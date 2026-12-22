export const API_BASE = (
  process.env.NEXT_PUBLIC_API_URL || 'http://localhost:8080'
).replace(/\/$/, '');

export interface StepDef {
  action: string;
  target?: string;
  value?: string;
  expected?: string;
}

export interface DatasetRow {
  name: string;
  vars: Record<string, string>;
}

export interface ViewportDef {
  name: string;
  width: number;
  height: number;
}

export interface SuiteItem {
  id: string;
  name: string;
  slug: string;
  description: string;
  targetBaseUrl: string;
  steps: StepDef[];
  dataset: DatasetRow[];
  viewports: ViewportDef[];
  diffThresholdPct: number;
  createdAt: string;
  runCount?: number;
  baselineCount?: number;
}

export interface RunItem {
  id: string;
  suiteId: string;
  suiteName: string;
  triggerSource: string;
  gitSha: string;
  gitBranch: string;
  status: 'queued' | 'running' | 'passed' | 'failed';
  totalJobs: number;
  passedJobs: number;
  failedJobs: number;
  visualDiffsCount: number;
  startedAt: string | null;
  finishedAt: string | null;
  createdAt: string;
}

export interface AssertionRecord {
  stepIndex: number;
  action: string;
  target: string;
  expected?: string;
  actual?: string;
  passed: boolean;
  durationMs: number;
  error?: string;
}

export interface JobExecution {
  id: string;
  runId: string;
  suiteId: string;
  shardKey: string;
  rowIndex: number;
  rowName: string;
  rowVars: Record<string, string>;
  viewportName: string;
  viewportWidth: number;
  viewportHeight: number;
  status: 'queued' | 'running' | 'passed' | 'failed' | 'visual_diff';
  durationMs: number;
  assertions: AssertionRecord[];
  consoleErrors: Array<{ type: string; text: string }>;
  networkErrors: Array<{ url: string; status: number }>;
  baselineS3Key: string;
  actualS3Key: string;
  diffS3Key: string;
  diffPixels: number;
  totalPixels: number;
  diffRatioPct: number;
  errorMessage: string;
  workerId: string;
}

export interface HealthInfo {
  status: string;
  postgres: string;
  minio: string;
  jetstream: {
    stream: string;
    messages: number;
    consumers: number;
  };
}

export function artifactUrl(key: string): string {
  if (!key) return '';
  return `${API_BASE}/v1/artifacts/${key}`;
}

async function req<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(`${API_BASE}${path}`, {
    ...init,
    headers: {
      'Content-Type': 'application/json',
      ...(init?.headers || {}),
    },
    cache: 'no-store',
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error((data as { error?: string }).error || `HTTP ${res.status}`);
  }
  return data as T;
}

export const api = {
  health: () => req<HealthInfo>('/health'),
  listSuites: () => req<{ suites: SuiteItem[] }>('/v1/suites'),
  createSuite: (payload: {
    name: string;
    description: string;
    targetBaseUrl: string;
    steps: StepDef[];
    dataset: DatasetRow[];
    viewports: ViewportDef[];
    diffThresholdPct: number;
  }) => req<{ suite: SuiteItem }>('/v1/suites', { method: 'POST', body: JSON.stringify(payload) }),
  triggerRun: (
    suiteId: string,
    payload?: {
      triggerSource?: string;
      gitBranch?: string;
      gitSha?: string;
      varOverrides?: Record<string, string>;
    },
  ) =>
    req<{ runId: string; totalJobs: number }>(`/v1/suites/${suiteId}/runs`, {
      method: 'POST',
      body: JSON.stringify(payload || {}),
    }),
  listRuns: (suiteId?: string) =>
    req<{ runs: RunItem[] }>(suiteId ? `/v1/runs?suiteId=${suiteId}` : '/v1/runs'),
  getRun: (runId: string) => req<{ run: RunItem; jobs: JobExecution[] }>(`/v1/runs/${runId}`),
  approveBaseline: (jobId: string) =>
    req<{ approved: boolean; baselineS3Key: string }>(`/v1/jobs/${jobId}/approve-baseline`, {
      method: 'POST',
    }),
};
