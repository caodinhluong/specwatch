import os from 'node:os';
import { connect, type Consumer } from 'nats';
import { launchGuardedBrowser } from './browser.js';
import { loadConfig } from './config.js';
import { createControlPlaneClient } from './controlPlane.js';
import { EgressPolicy } from './egress.js';
import { executePlaywrightShard } from './executor.js';
import { handleDelivery } from './jobRunner.js';
import { runPullLoop } from './pullLoop.js';
import { ArtifactStorage } from './s3.js';

const STREAM_NAME = 'SPECWATCH_JOBS';
const CONSUMER_NAME = 'specwatch-playwright-workers';

const sleep = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms));

async function main() {
  const cfg = loadConfig();
  const policy = EgressPolicy.fromEnv(cfg.allowedTargetHosts);
  const storage = new ArtifactStorage(cfg.minio);
  const controlPlane = createControlPlaneClient(cfg.controlPlaneUrl, cfg.workerToken, cfg.workerId);

  console.log(
    `[specwatch-worker] Starting ${cfg.workerId} (concurrency=${cfg.concurrency}) | nats=${cfg.natsUrl} | cp=${cfg.controlPlaneUrl} | allowedTargetHosts=[${policy.allowList.join(', ')}]`,
  );

  const nc = await connect({ servers: cfg.natsUrl, name: cfg.workerId, maxReconnectAttempts: -1 });
  const js = nc.jetstream();

  const getConsumer = async (attempts: number): Promise<Consumer> => {
    for (let attempt = 1; ; attempt++) {
      try {
        return await js.consumers.get(STREAM_NAME, CONSUMER_NAME);
      } catch (err) {
        if (attempt >= attempts) {
          throw new Error(`JetStream consumer ${STREAM_NAME}/${CONSUMER_NAME} unavailable: ${err instanceof Error ? err.message : err}`);
        }
        console.log(`[specwatch-worker] Waiting for JetStream consumer (${attempt}/${attempts})...`);
        await sleep(1500);
      }
    }
  };
  let consumer = await getConsumer(20);

  const guarded = await launchGuardedBrowser(policy, {
    executablePath: cfg.chromiumExecutablePath,
    log: (line) => console.warn(line),
  });
  const { browser } = guarded;
  const chromiumVersion = browser.version();
  console.log(`[specwatch-worker] Chromium ${chromiumVersion} ready behind egress proxy ${guarded.proxy.url}. Pulling jobs...`);

  const inFlight = new Set<Promise<void>>();
  let completedJobs = 0;

  const sendHeartbeat = () => {
    void controlPlane
      .workerHeartbeat({
        hostname: os.hostname(),
        chromiumVersion,
        concurrency: cfg.concurrency,
        inFlight: inFlight.size,
        completedJobs,
      })
      .catch((err: unknown) => {
        console.warn('[specwatch-worker] Heartbeat failed:', err instanceof Error ? err.message : err);
      });
  };
  sendHeartbeat();
  const heartbeatTimer = setInterval(sendHeartbeat, 10_000);

  let stopping = false;
  const shutdown = new AbortController();
  const requestStop = (signal: string) => {
    if (stopping) return;
    stopping = true;
    console.log(`[specwatch-worker] ${signal} received: no new jobs, waiting up to ${cfg.shutdownGraceSec}s for ${inFlight.size} in-flight job(s)`);
  };
  process.on('SIGINT', () => requestStop('SIGINT'));
  process.on('SIGTERM', () => requestStop('SIGTERM'));

  const deps = {
    controlPlane,
    workerId: cfg.workerId,
    jobDeadlineSec: cfg.jobDeadlineSec,
    shutdownSignal: shutdown.signal,
    execute: (job: Parameters<typeof executePlaywrightShard>[3], signal: AbortSignal) =>
      executePlaywrightShard(browser, storage, cfg.workerId, job, signal),
  };

  await runPullLoop({
    getConsumer: async () => {
      // The control plane recreates the consumer when it restarts against an empty NATS.
      consumer = await getConsumer(5).catch(() => consumer);
      return consumer;
    },
    concurrency: cfg.concurrency,
    shouldStop: () => stopping,
    inFlight,
    handle: async (msg) => {
      const outcome = await handleDelivery(deps, msg);
      if (outcome === 'completed' || outcome === 'timed-out' || outcome === 'failed-final') completedJobs++;
    },
  });

  // Graceful stop: let running jobs finish, then hand back whatever is left so another worker takes it.
  const graceTimer = setTimeout(() => shutdown.abort(), cfg.shutdownGraceSec * 1000);
  await Promise.allSettled([...inFlight]);
  clearTimeout(graceTimer);
  clearInterval(heartbeatTimer);
  await guarded.close();
  await nc.drain().catch(() => {});
  console.log('[specwatch-worker] Shutdown complete.');
  process.exit(0);
}

main().catch((err) => {
  console.error('[specwatch-worker] Fatal error:', err instanceof Error ? err.message : err);
  process.exit(1);
});
