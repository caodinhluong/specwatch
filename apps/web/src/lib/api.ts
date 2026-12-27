export const API_BASE = (
  process.env.NEXT_PUBLIC_API_URL || 'http://localhost:8080'
).replace(/\/$/, '');

const ACCESS_KEY = 'specwatch_access_token';
const REFRESH_KEY = 'specwatch_refresh_token';

export type UserRole = 'viewer' | 'reviewer' | 'admin' | 'owner';
export type WebhookFormat = 'generic' | 'slack' | 'discord';

export interface AuthUser {
  id: string;
  email: string;
  name: string;
  role: UserRole;
  createdAt?: string;
}

export interface StepDef {
  action: string;
  target?: string;
  value?: string;
  expected?: string;
  attribute?: string;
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
  maskSelectors: string[];
  diffThresholdPct: number;
  maxRetries: number;
  scheduleIntervalMin: number;
  webhookUrl: string;
  webhookFormat: WebhookFormat;
  webhookSecret?: string;
  createdAt: string;
  runCount?: number;
  baselineCount?: number;
}

export interface RunItem {
  id: string;
  suiteId: string;
  suiteName: string;
  parentRunId?: string | null;
  triggerSource: string;
  gitSha: string;
  gitBranch: string;
  status: 'queued' | 'running' | 'passed' | 'failed' | 'cancelled';
  totalJobs: number;
  passedJobs: number;
  failedJobs: number;
  visualDiffsCount: number;
  flakyJobs: number;
  approvedJobs?: number;
  rejectedJobs?: number;
  reviewState?: 'none' | 'unreviewed' | 'rejected' | 'approved';
  startedAt: string | null;
  finishedAt: string | null;
  cancelledAt?: string | null;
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

export interface WebVitalsMetrics {
  ttfbMs?: number;
  domContentLoadedMs?: number;
  loadMs?: number;
  resourceCount?: number;
  slowRequestsCount?: number;
}

export interface MaskBox {
  x: number;
  y: number;
  width: number;
  height: number;
  selector?: string;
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
  status: 'queued' | 'running' | 'passed' | 'failed' | 'visual_diff' | 'cancelled';
  durationMs: number;
  attemptCount: number;
  isFlaky: boolean;
  assertions: AssertionRecord[];
  consoleErrors: Array<{ type: string; text: string }>;
  networkErrors: Array<{ url: string; status: number }>;
  metrics?: WebVitalsMetrics;
  maskedBoxes?: MaskBox[];
  baselineS3Key: string;
  /** Baseline version the job was compared with; null when the shard had none. */
  baselineVersion?: number | null;
  actualS3Key: string;
  diffS3Key: string;
  /** Short-lived signed URLs (relative to the API), "" when there is no image. See artifactUrl(). */
  baselineUrl?: string;
  actualUrl?: string;
  diffUrl?: string;
  imageWidth?: number;
  imageHeight?: number;
  diffPixels: number;
  totalPixels: number;
  diffRatioPct: number;
  errorMessage: string;
  workerId: string;
  /** Latest reviewer decision on the visual diff, if any. */
  review?: { decision: 'approved' | 'rejected'; reviewer: string; note: string; createdAt: string } | null;
}

export interface CiTokenItem {
  id: string;
  name: string;
  createdBy: string;
  createdAt: string;
  lastUsedAt: string | null;
}

export interface BaselineVersionItem {
  id: string;
  versionNum: number;
  s3Key: string;
  url?: string;
  approvedBy: string;
  note: string;
  createdAt: string;
}

export interface BaselineItem {
  shardKey: string;
  s3Key: string;
  url?: string;
  width: number;
  height: number;
  currentVersion: number;
  updatedAt: string;
  versions: BaselineVersionItem[];
}

export interface SuiteAnalyticsResponse {
  suiteId: string;
  trend: Array<{
    runId: string;
    status: string;
    passRatePct: number;
    totalJobs: number;
    flakyJobs: number;
    visualDiffs: number;
    gitBranch: string;
    createdAt: string;
  }>;
  shards: Array<{
    shardKey: string;
    viewport: string;
    totalRuns: number;
    flakyRuns: number;
    failedRuns: number;
    flakeRatePct: number;
    avgDurationMs: number;
    p95DurationMs: number;
  }>;
}

export interface WorkerHeartbeatItem {
  workerId: string;
  hostname: string;
  chromiumVersion: string;
  concurrency: number;
  inFlight: number;
  completedJobs: number;
  lastSeenAt: string;
  online: boolean;
}

export interface WebhookDeliveryItem {
  id: string;
  runId?: string | null;
  eventType: string;
  targetUrl: string;
  format: WebhookFormat;
  status: string;
  httpStatus: number;
  latencyMs: number;
  errorMessage: string;
  createdAt: string;
}

export interface AuditLogItem {
  id: string;
  actorEmail: string;
  action: string;
  targetType: string;
  targetId: string;
  metadata: Record<string, unknown>;
  createdAt: string;
}

/** Public, unauthenticated: only what the sign-in screen needs. */
export interface HealthInfo {
  status: string;
  version?: string;
  demoMode?: boolean;
  signupEnabled?: boolean;
}

/** Infrastructure details, for signed-in users only. */
export interface SystemStatus {
  status: string;
  version?: string;
  postgres: string;
  minio: string;
  onlineWorkers?: number;
  jetstream: {
    stream: string;
    messages: number;
    consumers: number;
  };
}

export const ROLE_RANK: Record<UserRole, number> = {
  viewer: 1,
  reviewer: 2,
  admin: 3,
  owner: 4,
};

export function canRole(role: UserRole | undefined, min: UserRole): boolean {
  if (!role) return false;
  return ROLE_RANK[role] >= ROLE_RANK[min];
}

export const tokenStore = {
  getAccess(): string | null {
    try {
      return localStorage.getItem(ACCESS_KEY);
    } catch {
      return null;
    }
  },
  getRefresh(): string | null {
    try {
      return localStorage.getItem(REFRESH_KEY);
    } catch {
      return null;
    }
  },
  set(access: string, refresh: string): void {
    try {
      localStorage.setItem(ACCESS_KEY, access);
      localStorage.setItem(REFRESH_KEY, refresh);
    } catch {
      // ignore
    }
  },
  clear(): void {
    try {
      localStorage.removeItem(ACCESS_KEY);
      localStorage.removeItem(REFRESH_KEY);
    } catch {
      // ignore
    }
  },
};

/**
 * Turns a signed artifact URL from the API (e.g. job.actualUrl, "/v1/artifacts/...?exp=...&sig=...") into
 * an absolute one. Screenshots are no longer public: an URL cannot be built from an S3 key on the client,
 * it has to come from an authenticated API response, and it expires after a few minutes.
 */
export function artifactUrl(signedPath: string | undefined | null): string {
  if (!signedPath) return '';
  return signedPath.startsWith('/') ? `${API_BASE}${signedPath}` : signedPath;
}

let refreshLock: Promise<boolean> | null = null;

async function tryRefresh(): Promise<boolean> {
  if (refreshLock) return refreshLock;
  const rt = tokenStore.getRefresh();
  if (!rt) return false;
  refreshLock = (async () => {
    try {
      const res = await fetch(`${API_BASE}/v1/auth/refresh`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ refreshToken: rt }),
      });
      if (!res.ok) {
        tokenStore.clear();
        return false;
      }
      const data = (await res.json()) as { accessToken?: string; refreshToken?: string };
      if (data.accessToken && data.refreshToken) {
        tokenStore.set(data.accessToken, data.refreshToken);
        return true;
      }
      return false;
    } catch {
      return false;
    } finally {
      refreshLock = null;
    }
  })();
  return refreshLock;
}

async function req<T>(path: string, init?: RequestInit & { skipAuth?: boolean }): Promise<T> {
  const buildHeaders = () => {
    const headers: Record<string, string> = {
      'Content-Type': 'application/json',
      ...((init?.headers as Record<string, string>) || {}),
    };
    const tok = tokenStore.getAccess();
    if (!init?.skipAuth && tok) {
      headers.Authorization = `Bearer ${tok}`;
    }
    return headers;
  };

  let res = await fetch(`${API_BASE}${path}`, {
    ...init,
    headers: buildHeaders(),
    cache: 'no-store',
  });

  if (res.status === 401 && !init?.skipAuth && tokenStore.getRefresh()) {
    const refreshed = await tryRefresh();
    if (refreshed) {
      res = await fetch(`${API_BASE}${path}`, {
        ...init,
        headers: buildHeaders(),
        cache: 'no-store',
      });
    }
  }

  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error((data as { error?: string }).error || `HTTP ${res.status}`);
  }
  return data as T;
}

export const api = {
  health: () => req<HealthInfo>('/health', { skipAuth: true }),
  systemStatus: () => req<SystemStatus>('/v1/system/status'),

  // Auth
  login: (payload: { email: string; password: string }) =>
    req<{ user: AuthUser; accessToken: string; refreshToken: string }>('/v1/auth/login', {
      method: 'POST',
      body: JSON.stringify(payload),
      skipAuth: true,
    }),
  register: (payload: { email: string; password: string; name: string }) =>
    req<{ user: AuthUser; accessToken: string; refreshToken: string }>('/v1/auth/register', {
      method: 'POST',
      body: JSON.stringify(payload),
      skipAuth: true,
    }),
  /** Only exists while the server runs in demo mode (AUTO_SEED=true); see HealthInfo.demoMode. */
  demoLogin: (role: UserRole) =>
    req<{ user: AuthUser; accessToken: string; refreshToken: string }>('/v1/auth/demo-login', {
      method: 'POST',
      body: JSON.stringify({ role }),
      skipAuth: true,
    }),
  me: () => req<{ user: AuthUser }>('/v1/auth/me'),

  // Suites
  listSuites: () => req<{ suites: SuiteItem[] }>('/v1/suites'),
  createSuite: (payload: {
    name: string;
    description: string;
    targetBaseUrl: string;
    steps: StepDef[];
    dataset: DatasetRow[];
    viewports: ViewportDef[];
    maskSelectors?: string[];
    diffThresholdPct: number;
    maxRetries?: number;
    scheduleIntervalMin?: number;
    webhookUrl?: string;
    webhookFormat?: WebhookFormat;
  }) => req<{ suite: SuiteItem }>('/v1/suites', { method: 'POST', body: JSON.stringify(payload) }),
  updateSuite: (
    suiteId: string,
    payload: Partial<{
      name: string;
      description: string;
      targetBaseUrl: string;
      steps: StepDef[];
      dataset: DatasetRow[];
      viewports: ViewportDef[];
      maskSelectors: string[];
      diffThresholdPct: number;
      maxRetries: number;
      scheduleIntervalMin: number;
      webhookUrl: string;
      webhookFormat: WebhookFormat;
    }>,
  ) =>
    req<{ suite: SuiteItem }>(`/v1/suites/${suiteId}`, {
      method: 'PATCH',
      body: JSON.stringify(payload),
    }),
  deleteSuite: (suiteId: string) =>
    req<{ deleted: boolean }>(`/v1/suites/${suiteId}`, { method: 'DELETE' }),

  // Runs & Orchestration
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
  cancelRun: (runId: string) =>
    req<{ cancelled: boolean }>(`/v1/runs/${runId}/cancel`, { method: 'POST' }),
  retryFailedShards: (runId: string) =>
    req<{ runId: string; totalJobs: number; shardKeys: string[] }>(
      `/v1/runs/${runId}/retry-failed`,
      { method: 'POST' },
    ),
  approveAllDiffs: (runId: string) =>
    req<{
      approvedCount: number;
      runStatus: string;
      skipped: Array<{ jobId: string; shardKey: string; reason: string }>;
    }>(`/v1/runs/${runId}/approve-all-diffs`, { method: 'POST' }),
  async downloadJUnitXML(runId: string): Promise<void> {
    const tok = tokenStore.getAccess();
    const res = await fetch(`${API_BASE}/v1/runs/${runId}/junit.xml`, {
      headers: tok ? { Authorization: `Bearer ${tok}` } : {},
    });
    if (!res.ok) throw new Error(`JUnit download failed (${res.status})`);
    const blob = await res.blob();
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `specwatch-run-${runId.slice(0, 8)}.xml`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(url);
  },

  // Baselines & Rollback
  approveBaseline: (jobId: string, note = '') =>
    req<{ approved: boolean; baselineS3Key: string; version: number }>(
      `/v1/jobs/${jobId}/approve-baseline`,
      { method: 'POST', body: JSON.stringify({ note }) },
    ),
  rejectDiff: (jobId: string, note: string) =>
    req<{ rejected: boolean }>(`/v1/jobs/${jobId}/reject`, {
      method: 'POST',
      body: JSON.stringify({ note }),
    }),
  listBaselines: (suiteId: string) =>
    req<{ baselines: BaselineItem[] }>(`/v1/suites/${suiteId}/baselines`),
  rollbackBaseline: (suiteId: string, shardKey: string, versionNum: number) =>
    req<{ rolledBack: boolean; currentVersion: number }>(
      `/v1/suites/${suiteId}/baselines/${encodeURIComponent(shardKey)}/rollback`,
      { method: 'POST', body: JSON.stringify({ versionNum }) },
    ),

  // CI tokens (admin)
  listCiTokens: (suiteId: string) => req<{ tokens: CiTokenItem[] }>(`/v1/suites/${suiteId}/ci-tokens`),
  createCiToken: (suiteId: string, name: string) =>
    req<{ token: string; ciToken: CiTokenItem }>(`/v1/suites/${suiteId}/ci-tokens`, {
      method: 'POST',
      body: JSON.stringify({ name }),
    }),
  revokeCiToken: (suiteId: string, tokenId: string) =>
    req<{ revoked: boolean }>(`/v1/suites/${suiteId}/ci-tokens/${tokenId}`, { method: 'DELETE' }),

  // Analytics, Workers, Webhooks & Audit
  getSuiteAnalytics: (suiteId: string) =>
    req<SuiteAnalyticsResponse>(`/v1/suites/${suiteId}/analytics`),
  listWorkers: () => req<{ workers: WorkerHeartbeatItem[] }>('/v1/workers'),
  listWebhookDeliveries: (suiteId: string) =>
    req<{ deliveries: WebhookDeliveryItem[] }>(`/v1/suites/${suiteId}/webhooks/deliveries`),
  testWebhook: (suiteId: string) =>
    req<{ deliveryId: string; status: string; httpStatus: number; latencyMs: number; error: string }>(
      `/v1/suites/${suiteId}/webhooks/test`,
      { method: 'POST' },
    ),
  listAuditLogs: () => req<{ logs: AuditLogItem[] }>('/v1/audit-logs'),

  getStreamUrl(): string {
    const tok = tokenStore.getAccess() || '';
    return `${API_BASE}/v1/events/stream?token=${encodeURIComponent(tok)}`;
  },
};
