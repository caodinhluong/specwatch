'use client';

import { useCallback, useEffect, useRef, useState } from 'react';
import {
  AlertTriangle,
  BarChart3,
  CheckCheck,
  CheckCircle2,
  Clock,
  Code2,
  Cpu,
  Download,
  Edit3,
  Flame,
  Image as ImageIcon,
  Layers,
  Loader2,
  LogOut,
  Monitor,
  Play,
  Plus,
  Radio,
  RefreshCw,
  RotateCcw,
  ScanEye,
  Sparkles,
  Square,
  Users,
  XCircle,
} from 'lucide-react';
import {
  API_BASE,
  SIGNED_OUT_EVENT,
  api,
  artifactUrl,
  canRole,
  formatDiffPct,
  isSessionChange,
  openEventStream,
  tokenStore,
  type AuthUser,
  type SystemStatus,
  type JobExecution,
  type RunItem,
  type SuiteItem,
} from '@/lib/api';
import { AuthGate } from '@/components/AuthGate';
import { SuiteBuilderModal } from '@/components/SuiteBuilderModal';
import { VisualDiffViewer } from '@/components/VisualDiffViewer';
import { CiSnippetModal } from '@/components/CiSnippetModal';
import { BaselinesView } from '@/components/BaselinesView';
import { AnalyticsView } from '@/components/AnalyticsView';
import { FleetWebhooksView } from '@/components/FleetWebhooksView';
import { PasswordModal } from '@/components/PasswordModal';
import { TeamView } from '@/components/TeamView';
import { QueueBar } from '@/components/QueueBar';

type Tab = 'runs' | 'baselines' | 'analytics' | 'fleet' | 'team';

/** What reviewers decided about the visual diffs; nothing while there is nothing to decide. */
function ReviewBadge({ state }: { state?: string }) {
  const map: Record<string, { cls: string; label: string }> = {
    unreviewed: { cls: 'border-amber-500/40 text-amber-300', label: 'Needs review' },
    rejected: { cls: 'border-rose-500/50 text-rose-300', label: 'Rejected' },
    approved: { cls: 'border-emerald-500/40 text-emerald-300', label: 'Approved' },
  };
  const item = map[state || ''];
  if (!item) return null;
  return (
    <span className={`rounded-md border bg-slate-950/85 px-2 py-0.5 text-[11px] font-semibold ${item.cls}`}>
      {item.label}
    </span>
  );
}

function StatusBadge({ status }: { status: string }) {
  const map: Record<string, { cls: string; label: string }> = {
    passed: { cls: 'bg-emerald-500/15 text-emerald-300 border-emerald-500/30', label: 'Passed' },
    failed: { cls: 'bg-rose-500/15 text-rose-300 border-rose-500/30', label: 'Failed' },
    visual_diff: { cls: 'bg-amber-500/15 text-amber-300 border-amber-500/40', label: 'Visual Diff' },
    running: { cls: 'bg-sky-500/15 text-sky-300 border-sky-500/30', label: 'Running' },
    cancelled: { cls: 'bg-slate-700/60 text-slate-300 border-slate-600', label: 'Cancelled' },
    queued: { cls: 'bg-slate-800 text-slate-300 border-slate-700', label: 'Queued' },
  };
  const item = map[status] || map.queued;
  return (
    <span className={`inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-[11px] font-semibold ${item.cls}`}>
      {status === 'running' && <Loader2 className="h-3 w-3 animate-spin" />}
      {status === 'passed' && <CheckCircle2 className="h-3 w-3" />}
      {status === 'failed' && <XCircle className="h-3 w-3" />}
      {status === 'visual_diff' && <AlertTriangle className="h-3 w-3" />}
      {item.label}
    </span>
  );
}

const isDemoSuite = (suite: SuiteItem) => suite.steps.some((s) => s.target?.includes('/demo-target'));

export default function SpecWatchDashboard() {
  const [user, setUser] = useState<AuthUser | null>(null);
  const userRef = useRef(user);
  userRef.current = user;
  const [authChecked, setAuthChecked] = useState(false);
  // From a one-time link ("#setup=<token>"). Such a link wins over whoever is signed in on this browser.
  const [setupToken, setSetupToken] = useState('');
  const [passwordOpen, setPasswordOpen] = useState(false);
  const [tab, setTab] = useState<Tab>('runs');
  const [health, setHealth] = useState<SystemStatus | null>(null);
  const [suites, setSuites] = useState<SuiteItem[]>([]);
  const [runs, setRuns] = useState<RunItem[]>([]);
  const [selectedRunId, setSelectedRunId] = useState<string>('');
  const selectedRunRef = useRef(selectedRunId);
  selectedRunRef.current = selectedRunId;
  const [runDetail, setRunDetail] = useState<{ run: RunItem; jobs: JobExecution[] } | null>(null);
  const [shardFilter, setShardFilter] = useState<string>('all');
  const [inspectJob, setInspectJob] = useState<JobExecution | null>(null);
  const [ciSuite, setCiSuite] = useState<SuiteItem | null>(null);
  const [builderOpen, setBuilderOpen] = useState(false);
  const [editingSuite, setEditingSuite] = useState<SuiteItem | null>(null);
  const [sseConnected, setSseConnected] = useState(false);
  const [triggering, setTriggering] = useState<string | null>(null);
  const [actionBusy, setActionBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // Kept apart from `error`, which every background refresh clears. So is a run that could not be loaded.
  const [runError, setRunError] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  useEffect(() => {
    const tok = tokenStore.getAccess();
    if (!tok) {
      setAuthChecked(true);
      return;
    }
    api
      .me()
      .then((res) => setUser(res.user))
      .catch(() => setUser(null))
      .finally(() => setAuthChecked(true));
  }, []);

  useEffect(() => {
    const readHash = () => setSetupToken(new URLSearchParams(window.location.hash.slice(1)).get('setup') || '');
    readHash();
    window.addEventListener('hashchange', readHash);
    return () => window.removeEventListener('hashchange', readHash);
  }, []);

  const loadOverview = useCallback(async () => {
    if (!user) return;
    try {
      const [h, s, r] = await Promise.all([
        api.systemStatus().catch(() => null),
        api.listSuites(),
        api.listRuns(),
      ]);
      setHealth(h);
      setSuites(s.suites);
      setRuns(r.runs);
      if (r.runs.length > 0) {
        setSelectedRunId((prev) => prev || r.runs[0]!.id);
      }
      setError(null);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Unable to reach Go Control Plane');
    }
  }, [user]);

  const loadRunDetail = useCallback(async (runId: string) => {
    if (!user || !runId) return;
    try {
      const detail = await api.getRun(runId);
      // The user may have moved to another run while this one was loading.
      if (selectedRunRef.current !== runId) return;
      setRunDetail(detail);
      setRunError(null);
      setInspectJob((prev) =>
        prev ? detail.jobs.find((j) => j.id === prev.id) || prev : null,
      );
    } catch (err) {
      if (selectedRunRef.current !== runId) return;
      // A failed refresh keeps what is on screen, but another run must not stay there under this one's name.
      setRunDetail((prev) => (prev?.run.id === runId ? prev : null));
      setRunError(err instanceof Error ? err.message : 'The run could not be loaded');
    }
  }, [user]);

  useEffect(() => {
    if (user) void loadOverview();
  }, [user, loadOverview]);

  useEffect(() => {
    if (user && selectedRunId) void loadRunDetail(selectedRunId);
  }, [user, selectedRunId, loadRunDetail]);

  // Real-time SSE stream backed by NATS Core
  useEffect(() => {
    if (!user) return;
    // A run with a hundred shards sends hundreds of events within seconds: one reload serves all that arrive
    // while it waits.
    let pending: ReturnType<typeof setTimeout> | undefined;
    const close = openEventStream(() => {
      pending ??= setTimeout(() => {
        pending = undefined;
        void loadOverview();
        if (selectedRunRef.current) void loadRunDetail(selectedRunRef.current);
      }, 250);
    }, setSseConnected);
    return () => {
      close();
      clearTimeout(pending);
      setSseConnected(false);
    };
  }, [user, loadOverview, loadRunDetail]);

  const resetSession = useCallback(() => {
    setUser(null);
    setTab('runs');
    setSuites([]);
    setRuns([]);
    setRunDetail(null);
    setSelectedRunId('');
    setInspectJob(null);
    setCiSuite(null);
    setBuilderOpen(false);
    setPasswordOpen(false);
    setActionError(null);
    setRunError(null);
  }, []);

  // Tabs share one session. When another tab signs in as somebody else, this one must not go on showing the
  // previous user while its requests already run as the new one.
  const syncUser = useCallback(async () => {
    const next = tokenStore.getAccess() ? await api.me().then((r) => r.user, () => undefined) : null;
    if (next === undefined) return;
    if (next?.id !== userRef.current?.id) resetSession();
    setUser(next);
  }, [resetSession]);

  useEffect(() => {
    const onStorage = (e: StorageEvent) => {
      if (isSessionChange(e)) void syncUser();
    };
    window.addEventListener('storage', onStorage);
    return () => window.removeEventListener('storage', onStorage);
  }, [syncUser]);

  useEffect(() => {
    window.addEventListener(SIGNED_OUT_EVENT, resetSession);
    return () => window.removeEventListener(SIGNED_OUT_EVENT, resetSession);
  }, [resetSession]);

  const handleLogout = async () => {
    // Signing out here must work even when the server cannot be reached.
    await api.logout().catch(() => {});
    tokenStore.clear();
    resetSession();
  };

  if (!authChecked) {
    return (
      <div className="min-h-screen bg-slate-950 text-slate-400 flex items-center justify-center text-sm">
        Checking SpecWatch session...
      </div>
    );
  }

  if (!user || setupToken) {
    return (
      <AuthGate
        setupToken={setupToken}
        onAuthenticated={(u) => {
          if (setupToken) {
            window.history.replaceState(null, '', window.location.pathname);
            setSetupToken('');
          }
          resetSession();
          setUser(u);
        }}
      />
    );
  }

  const canReview = canRole(user.role, 'reviewer');
  const canAdmin = canRole(user.role, 'admin');

  // Only the built-in demo page knows the two variants. For any other suite they would be made-up input.
  const handleRunSuite = async (suite: SuiteItem, regression: boolean) => {
    if (!canReview) return;
    setTriggering(`${suite.id}-${regression ? 'reg' : 'ok'}`);
    setActionError(null);
    try {
      const res = await api.triggerRun(suite.id, {
        triggerSource: 'manual',
        ...(isDemoSuite(suite) && {
          gitBranch: regression ? 'feat/checkout-redesign' : 'main',
          gitSha: regression ? 'e4f91b2' : 'a81c04d',
          varOverrides: { variant: regression ? 'regression' : 'stable' },
        }),
      });
      setSelectedRunId(res.runId);
      await loadOverview();
      await loadRunDetail(res.runId);
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Failed to trigger run');
    } finally {
      setTriggering(null);
    }
  };

  // Runs one action on the selected run, then reloads. A refusal from the server is shown, never swallowed.
  const runAction = async (action: (runId: string) => Promise<string | void>) => {
    if (!runDetail || !canReview) return;
    setActionBusy(true);
    setActionError(null);
    let runId = runDetail.run.id;
    try {
      const startedOn = runId;
      runId = (await action(startedOn)) || startedOn;
      if (selectedRunRef.current === startedOn) setSelectedRunId(runId);
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'The action failed');
    }
    await loadOverview();
    await loadRunDetail(runId);
    setActionBusy(false);
  };

  const handleBulkApprove = () =>
    runAction(async (runId) => {
      const { approvedCount, skipped } = await api.approveAllDiffs(runId);
      if (skipped.length > 0) {
        throw new Error(
          `${approvedCount} approved, ${skipped.length} skipped. ${skipped.map((s) => `${s.shardKey}: ${s.reason}`).join(' · ')}`,
        );
      }
    });
  const handleRetryFailed = () => runAction(async (runId) => (await api.retryFailedShards(runId)).runId);
  const handleCancelRun = () =>
    runAction(async (runId) => {
      await api.cancelRun(runId);
    });

  const filteredJobs = (runDetail?.jobs || []).filter((j) => {
    if (shardFilter === 'all') return true;
    if (shardFilter === 'flaky') return j.isFlaky;
    return j.status === shardFilter;
  });

  const tabs = [
    { id: 'runs', label: 'Suites & Matrix Runs', icon: Layers },
    { id: 'baselines', label: 'Baselines & Rollback', icon: ImageIcon },
    { id: 'analytics', label: 'Flakiness Analytics', icon: BarChart3 },
    { id: 'fleet', label: 'Worker Fleet & Webhooks', icon: Cpu },
    ...(canRole(user.role, 'owner') ? [{ id: 'team' as const, label: 'Team', icon: Users }] : []),
  ] as const;

  return (
    <div className="min-h-screen bg-slate-950 text-slate-100">
      <header className="sticky top-0 z-30 border-b border-slate-800/90 bg-slate-950/90 backdrop-blur-md">
        <div className="mx-auto flex max-w-7xl flex-wrap items-center justify-between gap-3 px-5 py-3">
          <div className="flex items-center gap-3">
            <div className="flex h-8 w-8 items-center justify-center rounded-lg border border-sky-500/40 bg-sky-500/15 text-sky-400">
              <ScanEye className="h-4 w-4" />
            </div>
            <div>
              <div className="flex items-center gap-2">
                <span className="font-semibold tracking-tight text-white">SpecWatch</span>
                <span className="rounded bg-sky-500/15 border border-sky-500/30 px-1.5 py-0.5 font-mono text-[10px] font-semibold text-sky-300">
                  v{health?.version ?? '2'}
                </span>
                {sseConnected && (
                  <span
                    data-testid="live-sse-badge"
                    className="inline-flex items-center gap-1 rounded-full border border-emerald-500/40 bg-emerald-500/15 px-2 py-0.5 font-mono text-[10px] font-semibold text-emerald-300"
                  >
                    <Radio className="h-2.5 w-2.5 animate-pulse" /> LIVE SSE
                  </span>
                )}
              </div>
              <p className="text-[11px] text-slate-400">
                Distributed Playwright · Dynamic Masking · S3 Baselines · NATS JetStream
              </p>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            {health && (
              <div className="hidden lg:flex items-center gap-2 rounded-full border border-emerald-500/30 bg-emerald-500/10 px-3 py-1 font-mono text-[11px] text-emerald-300">
                <span className="h-1.5 w-1.5 rounded-full bg-emerald-400" />
                {health.onlineWorkers ?? 0} worker{(health.onlineWorkers ?? 0) === 1 ? '' : 's'} ·
                NATS · MinIO:{health.minio}
              </div>
            )}

            <button
              type="button"
              onClick={() => {
                void loadOverview();
                if (selectedRunId) void loadRunDetail(selectedRunId);
              }}
              className="inline-flex items-center gap-1 rounded-lg border border-slate-700 bg-slate-900 px-2.5 py-1.5 text-xs text-slate-200 hover:bg-slate-800"
            >
              <RefreshCw className="h-3.5 w-3.5" />
            </button>

            <div className="flex items-center gap-2 rounded-lg border border-slate-800 bg-slate-900 px-2.5 py-1 text-xs">
              <button
                type="button"
                title="Change password"
                onClick={() => setPasswordOpen(true)}
                className="font-medium text-slate-200 hover:text-white"
              >
                {user.name}
              </button>
              <span className="rounded bg-slate-800 px-1.5 py-0.5 font-mono text-[10px] uppercase text-sky-300">
                {user.role}
              </span>
              <button
                type="button"
                onClick={() => void handleLogout()}
                title="Sign out"
                className="text-slate-400 hover:text-rose-300"
              >
                <LogOut className="h-3.5 w-3.5" />
              </button>
            </div>
          </div>
        </div>

        <div className="mx-auto flex max-w-7xl items-center gap-1 overflow-x-auto px-5 border-t border-slate-800/60">
          {tabs.map((t) => {
            const Icon = t.icon;
            const active = tab === t.id;
            return (
              <button
                key={t.id}
                type="button"
                onClick={() => setTab(t.id)}
                className={`shrink-0 inline-flex items-center gap-1.5 border-b-2 px-3.5 py-2.5 text-xs font-medium ${
                  active
                    ? 'border-sky-400 text-sky-300'
                    : 'border-transparent text-slate-400 hover:text-slate-200'
                }`}
              >
                <Icon className="h-3.5 w-3.5" />
                {t.label}
              </button>
            );
          })}
        </div>
      </header>

      <main className="mx-auto max-w-7xl px-5 py-6 space-y-6">
        {(error || runError) && (
          <div role="alert" className="rounded-xl border border-rose-500/40 bg-rose-950/30 p-4 text-sm text-rose-200">
            {error || runError}
          </div>
        )}

        {actionError && (
          <div
            role="alert"
            className="flex items-start justify-between gap-3 rounded-xl border border-amber-500/40 bg-amber-950/30 p-4 text-sm text-amber-200"
          >
            {actionError}
            <button type="button" onClick={() => setActionError(null)} className="shrink-0 font-semibold hover:text-white">
              Dismiss
            </button>
          </div>
        )}

        {tab === 'runs' && (
          <>
            {/* Suites Section */}
            <section className="space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h2 className="flex items-center gap-2 text-sm font-semibold text-white">
                  <Layers className="h-4 w-4 text-sky-400" />
                  Data-Driven Test Suites ({suites.length})
                </h2>
                {canAdmin && (
                  <button
                    type="button"
                    onClick={() => {
                      setEditingSuite(null);
                      setBuilderOpen(true);
                    }}
                    className="inline-flex items-center gap-1.5 rounded-lg bg-sky-500 px-3 py-1.5 text-xs font-semibold text-slate-950 hover:bg-sky-400"
                  >
                    <Plus className="h-3.5 w-3.5" /> New Suite
                  </button>
                )}
              </div>

              <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
                {suites.map((suite) => {
                  const totalShards =
                    Math.max(1, suite.dataset.length) * Math.max(1, suite.viewports.length);
                  return (
                    <div
                      key={suite.id}
                      className="rounded-xl border border-slate-800 bg-slate-900/60 p-5 flex flex-col justify-between gap-4"
                    >
                      <div className="space-y-2">
                        <div className="flex items-center justify-between gap-2">
                          <h3 className="text-sm font-semibold text-white">{suite.name}</h3>
                          <span className="rounded bg-slate-800 px-2 py-0.5 font-mono text-[11px] text-sky-300">
                            {suite.dataset.length}×{suite.viewports.length} = {totalShards} shards
                          </span>
                        </div>
                        <p className="text-xs text-slate-400 leading-relaxed">{suite.description}</p>
                        <div className="flex flex-wrap gap-1.5 pt-1 font-mono text-[11px] text-slate-400">
                          <span className="rounded bg-slate-950 border border-slate-800 px-2 py-0.5">
                            slug: {suite.slug}
                          </span>
                          <span className="rounded bg-slate-950 border border-slate-800 px-2 py-0.5">
                            diff &le; {suite.diffThresholdPct}%{suite.maxDiffPixels > 0 && ` and ${suite.maxDiffPixels} px`}
                          </span>
                          <span className="rounded bg-slate-950 border border-slate-800 px-2 py-0.5">
                            retries: {suite.maxRetries}
                          </span>
                          <span className="rounded bg-slate-950 border border-slate-800 px-2 py-0.5 text-cyan-300">
                            masks: {suite.maskSelectors?.length ?? 0}
                          </span>
                          <span className="rounded bg-slate-950 border border-slate-800 px-2 py-0.5">
                            baselines: {suite.baselineCount ?? 0}
                          </span>
                        </div>
                      </div>

                      <div className="flex flex-wrap items-center gap-2 pt-2 border-t border-slate-800/80">
                        <button
                          type="button"
                          disabled={Boolean(triggering) || !canReview}
                          onClick={() => void handleRunSuite(suite, false)}
                          className="inline-flex items-center gap-1.5 rounded-lg bg-emerald-500 px-3 py-1.5 text-xs font-semibold text-slate-950 hover:bg-emerald-400 disabled:opacity-40"
                        >
                          <Play className="h-3.5 w-3.5" />
                          {triggering === `${suite.id}-ok` ? 'Queueing...' : isDemoSuite(suite) ? 'Run Stable Matrix' : 'Run Matrix'}
                        </button>

                        {isDemoSuite(suite) && (
                          <button
                            type="button"
                            disabled={Boolean(triggering) || !canReview}
                            onClick={() => void handleRunSuite(suite, true)}
                            className="inline-flex items-center gap-1.5 rounded-lg border border-rose-500/40 bg-rose-500/15 px-3 py-1.5 text-xs font-semibold text-rose-200 hover:bg-rose-500/25 disabled:opacity-40"
                          >
                            <Flame className="h-3.5 w-3.5" />
                            {triggering === `${suite.id}-reg` ? 'Queueing...' : 'Inject Regression Run'}
                          </button>
                        )}

                        <div className="ml-auto flex items-center gap-1.5">
                          {canAdmin && (
                            <button
                              type="button"
                              onClick={() => {
                                setEditingSuite(suite);
                                setBuilderOpen(true);
                              }}
                              className="inline-flex items-center gap-1 rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-xs text-slate-300 hover:bg-slate-800"
                            >
                              <Edit3 className="h-3.5 w-3.5" /> Edit
                            </button>
                          )}
                          <button
                            type="button"
                            onClick={() => setCiSuite(suite)}
                            className="inline-flex items-center gap-1 rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-xs text-slate-300 hover:bg-slate-800"
                          >
                            <Code2 className="h-3.5 w-3.5" /> CI
                          </button>
                        </div>
                      </div>
                    </div>
                  );
                })}
              </div>
            </section>

            {/* Runs History + Active Run Shard Inspector */}
            <section className="grid grid-cols-1 lg:grid-cols-12 gap-5">
              <div className="lg:col-span-4 rounded-xl border border-slate-800 bg-slate-900/60 overflow-hidden">
                <div className="border-b border-slate-800 px-4 py-3 text-xs font-semibold uppercase tracking-wider text-slate-400">
                  Recent Matrix Runs ({runs.length})
                </div>
                <div className="divide-y divide-slate-800/80 max-h-[580px] overflow-y-auto">
                  {runs.length === 0 ? (
                    <div className="p-6 text-center text-xs text-slate-500">
                      Click <strong>Run Stable Matrix</strong> above to bootstrap baselines, then
                      run <strong>Inject Regression Run</strong>.
                    </div>
                  ) : (
                    runs.map((run) => {
                      const selected = run.id === selectedRunId;
                      return (
                        <button
                          key={run.id}
                          type="button"
                          onClick={() => setSelectedRunId(run.id)}
                          className={`w-full text-left px-4 py-3.5 transition-colors ${
                            selected ? 'bg-sky-500/10 border-l-2 border-sky-400' : 'hover:bg-slate-800/40'
                          }`}
                        >
                          <div className="flex items-center justify-between gap-2">
                            <span className="text-xs font-semibold text-white truncate">
                              {run.suiteName}
                            </span>
                            <span className="flex shrink-0 items-center gap-1">
                              <ReviewBadge state={run.reviewState} />
                              <StatusBadge status={run.status} />
                            </span>
                          </div>
                          <div className="mt-1.5 flex items-center justify-between font-mono text-[11px] text-slate-400">
                            <span>
                              {run.gitBranch}
                              {run.gitSha ? ` @ ${run.gitSha.slice(0, 7)}` : ''}
                            </span>
                            <span>
                              {run.passedJobs}/{run.totalJobs} pass
                              {run.visualDiffsCount > 0 ? ` · ${run.visualDiffsCount} diff` : ''}
                              {run.flakyJobs > 0 ? ` · ${run.flakyJobs} flaky` : ''}
                            </span>
                          </div>
                        </button>
                      );
                    })
                  )}
                </div>
              </div>

              <div className="lg:col-span-8 rounded-xl border border-slate-800 bg-slate-900/60 overflow-hidden">
                <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-800 px-5 py-3">
                  <div>
                    <h3 className="text-sm font-semibold text-white">
                      {runDetail ? runDetail.run.suiteName : 'Shard Execution Matrix'}
                    </h3>
                    {runDetail && (
                      <p className="font-mono text-[11px] text-slate-400">
                        Run {runDetail.run.id.slice(0, 8)} · {runDetail.run.triggerSource} ·{' '}
                        {runDetail.run.passedJobs} pass / {runDetail.run.failedJobs} fail /{' '}
                        {runDetail.run.flakyJobs} flaky
                      </p>
                    )}
                  </div>

                  {runDetail && (
                    <div className="flex flex-wrap items-center gap-1.5">
                      {canReview && runDetail.run.visualDiffsCount > (runDetail.run.rejectedJobs ?? 0) && (
                        <button
                          type="button"
                          disabled={actionBusy}
                          onClick={() => void handleBulkApprove()}
                          className="inline-flex items-center gap-1 rounded-lg bg-emerald-500/20 border border-emerald-500/40 px-2.5 py-1 text-[11px] font-semibold text-emerald-200 hover:bg-emerald-500/30"
                        >
                          <CheckCheck className="h-3.5 w-3.5" /> Approve All Diffs
                        </button>
                      )}
                      {canReview && runDetail.run.failedJobs > 0 && (
                        <button
                          type="button"
                          disabled={actionBusy}
                          onClick={() => void handleRetryFailed()}
                          className="inline-flex items-center gap-1 rounded-lg bg-amber-500/20 border border-amber-500/40 px-2.5 py-1 text-[11px] font-semibold text-amber-200 hover:bg-amber-500/30"
                        >
                          <RotateCcw className="h-3.5 w-3.5" /> Retry Failed
                        </button>
                      )}
                      {canReview &&
                        (runDetail.run.status === 'queued' || runDetail.run.status === 'running') && (
                          <button
                            type="button"
                            disabled={actionBusy}
                            onClick={() => void handleCancelRun()}
                            className="inline-flex items-center gap-1 rounded-lg bg-rose-500/20 border border-rose-500/40 px-2.5 py-1 text-[11px] font-semibold text-rose-200"
                          >
                            <Square className="h-3 w-3" /> Cancel
                          </button>
                        )}
                      <button
                        type="button"
                        onClick={() => {
                          setActionError(null);
                          api.downloadJUnitXML(runDetail.run.id).catch((err: Error) => setActionError(err.message));
                        }}
                        className="inline-flex items-center gap-1 rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1 text-[11px] text-slate-200 hover:bg-slate-800"
                      >
                        <Download className="h-3.5 w-3.5 text-sky-400" /> JUnit XML
                      </button>
                    </div>
                  )}
                </div>

                {runDetail && (runDetail.run.status === 'queued' || runDetail.run.status === 'running') && (
                  <QueueBar
                    key={runDetail.run.id}
                    status={runDetail.run.status}
                    done={runDetail.run.passedJobs + runDetail.run.failedJobs}
                    total={runDetail.run.totalJobs}
                  />
                )}

                {runDetail && (
                  <div className="flex flex-wrap items-center gap-1.5 border-b border-slate-800/70 bg-slate-950/40 px-5 py-2 text-[11px]">
                    {['all', 'failed', 'visual_diff', 'flaky', 'passed'].map((f) => (
                      <button
                        key={f}
                        type="button"
                        onClick={() => setShardFilter(f)}
                        className={`rounded-md px-2 py-0.5 font-medium capitalize ${
                          shardFilter === f
                            ? 'bg-sky-500/20 text-sky-300 border border-sky-500/30'
                            : 'text-slate-400 hover:text-slate-200'
                        }`}
                      >
                        {f.replace('_', ' ')}
                      </button>
                    ))}
                  </div>
                )}

                {!runDetail ? (
                  <div className="p-12 text-center text-sm text-slate-500">
                    Select or trigger a matrix run to inspect Playwright shards &amp; visual diffs.
                  </div>
                ) : (
                  <div className="grid grid-cols-1 md:grid-cols-2 gap-4 p-5">
                    {filteredJobs.map((job) => {
                      // The heatmap of a shard without differences is just a washed-out copy of the page.
                      const thumbSrc = artifactUrl((job.diffPixels > 0 && job.diffUrl) || job.actualUrl);
                      return (
                        <div
                          key={job.id}
                          data-testid={`shard-card-${job.shardKey}`}
                          onClick={() => setInspectJob(job)}
                          className="group cursor-pointer overflow-hidden rounded-xl border border-slate-800 bg-slate-950 hover:border-sky-500/50 transition-colors"
                        >
                          <div className="relative h-40 bg-slate-900 overflow-hidden border-b border-slate-800">
                            {thumbSrc ? (
                              <img
                                src={thumbSrc}
                                alt={job.shardKey}
                                className="h-full w-full object-cover object-top group-hover:scale-[1.02] transition-transform"
                              />
                            ) : (
                              <div className="flex h-full items-center justify-center text-xs text-slate-500">
                                {job.status === 'running' || job.status === 'queued'
                                  ? 'Rendering in headless Chromium...'
                                  : `Status: ${job.status}`}
                              </div>
                            )}
                            <div className="absolute top-2.5 right-2.5 flex items-center gap-1">
                              {job.isFlaky && (
                                <span className="inline-flex items-center gap-0.5 rounded bg-amber-500/25 border border-amber-400/50 px-1.5 py-0.5 text-[10px] font-semibold text-amber-200">
                                  <Sparkles className="h-2.5 w-2.5" /> Flaky
                                </span>
                              )}
                              <ReviewBadge state={job.review?.decision} />
                              <span className="flex rounded-md bg-slate-950/85">
                                <StatusBadge status={job.status} />
                              </span>
                            </div>
                            {job.diffRatioPct > 0 && (
                              <div className="absolute bottom-2 left-2 rounded bg-black/80 px-2 py-0.5 font-mono text-[11px] font-semibold text-rose-300">
                                {formatDiffPct(job.diffRatioPct)} pixel diff
                              </div>
                            )}
                          </div>

                          <div className="p-3.5 space-y-1.5">
                            <div className="flex items-center justify-between gap-2">
                              <span className="text-xs font-semibold text-white truncate">
                                {job.rowName}
                              </span>
                              <span className="inline-flex items-center gap-1 font-mono text-[11px] text-slate-400">
                                <Monitor className="h-3 w-3" /> {job.viewportName} ({job.viewportWidth}px)
                              </span>
                            </div>

                            <div className="flex items-center justify-between font-mono text-[11px] text-slate-500">
                              <span className="flex items-center gap-1">
                                <Clock className="h-3 w-3" /> {job.durationMs}ms
                              </span>
                              <span>
                                {job.consoleErrors?.length
                                  ? `${job.consoleErrors.length} console err`
                                  : '0 console err'}
                              </span>
                            </div>

                            {job.errorMessage && job.status !== 'passed' && (
                              <p title={job.errorMessage} className="truncate font-mono text-[11px] text-rose-400">
                                {job.errorMessage}
                              </p>
                            )}
                          </div>
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            </section>
          </>
        )}

        {tab === 'baselines' && (
          <BaselinesView
            suites={suites}
            userRole={user.role}
            onUpdated={() => void loadOverview()}
          />
        )}

        {tab === 'analytics' && <AnalyticsView suites={suites} />}

        {tab === 'fleet' && <FleetWebhooksView suites={suites} userRole={user.role} />}

        {tab === 'team' && canRole(user.role, 'owner') && <TeamView currentUserId={user.id} onSelfChanged={() => void syncUser()} />}
      </main>

      {passwordOpen && <PasswordModal onClose={() => setPasswordOpen(false)} />}

      <VisualDiffViewer
        job={inspectJob}
        userRole={user.role}
        onClose={() => setInspectJob(null)}
        onReviewed={() => {
          void loadOverview();
          if (selectedRunId) void loadRunDetail(selectedRunId);
        }}
      />

      <SuiteBuilderModal
        open={builderOpen}
        editingSuite={editingSuite}
        defaultBaseUrl={API_BASE}
        onClose={() => setBuilderOpen(false)}
        onSaved={() => void loadOverview()}
      />

      {ciSuite && <CiSnippetModal suite={ciSuite} canManageTokens={canAdmin} onClose={() => setCiSuite(null)} />}
    </div>
  );
}
