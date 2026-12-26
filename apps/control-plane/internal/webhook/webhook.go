package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/caodinhluong/specwatch/control-plane/internal/matrix"
	"github.com/caodinhluong/specwatch/control-plane/internal/netguard"
)

// defaultClient is used when the caller passes no client. It is the strict guard: public destinations only,
// redirects re-validated, the dialled address checked. There is deliberately no unguarded fallback.
var defaultClient = netguard.NewPolicy(nil).HTTPClient(8 * time.Second)

type Format string

const (
	FormatGeneric Format = "generic"
	FormatSlack   Format = "slack"
	FormatDiscord Format = "discord"
)

type RunNotification struct {
	Event            string    `json:"event"` // specwatch.run_failed | specwatch.run_passed | specwatch.webhook_test
	SuiteID          string    `json:"suiteId"`
	SuiteName        string    `json:"suiteName"`
	RunID            string    `json:"runId,omitempty"`
	Status           string    `json:"status"`
	GitBranch        string    `json:"gitBranch,omitempty"`
	GitSHA           string    `json:"gitSha,omitempty"`
	TotalJobs        int       `json:"totalJobs"`
	PassedJobs       int       `json:"passedJobs"`
	FailedJobs       int       `json:"failedJobs"`
	VisualDiffsCount int       `json:"visualDiffsCount"`
	FlakyJobs        int       `json:"flakyJobs"`
	TriggeredAt      time.Time `json:"triggeredAt"`
}

func FormatPayload(format Format, p RunNotification) map[string]any {
	summary := fmt.Sprintf("%d/%d passed · %d failed · %d visual diffs · %d flaky",
		p.PassedJobs, p.TotalJobs, p.FailedJobs, p.VisualDiffsCount, p.FlakyJobs)
	if p.Event == "specwatch.webhook_test" {
		summary = "HMAC-SHA256 connectivity verification ping from SpecWatch v2"
	}

	switch format {
	case FormatSlack:
		return map[string]any{
			"text": fmt.Sprintf("[SpecWatch] %s — %s", p.SuiteName, p.Status),
			"blocks": []map[string]any{
				{
					"type": "header",
					"text": map[string]string{
						"type": "plain_text",
						"text": fmt.Sprintf("SpecWatch %s: %s", p.Status, p.SuiteName),
					},
				},
				{
					"type": "section",
					"text": map[string]string{
						"type": "mrkdwn",
						"text": fmt.Sprintf("*Event:* `%s`\n*Summary:* %s\n*Branch:* `%s`", p.Event, summary, p.GitBranch),
					},
				},
			},
		}
	case FormatDiscord:
		color := 0x10b981
		if p.Status == "failed" {
			color = 0xf43f5e
		}
		return map[string]any{
			"username": "SpecWatch Runner",
			"embeds": []map[string]any{
				{
					"title":       fmt.Sprintf("%s (%s)", p.SuiteName, p.Status),
					"description": summary,
					"color":       color,
					"fields": []map[string]any{
						{"name": "Event", "value": p.Event, "inline": true},
						{"name": "Branch", "value": p.GitBranch, "inline": true},
					},
					"timestamp": p.TriggeredAt.UTC().Format(time.RFC3339),
				},
			},
		}
	default:
		return map[string]any{
			"event":            p.Event,
			"suiteId":          p.SuiteID,
			"suiteName":        p.SuiteName,
			"runId":            p.RunID,
			"status":           p.Status,
			"gitBranch":        p.GitBranch,
			"gitSha":           p.GitSHA,
			"totalJobs":        p.TotalJobs,
			"passedJobs":       p.PassedJobs,
			"failedJobs":       p.FailedJobs,
			"visualDiffsCount": p.VisualDiffsCount,
			"flakyJobs":        p.FlakyJobs,
			"triggeredAt":      p.TriggeredAt.UTC().Format(time.RFC3339),
		}
	}
}

type DeliveryResult struct {
	HTTPStatus int
	LatencyMs  int
	Error      string
}

func Deliver(
	ctx context.Context,
	client *http.Client,
	targetURL string,
	format Format,
	secret string,
	payload RunNotification,
) DeliveryResult {
	if client == nil {
		client = defaultClient
	}
	bodyObj := FormatPayload(format, payload)
	raw, err := json.Marshal(bodyObj)
	if err != nil {
		return DeliveryResult{Error: err.Error()}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(raw))
	if err != nil {
		return DeliveryResult{Error: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "SpecWatch-Webhook/2.0")
	if secret != "" {
		req.Header.Set("X-SpecWatch-Signature-256", matrix.ComputeHMACSignature(raw, secret))
	}

	started := time.Now()
	resp, err := client.Do(req)
	latency := int(time.Since(started).Milliseconds())
	if err != nil {
		return DeliveryResult{LatencyMs: latency, Error: err.Error()}
	}
	defer resp.Body.Close()

	res := DeliveryResult{
		HTTPStatus: resp.StatusCode,
		LatencyMs:  latency,
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		res.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	return res
}
