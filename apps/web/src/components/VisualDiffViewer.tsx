'use client';

import { useState } from 'react';
import {
  AlertTriangle,
  Blend,
  CheckCircle2,
  Columns2,
  Eye,
  Gauge,
  Layers,
  Monitor,
  ScanLine,
  SlidersHorizontal,
  Sparkles,
  Terminal,
  X,
  XCircle,
} from 'lucide-react';
import { api, artifactUrl, canRole, formatDiffPct, type JobExecution, type UserRole } from '@/lib/api';

type ViewMode = 'slider' | 'onion' | 'side-by-side' | 'diff';

interface Props {
  job: JobExecution | null;
  userRole?: UserRole;
  onClose: () => void;
  onReviewed: () => void;
}

// Only a visual_diff job can be decided on: its steps all passed, only the picture differs.
function ReviewBar({ job, canReview, onReviewed }: { job: JobExecution; canReview: boolean; onReviewed: () => void }) {
  const [note, setNote] = useState('');
  const [busy, setBusy] = useState<'approve' | 'reject' | null>(null);
  const [reviewError, setReviewError] = useState<string | null>(null);

  const decide = async (decision: 'approve' | 'reject') => {
    if (!canReview) return;
    setBusy(decision);
    setReviewError(null);
    try {
      if (decision === 'approve') await api.approveBaseline(job.id, note.trim());
      else await api.rejectDiff(job.id, note.trim());
      setNote('');
      onReviewed();
    } catch (err) {
      setReviewError(err instanceof Error ? err.message : 'The decision was not saved');
    } finally {
      setBusy(null);
    }
  };

  if (job.status !== 'visual_diff' && !job.review) return null;
  return (
    <div className="space-y-2 border-b border-slate-800 bg-slate-900/40 px-6 py-3 text-xs">
      {job.errorMessage && <p className="font-semibold text-amber-200">{job.errorMessage}</p>}
      {job.review && (
        <p
          data-testid="review-decision"
          className={job.review.decision === 'approved' ? 'text-emerald-300' : 'text-rose-300'}
        >
          <strong>{job.review.decision === 'approved' ? 'Approved' : 'Rejected'}</strong> by {job.review.reviewer} on{' '}
          {new Date(job.review.createdAt).toLocaleString()}
          {job.review.note && <>: {job.review.note}</>}
        </p>
      )}
      {job.status === 'visual_diff' && job.actualS3Key && (
        <div className="flex flex-wrap items-center gap-2">
          <input
            aria-label="Review note"
            value={note}
            maxLength={500}
            disabled={!canReview || busy !== null}
            onChange={(e) => setNote(e.target.value)}
            placeholder="Note (required to reject)"
            className="min-w-0 flex-1 rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-slate-200 placeholder:text-slate-500 disabled:opacity-40"
          />
          <button
            type="button"
            disabled={busy !== null || !canReview || !note.trim()}
            title={canReview ? 'Record this change as a regression' : 'Viewer role cannot review diffs'}
            onClick={() => void decide('reject')}
            className="inline-flex items-center gap-1.5 rounded-lg border border-rose-500/50 bg-rose-500/15 px-3.5 py-2 font-semibold text-rose-200 hover:bg-rose-500/25 disabled:opacity-40"
          >
            <XCircle className="h-3.5 w-3.5" />
            {busy === 'reject' ? 'Rejecting...' : 'Reject'}
          </button>
          <button
            type="button"
            disabled={busy !== null || !canReview}
            title={canReview ? 'Make this screenshot the new baseline' : 'Viewer role cannot review diffs'}
            onClick={() => void decide('approve')}
            className="inline-flex items-center gap-1.5 rounded-lg bg-emerald-500 px-3.5 py-2 font-semibold text-slate-950 hover:bg-emerald-400 disabled:opacity-40"
          >
            <CheckCircle2 className="h-3.5 w-3.5" />
            {busy === 'approve' ? 'Approving...' : 'Approve as New Baseline'}
          </button>
        </div>
      )}
      {reviewError && (
        <p role="alert" className="text-rose-300">
          {reviewError}
        </p>
      )}
    </div>
  );
}

export function VisualDiffViewer({ job, userRole, onClose, onReviewed }: Props) {
  const [mode, setMode] = useState<ViewMode>('slider');
  const [sliderPct, setSliderPct] = useState(50);
  const [onionOpacity, setOnionOpacity] = useState(50);
  const [showMasks, setShowMasks] = useState(true);

  if (!job) return null;

  const canReview = canRole(userRole, 'reviewer');
  const baseSrc = artifactUrl(job.baselineUrl);
  const actualSrc = artifactUrl(job.actualUrl);
  const diffSrc = artifactUrl(job.diffUrl);
  const masks = job.maskedBoxes || [];
  const vitals = job.metrics || {};

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4 backdrop-blur-xs">
      <div className="flex max-h-[92vh] w-full max-w-6xl flex-col overflow-hidden rounded-2xl border border-slate-800 bg-slate-950 shadow-2xl">
        {/* Header */}
        <div className="flex flex-wrap items-center justify-between gap-3 border-b border-slate-800 px-6 py-4">
          <div>
            <div className="flex flex-wrap items-center gap-2">
              <span className="font-mono text-xs text-sky-400">{job.shardKey}</span>
              <span className="inline-flex items-center gap-1 rounded bg-slate-800 px-2 py-0.5 font-mono text-[11px] text-slate-300">
                <Monitor className="h-3 w-3" /> {job.viewportWidth}x{job.viewportHeight}
              </span>
              <span className="font-mono text-[11px] text-slate-400">
                {job.durationMs}ms · {job.workerId || 'worker'} · attempt {job.attemptCount || 1}
              </span>
              {job.isFlaky && (
                <span className="inline-flex items-center gap-1 rounded bg-amber-500/20 border border-amber-500/40 px-2 py-0.5 text-[10px] font-semibold text-amber-300">
                  <Sparkles className="h-3 w-3" /> FLAKY (passed on retry)
                </span>
              )}
            </div>
            <h2 className="mt-1 text-base font-semibold text-white">
              {job.rowName} — Visual &amp; Assertion Inspector
            </h2>
          </div>

          <div className="flex items-center gap-2">
            {job.status === 'failed' && job.actualS3Key && (
              <span className="max-w-xs text-[11px] text-amber-300">
                Functional steps failed, so this screenshot cannot become a baseline.
              </span>
            )}
            <button
              type="button"
              aria-label="Close visual inspector"
              onClick={onClose}
              className="rounded-lg p-1.5 text-slate-400 hover:bg-slate-800 hover:text-white"
            >
              <X className="h-5 w-5" />
            </button>
          </div>
        </div>

        {/* Keyed by job: a half-written note or a late error must not carry over to another shard. */}
        <ReviewBar key={job.id} job={job} canReview={canReview} onReviewed={onReviewed} />

        {/* Body */}
        <div className="flex-1 overflow-y-auto p-6 space-y-5">
          {/* Diff Toolbar */}
          <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-slate-800 bg-slate-900/60 px-4 py-3">
            <div className="flex flex-wrap items-center gap-1.5">
              {[
                { id: 'slider', label: 'Split Slider', icon: SlidersHorizontal },
                { id: 'onion', label: 'Onion Skin', icon: Blend },
                { id: 'side-by-side', label: 'Side-by-Side', icon: Columns2 },
                { id: 'diff', label: 'Diff Heatmap', icon: Layers },
              ].map((m) => {
                const Icon = m.icon;
                const active = mode === m.id;
                return (
                  <button
                    key={m.id}
                    type="button"
                    onClick={() => setMode(m.id as ViewMode)}
                    className={`inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium ${
                      active
                        ? 'bg-sky-500/20 text-sky-300 border border-sky-500/40'
                        : 'text-slate-400 hover:bg-slate-800 hover:text-slate-200'
                    }`}
                  >
                    <Icon className="h-3.5 w-3.5" />
                    {m.label}
                  </button>
                );
              })}

              {masks.length > 0 && (
                <button
                  type="button"
                  onClick={() => setShowMasks((v) => !v)}
                  className={`inline-flex items-center gap-1 rounded-lg border px-2.5 py-1.5 text-xs ${
                    showMasks
                      ? 'border-cyan-500/40 bg-cyan-500/15 text-cyan-300'
                      : 'border-slate-700 text-slate-400'
                  }`}
                >
                  <ScanLine className="h-3.5 w-3.5" />
                  Masks ({masks.length})
                </button>
              )}
            </div>

            <div className="flex items-center gap-4 font-mono text-xs">
              <span className="text-slate-400">
                Changed:{' '}
                <strong className={job.diffPixels > 0 ? 'text-rose-400' : 'text-emerald-400'}>
                  {job.diffPixels.toLocaleString()}
                </strong>{' '}
                / {job.totalPixels.toLocaleString()}
              </span>
              <span
                className={`rounded-md px-2 py-0.5 font-semibold ${
                  job.status === 'visual_diff'
                    ? 'bg-rose-500/20 text-rose-300 border border-rose-500/40'
                    : 'bg-emerald-500/15 text-emerald-300 border border-emerald-500/30'
                }`}
              >
                {formatDiffPct(job.diffRatioPct)} pixel diff
              </span>
            </div>
          </div>

          {/* Web Vitals Telemetry Strip */}
          {(vitals.loadMs || vitals.domContentLoadedMs || vitals.ttfbMs) ? (
            <div className="flex flex-wrap items-center gap-4 rounded-xl border border-slate-800/80 bg-slate-900/40 px-4 py-2.5 text-xs font-mono">
              <span className="inline-flex items-center gap-1.5 text-slate-400 font-sans font-semibold">
                <Gauge className="h-3.5 w-3.5 text-emerald-400" /> Web Vitals
              </span>
              <span className="text-slate-300">TTFB: {vitals.ttfbMs ?? 0}ms</span>
              <span className="text-slate-300">DCL: {vitals.domContentLoadedMs ?? 0}ms</span>
              <span className="text-emerald-300">Load: {vitals.loadMs ?? 0}ms</span>
              <span className="text-slate-400">Resources: {vitals.resourceCount ?? 0}</span>
            </div>
          ) : null}

          {/* Visual Inspection Canvas */}
          {actualSrc ? (
            <div className="rounded-xl border border-slate-800 bg-slate-900/40 p-4">
              {mode === 'slider' && baseSrc && (
                <div className="space-y-3">
                  <div className="flex items-center justify-between text-xs text-slate-400">
                    <span>
                      Left: Baseline{job.baselineVersion ? ` v${job.baselineVersion}` : ''} ({sliderPct}%)
                    </span>
                    <input
                      aria-label="Split slider position"
                      type="range"
                      min={0}
                      max={100}
                      value={sliderPct}
                      onChange={(e) => setSliderPct(Number(e.target.value))}
                      className="w-64 accent-sky-400"
                    />
                    <span>Right: Actual ({100 - sliderPct}%)</span>
                  </div>

                  <div className="relative mx-auto grid w-full max-w-4xl items-start overflow-hidden rounded-lg border border-slate-700 bg-slate-950 select-none">
                    {/* Both images share one grid cell: the longer page decides the height, nothing is cut off. */}
                    <img src={actualSrc} alt="Actual screenshot" className="block w-full h-auto [grid-area:1/1]" />
                    <div
                      className="pointer-events-none [grid-area:1/1]"
                      style={{ clipPath: `inset(0 ${100 - sliderPct}% 0 0)` }}
                    >
                      <img src={baseSrc} alt="Baseline screenshot" className="block w-full h-auto" />
                    </div>
                    <div
                      className="pointer-events-none absolute top-0 bottom-0 w-0.5 bg-sky-400 shadow-[0_0_12px_rgba(56,189,248,0.8)]"
                      style={{ left: `${sliderPct}%` }}
                    />
                  </div>
                </div>
              )}

              {mode === 'onion' && baseSrc && (
                <div className="space-y-3">
                  <div className="flex items-center justify-between text-xs text-slate-400">
                    <span>Baseline (0%)</span>
                    <input
                      aria-label="Onion skin opacity"
                      type="range"
                      min={0}
                      max={100}
                      value={onionOpacity}
                      onChange={(e) => setOnionOpacity(Number(e.target.value))}
                      className="w-64 accent-emerald-400"
                    />
                    <span>Actual Blend ({onionOpacity}%)</span>
                  </div>
                  <div className="mx-auto grid w-full max-w-4xl items-start overflow-hidden rounded-lg border border-slate-700 bg-slate-950">
                    <img src={baseSrc} alt="Baseline layer" className="block w-full h-auto [grid-area:1/1]" />
                    <img
                      src={actualSrc}
                      alt="Actual overlay"
                      className="pointer-events-none block w-full h-auto [grid-area:1/1]"
                      style={{ opacity: onionOpacity / 100 }}
                    />
                  </div>
                </div>
              )}

              {mode === 'side-by-side' && (
                <div className="grid grid-cols-1 md:grid-cols-3 gap-4">
                  <div className="space-y-1.5">
                    <div className="text-xs font-semibold text-slate-400">
                      Baseline{job.baselineVersion ? ` v${job.baselineVersion}` : ''}
                    </div>
                    {baseSrc ? (
                      <img src={baseSrc} alt="Baseline" className="w-full rounded-lg border border-slate-700" />
                    ) : (
                      <div className="rounded-lg border border-dashed border-slate-800 p-8 text-center text-xs text-slate-500">
                        Bootstrapped on this run
                      </div>
                    )}
                  </div>
                  <div className="space-y-1.5">
                    <div className="text-xs font-semibold text-slate-400">Actual Capture</div>
                    <img src={actualSrc} alt="Actual" className="w-full rounded-lg border border-slate-700" />
                  </div>
                  <div className="space-y-1.5">
                    <div className="text-xs font-semibold text-rose-300">Pixel Diff Heatmap</div>
                    {diffSrc ? (
                      <img src={diffSrc} alt="Diff" className="w-full rounded-lg border border-rose-500/40" />
                    ) : (
                      <div className="rounded-lg border border-dashed border-slate-800 p-8 text-center text-xs text-slate-500">
                        No prior baseline to diff
                      </div>
                    )}
                  </div>
                </div>
              )}

              {mode === 'diff' && (
                <div className="mx-auto max-w-4xl space-y-2">
                  <div className="flex items-center gap-2 text-xs text-rose-300">
                    <Eye className="h-3.5 w-3.5" />
                    Highlighted rose pixels indicate exact visual mutations outside masked regions
                  </div>
                  {diffSrc ? (
                    <img src={diffSrc} alt="Pixel diff heatmap" className="w-full rounded-lg border border-rose-500/40" />
                  ) : (
                    <img src={actualSrc} alt="Actual screenshot" className="w-full rounded-lg border border-slate-700" />
                  )}
                </div>
              )}

              {showMasks && masks.length > 0 && (
                <div className="mt-3 flex flex-wrap items-center gap-2 text-[11px] font-mono text-cyan-300">
                  <span>Masked dynamic regions excluded from diff:</span>
                  {masks.map((m, idx) => (
                    <span key={idx} className="rounded bg-cyan-500/15 border border-cyan-500/30 px-2 py-0.5">
                      {m.selector || 'box'} ({m.width}×{m.height} @ {m.x},{m.y})
                    </span>
                  ))}
                </div>
              )}
            </div>
          ) : (
            <div className="rounded-xl border border-slate-800 bg-slate-900/40 p-8 text-center text-sm text-slate-500">
              Screenshot not available yet (status: {job.status})
            </div>
          )}

          {/* Assertions + Console Errors */}
          <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
            <div className="rounded-xl border border-slate-800 bg-slate-900/50 p-4 space-y-2.5">
              <h3 className="text-xs font-semibold uppercase tracking-wider text-slate-400">
                Step-by-Step Playwright Assertions ({job.assertions?.length || 0})
              </h3>
              <div className="space-y-2">
                {(job.assertions || []).map((a) => (
                  <div
                    key={a.stepIndex}
                    className={`rounded-lg border px-3 py-2 text-xs ${
                      a.passed
                        ? 'border-slate-800 bg-slate-950/70'
                        : 'border-rose-500/40 bg-rose-950/30'
                    }`}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <div className="flex items-center gap-2">
                        {a.passed ? (
                          <CheckCircle2 className="h-3.5 w-3.5 text-emerald-400 shrink-0" />
                        ) : (
                          <XCircle className="h-3.5 w-3.5 text-rose-400 shrink-0" />
                        )}
                        <span className="font-mono font-semibold text-slate-200">
                          {a.stepIndex}. {a.action}
                        </span>
                        <span className="font-mono text-slate-400 truncate max-w-[220px]">
                          {a.target}
                        </span>
                      </div>
                      <span className="font-mono text-[11px] text-slate-500">{a.durationMs}ms</span>
                    </div>
                    {a.error && <p className="mt-1.5 font-mono text-[11px] text-rose-300">{a.error}</p>}
                  </div>
                ))}
              </div>
            </div>

            <div className="rounded-xl border border-slate-800 bg-slate-900/50 p-4 space-y-3">
              <h3 className="flex items-center gap-1.5 text-xs font-semibold uppercase tracking-wider text-slate-400">
                <Terminal className="h-3.5 w-3.5" />
                Captured Console &amp; Network Errors
              </h3>
              {(job.consoleErrors?.length || 0) === 0 && (job.networkErrors?.length || 0) === 0 ? (
                <p className="text-xs text-emerald-400/80">
                  Zero browser console errors or failed HTTP responses captured.
                </p>
              ) : (
                <div className="space-y-2">
                  {(job.consoleErrors || []).map((err, idx) => (
                    <div
                      key={idx}
                      className="rounded-lg border border-rose-500/30 bg-rose-950/30 p-2.5 font-mono text-[11px] text-rose-200"
                    >
                      <div className="flex items-center gap-1 text-rose-400 font-semibold mb-0.5">
                        <AlertTriangle className="h-3 w-3" /> {err.type}
                      </div>
                      {err.text}
                    </div>
                  ))}
                  {(job.networkErrors || []).map((ne, idx) => (
                    <div
                      key={`net-${idx}`}
                      className="rounded-lg border border-amber-500/30 bg-amber-950/30 p-2.5 font-mono text-[11px] text-amber-200"
                    >
                      HTTP {ne.status} — {ne.url}
                    </div>
                  ))}
                </div>
              )}

              <div className="pt-2 border-t border-slate-800">
                <div className="text-[11px] font-semibold text-slate-400 mb-1">Data Row Variables</div>
                <pre className="rounded-lg bg-slate-950 p-2.5 font-mono text-[11px] text-sky-300 overflow-x-auto">
                  {JSON.stringify(job.rowVars, null, 2)}
                </pre>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}
