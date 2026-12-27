import { describe, expect, it } from 'vitest';
import { PNG } from 'pngjs';
import { comparePngBuffers, comparisonMasks, visualChangeReason } from '../src/visual.js';

function makeSolidPng(
  width: number,
  height: number,
  rgba: [number, number, number, number],
  rects: Array<{ x: number; y: number; w: number; h: number; color: [number, number, number, number] }> = [],
): Buffer {
  const png = new PNG({ width, height });
  for (let y = 0; y < height; y++) {
    for (let x = 0; x < width; x++) {
      const idx = (width * y + x) << 2;
      let c = rgba;
      for (const rect of rects) {
        if (x >= rect.x && x < rect.x + rect.w && y >= rect.y && y < rect.y + rect.h) {
          c = rect.color;
        }
      }
      png.data[idx] = c[0];
      png.data[idx + 1] = c[1];
      png.data[idx + 2] = c[2];
      png.data[idx + 3] = c[3];
    }
  }
  return PNG.sync.write(png);
}

describe('SpecWatch Visual Regression Diff Engine v2 (with Dynamic Masking)', () => {
  it('returns 0% diff for pixel-identical screenshots', () => {
    const a = makeSolidPng(100, 100, [15, 23, 42, 255], [
      { x: 20, y: 20, w: 30, h: 20, color: [16, 185, 129, 255] },
    ]);
    const res = comparePngBuffers(a, a);
    expect(res.diffPixels).toBe(0);
    expect(res.diffRatioPct).toBe(0);
    expect(res.totalPixels).toBe(10_000);
  });

  it('detects shifted UI blocks accurately and produces a valid diff PNG', () => {
    const baseline = makeSolidPng(100, 100, [15, 23, 42, 255], [
      { x: 10, y: 10, w: 20, h: 20, color: [16, 185, 129, 255] },
    ]);
    const shifted = makeSolidPng(100, 100, [15, 23, 42, 255], [
      { x: 40, y: 10, w: 20, h: 20, color: [239, 68, 68, 255] },
    ]);

    const res = comparePngBuffers(baseline, shifted);
    expect(res.diffPixels).toBe(800);
    expect(res.diffRatioPct).toBe(8);
    const decoded = PNG.sync.read(res.diffBuffer);
    expect(decoded.width).toBe(100);
    expect(decoded.height).toBe(100);
  });

  it('safely pads mismatched screenshot heights without crashing', () => {
    const base = makeSolidPng(80, 60, [15, 23, 42, 255]);
    const taller = makeSolidPng(80, 90, [15, 23, 42, 255]);

    const res = comparePngBuffers(base, taller);
    expect(res.width).toBe(80);
    expect(res.height).toBe(90);
    expect(res.diffPixels).toBe(80 * 30);
    expect(res.diffRatioPct).toBeCloseTo(33.33, 1);
  });

  it('suppresses false diffs inside dynamic masked regions while still catching unmasked regressions', () => {
    const base = makeSolidPng(100, 100, [15, 23, 42, 255], [
      // Dynamic clock region (changes between runs)
      { x: 5, y: 5, w: 40, h: 15, color: [56, 189, 248, 255] },
    ]);
    const updatedClockOnly = makeSolidPng(100, 100, [15, 23, 42, 255], [
      { x: 5, y: 5, w: 40, h: 15, color: [250, 204, 21, 255] },
    ]);

    // Without mask -> triggers 6% diff
    const unmasked = comparePngBuffers(base, updatedClockOnly);
    expect(unmasked.diffPixels).toBe(600);
    expect(unmasked.diffRatioPct).toBe(6);

    // With mask over clock region -> strictly 0% diff!
    const masked = comparePngBuffers(base, updatedClockOnly, 0.12, [
      { x: 5, y: 5, width: 40, height: 15, selector: '[data-testid="live-clock"]' },
    ]);
    expect(masked.diffPixels).toBe(0);
    expect(masked.diffRatioPct).toBe(0);
    expect(masked.maskedPixels).toBe(600);

    // Unmasked regression outside clock region is still caught!
    const clockPlusRealBug = makeSolidPng(100, 100, [15, 23, 42, 255], [
      { x: 5, y: 5, w: 40, h: 15, color: [250, 204, 21, 255] },
      { x: 50, y: 50, w: 20, h: 10, color: [239, 68, 68, 255] },
    ]);
    const caught = comparePngBuffers(base, clockPlusRealBug, 0.12, [
      { x: 5, y: 5, width: 40, height: 15 },
    ]);
    expect(caught.diffPixels).toBe(200);
    expect(caught.diffRatioPct).toBe(2);
  });

  it('reports a page that only became longer or shorter, even when the new part is as white as the rest', () => {
    const short = makeSolidPng(80, 60, [255, 255, 255, 255]);
    const long = makeSolidPng(80, 90, [255, 255, 255, 255]);
    for (const [from, to, reason] of [
      [short, long, 'Page size changed from 80x60 to 80x90'],
      [long, short, 'Page size changed from 80x90 to 80x60'],
    ] as const) {
      const diff = comparePngBuffers(from, to);
      expect(diff.diffPixels).toBe(80 * 30);
      // However generous the limits are: a page of another size is another page.
      expect(visualChangeReason(diff, { diffThresholdPct: 50, maxDiffPixels: 0 })).toBe(reason);
    }
  });

  it('applies whichever limit is reached first and compares before rounding', () => {
    const base = makeSolidPng(1280, 800, [255, 255, 255, 255]);
    const changed = (w: number, h: number) =>
      comparePngBuffers(base, makeSolidPng(1280, 800, [255, 255, 255, 255], [{ x: 100, y: 100, w, h, color: [220, 38, 38, 255] }]));
    const block = changed(70, 70);
    expect(block.diffPixels).toBe(4900); // 0.48 % of the page
    expect(visualChangeReason(block, { diffThresholdPct: 0.5, maxDiffPixels: 0 })).toBe('');
    expect(visualChangeReason(block, { diffThresholdPct: 0.5 })).toBe(''); // a message from an older control plane
    expect(visualChangeReason(block, { diffThresholdPct: 0.5, maxDiffPixels: 5 })).toBe('4900 pixels changed, the suite allows 5');
    expect(visualChangeReason(changed(1, 5), { diffThresholdPct: 0.5, maxDiffPixels: 5 })).toBe('');

    const justOver = changed(43, 120); // 0.5039 %
    expect(visualChangeReason(justOver, { diffThresholdPct: 0.5 })).toBe('0.5039% of the page changed, the suite allows 0.5%');
  });

  it('sees a slightly different shade of a whole page', () => {
    const diff = comparePngBuffers(makeSolidPng(50, 50, [255, 255, 255, 255]), makeSolidPng(50, 50, [249, 250, 251, 255]));
    expect(diff.diffRatioPct).toBe(100);
  });

  it('ignores what a resized mask of the baseline leaves behind, but not a removed, missing or moved one', () => {
    const box = (x: number, y: number, width: number, selector: string) => ({ x, y, width, height: 10, selector });
    const actual = [box(0, 0, 40, '#date'), box(104, 0, 40, '#centred'), box(200, 0, 10, '.avatar'), box(0, 90, 40, '#ad'), box(0, 210, 40, '#banner')];
    const baseline = [
      box(0, 0, 48, '#date'), box(100, 0, 48, '#centred'),
      box(200, 0, 10, '.avatar'), box(220, 0, 10, '.avatar'), // one of two is gone
      box(300, 0, 10, '#old'), // no longer masked
      box(0, 50, 40, '#ad'), // somewhere else
      box(0, 205, 40, '#banner'), // pushed down, still overlapping its old place
    ];
    expect(comparisonMasks(actual, baseline)).toEqual([...actual, baseline[0], baseline[1]]);
  });
});
