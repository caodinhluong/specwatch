package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/caodinhluong/specwatch/control-plane/internal/matrix"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

const (
	StreamName    = "SPECWATCH_JOBS"
	SubjectName   = "specwatch.jobs.execute"
	ConsumerName  = "specwatch-playwright-workers"
	EventsSubject = "specwatch.events"

	// AckWait is how long JetStream waits for an ack or an in-progress signal before redelivering.
	// Workers send msg.working() every 20s, so a healthy job of any length is never redelivered, while a
	// crashed worker's job comes back within a minute.
	AckWait = 60 * time.Second
	// MaxDeliver bounds redelivery. Workers report the job as failed on the final delivery instead of
	// letting the message die silently; the control-plane reaper covers workers that crash on it.
	MaxDeliver = 5
	// MaxAckPending caps messages handed out but not yet acknowledged across all workers.
	MaxAckPending = 256
)

type JobMessage struct {
	JobID            string            `json:"jobId"`
	RunID            string            `json:"runId"`
	SuiteID          string            `json:"suiteId"`
	ShardKey         string            `json:"shardKey"`
	RowName          string            `json:"rowName"`
	RowVars          map[string]string `json:"rowVars"`
	Viewport         matrix.Viewport   `json:"viewport"`
	Steps            []matrix.Step     `json:"steps"`
	MaskSelectors    []string          `json:"maskSelectors"`
	MaxRetries       int               `json:"maxRetries"`
	BaselineS3Key    string            `json:"baselineS3Key"`
	DiffThresholdPct float64           `json:"diffThresholdPct"`
	MaxDiffPixels    int               `json:"maxDiffPixels"`
}

type LiveEvent struct {
	Type      string         `json:"type"`
	RunID     string         `json:"runId,omitempty"`
	SuiteID   string         `json:"suiteId,omitempty"`
	JobID     string         `json:"jobId,omitempty"`
	Timestamp string         `json:"timestamp"`
	Data      map[string]any `json:"data,omitempty"`
}

type Broker struct {
	Conn *nats.Conn
	JS   jetstream.JetStream
}

func Connect(ctx context.Context, natsURL string) (*Broker, error) {
	b := &Broker{}
	nc, err := nats.Connect(natsURL,
		nats.Name("specwatch-control-plane"),
		// Never give up: a control plane that stops reconnecting silently stops dispatching jobs.
		nats.MaxReconnects(-1),
		nats.ReconnectWait(2*time.Second),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			if err != nil { // nil means we closed the connection ourselves
				slog.Error("NATS disconnected", "error", err)
			}
		}),
		nats.ReconnectHandler(func(_ *nats.Conn) {
			slog.Info("NATS reconnected; re-asserting stream and consumer")
			rctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := b.EnsureTopology(rctx); err != nil {
				slog.Error("NATS topology re-assert failed", "error", err)
			}
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("nats.Connect: %w", err)
	}

	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("jetstream.New: %w", err)
	}
	b.Conn = nc
	b.JS = js

	if err := b.EnsureTopology(ctx); err != nil {
		nc.Close()
		return nil, err
	}
	return b, nil
}

// EnsureTopology creates or updates the job stream and the shared worker consumer. It is idempotent and is
// re-run after every reconnect so a NATS server that came back without its data is usable again.
func (b *Broker) EnsureTopology(ctx context.Context) error {
	_, err := b.JS.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name:       StreamName,
		Subjects:   []string{SubjectName},
		Retention:  jetstream.WorkQueuePolicy,
		Storage:    jetstream.FileStorage,
		MaxAge:     24 * time.Hour,
		Duplicates: 2 * time.Minute,
	})
	if err != nil {
		return fmt.Errorf("create jetstream stream: %w", err)
	}

	_, err = b.JS.CreateOrUpdateConsumer(ctx, StreamName, jetstream.ConsumerConfig{
		Durable:       ConsumerName,
		AckPolicy:     jetstream.AckExplicitPolicy,
		AckWait:       AckWait,
		MaxDeliver:    MaxDeliver,
		MaxAckPending: MaxAckPending,
		FilterSubject: SubjectName,
	})
	if err != nil {
		return fmt.Errorf("create jetstream consumer: %w", err)
	}
	return nil
}

// PublishRaw publishes an already-encoded job. msgID feeds JetStream's duplicate window, so re-sending the
// same (job, publish number) within two minutes cannot enqueue the shard twice.
func (b *Broker) PublishRaw(ctx context.Context, payload []byte, msgID string) error {
	_, err := b.JS.Publish(ctx, SubjectName, payload, jetstream.WithMsgID(msgID))
	return err
}

func (b *Broker) PublishJob(ctx context.Context, msg JobMessage, msgID string) error {
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return b.PublishRaw(ctx, payload, msgID)
}

// ConsumerInfo describes the shared worker consumer: what waits, what is being worked on, what came back. It
// fails when the stream or the consumer is missing.
func (b *Broker) ConsumerInfo(ctx context.Context) (*jetstream.ConsumerInfo, error) {
	cons, err := b.JS.Consumer(ctx, StreamName, ConsumerName)
	if err != nil {
		return nil, err
	}
	return cons.Info(ctx)
}

// ConsumerIdle reports whether the worker consumer has nothing left to deliver and nothing awaiting an ack.
// When that is true, any job still marked queued has lost its message.
func (b *Broker) ConsumerIdle(ctx context.Context) (bool, error) {
	info, err := b.ConsumerInfo(ctx)
	if err != nil {
		return false, err
	}
	return info.NumPending == 0 && info.NumAckPending == 0, nil
}

func (b *Broker) PublishEvent(ev LiveEvent) {
	if b == nil || b.Conn == nil {
		return
	}
	if ev.Timestamp == "" {
		ev.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	_ = b.Conn.Publish(EventsSubject, raw)
}

func (b *Broker) SubscribeEvents(handler func(ev LiveEvent)) (*nats.Subscription, error) {
	return b.Conn.Subscribe(EventsSubject, func(m *nats.Msg) {
		var ev LiveEvent
		if json.Unmarshal(m.Data, &ev) == nil {
			handler(ev)
		}
	})
}

func (b *Broker) StreamStats(ctx context.Context) (map[string]any, error) {
	stream, err := b.JS.Stream(ctx, StreamName)
	if err != nil {
		if errors.Is(err, jetstream.ErrStreamNotFound) {
			return map[string]any{"stream": StreamName, "messages": 0}, nil
		}
		return nil, err
	}
	info, err := stream.Info(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"stream":    StreamName,
		"messages":  info.State.Msgs,
		"consumers": info.State.Consumers,
	}, nil
}

func (b *Broker) Close() {
	b.Conn.Close()
}
