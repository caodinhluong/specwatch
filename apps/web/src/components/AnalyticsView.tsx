'use client';

import { useEffect, useState } from 'react';
import { BarChart3, Clock, Sparkles } from 'lucide-react';
import { api, type SuiteAnalyticsResponse, type SuiteItem } from '@/lib/api';

interface Props {
  suites: SuiteItem[];
}

export function AnalyticsView({ suites }: Props) {
  const [suiteId, setSuiteId] = useState(suites[0]?.id || '');
  const [data, setData] = useState<SuiteAnalyticsResponse | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!suiteId && suites[0]) setSuiteId(suites[0].id);
  }, [suites, suiteId]);

  useEffect(() => {
    if (!suiteId) return;
    let left = false;
    setError(null);
    api.getSuiteAnalytics(suiteId).then(
      (res) => {
        if (!left) setData(res);
      },
      (err: unknown) => {
        if (left) return;
        setData(null);
        setError(err instanceof Error ? err.message : 'Analytics could not be loaded');
      },
    );
    return () => {
      left = true;
    };
  }, [suiteId]);

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2 text-sm font-semibold text-white">
          <BarChart3 className="h-4 w-4 text-emerald-400" />
          Flakiness &amp; Shard Execution Latency Analytics
        </div>
        <select
          value={suiteId}
          onChange={(e) => setSuiteId(e.target.value)}
          className="rounded-lg border border-slate-700 bg-slate-900 px-3 py-1.5 text-xs text-white"
        >
          {suites.map((s) => (
            <option key={s.id} value={s.id}>
              {s.name}
            </option>
          ))}
        </select>
      </div>

      {error && (
        <div role="alert" className="rounded-xl border border-rose-500/30 bg-rose-950/30 px-4 py-2.5 text-xs text-rose-200">
          {error}
        </div>
      )}

      {/* Pass Rate Trend */}
      <div className="rounded-xl border border-slate-800 bg-slate-900/60 p-5 space-y-4">
        <h3 className="text-xs font-semibold uppercase tracking-wider text-slate-400">
          Pass Rate Trend (Last {data?.trend.length ?? 0} Finished Matrix Runs)
        </h3>
        {!data || data.trend.length === 0 ? (
          <p className="text-xs text-slate-500">Run this suite at least once to see trend metrics.</p>
        ) : (
          <div className="flex items-end gap-2 h-36 pt-4 overflow-x-auto">
            {[...data.trend].reverse().map((pt) => (
              <div key={pt.runId} className="flex flex-col items-center gap-1.5 min-w-[36px]">
                <span className="font-mono text-[10px] text-slate-400">{pt.passRatePct}%</span>
                <div className="w-7 h-24 rounded-md bg-slate-950 border border-slate-800 flex items-end overflow-hidden">
                  <div
                    className={`w-full transition-all ${
                      pt.status === 'passed' ? 'bg-emerald-500' : 'bg-rose-500'
                    }`}
                    style={{ height: `${Math.max(8, pt.passRatePct)}%` }}
                  />
                </div>
                <span className="font-mono text-[10px] text-slate-500 truncate max-w-[44px]">
                  {pt.runId.slice(0, 5)}
                </span>
              </div>
            ))}
          </div>
        )}
      </div>

      {/* Per-Shard Flakiness & p95 Duration Table */}
      <div className="rounded-xl border border-slate-800 bg-slate-900/60 overflow-hidden">
        <div className="border-b border-slate-800 px-5 py-3 flex items-center gap-2 text-sm font-semibold text-white">
          <Sparkles className="h-4 w-4 text-amber-400" />
          Shard Reliability &amp; p95 Duration Breakdown
        </div>
        <div className="overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead className="border-b border-slate-800 bg-slate-950/60 text-slate-400">
              <tr>
                <th className="px-4 py-2.5">Shard Key</th>
                <th className="px-4 py-2.5">Viewport</th>
                <th className="px-4 py-2.5">Runs</th>
                <th className="px-4 py-2.5">Flaky Rate</th>
                <th className="px-4 py-2.5">Failed / Diff</th>
                <th className="px-4 py-2.5">Avg / p95 Duration</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-800/80">
              {!data || data.shards.length === 0 ? (
                <tr>
                  <td colSpan={6} className="px-4 py-8 text-center text-slate-500">
                    No shard execution telemetry recorded yet.
                  </td>
                </tr>
              ) : (
                data.shards.map((st) => (
                  <tr key={st.shardKey} className="hover:bg-slate-800/30">
                    <td className="px-4 py-2.5 font-mono text-sky-300">{st.shardKey}</td>
                    <td className="px-4 py-2.5 font-mono text-slate-300">{st.viewport}</td>
                    <td className="px-4 py-2.5 font-mono text-white">{st.totalRuns}</td>
                    <td className="px-4 py-2.5 font-mono">
                      <span
                        className={
                          st.flakeRatePct > 0 ? 'text-amber-300 font-semibold' : 'text-emerald-400'
                        }
                      >
                        {st.flakeRatePct}% ({st.flakyRuns})
                      </span>
                    </td>
                    <td className="px-4 py-2.5 font-mono text-rose-300">{st.failedRuns}</td>
                    <td className="px-4 py-2.5 font-mono text-slate-300">
                      <span className="inline-flex items-center gap-1">
                        <Clock className="h-3 w-3 text-slate-500" />
                        {st.avgDurationMs}ms / p95 {st.p95DurationMs}ms
                      </span>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </div>
    </div>
  );
}
