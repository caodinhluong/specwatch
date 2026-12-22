'use client';

import { useCallback, useEffect, useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  Clock,
  Code2,
  Flame,
  Layers,
  Loader2,
  Monitor,
  Play,
  RefreshCw,
  ScanEye,
  XCircle,
} from 'lucide-react';
import {
  api,
  artifactUrl,
  type HealthInfo,
  type JobExecution,
  type RunItem,
  type SuiteItem,
} from '@/lib/api';
import { VisualDiffViewer } from '@/components/VisualDiffViewer';
import { CiSnippetModal } from '@/components/CiSnippetModal';

function StatusBadge({ status }: { status: string }) {
  const map: Record<string, { cls: string; label: string }> = {
    passed: { cls: 'bg-emerald-500/15 text-emerald-300 border-emerald-500/30', label: 'Passed' },
    failed: { cls: 'bg-rose-500/15 text-rose-300 border-rose-500/30', label: 'Failed' },
    visual_diff: { cls: 'bg-amber-500/15 text-amber-300 border-amber-500/40', label: 'Visual Diff' },
    running: { cls: 'bg-sky-500/15 text-sky-300 border-sky-500/30', label: 'Running' },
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

export default function SpecWatchDashboard() {
  const [health, setHealth] = useState<HealthInfo | null>(null);
  const [suites, setSuites] = useState<SuiteItem[]>([]);
  const [runs, setRuns] = useState<RunItem[]>([]);
  const [selectedRunId, setSelectedRunId] = useState<string>('');
  const [runDetail, setRunDetail] = useState<{ run: RunItem; jobs: JobExecution[] } | null>(null);
  const [inspectJob, setInspectJob] = useState<JobExecution | null>(null);
  const [ciSuiteSlug, setCiSuiteSlug] = useState<string | null>(null);
  const [triggering, setTriggering] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const loadOverview = useCallback(async () => {
    try {
      const [h, s, r] = await Promise.all([
        api.health().catch(() => null),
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
  }, []);

  const loadRunDetail = useCallback(async (runId: string) => {
    if (!runId) return;
    try {
      const detail = await api.getRun(runId);
      setRunDetail(detail);
      setInspectJob((prev) =>
        prev ? detail.jobs.find((j) => j.id === prev.id) || prev : null,
      );
    } catch {
      // Ignore transient poll errors
    }
  }, []);

  useEffect(() => {
    void loadOverview();
  }, [loadOverview]);

  useEffect(() => {
    if (selectedRunId) {
      void loadRunDetail(selectedRunId);
    }
  }, [selectedRunId, loadRunDetail]);

  // Auto-poll every 1.5s while any run is still queued or executing on Playwright workers
  const hasActiveRuns = runs.some((r) => r.status === 'queued' || r.status === 'running');
  useEffect(() => {
    if (!hasActiveRuns) return;
    const timer = setInterval(() => {
      void loadOverview();
      if (selectedRunId) void loadRunDetail(selectedRunId);
    }, 1500);
    return () => clearInterval(timer);
  }, [hasActiveRuns, selectedRunId, loadOverview, loadRunDetail]);

  const handleRunSuite = async (suite: SuiteItem, regression: boolean) => {
    setTriggering(`${suite.id}-${regression ? 'reg' : 'ok'}`);
    try {
      const res = await api.triggerRun(suite.id, {
        triggerSource: 'manual',
        gitBranch: regression ? 'feat/checkout-redesign' : 'main',
        gitSha: regression ? 'e4f91b2' : 'a81c04d',
        varOverrides: regression ? { variant: 'regression' } : { variant: 'stable' },
      });
      setSelectedRunId(res.runId);
      await loadOverview();
      await loadRunDetail(res.runId);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to trigger run');
    } finally {
      setTriggering(null);
    }
  };

  return (
    <div className="min-h-screen bg-[#070b14] text-slate-100">
      {/* Header */}
      <header className="sticky top-0 z-30 border-b border-slate-800/90 bg-[#070b14]/90 backdrop-blur-md">
        <div className="mx-auto flex max-w-7xl flex-wrap items-center justify-between gap-3 px-5 py-3.5">
          <div className="flex items-center gap-3">
            <div className="flex h-8 w-8 items-center justify-center rounded-lg border border-sky-500/40 bg-sky-500/15 text-sky-400">
              <ScanEye className="h-4 w-4" />
            </div>
            <div>
              <div className="flex items-center gap-2">
                <span className="font-semibold tracking-tight text-white">SpecWatch</span>
                <span className="rounded bg-slate-800 px-1.5 py-0.5 font-mono text-[10px] text-sky-300">
                  Go + NATS + Playwright
                </span>
              </div>
              <p className="text-[11px] text-slate-400">
                Distributed Data-Driven E2E &amp; Visual Regression Runner
              </p>
            </div>
          </div>

          <div className="flex items-center gap-2.5">
            {health && (
              <div className="hidden md:flex items-center gap-2 rounded-full border border-emerald-500/30 bg-emerald-500/10 px-3 py-1 font-mono text-[11px] text-emerald-300">
                <span className="h-1.5 w-1.5 rounded-full bg-emerald-400" />
                NATS JetStream ({health.jetstream?.consumers ?? 0} consumer) · MinIO:{' '}
                {health.minio}
              </div>
            )}
            <button
              type="button"
              onClick={() => {
                void loadOverview();
                if (selectedRunId) void loadRunDetail(selectedRunId);
              }}
              className="inline-flex items-center gap-1.5 rounded-lg border border-slate-700 bg-slate-900 px-3 py-1.5 text-xs text-slate-200 hover:bg-slate-800"
            >
              <RefreshCw className="h-3.5 w-3.5" /> Refresh
            </button>
          </div>
        </div>
      </header>

      <main className="mx-auto max-w-7xl px-5 py-6 space-y-6">
        {error && (
          <div className="rounded-xl border border-rose-500/40 bg-rose-950/30 p-4 text-sm text-rose-200">
            {error}
          </div>
        )}

        {/* Suites Section */}
        <section className="space-y-3">
          <div className="flex items-center justify-between">
            <h2 className="flex items-center gap-2 text-sm font-semibold text-white">
              <Layers className="h-4 w-4 text-sky-400" />
              Data-Driven Test Suites
            </h2>
            <span className="text-xs text-slate-500">
              Each run expands rows × viewports into parallel NATS JetStream shards
            </span>
          </div>

          <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
            {suites.map((suite) => {
              const totalShards = Math.max(1, suite.dataset.length) * Math.max(1, suite.viewports.length);
              return (
                <div
                  key={suite.id}
                  className="rounded-xl border border-slate-800 bg-slate-900/60 p-5 flex flex-col justify-between gap-4"
                >
                  <div className="space-y-2">
                    <div className="flex items-center justify-between gap-2">
                      <h3 className="text-sm font-semibold text-white">{suite.name}</h3>
                      <span className="rounded bg-slate-800 px-2 py-0.5 font-mono text-[11px] text-sky-300">
                        {suite.dataset.length} rows × {suite.viewports.length} viewports = {totalShards} shards
                      </span>
                    </div>
                    <p className="text-xs text-slate-400 leading-relaxed">{suite.description}</p>
                    <div className="flex flex-wrap gap-2 pt-1 font-mono text-[11px] text-slate-400">
                      <span className="rounded bg-slate-950 border border-slate-800 px-2 py-0.5">
                        slug: {suite.slug}
                      </span>
                      <span className="rounded bg-slate-950 border border-slate-800 px-2 py-0.5">
                        threshold: {suite.diffThresholdPct}%
                      </span>
                      <span className="rounded bg-slate-950 border border-slate-800 px-2 py-0.5">
                        baselines: {suite.baselineCount ?? 0}
                      </span>
                    </div>
                  </div>

                  <div className="flex flex-wrap items-center gap-2 pt-2 border-t border-slate-800/80">
                    <button
                      type="button"
                      disabled={Boolean(triggering)}
                      onClick={() => void handleRunSuite(suite, false)}
                      className="inline-flex items-center gap-1.5 rounded-lg bg-emerald-500 px-3 py-1.5 text-xs font-semibold text-slate-950 hover:bg-emerald-400 disabled:opacity-50"
                    >
                      <Play className="h-3.5 w-3.5" />
                      {triggering === `${suite.id}-ok` ? 'Queueing...' : 'Run Stable Matrix'}
                    </button>

                    <button
                      type="button"
                      disabled={Boolean(triggering)}
                      onClick={() => void handleRunSuite(suite, true)}
                      className="inline-flex items-center gap-1.5 rounded-lg border border-rose-500/40 bg-rose-500/15 px-3 py-1.5 text-xs font-semibold text-rose-200 hover:bg-rose-500/25 disabled:opacity-50"
                    >
                      <Flame className="h-3.5 w-3.5" />
                      {triggering === `${suite.id}-reg` ? 'Queueing...' : 'Inject Regression Run'}
                    </button>

                    <button
                      type="button"
                      onClick={() => setCiSuiteSlug(suite.slug)}
                      className="ml-auto inline-flex items-center gap-1 rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-xs text-slate-300 hover:bg-slate-800"
                    >
                      <Code2 className="h-3.5 w-3.5" /> CI Webhook
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
        </section>

        {/* Runs History + Active Run Shard Inspector */}
        <section className="grid grid-cols-1 lg:grid-cols-12 gap-5">
          {/* Left: Runs List */}
          <div className="lg:col-span-4 rounded-xl border border-slate-800 bg-slate-900/60 overflow-hidden">
            <div className="border-b border-slate-800 px-4 py-3 text-xs font-semibold uppercase tracking-wider text-slate-400">
              Recent Matrix Runs ({runs.length})
            </div>
            <div className="divide-y divide-slate-800/80 max-h-[540px] overflow-y-auto">
              {runs.length === 0 ? (
                <div className="p-6 text-center text-xs text-slate-500">
                  Click <strong>Run Stable Matrix</strong> above to bootstrap baselines, then try{' '}
                  <strong>Inject Regression Run</strong> to inspect live pixel diffs.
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
                        <StatusBadge status={run.status} />
                      </div>
                      <div className="mt-1.5 flex items-center justify-between font-mono text-[11px] text-slate-400">
                        <span>
                          {run.gitBranch}
                          {run.gitSha ? ` @ ${run.gitSha.slice(0, 7)}` : ''}
                        </span>
                        <span>
                          {run.passedJobs}/{run.totalJobs} pass
                          {run.visualDiffsCount > 0 ? ` · ${run.visualDiffsCount} diff` : ''}
                        </span>
                      </div>
                    </button>
                  );
                })
              )}
            </div>
          </div>

          {/* Right: Selected Run Shard Grid */}
          <div className="lg:col-span-8 rounded-xl border border-slate-800 bg-slate-900/60 overflow-hidden">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-800 px-5 py-3">
              <div>
                <h3 className="text-sm font-semibold text-white">
                  {runDetail ? runDetail.run.suiteName : 'Shard Execution Matrix'}
                </h3>
                {runDetail && (
                  <p className="font-mono text-[11px] text-slate-400">
                    Run {runDetail.run.id.slice(0, 8)} · trigger={runDetail.run.triggerSource} ·{' '}
                    {runDetail.run.passedJobs} passed / {runDetail.run.failedJobs} failed
                  </p>
                )}
              </div>
              {runDetail && <StatusBadge status={runDetail.run.status} />}
            </div>

            {!runDetail ? (
              <div className="p-12 text-center text-sm text-slate-500">
                Select or trigger a matrix run to inspect Playwright shards &amp; visual diffs.
              </div>
            ) : (
              <div className="grid grid-cols-1 md:grid-cols-2 gap-4 p-5">
                {runDetail.jobs.map((job) => {
                  const thumbSrc = artifactUrl(job.diffS3Key || job.actualS3Key);
                  return (
                    <div
                      key={job.id}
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
                              : 'No screenshot captured'}
                          </div>
                        )}
                        <div className="absolute top-2.5 right-2.5">
                          <StatusBadge status={job.status} />
                        </div>
                        {job.diffRatioPct > 0 && (
                          <div className="absolute bottom-2 left-2 rounded bg-black/80 px-2 py-0.5 font-mono text-[11px] font-semibold text-rose-300">
                            {job.diffRatioPct.toFixed(2)}% pixel diff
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
                            {job.consoleErrors?.length ? `${job.consoleErrors.length} console err` : '0 console err'}
                          </span>
                        </div>

                        {job.errorMessage && (
                          <p className="truncate font-mono text-[11px] text-rose-400">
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
      </main>

      <VisualDiffViewer
        job={inspectJob}
        onClose={() => setInspectJob(null)}
        onApproved={() => {
          void loadOverview();
          if (selectedRunId) void loadRunDetail(selectedRunId);
        }}
      />

      <CiSnippetModal
        open={Boolean(ciSuiteSlug)}
        suiteSlug={ciSuiteSlug || ''}
        onClose={() => setCiSuiteSlug(null)}
      />
    </div>
  );
}
