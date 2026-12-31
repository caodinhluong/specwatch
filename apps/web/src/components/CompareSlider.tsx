// Lucian UX/UI Prompt #060 · MIT License (c) 2026 Seokwoooo · https://lucianlabs.dev/uxui-prompt/#060
'use client';

import { useEffect, useRef, type CSSProperties, type KeyboardEvent, type PointerEvent } from 'react';

interface Props {
  baseSrc: string;
  actualSrc: string;
  /** Share of the width that shows the baseline, 0 to 100. */
  value: number;
  onChange: (pct: number) => void;
}

const clamp = (pct: number) => Math.max(0, Math.min(100, pct));

export function CompareSlider({ baseSrc, actualSrc, value, onChange }: Props) {
  const root = useRef<HTMLDivElement>(null);
  const frame = useRef(0);
  const dragging = useRef(false);

  useEffect(() => () => cancelAnimationFrame(frame.current), []);

  const jump = (to: number) => {
    cancelAnimationFrame(frame.current);
    onChange(clamp(to));
  };

  // Springs to the pressed spot instead of cutting to it.
  const glide = (target: number) => {
    const to = clamp(target);
    if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) return jump(to);
    cancelAnimationFrame(frame.current);
    let x = value;
    let v = 0;
    const step = () => {
      v += (to - x) * 0.14 - v * 0.38;
      x += v;
      const settled = Math.abs(to - x) <= 0.05 && Math.abs(v) <= 0.05;
      onChange(settled ? to : clamp(x));
      if (!settled) frame.current = requestAnimationFrame(step);
    };
    step();
  };

  const pctAt = (e: PointerEvent) => {
    const r = root.current!.getBoundingClientRect();
    return ((e.clientX - r.left) / r.width) * 100;
  };

  const setDragging = (on: boolean) => {
    dragging.current = on;
    root.current?.classList.toggle('drag', on);
  };

  const onKeyDown = (e: KeyboardEvent) => {
    const now = Math.round(value);
    const to = {
      ArrowRight: now + 1,
      ArrowUp: now + 1,
      ArrowLeft: now - 1,
      ArrowDown: now - 1,
      PageUp: now + 10,
      PageDown: now - 10,
      Home: 0,
      End: 100,
    }[e.key];
    if (to === undefined) return;
    e.preventDefault();
    jump(to);
  };

  return (
    <div
      ref={root}
      className="u060 bg-slate-950"
      role="slider"
      tabIndex={0}
      aria-label="Split slider position"
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={Math.round(value)}
      aria-valuetext={`Baseline ${Math.round(value)}%`}
      style={{ '--x': `${value}%` } as CSSProperties}
      onPointerDown={(e) => {
        if (e.button !== 0) return;
        e.currentTarget.setPointerCapture(e.pointerId);
        setDragging(true);
        glide(pctAt(e));
      }}
      onPointerMove={(e) => {
        if (dragging.current) jump(pctAt(e));
      }}
      onPointerUp={() => setDragging(false)}
      onPointerCancel={() => setDragging(false)}
      onDoubleClick={() => glide(50)}
      onKeyDown={onKeyDown}
    >
      {/* Both images share one grid cell: the longer page decides the height, nothing is cut off. */}
      <img src={actualSrc} alt="Actual screenshot" draggable={false} />
      <img src={baseSrc} alt="Baseline screenshot" draggable={false} className="u060-base" />
      <div className="u060-line" aria-hidden="true">
        <span className="u060-hd">
          <svg viewBox="0 0 24 24">
            <path d="M9 6l-5 6 5 6M15 6l5 6-5 6" />
          </svg>
        </span>
      </div>
    </div>
  );
}
