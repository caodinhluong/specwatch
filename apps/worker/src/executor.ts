import type { Browser, Locator } from 'playwright';
import { PNG } from 'pngjs';
import { assertNavigableUrl, EGRESS_BLOCK_HEADER } from './egress.js';
import { log } from './log.js';
import { isObjectNotFound, type ArtifactStorage } from './s3.js';
import {
  COLOR_TOLERANCE,
  comparePngBuffers,
  comparisonMasks,
  MASK_COLOR_HEX,
  visualChangeReason,
  type MaskBox,
} from './visual.js';

/** Thrown when the job's deadline passed or the control plane said to stop; the job is not reported. */
export class JobAbortedError extends Error {
  constructor(reason: string) {
    super(reason);
    this.name = 'JobAbortedError';
  }
}

function abortReason(signal: AbortSignal): string {
  const r: unknown = signal.reason;
  if (r instanceof Error) return r.message;
  return typeof r === 'string' && r ? r : 'job aborted';
}

export interface StepDef {
  action: string;
  target?: string;
  value?: string;
  expected?: string;
  attribute?: string;
  /** Text, URL and attribute assertions: equal instead of contains. */
  exact?: boolean;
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
  /**
   * The baseline to compare against. The worker overwrites whatever the queue message carried with the value
   * the control plane returns from /start, because the message may be older than the latest approval.
   * Empty means the shard has no baseline yet: the worker only uploads its screenshot, and the control plane
   * decides whether that screenshot becomes the first baseline.
   */
  baselineS3Key: string;
  /** Regions that were masked when the baseline was captured, also from /start. */
  baselineMasks?: MaskBox[];
  diffThresholdPct: number;
  /** Absolute limit next to the percentage; 0 or absent means there is none. */
  maxDiffPixels?: number;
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
  actualS3Key: string;
  diffS3Key: string;
  diffPixels: number;
  totalPixels: number;
  diffRatioPct: number;
  errorMessage: string;
  workerId: string;
  /** Size of the screenshot itself (a full-page capture is usually taller than the viewport). */
  width: number;
  height: number;
}

function matches(step: StepDef, actual: string, expected: string): boolean {
  return step.exact ? actual === expected : actual.includes(expected);
}

async function runSingleAttempt(
  browser: Browser,
  storage: ArtifactStorage,
  workerId: string,
  job: JobMessage,
  signal?: AbortSignal,
): Promise<Omit<JobExecutionReport, 'attemptCount' | 'isFlaky' | 'durationMs'>> {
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
  // Closing the context makes every pending Playwright call reject, which is how a deadline or a
  // cancellation interrupts a step that is still waiting.
  // close() is shared: a second call while the first is still in flight returns before the context is gone.
  let closing: Promise<void> | null = null;
  const closeContext = (): Promise<void> => (closing ??= context.close().catch(() => {}));
  const onAbort = () => {
    void closeContext();
  };
  signal?.addEventListener('abort', onAbort, { once: true });
  const throwIfAborted = () => {
    if (signal?.aborted) throw new JobAbortedError(abortReason(signal));
  };

  const page = await context.newPage().catch((err: unknown) => {
    throwIfAborted();
    throw err;
  });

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

  /**
   * Resolves mask selectors to locators (for Playwright's own masking of the capture) and to boxes in page
   * coordinates (for masking the baseline during comparison). boundingBox() is relative to the viewport, so
   * the scroll offset is added: a full-page screenshot is in page coordinates.
   */
  const collectMasks = async (): Promise<{ boxes: MaskBox[]; locators: Locator[] }> => {
    const boxes: MaskBox[] = [];
    const locators: Locator[] = [];
    const scroll = await page
      .evaluate(() => {
        const w = globalThis as unknown as { scrollX?: number; scrollY?: number };
        return { x: w.scrollX || 0, y: w.scrollY || 0 };
      })
      .catch(() => ({ x: 0, y: 0 }));
    for (const selector of job.maskSelectors || []) {
      try {
        const locs = page.locator(selector);
        const count = await locs.count();
        if (count === 0) continue;
        locators.push(locs);
        for (let i = 0; i < Math.min(count, 50); i++) {
          const box = await locs.nth(i).boundingBox();
          if (box && box.width > 0 && box.height > 0) {
            boxes.push({
              x: Math.floor(box.x + scroll.x),
              y: Math.floor(box.y + scroll.y),
              width: Math.ceil(box.width) + 1,
              height: Math.ceil(box.height) + 1,
              selector,
            });
          }
        }
      } catch {
        // Ignore missing or invalid optional mask targets
      }
    }
    return { boxes, locators };
  };

  /** Reads a value until it is the right one: a page is allowed to need a moment. Resolves to the last value. */
  const settle = async <T>(read: () => Promise<T>, right: (value: T) => boolean): Promise<[T, boolean]> => {
    const deadline = Date.now() + 5_000;
    for (;;) {
      const value = await read();
      if (right(value)) return [value, true];
      if (Date.now() >= deadline) return [value, false];
      await page.waitForTimeout(100);
    }
  };

  const capture = async (): Promise<Buffer> => {
    const masks = await collectMasks();
    maskedBoxes = masks.boxes;
    return page.screenshot({
      fullPage: true,
      type: 'png',
      animations: 'disabled',
      caret: 'hide',
      mask: masks.locators,
      maskColor: MASK_COLOR_HEX,
    });
  };

  let functionalFailed = false;
  let errorMessage = '';
  let screenshotBuf: Buffer | null = null;

  try {
    for (let idx = 0; idx < job.steps.length; idx++) {
      throwIfAborted();
      const step = job.steps[idx]!;
      const stepStart = Date.now();
      const target = step.target || '';

      try {
        switch (step.action) {
          case 'goto': {
            assertNavigableUrl(target);
            const resp = await page.goto(target, { waitUntil: 'load', timeout: 20_000 });
            if (resp && resp.headers()[EGRESS_BLOCK_HEADER] === 'blocked') {
              const why = (await resp.text().catch(() => '')).slice(0, 300);
              throw new Error(why || 'Navigation blocked by SpecWatch egress policy');
            }
            // Testing an error page is legitimate, but it has to be said: a login or "not found" page must
            // never quietly become the picture everything is compared with.
            const wanted = /^\s*\d{3}\s*$/.test(step.expected || '') ? Number(step.expected) : 0;
            const got = resp?.status() ?? 0;
            if (wanted ? got !== wanted : got >= 400) {
              throw new Error(`Navigation returned HTTP ${got}${wanted ? `, expected ${wanted}` : ''}`);
            }
            // Content loaded by scripts. A page that keeps a connection open never goes idle; that is no error.
            await page.waitForLoadState('networkidle', { timeout: 10_000 }).catch(() => {});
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
            await page
              .locator(target)
              .first()
              .waitFor({ state: 'visible', timeout: 10_000 })
              .catch(() => {
                throw new Error(`Expected element ${target} to be visible`);
              });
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
            const expected = (step.expected || '').trim();
            const [raw, ok] = await settle(
              async () => (await page.locator(target).first().innerText({ timeout: 10_000 })).trim(),
              (text) => matches(step, text, expected),
            );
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
            const expected = (step.expected || '').trim();
            const [actualUrl, ok] = await settle(async () => page.url(), (url) => matches(step, url, expected));
            assertions.push({
              stepIndex: idx + 1,
              action: step.action,
              target: actualUrl,
              expected,
              actual: actualUrl,
              passed: ok,
              durationMs: Date.now() - stepStart,
              error: ok ? undefined : `Expected URL ${step.exact ? '' : 'containing '}"${expected}", got "${actualUrl}"`,
            });
            if (!ok) {
              functionalFailed = true;
              errorMessage = errorMessage || `Step ${idx + 1} assertUrl failed`;
            }
            break;
          }
          case 'assertAttribute': {
            const attrName = step.attribute || 'data-state';
            const expected = (step.expected || '').trim();
            const [actualAttr, ok] = await settle(
              async () => (await page.locator(target).first().getAttribute(attrName, { timeout: 10_000 })) ?? '',
              (value) => matches(step, value, expected),
            );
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
            const expected = Number(step.expected || 1);
            const [count, ok] = await settle(() => page.locator(target).count(), (n) => n === expected);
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
            screenshotBuf = await capture();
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
        // A wrong value still lets the other checks say something. After an action that did not happen they
        // would only look at the wrong page, each until its own timeout.
        const stop = !step.action.startsWith('assert');
        const skipped = stop ? job.steps.length - idx - 1 : 0;
        errorMessage =
          errorMessage ||
          `Step ${idx + 1} (${step.action}): ${msg}${skipped ? ` (${skipped} following step${skipped === 1 ? '' : 's'} skipped)` : ''}`;
        assertions.push({
          stepIndex: idx + 1,
          action: step.action,
          target,
          expected: step.expected,
          passed: false,
          durationMs: Date.now() - stepStart,
          error: msg,
        });
        if (stop) break;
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

    throwIfAborted();

    if (!screenshotBuf) {
      screenshotBuf = await capture().catch(() => null);
    }
    throwIfAborted();
  } finally {
    signal?.removeEventListener('abort', onAbort);
    await closeContext();
  }

  let actualS3Key = '';
  const baselineS3Key = job.baselineS3Key || '';
  let diffS3Key = '';
  let diffPixels = 0;
  let totalPixels = 0;
  let diffRatioPct = 0;
  let width = job.viewport.width;
  let height = job.viewport.height;
  let visualReason = '';
  // A comparison that could not be carried out is a failure, never a pass. Storage outages are thrown so
  // the message is redelivered; a baseline that is gone or unreadable fails the job with a clear reason.
  let compareError = '';

  if (!screenshotBuf) {
    compareError = 'Screenshot could not be captured, so the visual check did not run';
  } else {
    const parsedActual = PNG.sync.read(screenshotBuf);
    width = parsedActual.width;
    height = parsedActual.height;
    totalPixels = width * height;

    actualS3Key = `runs/${job.runId}/${job.shardKey}/actual.png`;
    await storage.putBuffer(actualS3Key, screenshotBuf, 'image/png');

    if (baselineS3Key) {
      let baseBuf: Buffer | null = null;
      try {
        baseBuf = await storage.getBuffer(baselineS3Key);
      } catch (err) {
        if (!isObjectNotFound(err)) throw err;
      }

      if (!baseBuf) {
        compareError = `Baseline image ${baselineS3Key} is missing from storage; roll the baseline back to a stored version before re-running`;
      } else {
        let diff: ReturnType<typeof comparePngBuffers> | null = null;
        try {
          diff = comparePngBuffers(
            baseBuf,
            screenshotBuf,
            COLOR_TOLERANCE,
            comparisonMasks(maskedBoxes, job.baselineMasks || []),
          );
        } catch (err) {
          compareError = `Baseline image ${baselineS3Key} could not be compared: ${err instanceof Error ? err.message : String(err)}`;
        }
        if (diff) {
          diffPixels = diff.diffPixels;
          totalPixels = diff.totalPixels;
          diffRatioPct = diff.diffRatioPct;

          diffS3Key = `runs/${job.runId}/${job.shardKey}/diff.png`;
          await storage.putBuffer(diffS3Key, diff.diffBuffer, 'image/png');

          visualReason = visualChangeReason(diff, job);
        }
      }
    }
  }

  if (compareError && !functionalFailed) {
    functionalFailed = true;
    errorMessage = compareError;
  }

  let status: 'passed' | 'failed' | 'visual_diff' = 'passed';
  if (functionalFailed) {
    status = 'failed';
  } else if (visualReason) {
    status = 'visual_diff';
    errorMessage = visualReason;
  }

  return {
    status,
    assertions,
    consoleErrors,
    networkErrors,
    metrics,
    maskedBoxes,
    actualS3Key,
    diffS3Key,
    diffPixels,
    totalPixels,
    diffRatioPct,
    errorMessage,
    workerId,
    width,
    height,
  };
}

/**
 * Executes a sharded Playwright job with automatic flake retry loop.
 * If an initial attempt fails and a retry succeeds, marks `isFlaky: true`.
 *
 * Throws JobAbortedError when `signal` fires (deadline, cancellation, shutdown) and rethrows storage
 * errors; in both cases nothing must be reported as a result.
 */
export async function executePlaywrightShard(
  browser: Browser,
  storage: ArtifactStorage,
  workerId: string,
  job: JobMessage,
  signal?: AbortSignal,
): Promise<JobExecutionReport> {
  const maxAttempts = 1 + Math.min(3, Math.max(0, job.maxRetries ?? 0));
  const started = Date.now(); // all attempts together: that is what the shard costs
  let lastReport: Omit<JobExecutionReport, 'attemptCount' | 'isFlaky' | 'durationMs'> | null = null;

  for (let attempt = 1; attempt <= maxAttempts; attempt++) {
    if (signal?.aborted) throw new JobAbortedError(abortReason(signal));
    lastReport = await runSingleAttempt(browser, storage, workerId, job, signal);
    if (lastReport.status === 'passed') {
      return {
        ...lastReport,
        durationMs: Date.now() - started,
        attemptCount: attempt,
        isFlaky: attempt > 1,
      };
    }
    if (attempt < maxAttempts) {
      log('INFO', 'attempt did not pass, retrying', {
        jobId: job.jobId,
        runId: job.runId,
        shard: job.shardKey,
        attempt,
        maxAttempts,
        status: lastReport.status,
      });
    }
  }

  return {
    ...lastReport!,
    durationMs: Date.now() - started,
    attemptCount: maxAttempts,
    isFlaky: false,
  };
}
