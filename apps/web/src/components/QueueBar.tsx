// Lucian UX/UI Prompt #083 · MIT License (c) 2026 Seokwoooo · https://lucianlabs.dev/uxui-prompt/#083
import type { CSSProperties } from 'react';

/** Two sliding segments until the first shard is done, then the same bar fills up. */
export function QueueBar({ status, done, total }: { status: string; done: number; total: number }) {
  const started = done > 0;
  return (
    <div className="space-y-1.5 border-b border-slate-800 px-5 py-3">
      <div
        role="progressbar"
        aria-label="Run progress"
        aria-valuemin={0}
        aria-valuemax={total}
        aria-valuenow={started ? done : undefined}
        className={`u083-trk ${started ? 'is-det' : ''}`}
        style={{ '--p': total > 0 ? done / total : 0 } as CSSProperties}
      >
        <span className="u083-seg a" />
        <span className="u083-seg b" />
        <span className="u083-fill" />
      </div>
      <div className="flex justify-between font-mono text-[11px] text-slate-400">
        <span>{status === 'queued' ? 'Waiting for a worker' : 'Running'}</span>
        <span>
          {done}/{total} shards done
        </span>
      </div>
    </div>
  );
}
