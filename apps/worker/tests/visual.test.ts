import { describe, expect, it } from 'vitest';
import { PNG } from 'pngjs';
import { comparePngBuffers } from '../src/visual.js';

function makeSolidPng(
  width: number,
  height: number,
  rgba: [number, number, number, number],
  rect?: { x: number; y: number; w: number; h: number; color: [number, number, number, number] },
): Buffer {
  const png = new PNG({ width, height });
  for (let y = 0; y < height; y++) {
    for (let x = 0; x < width; x++) {
      const idx = (width * y + x) << 2;
      const inRect =
        rect && x >= rect.x && x < rect.x + rect.w && y >= rect.y && y < rect.y + rect.h;
      const c = inRect ? rect.color : rgba;
      png.data[idx] = c[0];
      png.data[idx + 1] = c[1];
      png.data[idx + 2] = c[2];
      png.data[idx + 3] = c[3];
    }
  }
  return PNG.sync.write(png);
}

describe('SpecWatch Visual Regression Diff Engine', () => {
  it('returns 0% diff for pixel-identical screenshots', () => {
    const a = makeSolidPng(100, 100, [15, 23, 42, 255], {
      x: 20,
      y: 20,
      w: 30,
      h: 20,
      color: [16, 185, 129, 255],
    });
    const res = comparePngBuffers(a, a);
    expect(res.diffPixels).toBe(0);
    expect(res.diffRatioPct).toBe(0);
    expect(res.totalPixels).toBe(10_000);
  });

  it('detects shifted UI blocks accurately and produces a valid diff PNG', () => {
    const baseline = makeSolidPng(100, 100, [15, 23, 42, 255], {
      x: 10,
      y: 10,
      w: 20,
      h: 20,
      color: [16, 185, 129, 255],
    });
    const shifted = makeSolidPng(100, 100, [15, 23, 42, 255], {
      x: 40,
      y: 10,
      w: 20,
      h: 20,
      color: [239, 68, 68, 255],
    });

    const res = comparePngBuffers(baseline, shifted);
    expect(res.diffPixels).toBe(800); // 400 old block + 400 new block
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
    expect(res.diffPixels).toBe(80 * 30); // bottom 30 rows added
    expect(res.diffRatioPct).toBeCloseTo(33.33, 1);
  });
});
