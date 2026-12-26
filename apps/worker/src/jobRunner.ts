/**
 * Lifecycle of one JetStream delivery: claim the job, keep the claim alive while Chromium works, report the
 * result exactly once, and decide what happens to the message (ack, nak with back-off, or term).
 *
 * The rules:
 *   - /start decides whether this delivery runs at all. A duplicate delivery, a cancelled run or a finished
 *     job is acknowledged without launching a browser context.
 *   - While the job runs, the message's ack deadline is extended (`working()`) and the control-plane lease is
 *     renewed. If the control plane says the job is no longer ours, the browser context is closed.
 *   - A job that exceeds its deadline is reported as failed with a timeout message.
 *   - Any other error hands the job back (release + nak with exponential back-off). On the last delivery the
 *     worker reports the failure instead, so a job never silently disappears with the message.
 */
import { ControlPlaneError, type ControlPlane } from './controlPlane.js';
import { JobAbortedError, type JobExecutionReport, type JobMessage } from './executor.js';

/** Must equal `MaxDeliver` of the consumer (apps/control-plane/internal/queue/nats.go). */
export const MAX_DELIVER = 5;

/** The part of a JetStream message the runner uses; tests substitute a fake. */
export interface QueueMessage {
  data: Uint8Array;
  info: { deliveryCount: number };
  ack(): void;
  nak(delayMs?: number): void;
  term(reason?: string): void;
  working(): void;
}

export type ExecuteFn = (job: JobMessage, signal: AbortSignal) => Promise<JobExecutionReport>;

export interface RunnerDeps {
  controlPlane: ControlPlane;
  execute: ExecuteFn;
  workerId: string;
  jobDeadlineSec: number;
  /** Fires when the worker is shutting down and in-flight jobs must be handed back. */
  shutdownSignal?: AbortSignal;
  log?: (line: string) => void;
  /** Overridable for tests. */
  heartbeatIntervalMs?: number;
}

export type Outcome =
  | 'malformed'
  | 'unknown-job'
  | 'skipped'
  | 'completed'
  | 'timed-out'
  | 'ownership-lost'
  | 'handed-back'
  | 'failed-final';

/** 2s, 4s, 8s, 16s ... capped at 30s. */
export function backoffMs(deliveryCount: number): number {
  return Math.min(30_000, 1000 * 2 ** Math.max(1, deliveryCount));
}

function emptyReport(workerId: string, durationMs: number, errorMessage: string): JobExecutionReport {
  return {
    status: 'failed',
    durationMs,
    attemptCount: 1,
    isFlaky: false,
    assertions: [],
    consoleErrors: [],
    networkErrors: [],
    metrics: { ttfbMs: 0, domContentLoadedMs: 0, loadMs: 0, resourceCount: 0, slowRequestsCount: 0 },
    maskedBoxes: [],
    actualS3Key: '',
    diffS3Key: '',
    diffPixels: 0,
    totalPixels: 0,
    diffRatioPct: 0,
    errorMessage,
    workerId,
    width: 0,
    height: 0,
  };
}

export async function handleDelivery(deps: RunnerDeps, msg: QueueMessage): Promise<Outcome> {
  const log = deps.log ?? ((line: string) => console.log(line));
  const cp = deps.controlPlane;
  const delivery = msg.info.deliveryCount;

  let job: JobMessage;
  try {
    job = JSON.parse(new TextDecoder().decode(msg.data)) as JobMessage;
    if (!job || typeof job.jobId !== 'string' || !job.jobId || !Array.isArray(job.steps)) {
      throw new Error('missing jobId or steps');
    }
  } catch (err) {
    log(`[specwatch-worker] Malformed job payload, terminating message: ${err instanceof Error ? err.message : err}`);
    msg.term('malformed payload');
    return 'malformed';
  }

  // --- claim -------------------------------------------------------------------------------------------
  let lease: Awaited<ReturnType<ControlPlane['startJob']>>;
  try {
    lease = await cp.startJob(job.jobId);
  } catch (err) {
    if (err instanceof ControlPlaneError && err.status === 404) {
      log(`[specwatch-worker] Job ${job.jobId} no longer exists, terminating message`);
      msg.term('unknown job');
      return 'unknown-job';
    }
    log(`[specwatch-worker] /start failed for shard=${job.shardKey} (delivery ${delivery}): ${err instanceof Error ? err.message : err}`);
    msg.nak(backoffMs(delivery));
    return 'handed-back';
  }
  if (lease.skip) {
    log(`[specwatch-worker] Skipping shard=${job.shardKey}: ${lease.reason || 'not runnable'}`);
    msg.ack();
    return 'skipped';
  }
  // The queue message may predate the latest approval; the control plane's answer is authoritative.
  job.baselineS3Key = lease.baselineS3Key || '';

  // --- run ---------------------------------------------------------------------------------------------
  const started = Date.now();
  const abort = new AbortController();
  let timedOut = false;
  let ownershipLost = false;
  let shuttingDown = false;

  const leaseSec = lease.leaseSec && lease.leaseSec > 0 ? lease.leaseSec : 60;
  const deadlineSec = Math.max(
    1,
    Math.min(deps.jobDeadlineSec, lease.maxRuntimeSec && lease.maxRuntimeSec > 0 ? lease.maxRuntimeSec : Infinity),
  );
  const beatMs = deps.heartbeatIntervalMs ?? Math.max(1000, Math.min(20_000, Math.floor((leaseSec * 1000) / 3)));

  const deadlineTimer = setTimeout(() => {
    timedOut = true;
    abort.abort(new Error(`timeout: job exceeded the ${deadlineSec}s deadline on ${deps.workerId}`));
  }, deadlineSec * 1000);

  let beating = false;
  const beatTimer = setInterval(() => {
    msg.working();
    if (beating) return;
    beating = true;
    cp.heartbeatJob(job.jobId)
      .then((alive) => {
        if (!alive && !abort.signal.aborted) {
          ownershipLost = true;
          abort.abort(new Error('the control plane no longer assigns this job to this worker'));
        }
      })
      .catch((err: unknown) => {
        // A missed beat is not fatal: the lease outlives several of them, and /complete is idempotent.
        log(`[specwatch-worker] Job heartbeat failed for shard=${job.shardKey}: ${err instanceof Error ? err.message : err}`);
      })
      .finally(() => {
        beating = false;
      });
  }, beatMs);

  const onShutdown = () => {
    shuttingDown = true;
    abort.abort(new Error('worker is shutting down'));
  };
  if (deps.shutdownSignal?.aborted) onShutdown();
  else deps.shutdownSignal?.addEventListener('abort', onShutdown, { once: true });

  const stopTimers = () => {
    clearTimeout(deadlineTimer);
    clearInterval(beatTimer);
    deps.shutdownSignal?.removeEventListener('abort', onShutdown);
  };

  const handBack = async (why: string): Promise<Outcome> => {
    if (delivery >= MAX_DELIVER) {
      // JetStream will not deliver this message again, so the failure has to be recorded now.
      const message = `worker error after ${delivery} deliveries: ${why}`.slice(0, 1000);
      try {
        await cp.completeJob(job.jobId, emptyReport(deps.workerId, Date.now() - started, message));
        msg.ack();
      } catch (err) {
        log(`[specwatch-worker] Could not report final failure of shard=${job.shardKey}: ${err instanceof Error ? err.message : err}`);
        msg.term('delivery budget exhausted');
      }
      return 'failed-final';
    }
    // Free the job so that whichever worker gets the redelivery may start it straight away.
    await cp.releaseJob(job.jobId).catch((err: unknown) => {
      log(`[specwatch-worker] Release failed for shard=${job.shardKey}: ${err instanceof Error ? err.message : err}`);
    });
    msg.nak(shuttingDown ? 1000 : backoffMs(delivery));
    return 'handed-back';
  };

  try {
    let report: JobExecutionReport;
    try {
      report = await deps.execute(job, abort.signal);
    } catch (err) {
      stopTimers();
      if (err instanceof JobAbortedError || abort.signal.aborted) {
        if (ownershipLost) {
          log(`[specwatch-worker] Stopped shard=${job.shardKey}: cancelled or reassigned by the control plane`);
          msg.ack();
          return 'ownership-lost';
        }
        if (timedOut) {
          const message = `timeout: job exceeded the ${deadlineSec}s deadline on ${deps.workerId}`;
          log(`[specwatch-worker] Shard ${job.shardKey} ${message}`);
          try {
            await cp.completeJob(job.jobId, emptyReport(deps.workerId, Date.now() - started, message));
            msg.ack();
            return 'timed-out';
          } catch (reportErr) {
            return await handBack(`${message}; reporting it failed: ${reportErr instanceof Error ? reportErr.message : reportErr}`);
          }
        }
        log(`[specwatch-worker] Handing back shard=${job.shardKey}: worker is shutting down`);
        return await handBack('worker shut down mid-job');
      }
      const why = err instanceof Error ? err.message : String(err);
      log(`[specwatch-worker] Shard ${job.shardKey} error on delivery ${delivery}/${MAX_DELIVER}: ${why}`);
      return await handBack(why);
    }

    stopTimers();
    try {
      await cp.completeJob(job.jobId, report);
    } catch (err) {
      const why = err instanceof Error ? err.message : String(err);
      log(`[specwatch-worker] /complete failed for shard=${job.shardKey} on delivery ${delivery}/${MAX_DELIVER}: ${why}`);
      if (delivery >= MAX_DELIVER) {
        msg.term('result could not be reported');
        return 'failed-final';
      }
      await cp.releaseJob(job.jobId).catch(() => {});
      msg.nak(backoffMs(delivery));
      return 'handed-back';
    }
    msg.ack();
    log(
      `[specwatch-worker] Completed shard=${job.shardKey} status=${report.status} attempts=${report.attemptCount} flaky=${report.isFlaky} diff=${report.diffRatioPct}% (${report.durationMs}ms)`,
    );
    return 'completed';
  } finally {
    stopTimers();
  }
}
