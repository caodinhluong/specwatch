import { PNG } from 'pngjs';
import pixelmatch from 'pixelmatch';

export interface VisualDiffResult {
  diffBuffer: Buffer;
  diffPixels: number;
  totalPixels: number;
  diffRatioPct: number;
  width: number;
  height: number;
}

/**
 * Normalizes a PNG onto a target (width x height) RGBA canvas padded with
 * transparent dark pixels so responsive height/width changes never crash pixelmatch.
 */
function normalizeCanvas(src: PNG, targetW: number, targetH: number): PNG {
  if (src.width === targetW && src.height === targetH) {
    return src;
  }
  const out = new PNG({ width: targetW, height: targetH, fill: true });
  out.data.fill(0);
  PNG.bitblt(src, out, 0, 0, src.width, src.height, 0, 0);
  return out;
}

export function comparePngBuffers(
  baselineBuf: Buffer,
  actualBuf: Buffer,
  pixelThreshold = 0.12,
): VisualDiffResult {
  const basePng = PNG.sync.read(baselineBuf);
  const actualPng = PNG.sync.read(actualBuf);

  const width = Math.max(basePng.width, actualPng.width);
  const height = Math.max(basePng.height, actualPng.height);

  const normBase = normalizeCanvas(basePng, width, height);
  const normActual = normalizeCanvas(actualPng, width, height);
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
  };
}
