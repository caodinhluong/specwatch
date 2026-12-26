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
  maskedPixels: number;
}

/**
 * Normalizes a PNG onto a target (width x height) RGBA canvas padded with
 * transparent dark pixels so responsive height/width changes never crash pixelmatch.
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

export function comparePngBuffers(
  baselineBuf: Buffer,
  actualBuf: Buffer,
  pixelThreshold = 0.12,
  maskBoxes: MaskBox[] = [],
): VisualDiffResult {
  const basePng = PNG.sync.read(baselineBuf);
  const actualPng = PNG.sync.read(actualBuf);

  const width = Math.max(basePng.width, actualPng.width);
  const height = Math.max(basePng.height, actualPng.height);

  const normBase = normalizeCanvas(basePng, width, height);
  const normActual = normalizeCanvas(actualPng, width, height);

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
      includeAA: false,
      diffColor: [244, 63, 94], // Rose-500 highlight for changed pixels
      alpha: 0.15,
    },
  );

  const totalPixels = Math.max(1, width * height);
  const diffRatioPct = Math.round((diffPixels / totalPixels) * 10000) / 100;

  return {
    diffBuffer: PNG.sync.write(diffPng),
    diffPixels,
    totalPixels,
    diffRatioPct,
    width,
    height,
    maskedPixels,
  };
}
