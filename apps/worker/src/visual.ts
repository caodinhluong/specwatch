import { PNG } from 'pngjs';
import pixelmatch from 'pixelmatch';

export interface MaskBox {
  x: number;
  y: number;
  width: number;
  height: number;
  selector?: string;
}

export interface VisualDiffResult {
  diffBuffer: Buffer;
  diffPixels: number;
  totalPixels: number;
  diffRatioPct: number;
  width: number;
  height: number;
  /** Sizes of the two images; width and height above are the canvas that holds both. */
  from: { width: number; height: number };
  to: { width: number; height: number };
  maskedPixels: number;
}

/**
 * Copies a PNG onto a (width x height) canvas, because pixelmatch only takes images of equal size.
 */
function normalizeCanvas(src: PNG, targetW: number, targetH: number): PNG {
  if (src.width === targetW && src.height === targetH) {
    const clone = new PNG({ width: targetW, height: targetH });
    src.data.copy(clone.data);
    return clone;
  }
  const out = new PNG({ width: targetW, height: targetH, fill: true });
  out.data.fill(0);
  PNG.bitblt(src, out, 0, 0, src.width, src.height, 0, 0);
  return out;
}

/** Paints what only one of the two pages covers: that is a change, whatever colour it has there. */
function paintUnshared(canvas: PNG, a: PNG, b: PNG, abgr: number): void {
  const pixels = new Uint32Array(canvas.data.buffer, canvas.data.byteOffset, canvas.width * canvas.height);
  const sharedWidth = Math.min(a.width, b.width);
  const sharedHeight = Math.min(a.height, b.height);
  for (let y = 0; y < canvas.height; y++) {
    pixels.fill(abgr, y * canvas.width + (y < sharedHeight ? sharedWidth : 0), (y + 1) * canvas.width);
  }
}

/** Mask fill, slate-800. Playwright paints captures with the same colour, see executor.ts. */
export const MASK_COLOR_RGB = [30, 41, 59] as const;
export const MASK_COLOR_HEX = '#1e293b';

/**
 * Paints identical neutral mask pixels over dynamic regions (clocks, avatars, live counters)
 * on both baseline and actual canvases before pixelmatch runs so dynamic regions never
 * produce false visual regression diffs.
 */
export function applyMasksToCanvas(png: PNG, masks: MaskBox[]): number {
  let maskedPixels = 0;
  for (const box of masks) {
    const x0 = Math.max(0, Math.floor(box.x));
    const y0 = Math.max(0, Math.floor(box.y));
    const x1 = Math.min(png.width, Math.ceil(box.x + box.width));
    const y1 = Math.min(png.height, Math.ceil(box.y + box.height));
    if (x1 <= x0 || y1 <= y0) continue;

    for (let y = y0; y < y1; y++) {
      for (let x = x0; x < x1; x++) {
        const idx = (png.width * y + x) << 2;
        png.data[idx] = MASK_COLOR_RGB[0];
        png.data[idx + 1] = MASK_COLOR_RGB[1];
        png.data[idx + 2] = MASK_COLOR_RGB[2];
        png.data[idx + 3] = 255;
        maskedPixels++;
      }
    }
  }
  return maskedPixels;
}

/**
 * How far apart two colours must be to count as different (pixelmatch scale, 0 to 1). Captures come out of one
 * pinned Chromium and are identical when the page is, so this only absorbs rounding, about two grey levels.
 * At 0.05 a white page could still turn light grey with not one pixel reported.
 */
export const COLOR_TOLERANCE = 0.01;

/**
 * The regions to ignore on both images. A masked element may change its size between two captures, and what the
 * larger mask covers in excess is not a difference. A box of the baseline only counts for an element that was
 * resized in place: once it has moved, its old place shows something else, and that has to be compared. The same
 * goes for a mask that was removed and an element that is gone.
 */
export function comparisonMasks(actual: MaskBox[], baseline: MaskBox[]): MaskBox[] {
  const of = (boxes: MaskBox[], selector?: string) => boxes.filter((b) => b.selector === selector);
  return [
    ...actual,
    ...baseline.filter((box) => {
      const before = of(baseline, box.selector);
      const now = of(actual, box.selector);
      const partner = now[before.indexOf(box)];
      return (
        partner !== undefined &&
        now.length === before.length &&
        anchored(box.x, box.width, partner.x, partner.width) &&
        anchored(box.y, box.height, partner.y, partner.height)
      );
    }),
  ];
}

/** Whether two ranges share their start, their end or their centre, give or take the rounding of the boxes. */
function anchored(startA: number, sizeA: number, startB: number, sizeB: number): boolean {
  const start = startB - startA;
  const end = start + sizeB - sizeA;
  return Math.abs(start) <= 1 || Math.abs(end) <= 1 || Math.abs(start + end) <= 2;
}

/** Why a difference is more than the suite allows, or "" when it is not. */
export function visualChangeReason(
  diff: VisualDiffResult,
  limits: { diffThresholdPct: number; maxDiffPixels?: number },
): string {
  const { from, to } = diff;
  if (from.width !== to.width || from.height !== to.height) {
    return `Page size changed from ${from.width}x${from.height} to ${to.width}x${to.height}`;
  }
  if (diff.diffRatioPct > limits.diffThresholdPct) {
    return `${diff.diffRatioPct}% of the page changed, the suite allows ${limits.diffThresholdPct}%`;
  }
  if (limits.maxDiffPixels && diff.diffPixels > limits.maxDiffPixels) {
    return `${diff.diffPixels} pixels changed, the suite allows ${limits.maxDiffPixels}`;
  }
  return '';
}

export function comparePngBuffers(
  baselineBuf: Buffer,
  actualBuf: Buffer,
  pixelThreshold = COLOR_TOLERANCE,
  maskBoxes: MaskBox[] = [],
): VisualDiffResult {
  const basePng = PNG.sync.read(baselineBuf);
  const actualPng = PNG.sync.read(actualBuf);

  const width = Math.max(basePng.width, actualPng.width);
  const height = Math.max(basePng.height, actualPng.height);

  const normBase = normalizeCanvas(basePng, width, height);
  const normActual = normalizeCanvas(actualPng, width, height);
  paintUnshared(normBase, basePng, actualPng, 0xff000000);
  paintUnshared(normActual, basePng, actualPng, 0xffffffff);

  let maskedPixels = 0;
  if (maskBoxes.length > 0) {
    maskedPixels = applyMasksToCanvas(normBase, maskBoxes);
    applyMasksToCanvas(normActual, maskBoxes);
  }

  const diffPng = new PNG({ width, height });

  const diffPixels = pixelmatch(
    normBase.data,
    normActual.data,
    diffPng.data,
    width,
    height,
    {
      threshold: pixelThreshold,
      includeAA: true, // small glyphs are mostly anti-aliasing: without it 13.00 and 18.00 look the same
      diffColor: [244, 63, 94], // Rose-500 highlight for changed pixels
      alpha: 0.15,
    },
  );

  const totalPixels = Math.max(1, width * height);
  // Four decimals: rounding to two let 0.504 % pass a limit of 0.5 %.
  const diffRatioPct = Math.round((diffPixels / totalPixels) * 1_000_000) / 10_000;

  return {
    diffBuffer: PNG.sync.write(diffPng),
    diffPixels,
    totalPixels,
    diffRatioPct,
    width,
    height,
    from: { width: basePng.width, height: basePng.height },
    to: { width: actualPng.width, height: actualPng.height },
    maskedPixels,
  };
}
