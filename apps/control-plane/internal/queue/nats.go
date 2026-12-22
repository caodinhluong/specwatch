package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/caodinhluong/specwatch/control-plane/internal/matrix"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

const (
	StreamName   = "SPECWATCH_JOBS"
	SubjectName  = "specwatch.jobs.execute"
	ConsumerName = "specwatch-playwright-workers"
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
	BaselineS3Key    string            `json:"baselineS3Key"`
	DiffThresholdPct float64           `json:"diffThresholdPct"`
}

type Broker struct {
	Conn *nats.Conn
	JS   jetstream.JetStream
}

func Connect(ctx context.Context, natsURL string) (*Broker, error) {
	nc, err := nats.Connect(natsURL,
		nats.Name("specwatch-control-plane"),
		nats.MaxReconnects(10),
		nats.ReconnectWait(2*time.Second),
	)
	if err != nil {
		return nil, fmt.Errorf("nats.Connect: %w", err)
	}

	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("jetstream.New: %w", err)
	}

	_, err = js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name:      StreamName,
		Subjects:  []string{SubjectName},
		Retention: jetstream.WorkQueuePolicy,
		Storage:   jetstream.FileStorage,
		MaxAge:    24 * time.Hour,
	})
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("create jetstream stream: %w", err)
	}

	_, err = js.CreateOrUpdateConsumer(ctx, StreamName, jetstream.ConsumerConfig{
		Durable:       ConsumerName,
		AckPolicy:     jetstream.AckExplicitPolicy,
		AckWait:       90 * time.Second,
		MaxDeliver:    3,
		FilterSubject: SubjectName,
	})
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("create jetstream consumer: %w", err)
	}

	return &Broker{Conn: nc, JS: js}, nil
}

func (b *Broker) PublishJob(ctx context.Context, msg JobMessage) error {
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	_, err = b.JS.Publish(ctx, SubjectName, payload, jetstream.WithMsgID(msg.JobID))
	return err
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
