import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { existsSync } from 'node:fs';
import { mkdtemp, readFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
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

/** Runs the script block of the GitHub workflow exactly as the dashboard shows it. Resolves to its exit code. */
async function runCiStep(workflow: string, token: string, dir: string): Promise<{ code: number | null; junit: string }> {
  const block = workflow.split('run: |\n')[1]!.split('\n      - uses:')[0]!;
  const script = block.replace(/^ {10}/gm, '');
  const child = spawn('bash', ['-c', script], {
    cwd: dir,
    stdio: ['ignore', 'inherit', 'inherit'],
    env: {
      PATH: process.env.PATH,
      SPECWATCH_URL: API_URL,
      SPECWATCH_TOKEN: token,
      GITHUB_SHA: '0123456789abcdef',
      GITHUB_REF_NAME: '7/merge',
      GITHUB_HEAD_REF: 'feat/"quoted" branch',
    },
  });
  const code = await new Promise<number | null>((resolve) => child.on('close', resolve));
  return { code, junit: await readFile(join(dir, 'specwatch-junit.xml'), 'utf8') };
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
    // The shards opened below must be finished too, not only the first one that failed.
    await page.getByRole('progressbar', { name: 'Run progress' }).waitFor({ state: 'detached', timeout: 45_000 });
    console.log('  -> PASS: Regression Run detected live pixel diff & assertion failure via NATS + Chromium.');

    console.log('[E2E 3/3] Visual Diff Inspector (Split Slider + Onion Skin) + Reject/Approve + CI Gate + Rollback + JUnit XML...');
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

    // Reject it first: the reason is recorded and shown, and the shard can still be approved afterwards.
    await page.getByLabel('Review note').fill('button colour is wrong');
    await page.getByRole('button', { name: 'Reject', exact: true }).click();
    await page.getByTestId('review-decision').filter({ hasText: /Rejected by .*button colour is wrong/ }).waitFor({ timeout: 10_000 });

    // Approve baseline (creates v2 in baseline_versions!). The inspector keeps showing the v1 it was compared with.
    await page.getByRole('button', { name: /Approve as New Baseline/i }).click();
    await page.getByTestId('review-decision').filter({ hasText: /Approved by/ }).waitFor({ timeout: 10_000 });
    await page.getByRole('button', { name: /Side-by-Side/i }).click();
    await page.getByText('Baseline v1', { exact: true }).waitFor({ timeout: 5_000 });
    await page.getByRole('button', { name: /Close visual inspector/i }).click();

    // The CI gate, with the token and the workflow a user would copy. The stable page now differs from v2, so the
    // step has to fail; after rolling back to v1 the same step has to pass.
    await page.getByRole('button', { name: 'CI', exact: true }).first().click();
    await page.getByRole('button', { name: 'Create token' }).click();
    const ciToken = (await page.getByTestId('new-ci-token').textContent())!;
    const workflow = (await page.getByRole('dialog', { name: 'CI integration' }).locator('pre').textContent())!;
    await page.getByRole('button', { name: 'Close CI integration' }).click();
    const ciDir = await mkdtemp(join(tmpdir(), 'specwatch-ci-'));
    try {
      const blocked = await runCiStep(workflow, ciToken, ciDir);
      assert.equal(blocked.code, 1, 'the CI step must fail while a visual change is unreviewed');
      assert.match(blocked.junit, /VisualDiffUnreviewed/);

      // Verify Baselines tab shows v2 active and rolls back to v1!
      await page.getByRole('button', { name: /Baselines & Rollback/i }).click();
      await page.getByText('v2', { exact: true }).first().waitFor({ timeout: 10_000 });
      // Only the shard approved above has a second version, and with it a v2 to see and a v1 to go back to.
      const card = page.getByRole('group', { name: 'Versions of starter-standard__desktop' });
      await card.getByRole('button', { name: 'v1' }).click();
      const preview = page.getByRole('img', { name: 'starter-standard__desktop, version 1' });
      await preview.evaluate((img: HTMLImageElement) => img.decode());
      await page.getByRole('button', { name: 'Rollback to v1' }).click();
      await page.getByText(/Rolled back/i).waitFor({ timeout: 10_000 });

      const green = await runCiStep(workflow, ciToken, ciDir);
      assert.equal(green.code, 0, 'the CI step must pass once the baseline matches again');
      assert.match(green.junit, /failures="0"/);
    } finally {
      await rm(ciDir, { recursive: true, force: true });
    }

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

    // Accounts: invite a viewer, who chooses a password in another browser and is signed out when disabled.
    await page.getByRole('button', { name: 'Team', exact: true }).click();
    const viewerEmail = `viewer-${Date.now()}@example.com`;
    await page.getByLabel('Email').fill(viewerEmail);
    await page.getByLabel('Full name').fill('Invited Viewer');
    await page.getByRole('button', { name: 'Create invitation' }).click();
    const link = (await page.getByTestId('password-link').textContent())!.trim();

    const guestCtx = await browser.newContext({ viewport: { width: 1280, height: 800 } });
    const guest = await guestCtx.newPage();
    const urls: string[] = [];
    guest.on('request', (r) => urls.push(r.url()));
    await guest.goto(link, { waitUntil: 'networkidle' });
    await guest.getByLabel('Password').fill('a-password-for-e2e');
    await guest.getByRole('button', { name: 'Save and sign in' }).click();
    await guest.waitForSelector('[data-testid="live-sse-badge"]', { timeout: 15_000 });
    assert.equal(await guest.getByRole('button', { name: 'Team', exact: true }).count(), 0, 'a viewer must not see accounts');
    assert.ok(!guest.url().includes('setup='), 'the used link must leave the address bar');
    assert.ok(
      urls.every((u) => !/[?&]token=|swpw_/.test(u)),
      'no credential may appear in a request URL',
    );

    // An expired access token is renewed without the user noticing.
    await guest.evaluate(() => localStorage.setItem('specwatch_access_token', 'expired'));
    await guest.reload();
    await guest.waitForSelector('[data-testid="live-sse-badge"]', { timeout: 15_000 });

    // A second tab signs in as somebody else: the first one follows instead of acting under the old name.
    const secondTab = await guestCtx.newPage();
    await secondTab.goto(link);
    await secondTab.getByRole('link', { name: 'I already have a password' }).click();
    await secondTab.getByText('Invited Viewer').waitFor({ timeout: 10_000 });
    await secondTab.getByTitle('Sign out').click();
    await guest.getByRole('button', { name: 'Sign In' }).waitFor({ timeout: 10_000 });
    await secondTab.getByRole('button', { name: /QA Reviewer Demo/i }).click();
    await guest.getByText('Minh QA Reviewer').waitFor({ timeout: 10_000 });
    await secondTab.getByTitle('Sign out').click();
    await secondTab.getByLabel('Email').fill(viewerEmail);
    await secondTab.getByLabel('Password').fill('a-password-for-e2e');
    await secondTab.getByRole('button', { name: 'Sign In' }).click();
    await guest.getByText('Invited Viewer').waitFor({ timeout: 10_000 });
    await secondTab.close();

    await page.getByRole('button', { name: `Disable ${viewerEmail}` }).click();
    await page.getByRole('alertdialog').getByRole('button', { name: 'Disable account' }).click();
    await guest.getByRole('button', { name: 'Sign In' }).waitFor({ timeout: 20_000 });
    await guestCtx.close();

    await ctx.close();
    console.log('  -> PASS: Visual Diff Inspector, Onion Skin, Reject/Approve, CI Gate, Rollback, JUnit XML & Accounts verified!');
    console.log('\n[SPECWATCH E2E ALL 3 REAL BROWSER JOURNEYS PASSED!]');
  } finally {
    await browser.close();
  }
}

run().catch((err) => {
  console.error('[SPECWATCH E2E FAILED]', err);
  process.exit(1);
});
