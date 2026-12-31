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

// Lucian UX/UI Prompt #176 · MIT License (c) 2026 Seokwoooo · https://lucianlabs.dev/uxui-prompt/#176
function BaselineCard({
  baseline: b,
  canReview,
  busy,
  onRollback,
}: {
  baseline: BaselineItem;
  canReview: boolean;
  busy: boolean;
  onRollback: (versionNum: number) => void;
}) {
  const [picked, setPicked] = useState<number | null>(null);
  const shownNum = picked ?? b.currentVersion;
  const shown = b.versions.find((v) => v.versionNum === shownNum);
  const isCurrent = shownNum === b.currentVersion;
  const src = artifactUrl(isCurrent ? b.url : shown?.url);

  return (
    <div className="flex flex-col overflow-hidden rounded-xl border border-slate-800 bg-slate-900/60">
      <div className="flex items-center justify-between gap-3 border-b border-slate-800 px-4 py-3">
        <div className="min-w-0">
          <div className="truncate font-mono text-xs font-semibold text-sky-300">{b.shardKey}</div>
          <div className="font-mono text-[11px] text-slate-400">
            {b.width}×{b.height} · Active: <strong className="text-emerald-300">v{b.currentVersion}</strong>
          </div>
        </div>
        <span className="shrink-0 text-[11px] text-slate-500">{new Date(b.updatedAt).toLocaleString()}</span>
      </div>

      {/* The whole page can be scrolled through: what differs between two versions may be far down. */}
      <div
        role="region"
        aria-label={`${b.shardKey} v${shownNum}`}
        tabIndex={0}
        className="h-64 overflow-y-auto border-b border-slate-800 bg-slate-950 focus-visible:-outline-offset-2"
      >
        {/* Keyed by source: the previous version must not stay on screen while the next one loads. */}
        {src && <img key={src} src={src} alt={`${b.shardKey}, version ${shownNum}`} className="mx-auto max-w-full" />}
      </div>

      <div className="space-y-3 p-4">
        <div className="flex items-center gap-3">
          <History className="h-3.5 w-3.5 shrink-0 text-sky-400" aria-hidden="true" />
          <div role="group" aria-label={`Versions of ${b.shardKey}`} className="u176-film font-mono">
            {b.versions.map((v) => (
              <button
                key={v.id}
                type="button"
                aria-pressed={v.versionNum === shownNum}
                onClick={() => setPicked(v.versionNum)}
              >
                v{v.versionNum}
              </button>
            ))}
          </div>
          {isCurrent ? (
            <span className="shrink-0 rounded bg-emerald-500/20 px-1.5 py-0.5 text-[10px] font-semibold text-emerald-300">
              ACTIVE
            </span>
          ) : (
            canReview && (
              <button
                type="button"
                disabled={busy}
                onClick={() => onRollback(shownNum)}
                className="inline-flex shrink-0 items-center gap-1 rounded-md border border-amber-500/40 bg-amber-500/15 px-2.5 py-1 text-[11px] font-semibold text-amber-200 hover:bg-amber-500/25 disabled:opacity-40"
              >
                <RotateCcw className="h-3 w-3" /> Rollback to v{shownNum}
              </button>
            )
          )}
        </div>
        {shown && (
          <p className="text-[11px] text-slate-400">
            {shown.approvedBy} · {new Date(shown.createdAt).toLocaleString()}
            {shown.note && <span className="block break-words">{shown.note}</span>}
          </p>
        )}
      </div>
    </div>
  );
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
    setBusyKey(shardKey);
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
            <BaselineCard
              key={b.shardKey}
              baseline={b}
              canReview={canReview}
              busy={busyKey === b.shardKey}
              onRollback={(versionNum) => void handleRollback(b.shardKey, versionNum)}
            />
          ))}
        </div>
      )}
    </div>
  );
}
