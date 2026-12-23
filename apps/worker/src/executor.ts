import type { Browser } from 'playwright';
import { PNG } from 'pngjs';
import type { ArtifactStorage } from './s3.js';
import { comparePngBuffers, type MaskBox } from './visual.js';

export interface StepDef {
  action: string;
  target?: string;
  value?: string;
  expected?: string;
  attribute?: string;
}

export interface JobMessage {
  jobId: string;
  runId: string;
  suiteId: string;
  shardKey: string;
  rowName: string;
  rowVars: Record<string, string>;
  viewport: { name: string; width: number; height: number };
  steps: StepDef[];
  maskSelectors?: string[];
  maxRetries?: number;
  baselineS3Key: string;
  diffThresholdPct: number;
}

export interface AssertionRecord {
  stepIndex: number;
  action: string;
  target: string;
  expected?: string;
  actual?: string;
  passed: boolean;
  durationMs: number;
  error?: string;
}

export interface WebVitalsMetrics {
  ttfbMs: number;
  domContentLoadedMs: number;
  loadMs: number;
  resourceCount: number;
  slowRequestsCount: number;
}

export interface JobExecutionReport {
  status: 'passed' | 'failed' | 'visual_diff';
  durationMs: number;
  attemptCount: number;
  isFlaky: boolean;
  assertions: AssertionRecord[];
  consoleErrors: Array<{ type: string; text: string }>;
  networkErrors: Array<{ url: string; status: number }>;
  metrics: WebVitalsMetrics;
  maskedBoxes: MaskBox[];
  baselineS3Key: string;
  actualS3Key: string;
  diffS3Key: string;
  diffPixels: number;
  totalPixels: number;
  diffRatioPct: number;
  errorMessage: string;
  workerId: string;
  baselineBootstrapped: boolean;
  width: number;
  height: number;
}

async function runSingleAttempt(
  browser: Browser,
  storage: ArtifactStorage,
  workerId: string,
  job: JobMessage,
): Promise<Omit<JobExecutionReport, 'attemptCount' | 'isFlaky'>> {
  const started = Date.now();
  const assertions: AssertionRecord[] = [];
  const consoleErrors: Array<{ type: string; text: string }> = [];
  const networkErrors: Array<{ url: string; status: number }> = [];
  let maskedBoxes: MaskBox[] = [];
  let metrics: WebVitalsMetrics = {
    ttfbMs: 0,
    domContentLoadedMs: 0,
    loadMs: 0,
    resourceCount: 0,
    slowRequestsCount: 0,
  };

  const context = await browser.newContext({
    viewport: {
      width: job.viewport.width,
      height: job.viewport.height,
    },
    deviceScaleFactor: 1,
  });
  const page = await context.newPage();

  page.on('console', (msg) => {
    if (msg.type() === 'error') {
      consoleErrors.push({ type: 'console.error', text: msg.text().slice(0, 400) });
    }
  });
  page.on('pageerror', (err) => {
    consoleErrors.push({ type: 'pageerror', text: `${err.name}: ${err.message}`.slice(0, 400) });
  });
  page.on('response', (res) => {
    if (res.status() >= 400) {
      networkErrors.push({ url: res.url(), status: res.status() });
    }
  });

  const collectMaskBoxes = async (): Promise<MaskBox[]> => {
    const boxes: MaskBox[] = [];
    for (const selector of job.maskSelectors || []) {
      try {
        const locs = page.locator(selector);
        const count = await locs.count();
        for (let i = 0; i < Math.min(count, 10); i++) {
          const box = await locs.nth(i).boundingBox();
          if (box && box.width > 0 && box.height > 0) {
            boxes.push({
              x: Math.round(box.x),
              y: Math.round(box.y),
              width: Math.round(box.width),
              height: Math.round(box.height),
              selector,
            });
          }
        }
      } catch {
        // Ignore missing optional mask targets
      }
    }
    return boxes;
  };

  let functionalFailed = false;
  let errorMessage = '';
  let screenshotBuf: Buffer | null = null;

  try {
    for (let idx = 0; idx < job.steps.length; idx++) {
      const step = job.steps[idx]!;
      const stepStart = Date.now();
      const target = step.target || '';

      try {
        switch (step.action) {
          case 'goto': {
            const resp = await page.goto(target, { waitUntil: 'networkidle', timeout: 20_000 });
            if (resp && resp.status() >= 500) {
              throw new Error(`Navigation returned HTTP ${resp.status()}`);
            }
            assertions.push({
              stepIndex: idx + 1,
              action: step.action,
              target,
              passed: true,
              durationMs: Date.now() - stepStart,
            });
            break;
          }
          case 'fill': {
            await page.locator(target).first().fill(step.value || '', { timeout: 10_000 });
            assertions.push({
              stepIndex: idx + 1,
              action: step.action,
              target,
              passed: true,
              durationMs: Date.now() - stepStart,
            });
            break;
          }
          case 'click': {
            await page.locator(target).first().click({ timeout: 10_000 });
            assertions.push({
              stepIndex: idx + 1,
              action: step.action,
              target,
              passed: true,
              durationMs: Date.now() - stepStart,
            });
            break;
          }
          case 'selectOption': {
            await page.locator(target).first().selectOption(step.value || '', { timeout: 10_000 });
            assertions.push({
              stepIndex: idx + 1,
              action: step.action,
              target,
              passed: true,
              durationMs: Date.now() - stepStart,
            });
            break;
          }
          case 'hover': {
            await page.locator(target).first().hover({ timeout: 10_000 });
            assertions.push({
              stepIndex: idx + 1,
              action: step.action,
              target,
              passed: true,
              durationMs: Date.now() - stepStart,
            });
            break;
          }
          case 'press': {
            await page.locator(target).first().press(step.value || 'Enter', { timeout: 10_000 });
            assertions.push({
              stepIndex: idx + 1,
              action: step.action,
              target,
              passed: true,
              durationMs: Date.now() - stepStart,
            });
            break;
          }
          case 'waitForSelector': {
            await page.waitForSelector(target, { timeout: 10_000 });
            assertions.push({
              stepIndex: idx + 1,
              action: step.action,
              target,
              passed: true,
              durationMs: Date.now() - stepStart,
            });
            break;
          }
          case 'waitForTimeout': {
            const ms = Math.min(5000, Math.max(50, Number(step.value || 250)));
            await page.waitForTimeout(ms);
            assertions.push({
              stepIndex: idx + 1,
              action: step.action,
              target: `${ms}ms`,
              passed: true,
              durationMs: Date.now() - stepStart,
            });
            break;
          }
          case 'injectCss': {
            await page.addStyleTag({ content: step.value || '' });
            assertions.push({
              stepIndex: idx + 1,
              action: step.action,
              target: 'style-tag',
              passed: true,
              durationMs: Date.now() - stepStart,
            });
            break;
          }
          case 'assertVisible': {
            const visible = await page.locator(target).first().isVisible();
            if (!visible) throw new Error(`Expected element ${target} to be visible`);
            assertions.push({
              stepIndex: idx + 1,
              action: step.action,
              target,
              passed: true,
              durationMs: Date.now() - stepStart,
            });
            break;
          }
          case 'assertText': {
            const raw = (await page.locator(target).first().innerText({ timeout: 10_000 })).trim();
            const expected = (step.expected || '').trim();
            const ok = raw.includes(expected);
            assertions.push({
              stepIndex: idx + 1,
              action: step.action,
              target,
              expected,
              actual: raw,
              passed: ok,
              durationMs: Date.now() - stepStart,
              error: ok ? undefined : `Expected "${expected}", received "${raw}"`,
            });
            if (!ok) {
              functionalFailed = true;
              errorMessage =
                errorMessage || `Step ${idx + 1} assertText failed: expected "${expected}", got "${raw}"`;
            }
            break;
          }
          case 'assertUrl': {
            const actualUrl = page.url();
            const expected = (step.expected || '').trim();
            const ok = actualUrl.includes(expected);
            assertions.push({
              stepIndex: idx + 1,
              action: step.action,
              target: actualUrl,
              expected,
              actual: actualUrl,
              passed: ok,
              durationMs: Date.now() - stepStart,
              error: ok ? undefined : `Expected URL containing "${expected}", got "${actualUrl}"`,
            });
            if (!ok) {
              functionalFailed = true;
              errorMessage = errorMessage || `Step ${idx + 1} assertUrl failed`;
            }
            break;
          }
          case 'assertAttribute': {
            const attrName = step.attribute || 'data-state';
            const actualAttr = (await page.locator(target).first().getAttribute(attrName)) ?? '';
            const expected = (step.expected || '').trim();
            const ok = actualAttr.includes(expected);
            assertions.push({
              stepIndex: idx + 1,
              action: step.action,
              target: `${target}[${attrName}]`,
              expected,
              actual: actualAttr,
              passed: ok,
              durationMs: Date.now() - stepStart,
              error: ok ? undefined : `Attribute ${attrName}: expected "${expected}", got "${actualAttr}"`,
            });
            if (!ok) {
              functionalFailed = true;
              errorMessage = errorMessage || `Step ${idx + 1} assertAttribute failed`;
            }
            break;
          }
          case 'assertCount': {
            const count = await page.locator(target).count();
            const expected = Number(step.expected || 1);
            const ok = count === expected;
            assertions.push({
              stepIndex: idx + 1,
              action: step.action,
              target,
              expected: String(expected),
              actual: String(count),
              passed: ok,
              durationMs: Date.now() - stepStart,
              error: ok ? undefined : `Expected ${expected} elements matching ${target}, found ${count}`,
            });
            if (!ok) {
              functionalFailed = true;
              errorMessage = errorMessage || `Step ${idx + 1} assertCount failed`;
            }
            break;
          }
          case 'screenshot': {
            maskedBoxes = await collectMaskBoxes();
            screenshotBuf = await page.screenshot({ fullPage: true, type: 'png' });
            assertions.push({
              stepIndex: idx + 1,
              action: step.action,
              target: target || 'full-page',
              passed: true,
              durationMs: Date.now() - stepStart,
            });
            break;
          }
          default:
            throw new Error(`Unsupported step action: ${step.action}`);
        }
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        functionalFailed = true;
        errorMessage = errorMessage || `Step ${idx + 1} (${step.action}): ${msg}`;
        assertions.push({
          stepIndex: idx + 1,
          action: step.action,
          target,
          expected: step.expected,
          passed: false,
          durationMs: Date.now() - stepStart,
          error: msg,
        });
      }
    }

    // Collect Web Vitals navigation & resource telemetry
    metrics = await page
      .evaluate(() => {
        const perf = (globalThis as unknown as {
          performance: {
            getEntriesByType: (t: string) => Array<Record<string, number>>;
          };
        }).performance;
        const nav = perf.getEntriesByType('navigation')[0];
        const resources = perf.getEntriesByType('resource');
        return {
          ttfbMs: nav ? Math.max(0, Math.round((nav.responseStart || 0) - (nav.requestStart || 0))) : 0,
          domContentLoadedMs: nav ? Math.max(0, Math.round(nav.domContentLoadedEventEnd || 0)) : 0,
          loadMs: nav ? Math.max(0, Math.round(nav.loadEventEnd || 0)) : 0,
          resourceCount: resources.length,
          slowRequestsCount: resources.filter((r) => (r.duration || 0) > 1000).length,
        };
      })
      .catch(() => metrics);

    if (!screenshotBuf) {
      maskedBoxes = await collectMaskBoxes();
      screenshotBuf = await page.screenshot({ fullPage: true, type: 'png' }).catch(() => null);
    }
  } finally {
    await context.close();
  }

  let actualS3Key = '';
  let baselineS3Key = job.baselineS3Key || '';
  let diffS3Key = '';
  let diffPixels = 0;
  let totalPixels = 0;
  let diffRatioPct = 0;
  let baselineBootstrapped = false;
  let width = job.viewport.width;
  let height = job.viewport.height;
  let visualFailed = false;

  if (screenshotBuf) {
    const parsedActual = PNG.sync.read(screenshotBuf);
    width = parsedActual.width;
    height = parsedActual.height;

    actualS3Key = `runs/${job.runId}/${job.shardKey}/actual.png`;
    await storage.putBuffer(actualS3Key, screenshotBuf, 'image/png');

    if (!baselineS3Key) {
      baselineS3Key = `baselines/${job.suiteId}/${job.shardKey}.png`;
      await storage.putBuffer(baselineS3Key, screenshotBuf, 'image/png');
      baselineBootstrapped = true;
      totalPixels = width * height;
    } else {
      try {
        const baseBuf = await storage.getBuffer(baselineS3Key);
        const diff = comparePngBuffers(baseBuf, screenshotBuf, 0.12, maskedBoxes);
        diffPixels = diff.diffPixels;
        totalPixels = diff.totalPixels;
        diffRatioPct = diff.diffRatioPct;
        width = diff.width;
        height = diff.height;

        diffS3Key = `runs/${job.runId}/${job.shardKey}/diff.png`;
        await storage.putBuffer(diffS3Key, diff.diffBuffer, 'image/png');

        if (diffRatioPct > job.diffThresholdPct) {
          visualFailed = true;
        }
      } catch (err) {
        console.warn(`[specwatch-worker] Baseline fetch/diff failed for ${baselineS3Key}:`, err);
      }
    }
  }

  let status: 'passed' | 'failed' | 'visual_diff' = 'passed';
  if (functionalFailed) {
    status = 'failed';
  } else if (visualFailed) {
    status = 'visual_diff';
  }

  return {
    status,
    durationMs: Date.now() - started,
    assertions,
    consoleErrors,
    networkErrors,
    metrics,
    maskedBoxes,
    baselineS3Key,
    actualS3Key,
    diffS3Key,
    diffPixels,
    totalPixels,
    diffRatioPct,
    errorMessage,
    workerId,
    baselineBootstrapped,
    width,
    height,
  };
}

/**
 * Executes a sharded Playwright job with automatic flake retry loop.
 * If an initial attempt fails and a retry succeeds, marks `isFlaky: true`.
 */
export async function executePlaywrightShard(
  browser: Browser,
  storage: ArtifactStorage,
  workerId: string,
  job: JobMessage,
): Promise<JobExecutionReport> {
  const maxAttempts = 1 + Math.min(3, Math.max(0, job.maxRetries ?? 0));
  let lastReport: Omit<JobExecutionReport, 'attemptCount' | 'isFlaky'> | null = null;

  for (let attempt = 1; attempt <= maxAttempts; attempt++) {
    lastReport = await runSingleAttempt(browser, storage, workerId, job);
    if (lastReport.status === 'passed') {
      return {
        ...lastReport,
        attemptCount: attempt,
        isFlaky: attempt > 1,
      };
    }
    if (attempt < maxAttempts) {
      console.log(
        `[specwatch-worker] Shard ${job.shardKey} attempt ${attempt}/${maxAttempts} ended with ${lastReport.status}; retrying...`,
      );
    }
  }

  return {
    ...lastReport!,
    attemptCount: maxAttempts,
    isFlaky: false,
  };
}
