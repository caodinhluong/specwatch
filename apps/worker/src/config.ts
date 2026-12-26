import os from 'node:os';

export interface WorkerConfig {
  natsUrl: string;
  controlPlaneUrl: string;
  workerToken: string;
  workerId: string;
  concurrency: number;
  minio: { endpoint: string; accessKey: string; secretKey: string; bucket: string };
  allowedTargetHosts: string;
  chromiumExecutablePath?: string;
  /** Hard ceiling for one job on this worker, in seconds. The control plane's own limit also applies. */
  jobDeadlineSec: number;
  /** How long in-flight jobs may keep running after SIGTERM before they are handed back. */
  shutdownGraceSec: number;
}

const REQUIRED = ['WORKER_TOKEN', 'MINIO_ACCESS_KEY', 'MINIO_SECRET_KEY'] as const;

function positiveInt(raw: string | undefined, fallback: number): number {
  const n = Number(raw);
  return Number.isFinite(n) && n >= 1 ? Math.floor(n) : fallback;
}

/**
 * Reads the worker's configuration. Secrets have no built-in defaults: a worker that starts with a
 * well-known token or storage password is worse than one that refuses to start.
 */
export function loadConfig(env: NodeJS.ProcessEnv = process.env): WorkerConfig {
  const missing = REQUIRED.filter((name) => !(env[name] || '').trim());
  if (missing.length > 0) {
    throw new Error(
      `Missing required environment variable(s): ${missing.join(', ')}. ` +
        'They must match the control plane and MinIO (see .env.example; `make env` generates them).',
    );
  }
  return {
    natsUrl: env.NATS_URL || 'nats://localhost:4222',
    controlPlaneUrl: (env.CONTROL_PLANE_URL || 'http://localhost:8080').replace(/\/$/, ''),
    workerToken: env.WORKER_TOKEN!.trim(),
    workerId: env.WORKER_ID || `worker-${os.hostname()}-${process.pid}`,
    concurrency: positiveInt(env.WORKER_CONCURRENCY, 2),
    minio: {
      endpoint: env.MINIO_ENDPOINT || 'http://localhost:9000',
      accessKey: env.MINIO_ACCESS_KEY!.trim(),
      secretKey: env.MINIO_SECRET_KEY!.trim(),
      bucket: env.MINIO_BUCKET || 'specwatch-artifacts',
    },
    allowedTargetHosts: env.ALLOWED_TARGET_HOSTS || '',
    chromiumExecutablePath: env.CHROMIUM_EXECUTABLE_PATH || undefined,
    jobDeadlineSec: positiveInt(env.JOB_DEADLINE_SEC, 300),
    shutdownGraceSec: positiveInt(env.SHUTDOWN_GRACE_SEC, 20),
  };
}
