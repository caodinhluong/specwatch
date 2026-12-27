package matrix

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// ReservedVarBaseURL is injected by ExpandMatrix from the suite's target. Letting a dataset row or a
// per-run override redefine it would let whoever can trigger a run point the browser at any address.
const ReservedVarBaseURL = "baseUrl"

type Step struct {
	Action    string `json:"action"` // goto | fill | click | selectOption | hover | press | waitForSelector | waitForTimeout | assertVisible | assertText | assertUrl | assertAttribute | assertCount | injectCss | screenshot
	Target    string `json:"target,omitempty"`
	Value     string `json:"value,omitempty"`
	Expected  string `json:"expected,omitempty"` // for goto: the HTTP status, if an error page is what is being tested
	Attribute string `json:"attribute,omitempty"`
	Exact     bool   `json:"exact,omitempty"` // text, URL and attribute assertions: equal instead of contains
}

var SupportedActions = map[string]bool{
	"goto":            true,
	"fill":            true,
	"click":           true,
	"selectOption":    true,
	"hover":           true,
	"press":           true,
	"waitForSelector": true,
	"waitForTimeout":  true,
	"assertVisible":   true,
	"assertText":      true,
	"assertUrl":       true,
	"assertAttribute": true,
	"assertCount":     true,
	"injectCss":       true,
	"screenshot":      true,
}

type DatasetRow struct {
	Name string            `json:"name"`
	Vars map[string]string `json:"vars"`
}

type Viewport struct {
	Name   string `json:"name"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type ExpandedShard struct {
	ShardKey string            `json:"shardKey"`
	RowIndex int               `json:"rowIndex"`
	RowName  string            `json:"rowName"`
	RowVars  map[string]string `json:"rowVars"`
	Viewport Viewport          `json:"viewport"`
	Steps    []Step            `json:"steps"`
}

var (
	placeholderRe = regexp.MustCompile(`\{\{\s*([a-zA-Z0-9_.-]+)\s*\}\}`)
	nonSlugRe     = regexp.MustCompile(`[^a-z0-9]+`)
)

// foldToASCII strips combining marks after canonical decomposition so "Gói Pro" becomes "Goi Pro"
// instead of losing the accented letters entirely ("g-i-pro"), which made distinct rows collide.
func foldToASCII(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range norm.NFD.String(raw) {
		switch {
		case unicode.Is(unicode.Mn, r):
			continue
		case r == 'đ' || r == 'Đ':
			b.WriteByte('d')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func Slugify(raw string) string {
	s := strings.ToLower(strings.TrimSpace(foldToASCII(raw)))
	s = nonSlugRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		return "default"
	}
	return s
}

func SanitizeSelectors(selectors []string) []string {
	out := make([]string, 0, len(selectors))
	seen := make(map[string]bool)
	for _, s := range selectors {
		t := strings.TrimSpace(s)
		if t == "" || len(t) > 200 || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

func Interpolate(template string, vars map[string]string) (string, error) {
	if !strings.Contains(template, "{{") {
		return template, nil
	}
	var missing []string
	out := placeholderRe.ReplaceAllStringFunc(template, func(match string) string {
		sub := placeholderRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		key := sub[1]
		val, ok := vars[key]
		if !ok {
			missing = append(missing, key)
			return match
		}
		return val
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("missing template variables: %s", strings.Join(missing, ", "))
	}
	return out, nil
}

// ExpandMatrix computes the Cartesian product of dataset rows x viewports,
// interpolating {{var}} placeholders across every Playwright step.
func ExpandMatrix(
	baseURL string,
	steps []Step,
	dataset []DatasetRow,
	viewports []Viewport,
) ([]ExpandedShard, error) {
	if len(steps) == 0 {
		return nil, fmt.Errorf("suite must define at least one step")
	}
	for idx, st := range steps {
		if !SupportedActions[st.Action] {
			return nil, fmt.Errorf("step %d uses unsupported action %q", idx+1, st.Action)
		}
	}

	rows := dataset
	if len(rows) == 0 {
		rows = []DatasetRow{{Name: "default", Vars: map[string]string{}}}
	}
	vps := viewports
	if len(vps) == 0 {
		vps = []Viewport{{Name: "desktop", Width: 1440, Height: 900}}
	}

	shards := make([]ExpandedShard, 0, len(rows)*len(vps))
	seenKeys := make(map[string]string, len(rows)*len(vps))
	for rIdx, row := range rows {
		rowName := strings.TrimSpace(row.Name)
		if rowName == "" {
			rowName = fmt.Sprintf("row-%d", rIdx+1)
		}
		if _, clash := row.Vars[ReservedVarBaseURL]; clash {
			return nil, fmt.Errorf("row %q: variable %q is reserved and cannot be set by a dataset row or a run override", rowName, ReservedVarBaseURL)
		}

		// Merge baseUrl into variables so steps can reference {{baseUrl}}
		mergedVars := make(map[string]string, len(row.Vars)+1)
		mergedVars["baseUrl"] = strings.TrimRight(baseURL, "/")
		for k, v := range row.Vars {
			mergedVars[k] = v
		}

		for _, vp := range vps {
			if vp.Width < 200 || vp.Height < 200 {
				return nil, fmt.Errorf("invalid viewport dimensions for %q: %dx%d", vp.Name, vp.Width, vp.Height)
			}
			vpName := Slugify(vp.Name)
			expandedSteps := make([]Step, 0, len(steps))
			for sIdx, st := range steps {
				target, err := Interpolate(st.Target, mergedVars)
				if err != nil {
					return nil, fmt.Errorf("row %q step %d target: %w", rowName, sIdx+1, err)
				}
				value, err := Interpolate(st.Value, mergedVars)
				if err != nil {
					return nil, fmt.Errorf("row %q step %d value: %w", rowName, sIdx+1, err)
				}
				expected, err := Interpolate(st.Expected, mergedVars)
				if err != nil {
					return nil, fmt.Errorf("row %q step %d expected: %w", rowName, sIdx+1, err)
				}
				attr, err := Interpolate(st.Attribute, mergedVars)
				if err != nil {
					return nil, fmt.Errorf("row %q step %d attribute: %w", rowName, sIdx+1, err)
				}
				expandedSteps = append(expandedSteps, Step{
					Action:    st.Action,
					Target:    target,
					Value:     value,
					Expected:  expected,
					Attribute: attr,
					Exact:     st.Exact,
				})
			}

			shardKey := fmt.Sprintf("%s__%s", Slugify(rowName), vpName)
			label := fmt.Sprintf("row %q / viewport %q", rowName, vp.Name)
			if prev, dup := seenKeys[shardKey]; dup {
				return nil, fmt.Errorf("%s and %s both map to shard key %q; rename one of them", prev, label, shardKey)
			}
			seenKeys[shardKey] = label

			shards = append(shards, ExpandedShard{
				ShardKey: shardKey,
				RowIndex: rIdx,
				RowName:  rowName,
				RowVars:  row.Vars,
				Viewport: Viewport{Name: vpName, Width: vp.Width, Height: vp.Height},
				Steps:    expandedSteps,
			})
		}
	}

	return shards, nil
}

// ComputeHMACSignature returns "sha256=<hex>" for GitHub-style webhook verification.
func ComputeHMACSignature(payload []byte, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func VerifyHMACSignature(payload []byte, signatureHeader string, secret string) bool {
	if secret == "" || signatureHeader == "" {
		return false
	}
	expected := ComputeHMACSignature(payload, secret)
	return hmac.Equal([]byte(expected), []byte(strings.TrimSpace(signatureHeader)))
}
