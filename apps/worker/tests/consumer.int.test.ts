import { AckPolicy, connect, type JetStreamManager, type NatsConnection, RetentionPolicy, StorageType } from 'nats';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import type { ControlPlane } from '../src/controlPlane.js';
import type { JobExecutionReport, JobMessage } from '../src/executor.js';
import { handleDelivery } from '../src/jobRunner.js';
import { runPullLoop } from '../src/pullLoop.js';

const RUN = process.env.RUN_INTEGRATION === 'true';
const sleep = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms));

/**
 * Real NATS JetStream, real pull loop, real delivery handler; only Chromium and the control plane are faked.
 * The consumer's ack deadline is deliberately shorter than a job so that every job depends on the worker
 * extending it, and the stream is a work queue like production.
 */
describe.skipIf(!RUN)('Layer 3c — Real NATS JetStream: one message per free slot, no duplicate runs', () => {
  const stream = `SPECWATCH_TEST_${Date.now()}`;
  const subject = `${stream}.jobs`;
  const durable = 'workers';
  let nc: NatsConnection;
  let jsm: JetStreamManager;

  beforeAll(async () => {
    nc = await connect({ servers: process.env.NATS_URL || 'nats://127.0.0.1:4222' });
    jsm = await nc.jetstreamManager();
    await jsm.streams.add({ name: stream, subjects: [subject], retention: RetentionPolicy.Workqueue, storage: StorageType.Memory });
    await jsm.consumers.add(stream, {
      durable_name: durable,
      ack_policy: AckPolicy.Explicit,
      ack_wait: 1_000_000_000, // 1s, in nanoseconds
      max_deliver: 5,
    });
  }, 20_000);

  afterAll(async () => {
    await jsm?.streams.delete(stream).catch(() => {});
    await nc?.close();
  });

  it('runs every job exactly once although each job lasts longer than the ack deadline, and never holds more messages than slots', async () => {
    const JOBS = 12;
    const WORKERS = 2;
    const CONCURRENCY = 2;
    const JOB_MS = 2500; // 2.5x the consumer's ack deadline

    const js = nc.jetstream();
    for (let i = 0; i < JOBS; i++) {
      const job: JobMessage = {
        jobId: `job-${i}`,
        runId: 'run',
        suiteId: 'suite',
        shardKey: `shard-${i}`,
        rowName: `Row ${i}`,
        rowVars: {},
        viewport: { name: 'desktop', width: 800, height: 600 },
        steps: [],
        baselineS3Key: '',
        diffThresholdPct: 0.5,
      };
      await js.publish(subject, new TextEncoder().encode(JSON.stringify(job)), { msgID: job.jobId });
    }

    const executions = new Map<string, number>();
    const starts = new Map<string, number>();
    const completes = new Map<string, number>();
    const bump = (m: Map<string, number>, k: string) => m.set(k, (m.get(k) || 0) + 1);

    // A control plane that accepts everything: if JetStream redelivered a job, it WOULD run twice here.
    const controlPlane: ControlPlane = {
      startJob: async (id) => (bump(starts, id), { ok: true, skip: false, leaseSec: 60, maxRuntimeSec: 600 }),
      heartbeatJob: async () => true,
      releaseJob: async () => {},
      completeJob: async (id) => void bump(completes, id),
      workerHeartbeat: async () => {},
    };

    let stopping = false;
    let peakInFlight = 0;
    const loops = Array.from({ length: WORKERS }, (_v, w) => {
      const inFlight = new Set<Promise<void>>();
      return runPullLoop({
        getConsumer: () => js.consumers.get(stream, durable),
        concurrency: CONCURRENCY,
        shouldStop: () => stopping,
        inFlight,
        pullExpiresMs: 1000,
        log: () => {},
        handle: async (msg) => {
          peakInFlight = Math.max(peakInFlight, inFlight.size + 1);
          await handleDelivery(
            {
              controlPlane,
              workerId: `w${w}`,
              jobDeadlineSec: 60,
              heartbeatIntervalMs: 300, // extends the 1s ack deadline while the "browser" works
              log: () => {},
              execute: async (job) => {
                bump(executions, job.jobId);
                await sleep(JOB_MS);
                return { status: 'passed', attemptCount: 1, isFlaky: false, diffRatioPct: 0, durationMs: JOB_MS } as JobExecutionReport;
              },
            },
            msg,
          );
        },
      }).then(() => Promise.allSettled([...inFlight]));
    });

    // Sample what the server believes is out for delivery while the backlog drains.
    let peakAckPending = 0;
    let redelivered = 0;
    const deadline = Date.now() + 40_000;
    while (Date.now() < deadline) {
      const info = await jsm.consumers.info(stream, durable);
      peakAckPending = Math.max(peakAckPending, info.num_ack_pending);
      redelivered = Math.max(redelivered, info.num_redelivered);
      if (completes.size === JOBS && info.num_ack_pending === 0 && info.num_pending === 0) break;
      await sleep(100);
    }
    stopping = true;
    await Promise.all(loops);

    expect(completes.size).toBe(JOBS);
    expect([...executions.values()].every((n) => n === 1), `executions per job: ${JSON.stringify([...executions])}`).toBe(true);
    expect([...starts.values()].every((n) => n === 1)).toBe(true);
    expect([...completes.values()].every((n) => n === 1)).toBe(true);
    expect(redelivered).toBe(0);
    // The server never had more messages out than the fleet has slots (a buffering consumer would hold all 12).
    expect(peakAckPending).toBeLessThanOrEqual(WORKERS * CONCURRENCY);
    expect(peakAckPending).toBeGreaterThanOrEqual(2);
    expect(peakInFlight).toBeLessThanOrEqual(CONCURRENCY);

    const streamInfo = await jsm.streams.info(stream);
    expect(streamInfo.state.messages).toBe(0); // work queue fully drained
  }, 60_000);
});
