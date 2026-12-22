import type { Browser } from 'playwright';
import { PNG } from 'pngjs';
import type { ArtifactStorage } from './s3.js';
import { comparePngBuffers } from './visual.js';

export interface StepDef {
  action: string;
  target?: string;
  value?: string;
  expected?: string;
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

export interface JobExecutionReport {
  status: 'passed' | 'failed' | 'visual_diff';
  durationMs: number;
  assertions: AssertionRecord[];
  consoleErrors: Array<{ type: string; text: string }>;
  networkErrors: Array<{ url: string; status: number }>;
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

export async function executePlaywrightShard(
  browser: Browser,
  storage: ArtifactStorage,
  workerId: string,
  job: JobMessage,
): Promise<JobExecutionReport> {
  const started = Date.now();
  const assertions: AssertionRecord[] = [];
  const consoleErrors: Array<{ type: string; text: string }> = [];
  const networkErrors: Array<{ url: string; status: number }> = [];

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
            await page.goto(target, { waitUntil: 'networkidle', timeout: 20_000 });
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
              errorMessage = errorMessage || `Step ${idx + 1} assertText failed: expected "${expected}", got "${raw}"`;
            }
            break;
          }
          case 'screenshot': {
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

    if (!screenshotBuf) {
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
      // First run for this shard -> bootstrap canonical baseline automatically
      baselineS3Key = `baselines/${job.suiteId}/${job.shardKey}.png`;
      await storage.putBuffer(baselineS3Key, screenshotBuf, 'image/png');
      baselineBootstrapped = true;
      totalPixels = width * height;
    } else {
      try {
        const baseBuf = await storage.getBuffer(baselineS3Key);
        const diff = comparePngBuffers(baseBuf, screenshotBuf);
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
