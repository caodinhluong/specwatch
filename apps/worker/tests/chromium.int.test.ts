import { existsSync } from 'node:fs';
import http from 'node:http';
import type { AddressInfo } from 'node:net';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { PNG } from 'pngjs';
import type { Browser } from 'playwright';
import { launchGuardedBrowser, type GuardedBrowser } from '../src/browser.js';
import { EgressPolicy } from '../src/egress.js';
import { executePlaywrightShard, JobAbortedError, type JobMessage } from '../src/executor.js';
import { CreateBucketCommand, S3Client } from '@aws-sdk/client-s3';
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
    let guarded: GuardedBrowser;
    let browser: Browser;
    let targetServer: http.Server;
    let internalServer: http.Server;
    let internalHits = 0;
    let internalPort = 0;
    let baseUrl = '';
    let clockTick = 1;
    let flakeHits = 0;

    const minio = {
      endpoint: process.env.MINIO_ENDPOINT || 'http://localhost:9000',
      accessKey: process.env.MINIO_ACCESS_KEY || 'specwatch',
      secretKey: process.env.MINIO_SECRET_KEY || 'specwatch_secret',
      bucket: process.env.MINIO_BUCKET || 'specwatch-artifacts',
    };
    const storage = new ArtifactStorage(minio);

    // In a deployment the control plane creates the bucket; this suite runs without one.
    async function ensureBucket(): Promise<void> {
      const client = new S3Client({
        endpoint: minio.endpoint,
        region: 'us-east-1',
        forcePathStyle: true,
        credentials: { accessKeyId: minio.accessKey, secretAccessKey: minio.secretKey },
      });
      try {
        await client.send(new CreateBucketCommand({ Bucket: minio.bucket }));
      } catch (err) {
        const name = (err as { name?: string }).name;
        if (name !== 'BucketAlreadyOwnedByYou' && name !== 'BucketAlreadyExists') throw err;
      } finally {
        client.destroy();
      }
    }

    beforeAll(async () => {
      await ensureBucket();
      targetServer = http.createServer((req, res) => {
        const u = new URL(req.url || '/', 'http://127.0.0.1');
        if (u.pathname === '/redirect-internal') {
          // Same machine, reached through a name the operator did not allow-list.
          res.writeHead(302, { Location: `http://localhost:${internalPort}/secret` }).end();
          return;
        }
        if (u.pathname === '/embeds-internal') {
          res.writeHead(200, { 'Content-Type': 'text/html' }).end(
            `<!doctype html><html><body><h1 id="ok">Public page</h1>
               <img src="http://localhost:${internalPort}/pixel.png">
               <script>fetch('http://localhost:${internalPort}/api').catch(() => {});</script>
             </body></html>`,
          );
          return;
        }
        if (u.pathname === '/slow') {
          setTimeout(() => res.writeHead(200, { 'Content-Type': 'text/html' }).end('<h1>late</h1>'), 15_000).unref();
          return;
        }
        if (u.pathname === '/tall') {
          res.writeHead(200, { 'Content-Type': 'text/html' }).end(`<!doctype html>
            <html><body style="margin:0;background:#0b1120;color:#f8fafc;font-family:sans-serif">
              <h1 style="margin:0;padding:24px">Tall page</h1>
              <div style="height:1500px"></div>
              <div id="ticker" style="margin-left:40px;width:300px;height:40px;background:#334155;color:#38bdf8;font-family:monospace">
                TICK_${clockTick++}_${Math.random().toString(36).slice(2, 10)}
              </div>
              <div id="anchor" style="height:300px">footer</div>
            </body></html>`);
          return;
        }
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

        if (u.pathname === '/missing') {
          res.writeHead(404, { 'Content-Type': 'text/html' }).end('<h1 id="nf">Not found</h1>');
          return;
        }
        if (u.pathname === '/poll') return; // a long poll: never answered
        if (u.pathname === '/late') {
          // Content that needs a moment, on a page that never becomes idle.
          res.writeHead(200, { 'Content-Type': 'text/html' }).end(`<!doctype html><html><body>
            <b id="price">...</b><script>
              fetch('/poll').catch(() => {});
              setTimeout(() => {
                document.getElementById('price').textContent = '$19.00';
                document.body.insertAdjacentHTML('beforeend', '<p id="late" data-state="done">Loaded</p>');
                history.replaceState(null, '', '/late?ready=1');
              }, 11_000);
            </script></body></html>`);
          return;
        }
        if (u.pathname === '/date') {
          const text = u.searchParams.get('text');
          res.writeHead(200, { 'Content-Type': 'text/html' }).end(`<!doctype html><html><body style="font:16px sans-serif">
            <span id="date">${text}</span><p style="font-size:12px">Total: ${u.searchParams.get('price')}</p></body></html>`);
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

      internalServer = http.createServer((_req, res) => {
        internalHits++;
        res.writeHead(200, { 'Content-Type': 'text/html' }).end('<h1 id="secret">INTERNAL SECRET</h1>');
      });
      await new Promise<void>((resolve) => internalServer.listen(0, '127.0.0.1', resolve));
      internalPort = (internalServer.address() as AddressInfo).port;

      // The only internal destination the "operator" allowed is the target server itself.
      guarded = await launchGuardedBrowser(new EgressPolicy([`127.0.0.1:${port}`]), {
        executablePath: resolveChromium(),
      });
      browser = guarded.browser;
    }, 30_000);

    afterAll(async () => {
      await guarded?.close();
      // /slow answers 15 s late by design; do not wait for requests the tests abandoned.
      targetServer?.closeAllConnections();
      internalServer?.closeAllConnections();
      await new Promise<void>((resolve) => targetServer?.close(() => resolve()));
      await new Promise<void>((resolve) => internalServer?.close(() => resolve()));
    });

    const jobFor = (overrides: Partial<JobMessage>): JobMessage => ({
      jobId: `j-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
      runId: `r-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
      suiteId: `int-suite-${Date.now()}`,
      shardKey: 'case__desktop',
      rowName: 'Case',
      rowVars: {},
      viewport: { name: 'desktop', width: 800, height: 480 },
      steps: [],
      maskSelectors: [],
      maxRetries: 0,
      baselineS3Key: '',
      diffThresholdPct: 0.5,
      ...overrides,
    });

    /** What the control plane does when a first run passes: copy the run's screenshot to the baseline key. */
    const promote = async (actualKey: string, baselineKey: string) => {
      await storage.putBuffer(baselineKey, await storage.getBuffer(actualKey), 'image/png');
    };

    it('never writes under baselines/ itself and fails closed when the baseline cannot be read', async () => {
      const suiteId = `int-suite-closed-${Date.now()}`;
      const baselineKey = `baselines/${suiteId}/case__desktop.png`;
      const steps = [{ action: 'goto', target: `${baseUrl}/` }, { action: 'screenshot' }];

      const first = await executePlaywrightShard(browser, storage, 'int-w1', jobFor({ suiteId, steps }));
      expect(first.status).toBe('passed');
      expect(first.actualS3Key).toMatch(/^runs\//);
      expect(first).not.toHaveProperty('baselineBootstrapped');
      await expect(storage.getBuffer(baselineKey)).rejects.toThrow(); // the worker did not create it

      // A baseline key that points at nothing used to be swallowed and reported as "passed".
      const missing = await executePlaywrightShard(browser, storage, 'int-w1', jobFor({ suiteId, steps, baselineS3Key: baselineKey }));
      expect(missing.status).toBe('failed');
      expect(missing.errorMessage).toContain('is missing from storage');

      // Same for a baseline that is not a decodable image.
      await storage.putBuffer(baselineKey, Buffer.from('definitely not a png'), 'image/png');
      const corrupt = await executePlaywrightShard(browser, storage, 'int-w1', jobFor({ suiteId, steps, baselineS3Key: baselineKey }));
      expect(corrupt.status).toBe('failed');
      expect(corrupt.errorMessage).toContain('could not be compared');

      // Storage being unreachable is not a test result at all: it must surface as an error (the job is retried).
      const deadStorage = new ArtifactStorage({ endpoint: 'http://127.0.0.1:1', accessKey: 'x', secretKey: 'y', bucket: 'z' });
      await expect(executePlaywrightShard(browser, deadStorage, 'int-w1', jobFor({ suiteId, steps }))).rejects.toThrow();
    }, 60_000);

    it('masks an element below the fold at its page position and reports the real screenshot size', async () => {
      const suiteId = `int-suite-tall-${Date.now()}`;
      const baselineKey = `baselines/${suiteId}/case__desktop.png`;
      // Scrolling first is what used to break masking: boundingBox() is viewport-relative, the capture is not.
      const steps = [
        { action: 'goto', target: `${baseUrl}/tall` },
        { action: 'hover', target: '#anchor' },
        { action: 'screenshot' },
      ];
      const base = await executePlaywrightShard(browser, storage, 'int-w1', jobFor({ suiteId, steps, maskSelectors: ['#ticker'] }));
      expect(base.status).toBe('passed');
      expect(base.width).toBe(800);
      expect(base.height).toBeGreaterThan(1800); // the full page, not the 480px viewport
      expect(base.maskedBoxes).toHaveLength(1);
      expect(base.maskedBoxes[0]!.y).toBeGreaterThan(1500);
      expect(base.maskedBoxes[0]!.x).toBe(40);

      // Playwright painted the mask into the stored screenshot, so the changing text is not in the artifact.
      const png = PNG.sync.read(await storage.getBuffer(base.actualS3Key));
      const box = base.maskedBoxes[0]!;
      const idx = (png.width * (box.y + 10) + (box.x + 10)) << 2;
      expect([png.data[idx], png.data[idx + 1], png.data[idx + 2]]).toEqual([30, 41, 59]);

      await promote(base.actualS3Key, baselineKey);
      const again = await executePlaywrightShard(
        browser,
        storage,
        'int-w1',
        jobFor({ suiteId, steps, maskSelectors: ['#ticker'], baselineS3Key: baselineKey }),
      );
      expect(again.status).toBe('passed');
      expect(again.diffPixels).toBe(0);

      // Without the mask the changing ticker is a real difference: proves the mask is what made it pass.
      const unmasked = await executePlaywrightShard(
        browser,
        storage,
        'int-w1',
        jobFor({ suiteId, steps, maskSelectors: [], baselineS3Key: baselineKey, diffThresholdPct: 0 }),
      );
      expect(unmasked.status).toBe('visual_diff');
      expect(unmasked.diffPixels).toBeGreaterThan(0);
    }, 60_000);

    it('keeps the browser away from internal destinations: direct, by redirect, and as subresources', async () => {
      const run = (target: string, extra: JobMessage['steps'] = []) =>
        executePlaywrightShard(browser, storage, 'int-w1', jobFor({ steps: [{ action: 'goto', target }, ...extra] }));

      for (const target of ['file:///etc/passwd', 'chrome://version', 'data:text/html,<h1>x</h1>']) {
        const res = await run(target);
        expect(res.status, target).toBe('failed');
        expect(res.errorMessage, target).toMatch(/not allowed|not an absolute URL/);
      }

      const before = internalHits;
      const direct = await run(`http://localhost:${internalPort}/secret`);
      expect(direct.status).toBe('failed');
      expect(direct.errorMessage).toContain('Blocked by SpecWatch egress policy');

      const loopbackAlias = await run(`http://127.0.0.1:${internalPort}/secret`);
      expect(loopbackAlias.status).toBe('failed'); // only 127.0.0.1:<target port> is allow-listed

      // The allow-listed target redirects into the internal network. A request-interception hook would not
      // see the second hop; the proxy does.
      const redirected = await run(`${baseUrl}/redirect-internal`, [{ action: 'assertVisible', target: '#secret' }]);
      expect(redirected.status).toBe('failed');
      expect(redirected.errorMessage).toContain('Blocked by SpecWatch egress policy');

      // A public page that embeds internal URLs still renders, but those requests never leave the proxy.
      const blockedBefore = guarded.proxy.blockedCount();
      const embedding = await run(`${baseUrl}/embeds-internal`, [{ action: 'assertText', target: '#ok', expected: 'Public page' }]);
      expect(embedding.status).toBe('passed');
      expect(guarded.proxy.blockedCount()).toBeGreaterThanOrEqual(blockedBefore + 2);

      expect(internalHits).toBe(before); // nothing ever reached the internal server
    }, 90_000);

    it('treats an error page as a failure unless the step asks for it, and does not go on after a failed action', async () => {
      const run = (steps: JobMessage['steps']) => executePlaywrightShard(browser, storage, 'int-w1', jobFor({ steps }));
      const started = Date.now();
      const missing = await run([
        { action: 'goto', target: `${baseUrl}/missing` },
        { action: 'click', target: '#buy' },
        { action: 'screenshot' },
      ]);
      expect(missing.status).toBe('failed');
      expect(missing.errorMessage).toBe('Step 1 (goto): Navigation returned HTTP 404 (2 following steps skipped)');
      expect(missing.assertions).toHaveLength(1);
      expect(Date.now() - started).toBeLessThan(8_000); // did not wait for a button that cannot be there

      const wanted = await run([
        { action: 'goto', target: `${baseUrl}/missing`, expected: '404' },
        { action: 'assertText', target: '#nf', expected: 'Not found' },
      ]);
      expect(wanted.status, wanted.errorMessage).toBe('passed');

      const repaired = await run([{ action: 'goto', target: `${baseUrl}/`, expected: '404' }]);
      expect(repaired.errorMessage).toContain('HTTP 200, expected 404');
    }, 60_000);

    it('waits for late content on a page that never goes idle, and tells $9.00 from $19.00 when asked to', async () => {
      const report = await executePlaywrightShard(
        browser,
        storage,
        'int-w1',
        jobFor({
          steps: [
            { action: 'goto', target: `${baseUrl}/late` },
            { action: 'assertVisible', target: '#late' },
            { action: 'assertUrl', expected: 'ready=1' },
            { action: 'assertAttribute', target: '#late', attribute: 'data-state', expected: 'done', exact: true },
            { action: 'assertText', target: '#price', expected: '$19.00', exact: true },
            { action: 'assertText', target: '#price', expected: '9.00' },
            { action: 'assertText', target: '#price', expected: '9.00', exact: true },
            { action: 'assertCount', target: '#late', expected: '1' },
          ],
        }),
      );
      // Only the exact comparison fails, and the check after it still ran.
      expect(report.assertions.map((a) => a.passed)).toEqual([true, true, true, true, true, true, false, true]);
      expect(report.errorMessage).toContain('Step 7 assertText failed: expected "9.00", got "$19.00"');
    }, 60_000);

    it('catches one changed character of small text, but not a masked date that became shorter', async () => {
      const suiteId = `int-suite-date-${Date.now()}`;
      const key = `baselines/${suiteId}/case__desktop.png`;
      const run = (text: string, price: string, extra: Partial<JobMessage> = {}) =>
        executePlaywrightShard(
          browser,
          storage,
          'int-w1',
          jobFor({
            suiteId,
            steps: [{ action: 'goto', target: `${baseUrl}/date?text=${encodeURIComponent(text)}&price=${price}` }, { action: 'screenshot' }],
            maskSelectors: ['#date'],
            maxDiffPixels: 5,
            ...extra,
          }),
        );
      const first = await run('30 September 2026', '$39.20');
      await promote(first.actualS3Key, key);
      const baseline = { baselineS3Key: key, baselineMasks: first.maskedBoxes };

      const shorterDate = await run('1 May 2027', '$39.20', baseline);
      expect(shorterDate.status, shorterDate.errorMessage).toBe('passed');
      expect(shorterDate.diffPixels).toBe(0);
      // Without the baseline's boxes the rest of the old mask is taken for a change.
      expect((await run('1 May 2027', '$39.20', { baselineS3Key: key })).status).toBe('visual_diff');

      for (const price of ['$39.70', '$38.20', '$39,20']) {
        const changed = await run('1 May 2027', price, baseline);
        expect(changed.status, price).toBe('visual_diff');
        expect(changed.errorMessage, price).toMatch(/^\d+ pixels changed, the suite allows 5$/);
      }
    }, 60_000);

    it('aborts a hung job when its signal fires instead of holding the slot', async () => {
      const controller = new AbortController();
      setTimeout(() => controller.abort(new Error('timeout: test deadline')), 1500);
      const started = Date.now();
      await expect(
        executePlaywrightShard(
          browser,
          storage,
          'int-w1',
          jobFor({ steps: [{ action: 'goto', target: `${baseUrl}/slow` }, { action: 'screenshot' }], maxRetries: 3 }),
          controller.signal,
        ),
      ).rejects.toBeInstanceOf(JobAbortedError);
      expect(Date.now() - started).toBeLessThan(6000); // not 20s per attempt x 4 attempts
      expect(browser.contexts()).toHaveLength(0); // the context was closed, nothing leaked
    }, 30_000);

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

      const baselineKey = `baselines/${suiteId}/${shardKey}.png`;

      // 1. First run has no baseline: the worker only uploads its screenshot.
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
      expect(boot.maskedBoxes.length).toBe(1);
      await promote(boot.actualS3Key, baselineKey);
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
        baselineS3Key: baselineKey,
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
        baselineS3Key: baselineKey,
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
