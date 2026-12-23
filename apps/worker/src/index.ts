import os from 'node:os';
import { connect, StringCodec } from 'nats';
import { chromium } from 'playwright';
import { ArtifactStorage } from './s3.js';
import { executePlaywrightShard, type JobMessage } from './executor.js';

const STREAM_NAME = 'SPECWATCH_JOBS';
const CONSUMER_NAME = 'specwatch-playwright-workers';

const natsUrl = process.env.NATS_URL || 'nats://localhost:4222';
const controlPlaneUrl = (process.env.CONTROL_PLANE_URL || 'http://localhost:8080').replace(/\/$/, '');
const workerToken = process.env.WORKER_TOKEN || 'specwatch-dev-worker-token';
const workerId = process.env.WORKER_ID || `worker-${os.hostname()}-${process.pid}`;
const concurrency = Math.max(1, Number(process.env.WORKER_CONCURRENCY || 2));

const storage = new ArtifactStorage({
  endpoint: process.env.MINIO_ENDPOINT || 'http://localhost:9000',
  accessKey: process.env.MINIO_ACCESS_KEY || 'specwatch',
  secretKey: process.env.MINIO_SECRET_KEY || 'specwatch_secret',
  bucket: process.env.MINIO_BUCKET || 'specwatch-artifacts',
});

const sc = StringCodec();

async function notifyControlPlane<T = Record<string, unknown>>(path: string, body: unknown): Promise<T> {
  const res = await fetch(`${controlPlaneUrl}${path}`, {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      'X-Worker-Token': workerToken,
    },
    body: JSON.stringify(body),
    signal: AbortSignal.timeout(15_000),
  });
  if (!res.ok) {
    const text = await res.text().catch(() => '');
    throw new Error(`Control plane ${path} failed (${res.status}): ${text}`);
  }
  return (await res.json().catch(() => ({}))) as T;
}

async function main() {
  console.log(
    `[specwatch-worker] Starting ${workerId} (concurrency=${concurrency}) | nats=${natsUrl} | cp=${controlPlaneUrl}`,
  );

  const nc = await connect({ servers: natsUrl, name: workerId, maxReconnectAttempts: -1 });
  const js = nc.jetstream();

  let consumer = null;
  for (let attempt = 1; attempt <= 20; attempt++) {
    try {
      consumer = await js.consumers.get(STREAM_NAME, CONSUMER_NAME);
      break;
    } catch {
      console.log(`[specwatch-worker] Waiting for JetStream consumer (${attempt}/20)...`);
      await new Promise((r) => setTimeout(r, 1500));
    }
  }
  if (!consumer) {
    throw new Error(`JetStream consumer ${STREAM_NAME}/${CONSUMER_NAME} unavailable`);
  }

  const launchOpts: Parameters<typeof chromium.launch>[0] = {
    headless: true,
    args: ['--no-sandbox', '--disable-setuid-sandbox'],
  };
  if (process.env.CHROMIUM_EXECUTABLE_PATH) {
    launchOpts.executablePath = process.env.CHROMIUM_EXECUTABLE_PATH;
  }
  const browser = await chromium.launch(launchOpts);
  const chromiumVersion = browser.version();
  console.log(`[specwatch-worker] Chromium ${chromiumVersion} ready. Listening for sharded jobs...`);

  const inFlight = new Set<Promise<void>>();
  let completedJobs = 0;

  const sendHeartbeat = () => {
    void notifyControlPlane('/v1/internal/workers/heartbeat', {
      workerId,
      hostname: os.hostname(),
      chromiumVersion,
      concurrency,
      inFlight: inFlight.size,
      completedJobs,
    }).catch((err) => {
      console.warn('[specwatch-worker] Heartbeat failed:', err instanceof Error ? err.message : err);
    });
  };

  sendHeartbeat();
  const heartbeatTimer = setInterval(sendHeartbeat, 10_000);

  let shuttingDown = false;
  const shutdown = async () => {
    shuttingDown = true;
    clearInterval(heartbeatTimer);
    await browser.close().catch(() => {});
    await nc.drain().catch(() => {});
    process.exit(0);
  };
  process.on('SIGINT', shutdown);
  process.on('SIGTERM', shutdown);

  const messages = await consumer.consume({ max_messages: concurrency });

  for await (const msg of messages) {
    if (shuttingDown) break;

    const task = (async () => {
      let job: JobMessage;
      try {
        job = JSON.parse(sc.decode(msg.data)) as JobMessage;
      } catch (err) {
        console.error('[specwatch-worker] Malformed job payload, terminating message:', err);
        msg.term();
        return;
      }

      try {
        const startAck = await notifyControlPlane<{ cancelled?: boolean }>(
          `/v1/internal/jobs/${job.jobId}/start`,
          { workerId },
        );
        if (startAck.cancelled) {
          console.log(`[specwatch-worker] Skipping cancelled shard=${job.shardKey}`);
          msg.ack();
          return;
        }

        const report = await executePlaywrightShard(browser, storage, workerId, job);
        await notifyControlPlane(`/v1/internal/jobs/${job.jobId}/complete`, report);
        completedJobs++;
        msg.ack();
        console.log(
          `[specwatch-worker] Completed shard=${job.shardKey} status=${report.status} attempts=${report.attemptCount} flaky=${report.isFlaky} diff=${report.diffRatioPct}% (${report.durationMs}ms)`,
        );
      } catch (err) {
        console.error(`[specwatch-worker] Shard ${job.shardKey} error, NAK for retry:`, err);
        msg.nak(3000);
      }
    })();

    inFlight.add(task);
    void task.finally(() => inFlight.delete(task));

    if (inFlight.size >= concurrency) {
      await Promise.race(inFlight);
    }
  }
}

main().catch((err) => {
  console.error('[specwatch-worker] Fatal error:', err);
  process.exit(1);
});
