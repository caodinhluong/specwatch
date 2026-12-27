import type { MaskBox } from './visual.js';

export class ControlPlaneError extends Error {
  constructor(
    readonly path: string,
    readonly status: number,
    body: string,
  ) {
    super(`Control plane ${path} failed (${status}): ${body.slice(0, 300)}`);
    this.name = 'ControlPlaneError';
  }
}

export interface StartResponse {
  ok: boolean;
  /** True when this delivery must not be executed: the job is cancelled, finished, or owned by a live worker. */
  skip?: boolean;
  cancelled?: boolean;
  reason?: string;
  /** Current baseline of the shard, "" when there is none yet. */
  baselineS3Key?: string;
  baselineMasks?: MaskBox[];
  leaseSec?: number;
  maxRuntimeSec?: number;
}

export interface ControlPlane {
  startJob(jobId: string): Promise<StartResponse>;
  /** Resolves to false when the job is no longer this worker's to run (cancelled, timed out, taken over). */
  heartbeatJob(jobId: string): Promise<boolean>;
  releaseJob(jobId: string): Promise<void>;
  completeJob(jobId: string, report: unknown): Promise<void>;
  workerHeartbeat(body: Record<string, unknown>): Promise<void>;
}

export function createControlPlaneClient(baseUrl: string, workerToken: string, workerId: string): ControlPlane {
  async function post<T>(path: string, body: unknown): Promise<T> {
    const res = await fetch(`${baseUrl}${path}`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Worker-Token': workerToken },
      body: JSON.stringify(body),
      signal: AbortSignal.timeout(15_000),
    });
    if (!res.ok) {
      throw new ControlPlaneError(path, res.status, await res.text().catch(() => ''));
    }
    return (await res.json().catch(() => ({}))) as T;
  }

  return {
    startJob: (jobId) => post<StartResponse>(`/v1/internal/jobs/${jobId}/start`, { workerId }),
    heartbeatJob: async (jobId) => {
      const out = await post<{ alive?: boolean }>(`/v1/internal/jobs/${jobId}/heartbeat`, { workerId });
      return out.alive !== false;
    },
    releaseJob: async (jobId) => {
      await post(`/v1/internal/jobs/${jobId}/release`, { workerId });
    },
    completeJob: async (jobId, report) => {
      await post(`/v1/internal/jobs/${jobId}/complete`, report);
    },
    workerHeartbeat: async (body) => {
      await post('/v1/internal/workers/heartbeat', { workerId, ...body });
    },
  };
}
