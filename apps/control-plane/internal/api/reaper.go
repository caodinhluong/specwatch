package api

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

// The reaper guarantees that every job reaches a terminal state, whatever happens to workers or to NATS.
// Before it existed, a run could stay "running" forever: there was no code path that noticed a lost message
// or a dead worker.
//
// Each tick performs four independent sweeps:
//
//  1. unpublished – jobs whose message was never accepted by JetStream (the control plane crashed or NATS
//     was down between the database commit and the publish) are published now. This is the outbox relay.
//  2. overdue     – running jobs older than JobMaxRuntimeSec are failed with a timeout.
//  3. orphaned    – running jobs whose lease expired more than JobOrphanGraceSec ago were abandoned by their
//     worker and JetStream did not hand them to another one; they are re-queued and republished, or failed
//     once JobMaxPublishes is reached.
//  4. stranded    – jobs still queued long after publishing while the consumer has nothing left to deliver
//     lost their message (stream wiped, MaxAge, redelivery limit); same treatment as orphaned.
//
// Every sweep claims rows with a single UPDATE ... RETURNING guarded by FOR UPDATE SKIP LOCKED, so several
// control-plane replicas can run the reaper at once without acting twice on the same job.

type ReaperStats struct {
	Published int // sweep 1
	TimedOut  int // sweep 2
	Requeued  int // sweeps 3 and 4
	Failed    int // sweeps 3 and 4, publish budget exhausted
}

func (st ReaperStats) any() bool {
	return st.Published+st.TimedOut+st.Requeued+st.Failed > 0
}

func (s *Server) reaperTick() time.Duration {
	if s.Cfg.ReaperTickSec > 0 {
		return time.Duration(s.Cfg.ReaperTickSec) * time.Second
	}
	return 30 * time.Second
}

func (s *Server) maxPublishes() int {
	if s.Cfg.JobMaxPublishes > 0 {
		return s.Cfg.JobMaxPublishes
	}
	return 3
}

func (s *Server) orphanGraceSec() int {
	if s.Cfg.JobOrphanGraceSec > 0 {
		return s.Cfg.JobOrphanGraceSec
	}
	return 150
}

func (s *Server) queuedRepublishSec() int {
	if s.Cfg.JobQueuedRepublishSec > 0 {
		return s.Cfg.JobQueuedRepublishSec
	}
	return 600
}

// StartReaper runs ReapOnce on a ticker until ctx is cancelled.
func (s *Server) StartReaper(ctx context.Context) {
	ticker := time.NewTicker(s.reaperTick())
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			tickCtx, cancel := context.WithTimeout(ctx, s.reaperTick())
			stats, err := s.ReapOnce(tickCtx)
			cancel()
			if err != nil {
				slog.ErrorContext(ctx, "reaper failed", "error", err)
			}
			if stats.any() {
				slog.WarnContext(ctx, "reaper acted on abandoned jobs", "published", stats.Published,
					"timedOut", stats.TimedOut, "requeued", stats.Requeued, "failed", stats.Failed)
			}
		}
	}
}

type reapedJob struct {
	id, runID, suiteID string
	payload            []byte
	publishCount       int
}

func collectReaped(rows pgx.Rows, err error) ([]reapedJob, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []reapedJob
	for rows.Next() {
		var j reapedJob
		if err := rows.Scan(&j.id, &j.runID, &j.suiteID, &j.payload, &j.publishCount); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// ReapOnce runs the four sweeps once. It is exported so tests can drive it deterministically.
func (s *Server) ReapOnce(ctx context.Context) (stats ReaperStats, err error) {
	defer func() {
		jobsReaped.Add(float64(stats.Published), "published")
		jobsReaped.Add(float64(stats.TimedOut), "timed_out")
		jobsReaped.Add(float64(stats.Requeued), "requeued")
		jobsReaped.Add(float64(stats.Failed), "failed")
	}()

	// --- 1. unpublished ---------------------------------------------------------------------------------
	// The 10 second floor leaves the request that created the run time to publish by itself.
	unpublished, err := collectReaped(s.Pool.Query(ctx, `
		SELECT j.id, j.run_id, j.suite_id, j.message_json, j.publish_count
		FROM job_executions j
		WHERE j.status = 'queued' AND j.last_published_at IS NULL AND j.message_json IS NOT NULL
		  AND j.created_at < NOW() - INTERVAL '10 seconds'
		ORDER BY j.created_at
		LIMIT 500`))
	if err != nil {
		return stats, fmt.Errorf("select unpublished jobs: %w", err)
	}
	for _, j := range unpublished {
		// Same message id as the original attempt: if that attempt did reach JetStream and only its
		// acknowledgement was lost, the duplicate window drops this copy.
		if err := s.Broker.PublishRaw(ctx, j.payload, jobMsgID(j.id, j.publishCount)); err != nil {
			return stats, fmt.Errorf("publish job %s: %w", j.id, err)
		}
		if _, err := s.Pool.Exec(ctx, `
			UPDATE job_executions SET last_published_at = NOW()
			WHERE id = $1 AND status = 'queued' AND last_published_at IS NULL`, j.id); err != nil {
			return stats, fmt.Errorf("mark job %s published: %w", j.id, err)
		}
		stats.Published++
	}

	// --- 2. overdue -------------------------------------------------------------------------------------
	overdue, err := collectReaped(s.Pool.Query(ctx, `
		UPDATE job_executions SET
			status = 'failed', finished_at = NOW(), lease_expires_at = NULL,
			error_message = 'timeout: job exceeded the maximum runtime of ' || $1::int || 's and was stopped by the control plane'
		WHERE id IN (
			SELECT id FROM job_executions
			WHERE status = 'running' AND started_at < NOW() - make_interval(secs => $1::int)
			FOR UPDATE SKIP LOCKED
		)
		RETURNING id, run_id, suite_id, NULL::jsonb, publish_count`, s.maxRuntimeSec()))
	if err != nil {
		return stats, fmt.Errorf("fail overdue jobs: %w", err)
	}
	stats.TimedOut = len(overdue)
	s.rollupReaped(ctx, overdue)

	// --- 3. orphaned ------------------------------------------------------------------------------------
	if err := s.requeueOrFail(ctx, &stats,
		`status = 'running' AND lease_expires_at IS NOT NULL AND lease_expires_at < NOW() - make_interval(secs => $2::int)`,
		s.orphanGraceSec(),
		"worker lost: the worker stopped renewing its lease and no other worker picked the job up",
	); err != nil {
		return stats, err
	}

	// --- 4. stranded ------------------------------------------------------------------------------------
	// A job can legitimately wait in the queue for a long time behind other work, so age alone proves
	// nothing. Only when the consumer is completely idle is a still-queued job known to have no message.
	idle, err := s.Broker.ConsumerIdle(ctx)
	if err != nil {
		return stats, fmt.Errorf("consumer info: %w", err)
	}
	if idle {
		if err := s.requeueOrFail(ctx, &stats,
			`status = 'queued' AND last_published_at IS NOT NULL AND last_published_at < NOW() - make_interval(secs => $2::int)
			 AND EXISTS (SELECT 1 FROM runs r WHERE r.id = job_executions.run_id AND r.status <> 'cancelled')`,
			s.queuedRepublishSec(),
			"never executed: the job's queue message was lost and re-publishing did not get it picked up",
		); err != nil {
			return stats, err
		}
	}

	return stats, nil
}

// requeueOrFail handles one class of abandoned jobs. Jobs with publish budget left go back to queued with a
// fresh message; the rest are failed with reason so their run can finish.
func (s *Server) requeueOrFail(ctx context.Context, stats *ReaperStats, condition string, ageSec int, reason string) error {
	exhausted, err := collectReaped(s.Pool.Query(ctx, `
		UPDATE job_executions SET
			status = 'failed', finished_at = NOW(), lease_expires_at = NULL, error_message = $3
		WHERE id IN (
			SELECT id FROM job_executions
			WHERE `+condition+` AND (publish_count >= $1::int OR message_json IS NULL)
			FOR UPDATE SKIP LOCKED
		)
		RETURNING id, run_id, suite_id, NULL::jsonb, publish_count`, s.maxPublishes(), ageSec, reason))
	if err != nil {
		return fmt.Errorf("fail abandoned jobs: %w", err)
	}
	stats.Failed += len(exhausted)
	s.rollupReaped(ctx, exhausted)

	// last_published_at is cleared, which hands the actual publish to sweep 1's contract: if the publish
	// below fails, the next tick retries it.
	requeued, err := collectReaped(s.Pool.Query(ctx, `
		UPDATE job_executions SET
			status = 'queued', worker_id = '', started_at = NULL, lease_expires_at = NULL,
			publish_count = publish_count + 1, last_published_at = NULL
		WHERE id IN (
			SELECT id FROM job_executions
			WHERE `+condition+` AND publish_count < $1::int AND message_json IS NOT NULL
			FOR UPDATE SKIP LOCKED
		)
		RETURNING id, run_id, suite_id, message_json, publish_count`, s.maxPublishes(), ageSec))
	if err != nil {
		return fmt.Errorf("requeue abandoned jobs: %w", err)
	}
	for _, j := range requeued {
		if err := s.Broker.PublishRaw(ctx, j.payload, jobMsgID(j.id, j.publishCount)); err != nil {
			return fmt.Errorf("republish job %s: %w", j.id, err)
		}
		if _, err := s.Pool.Exec(ctx, `
			UPDATE job_executions SET last_published_at = NOW()
			WHERE id = $1 AND status = 'queued' AND last_published_at IS NULL`, j.id); err != nil {
			return fmt.Errorf("mark job %s republished: %w", j.id, err)
		}
		stats.Requeued++
	}
	return nil
}

// rollupReaped recomputes the runs touched by jobs the reaper just failed and emits the same events and
// webhook a worker-reported failure would.
func (s *Server) rollupReaped(ctx context.Context, jobs []reapedJob) {
	for _, j := range jobs {
		jobsFinished.Add(1, "failed")
		tx, err := s.Pool.Begin(ctx)
		if err != nil {
			slog.ErrorContext(ctx, "reaper: updating the run failed", "runId", j.runID, "error", err)
			continue
		}
		rollup, err := s.recomputeRunRollupTx(ctx, tx, j.runID)
		if err == nil {
			err = tx.Commit(ctx)
		}
		if err != nil {
			_ = tx.Rollback(ctx)
			slog.ErrorContext(ctx, "reaper: updating the run failed", "runId", j.runID, "error", err)
			continue
		}
		s.announceRollup(j.suiteID, j.runID, j.id, "failed", map[string]any{"reaped": true}, rollup)
	}
}
