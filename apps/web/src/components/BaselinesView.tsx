'use client';

import { useCallback, useEffect, useRef, useState } from 'react';
import { History, Image as ImageIcon, RotateCcw } from 'lucide-react';
import {
  api,
  artifactUrl,
  canRole,
  type BaselineItem,
  type SuiteItem,
  type UserRole,
} from '@/lib/api';

interface Props {
  suites: SuiteItem[];
  userRole?: UserRole;
  onUpdated: () => void;
}

export function BaselinesView({ suites, userRole, onUpdated }: Props) {
  const [suiteId, setSuiteId] = useState(suites[0]?.id || '');
  const [baselines, setBaselines] = useState<BaselineItem[]>([]);
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const canReview = canRole(userRole, 'reviewer');

  useEffect(() => {
    if (!suiteId && suites[0]) setSuiteId(suites[0].id);
  }, [suites, suiteId]);

  // The answer for a suite the user has left must not be listed, or rolled back, under the next one.
  const shownSuite = useRef(suiteId);
  shownSuite.current = suiteId;
  const loadBaselines = useCallback(async () => {
    if (!suiteId) return;
    try {
      const res = await api.listBaselines(suiteId);
      if (shownSuite.current !== suiteId) return;
      setBaselines(res.baselines);
      setError(null);
    } catch (err) {
      if (shownSuite.current !== suiteId) return;
      setBaselines([]);
      setError(err instanceof Error ? err.message : 'Baselines could not be loaded');
    }
  }, [suiteId]);

  useEffect(() => {
    setBaselines([]);
    void loadBaselines();
  }, [loadBaselines]);

  const handleRollback = async (shardKey: string, versionNum: number) => {
    if (!canReview || !suiteId) return;
    setBusyKey(`${shardKey}:${versionNum}`);
    setNotice(null);
    setError(null);
    try {
      await api.rollbackBaseline(suiteId, shardKey, versionNum);
      setNotice(`Rolled back ${shardKey} to v${versionNum}. New runs are compared with it.`);
      await loadBaselines();
      onUpdated();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Baseline rollback failed');
    } finally {
      setBusyKey(null);
    }
  };

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2 text-sm font-semibold text-white">
          <ImageIcon className="h-4 w-4 text-sky-400" />
          Baselines &amp; Version History
        </div>
        <select
          aria-label="Select suite for baselines"
          value={suiteId}
          onChange={(e) => setSuiteId(e.target.value)}
          className="rounded-lg border border-slate-700 bg-slate-900 px-3 py-1.5 text-xs text-white"
        >
          {suites.map((s) => (
            <option key={s.id} value={s.id}>
              {s.name} ({s.baselineCount ?? 0} baselines)
            </option>
          ))}
        </select>
      </div>

      {error && (
        <div role="alert" className="rounded-xl border border-rose-500/30 bg-rose-950/30 px-4 py-2.5 text-xs text-rose-200">
          {error}
        </div>
      )}
      {notice && (
        <div className="rounded-xl border border-emerald-500/30 bg-emerald-950/30 px-4 py-2.5 text-xs text-emerald-200">
          {notice}
        </div>
      )}

      {baselines.length === 0 ? (
        !error && (
          <div className="rounded-xl border border-slate-800 bg-slate-900/60 p-10 text-center text-sm text-slate-400">
            No baselines recorded for this suite yet. Run Stable Matrix first to bootstrap v1 baselines.
          </div>
        )
      ) : (
        <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
          {baselines.map((b) => (
            <div
              key={b.shardKey}
              className="rounded-xl border border-slate-800 bg-slate-900/60 overflow-hidden flex flex-col"
            >
              <div className="flex items-center justify-between border-b border-slate-800 px-4 py-3">
                <div>
                  <div className="font-mono text-xs font-semibold text-sky-300">{b.shardKey}</div>
                  <div className="font-mono text-[11px] text-slate-400">
                    {b.width}×{b.height} · Active: <strong className="text-emerald-300">v{b.currentVersion}</strong>
                  </div>
                </div>
                <span className="text-[11px] text-slate-500">
                  {new Date(b.updatedAt).toLocaleString()}
                </span>
              </div>

              <div className="h-44 bg-slate-950 border-b border-slate-800 overflow-hidden">
                <img
                  src={artifactUrl(b.url)}
                  alt={b.shardKey}
                  className="h-full w-full object-cover object-top"
                />
              </div>

              <div className="p-4 space-y-2">
                <div className="flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wider text-slate-400">
                  <History className="h-3.5 w-3.5 text-sky-400" />
                  Version History ({b.versions.length})
                </div>
                <div className="space-y-1.5 max-h-40 overflow-y-auto">
                  {b.versions.map((v) => {
                    const isCurrent = v.versionNum === b.currentVersion;
                    return (
                      <div
                        key={v.id}
                        className="flex items-center justify-between gap-2 rounded-lg border border-slate-800 bg-slate-950/70 px-3 py-2 text-xs"
                      >
                        <div className="min-w-0">
                          <div className="flex items-center gap-2">
                            <span className="font-mono font-semibold text-white">v{v.versionNum}</span>
                            {isCurrent && (
                              <span className="rounded bg-emerald-500/20 px-1.5 py-0.5 text-[10px] font-semibold text-emerald-300">
                                ACTIVE
                              </span>
                            )}
                            <span className="truncate text-[11px] text-slate-400">{v.approvedBy}</span>
                          </div>
                          {v.note && <div className="text-[11px] text-slate-500 truncate">{v.note}</div>}
                        </div>
                        {!isCurrent && canReview && (
                          <button
                            type="button"
                            disabled={busyKey === `${b.shardKey}:${v.versionNum}`}
                            onClick={() => void handleRollback(b.shardKey, v.versionNum)}
                            className="shrink-0 inline-flex items-center gap-1 rounded-md border border-amber-500/40 bg-amber-500/15 px-2.5 py-1 text-[11px] font-semibold text-amber-200 hover:bg-amber-500/25 disabled:opacity-40"
                          >
                            <RotateCcw className="h-3 w-3" /> Rollback
                          </button>
                        )}
                      </div>
                    );
                  })}
                </div>
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
