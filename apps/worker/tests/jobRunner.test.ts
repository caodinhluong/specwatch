import { describe, expect, it } from 'vitest';
import { ControlPlaneError, type ControlPlane, type StartResponse } from '../src/controlPlane.js';
import { JobAbortedError, type JobExecutionReport, type JobMessage } from '../src/executor.js';
import { backoffMs, handleDelivery, MAX_DELIVER, type ExecuteFn, type QueueMessage } from '../src/jobRunner.js';

const job = {
  jobId: '11111111-1111-4111-8111-111111111111',
  runId: 'run-1',
  suiteId: 'suite-1',
  shardKey: 'row__desktop',
  rowName: 'Row',
  rowVars: {},
  viewport: { name: 'desktop', width: 800, height: 600 },
  steps: [{ action: 'goto', target: 'https://example.com' }],
  baselineS3Key: 'baselines/suite-1/STALE.png',
  diffThresholdPct: 0.5,
} satisfies JobMessage;

function fakeMsg(deliveryCount = 1, data: unknown = job) {
  const events: string[] = [];
  const msg: QueueMessage = {
    data: new TextEncoder().encode(typeof data === 'string' ? data : JSON.stringify(data)),
    info: { deliveryCount },
    ack: () => events.push('ack'),
    nak: (ms) => events.push(`nak:${ms}`),
    term: (reason) => events.push(`term:${reason}`),
    working: () => events.push('working'),
  };
  return { msg, events, settled: () => events.filter((e) => e !== 'working') };
}

function fakeControlPlane(overrides: Partial<ControlPlane> & { start?: StartResponse } = {}) {
  const calls: Array<{ op: string; arg?: unknown }> = [];
  const cp: ControlPlane = {
    startJob: async (id) => {
      calls.push({ op: 'start', arg: id });
      return overrides.start ?? { ok: true, skip: false, baselineS3Key: 'baselines/suite-1/row__desktop.png', leaseSec: 60, maxRuntimeSec: 600 };
    },
    heartbeatJob: async () => {
      calls.push({ op: 'heartbeat' });
      return true;
    },
    releaseJob: async () => {
      calls.push({ op: 'release' });
    },
    completeJob: async (_id, report) => {
      calls.push({ op: 'complete', arg: report });
    },
    workerHeartbeat: async () => {},
    ...overrides,
  };
  return { cp, calls, ops: () => calls.map((c) => c.op) };
}

const passedReport = { status: 'passed', attemptCount: 1, isFlaky: false, diffRatioPct: 0, durationMs: 5 } as JobExecutionReport;
const quiet = () => {};

/** Resolves only when the signal fires, the way a hung page.goto() behaves once its context is closed. */
const hangUntilAborted: ExecuteFn = (_job, signal) =>
  new Promise((_resolve, reject) => {
    signal.addEventListener('abort', () => reject(new JobAbortedError('aborted')), { once: true });
  });

describe('worker job lifecycle', () => {
  it('runs a claimed job against the baseline returned by /start and acks after /complete', async () => {
    const { cp, ops, calls } = fakeControlPlane();
    const { msg, settled } = fakeMsg();
    let seenBaseline = '';
    const outcome = await handleDelivery(
      { controlPlane: cp, workerId: 'w1', jobDeadlineSec: 30, log: quiet, execute: async (j) => ((seenBaseline = j.baselineS3Key), passedReport) },
      msg,
    );
    expect(outcome).toBe('completed');
    expect(seenBaseline).toBe('baselines/suite-1/row__desktop.png'); // not the stale key from the queue message
    expect(ops()).toEqual(['start', 'complete']);
    expect(calls[1]!.arg).toBe(passedReport);
    expect(settled()).toEqual(['ack']);
  });

  it('clears the baseline when the control plane says there is none yet', async () => {
    const { cp } = fakeControlPlane({ start: { ok: true, skip: false, baselineS3Key: '' } });
    let seenBaseline = 'unset';
    await handleDelivery(
      { controlPlane: cp, workerId: 'w1', jobDeadlineSec: 30, log: quiet, execute: async (j) => ((seenBaseline = j.baselineS3Key), passedReport) },
      fakeMsg().msg,
    );
    expect(seenBaseline).toBe('');
  });

  it.each([
    ['cancelled', { ok: true, skip: true, cancelled: true, reason: 'cancelled' }],
    ['already finished', { ok: true, skip: true, reason: 'already passed' }],
    ['owned by a live worker', { ok: true, skip: true, reason: 'running on w9' }],
  ])('acks without running when the job is %s', async (_name, start) => {
    const { cp, ops } = fakeControlPlane({ start });
    const { msg, settled } = fakeMsg();
    let ran = false;
    const outcome = await handleDelivery(
      { controlPlane: cp, workerId: 'w1', jobDeadlineSec: 30, log: quiet, execute: async () => ((ran = true), passedReport) },
      msg,
    );
    expect(outcome).toBe('skipped');
    expect(ran).toBe(false);
    expect(ops()).toEqual(['start']);
    expect(settled()).toEqual(['ack']);
  });

  it('terminates malformed payloads and messages for jobs that no longer exist', async () => {
    const bad = fakeMsg(1, '{not json');
    expect(await handleDelivery({ controlPlane: fakeControlPlane().cp, workerId: 'w1', jobDeadlineSec: 30, log: quiet, execute: async () => passedReport }, bad.msg)).toBe('malformed');
    expect(bad.settled()).toEqual(['term:malformed payload']);

    const noSteps = fakeMsg(1, { jobId: 'x' });
    expect(await handleDelivery({ controlPlane: fakeControlPlane().cp, workerId: 'w1', jobDeadlineSec: 30, log: quiet, execute: async () => passedReport }, noSteps.msg)).toBe('malformed');

    const gone = fakeMsg();
    const { cp } = fakeControlPlane({
      startJob: async () => {
        throw new ControlPlaneError('/start', 404, 'job not found');
      },
    });
    expect(await handleDelivery({ controlPlane: cp, workerId: 'w1', jobDeadlineSec: 30, log: quiet, execute: async () => passedReport }, gone.msg)).toBe('unknown-job');
    expect(gone.settled()).toEqual(['term:unknown job']);
  });

  it('naks with growing back-off when the control plane is unreachable at /start', async () => {
    const { cp } = fakeControlPlane({
      startJob: async () => {
        throw new ControlPlaneError('/start', 503, 'down');
      },
    });
    const first = fakeMsg(1);
    const third = fakeMsg(3);
    const deps = { controlPlane: cp, workerId: 'w1', jobDeadlineSec: 30, log: quiet, execute: async () => passedReport };
    await handleDelivery(deps, first.msg);
    await handleDelivery(deps, third.msg);
    expect(first.settled()).toEqual(['nak:2000']);
    expect(third.settled()).toEqual(['nak:8000']);
    expect(backoffMs(10)).toBe(30_000);
  });

  it('hands the job back (release + nak) on an infrastructure error, so a redelivery can start at once', async () => {
    const { cp, ops } = fakeControlPlane();
    const { msg, settled } = fakeMsg(2);
    const outcome = await handleDelivery(
      {
        controlPlane: cp,
        workerId: 'w1',
        jobDeadlineSec: 30,
        log: quiet,
        execute: async () => {
          throw new Error('MinIO unreachable');
        },
      },
      msg,
    );
    expect(outcome).toBe('handed-back');
    expect(ops()).toEqual(['start', 'release']);
    expect(settled()).toEqual(['nak:4000']);
  });

  it('records a failure on the last delivery instead of letting the job vanish with the message', async () => {
    const { cp, calls, ops } = fakeControlPlane();
    const { msg, settled } = fakeMsg(MAX_DELIVER);
    const outcome = await handleDelivery(
      {
        controlPlane: cp,
        workerId: 'w1',
        jobDeadlineSec: 30,
        log: quiet,
        execute: async () => {
          throw new Error('MinIO unreachable');
        },
      },
      msg,
    );
    expect(outcome).toBe('failed-final');
    expect(ops()).toEqual(['start', 'complete']);
    const report = calls[1]!.arg as JobExecutionReport;
    expect(report.status).toBe('failed');
    expect(report.errorMessage).toContain(`after ${MAX_DELIVER} deliveries`);
    expect(report.errorMessage).toContain('MinIO unreachable');
    expect(settled()).toEqual(['ack']);
  });

  it('does not ack when the result could not be reported', async () => {
    const { cp, ops } = fakeControlPlane({
      completeJob: async () => {
        throw new ControlPlaneError('/complete', 500, 'db down');
      },
    });
    const { msg, settled } = fakeMsg(1);
    const outcome = await handleDelivery({ controlPlane: cp, workerId: 'w1', jobDeadlineSec: 30, log: quiet, execute: async () => passedReport }, msg);
    expect(outcome).toBe('handed-back');
    expect(ops()).toEqual(['start', 'release']);
    expect(settled()).toEqual(['nak:2000']);
  });

  it('reports a timeout when a job exceeds its deadline, bounded by the control plane limit', async () => {
    const { cp, calls } = fakeControlPlane({ start: { ok: true, skip: false, leaseSec: 60, maxRuntimeSec: 1 } });
    const { msg, settled } = fakeMsg();
    const started = Date.now();
    const outcome = await handleDelivery(
      { controlPlane: cp, workerId: 'w1', jobDeadlineSec: 999, log: quiet, execute: hangUntilAborted },
      msg,
    );
    expect(outcome).toBe('timed-out');
    expect(Date.now() - started).toBeLessThan(3000);
    const report = calls.find((c) => c.op === 'complete')!.arg as JobExecutionReport;
    expect(report.status).toBe('failed');
    expect(report.errorMessage).toMatch(/^timeout: job exceeded the 1s deadline/);
    expect(settled()).toEqual(['ack']);
  });

  it('extends the ack deadline, renews the lease, and stops when the control plane withdraws the job', async () => {
    let beats = 0;
    const { cp, ops } = fakeControlPlane({
      heartbeatJob: async () => {
        beats++;
        return beats < 3; // third beat: cancelled / taken over / past max runtime
      },
    });
    const { msg, events, settled } = fakeMsg();
    const outcome = await handleDelivery(
      { controlPlane: cp, workerId: 'w1', jobDeadlineSec: 30, log: quiet, heartbeatIntervalMs: 15, execute: hangUntilAborted },
      msg,
    );
    expect(outcome).toBe('ownership-lost');
    expect(beats).toBe(3);
    expect(events.filter((e) => e === 'working').length).toBeGreaterThanOrEqual(3);
    // Nothing is reported and nothing is released: the job is not ours any more.
    expect(ops()).toEqual(['start']);
    expect(settled()).toEqual(['ack']);
  });

  it('hands in-flight jobs back quickly on shutdown', async () => {
    const { cp, ops } = fakeControlPlane();
    const { msg, settled } = fakeMsg();
    const shutdown = new AbortController();
    setTimeout(() => shutdown.abort(), 20);
    const outcome = await handleDelivery(
      { controlPlane: cp, workerId: 'w1', jobDeadlineSec: 30, log: quiet, shutdownSignal: shutdown.signal, execute: hangUntilAborted },
      msg,
    );
    expect(outcome).toBe('handed-back');
    expect(ops()).toEqual(['start', 'release']);
    expect(settled()).toEqual(['nak:1000']);
  });
});
