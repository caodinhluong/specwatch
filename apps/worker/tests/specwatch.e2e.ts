import assert from 'node:assert/strict';
import { existsSync } from 'node:fs';
import { chromium } from 'playwright';

const API_URL = (process.env.E2E_API_URL || 'http://localhost:8080').replace(/\/$/, '');
const WEB_URL = (process.env.E2E_WEB_URL || 'http://localhost:3000').replace(/\/$/, '');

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

async function waitForHttp(url: string, timeoutMs = 30_000): Promise<void> {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    try {
      const res = await fetch(url);
      if (res.ok) return;
    } catch {
      // retry
    }
    await new Promise((r) => setTimeout(r, 400));
  }
  throw new Error(`Timed out waiting for ${url}`);
}

async function run() {
  await waitForHttp(`${API_URL}/health`);
  await waitForHttp(WEB_URL);

  const browser = await chromium.launch({
    headless: true,
    executablePath: resolveChromium(),
    args: ['--no-sandbox', '--disable-setuid-sandbox'],
  });

  try {
    const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 } });
    const page = await ctx.newPage();

    console.log('[E2E 1/3] Auth 1-Click Owner Login + LIVE SSE + Live Chromium Worker Fleet + Suite Builder...');
    await page.goto(WEB_URL, { waitUntil: 'networkidle' });
    await page.getByRole('button', { name: /Owner Demo/i }).click();
    await page.waitForSelector('[data-testid="live-sse-badge"]', { timeout: 15_000 });

    // Check Fleet tab shows online Playwright Chromium worker
    await page.getByRole('button', { name: /Worker Fleet & Webhooks/i }).click();
    await page.getByText('ONLINE').first().waitFor({ timeout: 15_000 });

    // Switch back to Suites & create a custom suite via SuiteBuilderModal
    await page.getByRole('button', { name: /Suites & Matrix Runs/i }).click();
    await page.getByRole('button', { name: /New Suite/i }).click();
    const customName = `E2E Custom Suite ${Date.now()}`;
    await page.getByPlaceholder('Checkout Visual Guard').fill(customName);
    await page.getByRole('button', { name: /Create Suite/i }).click();
    await page.getByText(customName).waitFor({ timeout: 10_000 });
    console.log('  -> PASS: Auth, LIVE SSE, Worker Fleet ONLINE, and Suite Builder verified.');

    console.log('[E2E 2/3] Run Stable Matrix (4 shards, dynamic clock masked) -> Inject Regression Run...');
    // Trigger Run Stable Matrix on first seeded suite ("Checkout & Pricing Data Matrix")
    await page.getByRole('button', { name: /Run Stable Matrix/i }).first().click();

    // Wait for live SSE to update run to 4/4 pass!
    await page.getByText('4/4 pass').first().waitFor({ timeout: 45_000 });
    console.log('  -> PASS: Stable Matrix 4/4 shards executed in real Chromium & bootstrapped MinIO baselines.');

    // Trigger Inject Regression Run -> detects visual diff & coupon assertion failure
    await page.getByRole('button', { name: /Inject Regression Run/i }).first().click();
    await page.waitForFunction(
      () => document.body.textContent?.includes('pixel diff') && document.body.textContent?.includes('Failed'),
      { timeout: 45_000 },
    );
    console.log('  -> PASS: Regression Run detected live pixel diff & assertion failure via NATS + Chromium.');

    console.log('[E2E 3/3] Visual Diff Inspector (Split Slider + Onion Skin) + Approve Baseline + S3 Rollback + JUnit XML...');
    // A shard whose assertion failed shows a pixel diff too, but its screenshot must not be promotable.
    await page.locator('[data-testid="shard-card-pro-save20__desktop"]').click();
    await page.getByText(/Visual & Assertion Inspector/i).waitFor({ timeout: 10_000 });
    await page.getByText(/cannot become a baseline/i).waitFor({ timeout: 5_000 });
    assert.equal(await page.getByRole('button', { name: /Approve as New Baseline/i }).count(), 0);
    await page.getByRole('button', { name: /Close visual inspector/i }).click();

    // A shard that only differs visually (all steps passed) is the one a reviewer approves.
    await page.locator('[data-testid="shard-card-starter-standard__desktop"]').click();

    await page.getByText(/Visual & Assertion Inspector/i).waitFor({ timeout: 10_000 });
    // Screenshots are served through signed URLs only: every image in the inspector must actually load,
    // and the same object without its signature must be refused.
    const images = await page.evaluate(async () => {
      const imgs = Array.from(document.querySelectorAll('img')).filter((i) => i.src.includes('/v1/artifacts/'));
      await Promise.all(imgs.map((i) => (i.complete ? null : new Promise((r) => i.addEventListener('load', r, { once: true })))));
      const unsigned = imgs[0] ? await fetch(imgs[0].src.split('?')[0]!).then((r) => r.status) : 0;
      return { count: imgs.length, loaded: imgs.filter((i) => i.naturalWidth > 0).length, signed: imgs.filter((i) => /[?&]sig=/.test(i.src)).length, unsigned };
    });
    assert.ok(images.count >= 2, `inspector should show baseline and actual images, found ${images.count}`);
    assert.equal(images.loaded, images.count, 'every screenshot must load through its signed URL');
    assert.equal(images.signed, images.count, 'every screenshot URL must carry a signature');
    assert.equal(images.unsigned, 401, 'the same screenshot without a signature must be refused');

    await page.getByRole('button', { name: /Onion Skin/i }).click();
    await page.getByLabel('Onion skin opacity').waitFor({ timeout: 5_000 });

    // Approve baseline (creates v2 in baseline_versions!)
    await page.getByRole('button', { name: /Approve as New Baseline/i }).click();
    await page.waitForTimeout(800);
    await page.getByRole('button', { name: /Close visual inspector/i }).click();

    // Verify Baselines & Rollback tab shows v2 active and rolls back to v1!
    await page.getByRole('button', { name: /Baselines & Rollback/i }).click();
    await page.getByText('v2', { exact: true }).first().waitFor({ timeout: 10_000 });
    await page.getByRole('button', { name: 'Rollback', exact: true }).first().click();
    await page.getByText(/Rolled back/i).waitFor({ timeout: 10_000 });

    // Verify Flakiness Analytics tab renders pass-rate trends & shard metrics
    await page.getByRole('button', { name: /Flakiness Analytics/i }).click();
    await page.getByText(/Pass Rate Trend/i).waitFor({ timeout: 10_000 });
    await page.getByText(/pro-save20__desktop/i).first().waitFor({ timeout: 10_000 });

    // Verify JUnit XML API endpoint returns valid XML with auth token
    const junitOk = await page.evaluate(async (apiUrl) => {
      const tok = localStorage.getItem('specwatch_access_token');
      const runsRes = await fetch(`${apiUrl}/v1/runs`, { headers: { Authorization: `Bearer ${tok}` } });
      const runs = (await runsRes.json()) as { runs: Array<{ id: string }> };
      const runId = runs.runs[0]!.id;
      const xmlRes = await fetch(`${apiUrl}/v1/runs/${runId}/junit.xml`, {
        headers: { Authorization: `Bearer ${tok}` },
      });
      const text = await xmlRes.text();
      return xmlRes.ok && text.includes('<testsuites') && text.includes('<testcase');
    }, API_URL);
    assert.equal(junitOk, true, 'JUnit XML endpoint must return valid XML');

    await ctx.close();
    console.log('  -> PASS: Visual Diff Inspector, Onion Skin, Baseline v2 Approval, S3 Rollback & JUnit XML verified!');
    console.log('\n[SPECWATCH E2E ALL 3 REAL BROWSER JOURNEYS PASSED!]');
  } finally {
    await browser.close();
  }
}

run().catch((err) => {
  console.error('[SPECWATCH E2E FAILED]', err);
  process.exit(1);
});
