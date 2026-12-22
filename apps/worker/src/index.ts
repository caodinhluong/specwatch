import os from 'node:os';
import { connect, StringCodec } from 'nats';
import { chromium } from 'playwright';
import { ArtifactStorage } from './s3.js';
import { executePlaywrightShard, type JobMessage } from './executor.js';

const STREAM_NAME = 'SPECWATCH_JOBS';
const CONSUMER_NAME = 'specwatch-playwright-workers';

const natsUrl = process.env.NATS_URL || 'nats://localhost:4222';
const controlPlaneUrl = (process.env.CONTROL_PLANE_URL || 'http://localhost:8080').replace(/\/$/, '');
const workerId = process.env.WORKER_ID || `worker-${os.hostname()}-${process.pid}`;
const concurrency = Math.max(1, Number(process.env.WORKER_CONCURRENCY || 2));

const storage = new ArtifactStorage({
  endpoint: process.env.MINIO_ENDPOINT || 'http://localhost:9000',
  accessKey: process.env.MINIO_ACCESS_KEY || 'specwatch',
  secretKey: process.env.MINIO_SECRET_KEY || 'specwatch_secret',
  bucket: process.env.MINIO_BUCKET || 'specwatch-artifacts',
});

const sc = StringCodec();

async function notifyControlPlane(path: string, body: unknown): Promise<void> {
  const res = await fetch(`${controlPlaneUrl}${path}`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
    signal: AbortSignal.timeout(15_000),
  });
  if (!res.ok) {
    const text = await res.text().catch(() => '');
    throw new Error(`Control plane ${path} failed (${res.status}): ${text}`);
  }
}

async function main() {
  console.log(
    `[specwatch-worker] Starting ${workerId} (concurrency=${concurrency}) | nats=${natsUrl} | cp=${controlPlaneUrl}`,
  );

  const nc = await connect({ servers: natsUrl, name: workerId, maxReconnectAttempts: -1 });
  const js = nc.jetstream();

  // Wait for durable consumer created by control-plane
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

  const launchOpts: Parameters<typeof chromium.launch>[0] = { headless: true };
  if (process.env.CHROMIUM_EXECUTABLE_PATH) {
    launchOpts.executablePath = process.env.CHROMIUM_EXECUTABLE_PATH;
  }
  const browser = await chromium.launch(launchOpts);
  console.log('[specwatch-worker] Chromium browser ready. Listening for sharded jobs...');

  let shuttingDown = false;
  const shutdown = async () => {
    shuttingDown = true;
    await browser.close().catch(() => {});
    await nc.drain().catch(() => {});
    process.exit(0);
  };
  process.on('SIGINT', shutdown);
  process.on('SIGTERM', shutdown);

  const messages = await consumer.consume({ max_messages: concurrency });
  const inFlight = new Set<Promise<void>>();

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
        await notifyControlPlane(`/v1/internal/jobs/${job.jobId}/start`, { workerId });
        const report = await executePlaywrightShard(browser, storage, workerId, job);
        await notifyControlPlane(`/v1/internal/jobs/${job.jobId}/complete`, report);
        msg.ack();
        console.log(
          `[specwatch-worker] Completed shard=${job.shardKey} status=${report.status} diff=${report.diffRatioPct}% (${report.durationMs}ms)`,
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
