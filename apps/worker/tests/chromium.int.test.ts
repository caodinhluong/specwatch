import { existsSync } from 'node:fs';
import http from 'node:http';
import type { AddressInfo } from 'node:net';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { chromium, type Browser } from 'playwright';
import { executePlaywrightShard } from '../src/executor.js';
import { ArtifactStorage } from '../src/s3.js';

const RUN_CHROMIUM_INT = process.env.RUN_INTEGRATION === 'true';

function resolveChromium(): string | undefined {
  return [
    process.env.CHROMIUM_EXECUTABLE_PATH,
    '/usr/bin/chromium',
    '/usr/bin/chromium-browser',
    '/usr/bin/google-chrome',
  ]
    .filter((p): p is string => Boolean(p))
    .find((p) => existsSync(p));
}

describe.skipIf(!RUN_CHROMIUM_INT)(
  'Layer 3b — Real Chromium + Real MinIO: Dynamic Masking, Visual Diff & Flake Auto-Retry',
  () => {
    let browser: Browser;
    let targetServer: http.Server;
    let baseUrl = '';
    let clockTick = 1;
    let flakeHits = 0;

    const storage = new ArtifactStorage({
      endpoint: process.env.MINIO_ENDPOINT || 'http://localhost:9000',
      accessKey: process.env.MINIO_ACCESS_KEY || 'specwatch',
      secretKey: process.env.MINIO_SECRET_KEY || 'specwatch_secret',
      bucket: process.env.MINIO_BUCKET || 'specwatch-artifacts',
    });

    beforeAll(async () => {
      targetServer = http.createServer((req, res) => {
        const u = new URL(req.url || '/', 'http://127.0.0.1');
        if (u.pathname === '/flaky') {
          flakeHits++;
          if (flakeHits === 1) {
            res.writeHead(500, { 'Content-Type': 'text/html' }).end('<h1>500 Flake</h1>');
            return;
          }
          res.writeHead(200, { 'Content-Type': 'text/html' }).end(
            '<!doctype html><html><body style="background:#0f172a;color:#fff;padding:40px"><h1 id="ok">Recovered OK</h1></body></html>',
          );
          return;
        }

        const shift = u.searchParams.get('shift') === 'true';
        const tick = clockTick++;
        res.writeHead(200, { 'Content-Type': 'text/html' });
        res.end(`<!doctype html>
          <html>
            <body style="margin:0;padding:32px;background:#0b1120;color:#f8fafc;font-family:sans-serif">
              <div data-testid="live-clock" style="display:inline-block;padding:6px 12px;background:#1e293b;color:#38bdf8;font-family:monospace">
                LIVE_TICK_${tick}_RANDOM_${Math.random().toString(36).slice(2, 8)}
              </div>
              <h1 data-testid="title" style="margin-top:${shift ? '80px' : '16px'};color:${shift ? '#ef4444' : '#34d399'}">
                Checkout Stable View
              </h1>
              <button id="go" data-state="ready">Pay</button>
            </body>
          </html>`);
      });

      await new Promise<void>((resolve) => targetServer.listen(0, '127.0.0.1', resolve));
      const port = (targetServer.address() as AddressInfo).port;
      baseUrl = `http://127.0.0.1:${port}`;

      browser = await chromium.launch({
        headless: true,
        executablePath: resolveChromium(),
        args: ['--no-sandbox', '--disable-setuid-sandbox'],
      });
    }, 30_000);

    afterAll(async () => {
      await browser?.close();
      await new Promise<void>((resolve) => targetServer?.close(() => resolve()));
    });

    it('masks changing live clock for 0.00% diff, catches unmasked layout shift, and recovers flaky 500 via auto-retry', async () => {
      const suiteId = `int-suite-${Date.now()}`;
      const shardKey = 'mask-check__desktop';
      const steps = [
        { action: 'goto', target: `${baseUrl}/` },
        { action: 'assertVisible', target: "[data-testid='title']" },
        { action: 'assertAttribute', target: '#go', attribute: 'data-state', expected: 'ready' },
        { action: 'assertCount', target: 'button', expected: '1' },
        { action: 'screenshot', target: 'full' },
      ];

      // 1. Bootstrap baseline on MinIO
      const boot = await executePlaywrightShard(browser, storage, 'int-w1', {
        jobId: `j1-${Date.now()}`,
        runId: `r1-${Date.now()}`,
        suiteId,
        shardKey,
        rowName: 'Mask Check',
        rowVars: {},
        viewport: { name: 'desktop', width: 800, height: 480 },
        steps,
        maskSelectors: ["[data-testid='live-clock']"],
        maxRetries: 0,
        baselineS3Key: '',
        diffThresholdPct: 0.5,
      });
      expect(boot.status).toBe('passed');
      expect(boot.baselineBootstrapped).toBe(true);
      expect(boot.maskedBoxes.length).toBe(1);
      expect(boot.metrics.domContentLoadedMs).toBeGreaterThanOrEqual(0);

      // 2. Second render has completely different clock text -> with maskSelectors, diffPixels MUST be 0!
      const second = await executePlaywrightShard(browser, storage, 'int-w1', {
        jobId: `j2-${Date.now()}`,
        runId: `r2-${Date.now()}`,
        suiteId,
        shardKey,
        rowName: 'Mask Check',
        rowVars: {},
        viewport: { name: 'desktop', width: 800, height: 480 },
        steps,
        maskSelectors: ["[data-testid='live-clock']"],
        maxRetries: 0,
        baselineS3Key: boot.baselineS3Key,
        diffThresholdPct: 0.5,
      });
      expect(second.status).toBe('passed');
      expect(second.diffPixels).toBe(0);
      expect(second.diffRatioPct).toBe(0);

      // 3. Layout shift outside masked clock -> MUST be caught as visual_diff!
      const shifted = await executePlaywrightShard(browser, storage, 'int-w1', {
        jobId: `j3-${Date.now()}`,
        runId: `r3-${Date.now()}`,
        suiteId,
        shardKey,
        rowName: 'Mask Check',
        rowVars: {},
        viewport: { name: 'desktop', width: 800, height: 480 },
        steps: [{ action: 'goto', target: `${baseUrl}/?shift=true` }, { action: 'screenshot' }],
        maskSelectors: ["[data-testid='live-clock']"],
        maxRetries: 0,
        baselineS3Key: boot.baselineS3Key,
        diffThresholdPct: 0.5,
      });
      expect(shifted.status).toBe('visual_diff');
      expect(shifted.diffRatioPct).toBeGreaterThan(0.5);

      // 4. Deterministic flake test: 1st request returns HTTP 500, retry #2 returns 200 -> isFlaky=true, passed!
      const flaky = await executePlaywrightShard(browser, storage, 'int-w1', {
        jobId: `j4-${Date.now()}`,
        runId: `r4-${Date.now()}`,
        suiteId,
        shardKey: 'flaky-check__desktop',
        rowName: 'Flaky Check',
        rowVars: {},
        viewport: { name: 'desktop', width: 800, height: 480 },
        steps: [
          { action: 'goto', target: `${baseUrl}/flaky` },
          { action: 'assertText', target: '#ok', expected: 'Recovered OK' },
        ],
        maxRetries: 2,
        baselineS3Key: '',
        diffThresholdPct: 0.5,
      });
      expect(flaky.status).toBe('passed');
      expect(flaky.isFlaky).toBe(true);
      expect(flaky.attemptCount).toBe(2);
    }, 30_000);
  },
);
