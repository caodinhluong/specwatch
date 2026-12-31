// @vitest-environment happy-dom
import '@testing-library/jest-dom/vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { AuthGate } from '@/components/AuthGate';
import { VisualDiffViewer } from '@/components/VisualDiffViewer';
import { SuiteBuilderModal } from '@/components/SuiteBuilderModal';
import { BaselinesView } from '@/components/BaselinesView';
import { AnalyticsView } from '@/components/AnalyticsView';
import { CiSnippetModal } from '@/components/CiSnippetModal';
import { TeamView } from '@/components/TeamView';
import { CopyButton } from '@/components/CopyButton';
import { QueueBar } from '@/components/QueueBar';
import { api, formatDiffPct, tokenStore, type AccountItem, type JobExecution, type SuiteItem } from '@/lib/api';

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  localStorage.clear();
});

describe('Layer 2 — SpecWatch Next.js 15 React Component Tests', () => {
  it('AuthGate offers 1-click demo login only when the server is in demo mode, and never sends a password for it', async () => {
    vi.spyOn(api, 'health').mockResolvedValue({ status: 'ok', demoMode: true, signupEnabled: false });
    const loginSpy = vi.spyOn(api, 'login');
    const demoSpy = vi.spyOn(api, 'demoLogin').mockResolvedValue({
      user: { id: 'u1', email: 'owner@specwatch.dev', name: 'Alex Owner', role: 'owner' },
      accessToken: 'sw_acc_123',
      refreshToken: 'sw_ref_456',
    });
    const onAuth = vi.fn();

    render(<AuthGate onAuthenticated={onAuth} />);
    expect(await screen.findByText('Owner Demo')).toBeInTheDocument();
    expect(screen.getByText('QA Reviewer Demo')).toBeInTheDocument();
    // Self-registration is off on this server, so the tab is not offered.
    expect(screen.queryByRole('button', { name: 'Register' })).not.toBeInTheDocument();

    fireEvent.click(screen.getByText('Owner Demo'));

    await waitFor(() => expect(onAuth).toHaveBeenCalledTimes(1));
    expect(demoSpy).toHaveBeenCalledWith('owner');
    expect(loginSpy).not.toHaveBeenCalled();
    expect(tokenStore.getAccess()).toBe('sw_acc_123');
  });

  it('AuthGate on a normal server shows no demo accounts, no prefilled credentials, and signs in with what the user typed', async () => {
    vi.spyOn(api, 'health').mockResolvedValue({ status: 'ok', demoMode: false, signupEnabled: true });
    const loginSpy = vi.spyOn(api, 'login').mockResolvedValue({
      user: { id: 'u2', email: 'qa@example.com', name: 'QA', role: 'viewer' },
      accessToken: 'acc',
      refreshToken: 'ref',
    });
    const onAuth = vi.fn();

    const { container } = render(<AuthGate onAuthenticated={onAuth} />);
    expect(await screen.findByRole('button', { name: 'Register' })).toBeInTheDocument();
    expect(screen.queryByTestId('demo-accounts')).not.toBeInTheDocument();
    expect(screen.queryByText('Owner Demo')).not.toBeInTheDocument();

    const emailInput = container.querySelector('input[type="email"]') as HTMLInputElement;
    const passwordInput = container.querySelector('input[type="password"]') as HTMLInputElement;
    expect(emailInput.value).toBe('');
    expect(passwordInput.value).toBe('');

    fireEvent.change(emailInput, { target: { value: 'qa@example.com' } });
    fireEvent.change(passwordInput, { target: { value: 'a-real-password' } });
    fireEvent.submit(emailInput.closest('form')!);

    await waitFor(() => expect(onAuth).toHaveBeenCalledTimes(1));
    expect(loginSpy).toHaveBeenCalledWith({ email: 'qa@example.com', password: 'a-real-password' });
  });

  it('AuthGate redeems a one-time link with a new password and asks for nothing else', async () => {
    vi.spyOn(api, 'health').mockResolvedValue({ status: 'ok', demoMode: true, signupEnabled: true });
    const setSpy = vi.spyOn(api, 'setPassword').mockResolvedValue({
      user: { id: 'u3', email: 'new@example.com', name: 'New', role: 'reviewer' },
      accessToken: 'acc',
      refreshToken: 'ref',
    });
    const onAuth = vi.fn();
    render(<AuthGate setupToken="swpw_1" onAuthenticated={onAuth} />);
    expect(screen.queryByLabelText('Email')).not.toBeInTheDocument();
    const password = screen.getByLabelText('Password');
    expect(password).toHaveAttribute('minlength', '12');
    expect(screen.getByRole('link', { name: 'I already have a password' })).toHaveAttribute('href', '#');
    fireEvent.change(password, { target: { value: 'a-long-password' } });
    fireEvent.submit(password.closest('form')!);
    await waitFor(() => expect(onAuth).toHaveBeenCalledTimes(1));
    expect(setSpy).toHaveBeenCalledWith('swpw_1', 'a-long-password');
    expect(screen.queryByRole('button', { name: 'Register' })).not.toBeInTheDocument();
  });

  it('TeamView invites with a one-time link, changes roles, and shows a refusal from the server', async () => {
    const owner: AccountItem = { id: 'u1', email: 'o@example.com', name: 'Owner', role: 'owner', status: 'active', lastLoginAt: null };
    const invited: AccountItem = { id: 'u2', email: 'n@example.com', name: 'New', role: 'reviewer', status: 'invited', lastLoginAt: null };
    const link = { token: 'swpw_abc', expiresAt: '2026-12-30T10:00:00Z' };
    vi.spyOn(api, 'listUsers').mockResolvedValueOnce({ users: [owner] }).mockResolvedValue({ users: [owner, invited] });
    const inviteSpy = vi.spyOn(api, 'inviteUser').mockResolvedValue({ user: invited, passwordLink: link });
    const updateSpy = vi.spyOn(api, 'updateUser').mockRejectedValue(new Error('this is the last active owner'));

    render(<TeamView currentUserId="u1" onSelfChanged={vi.fn()} />);
    expect(await screen.findByLabelText('Role of o@example.com')).toHaveValue('owner');
    fireEvent.change(screen.getByLabelText('Email'), { target: { value: 'n@example.com' } });
    fireEvent.change(screen.getByLabelText('Full name'), { target: { value: 'New' } });
    fireEvent.change(screen.getByLabelText('Role'), { target: { value: 'reviewer' } });
    fireEvent.click(screen.getByRole('button', { name: 'Create invitation' }));
    expect(await screen.findByTestId('password-link')).toHaveTextContent('/#setup=swpw_abc');
    expect(inviteSpy).toHaveBeenCalledWith({ email: 'n@example.com', name: 'New', role: 'reviewer' });
    expect(await screen.findByText('invited')).toBeInTheDocument();

    await waitFor(() => expect(screen.getByLabelText('Role of o@example.com')).toBeEnabled());
    fireEvent.change(screen.getByLabelText('Role of o@example.com'), { target: { value: 'viewer' } });
    expect(await screen.findByRole('alert')).toHaveTextContent('last active owner');
    expect(updateSpy).toHaveBeenCalledWith('u1', { role: 'viewer' });
    expect(screen.getByLabelText('Role of o@example.com')).toHaveValue('owner');

    // Disabling asks first, and does nothing when it is called off.
    updateSpy.mockReset().mockResolvedValue({ user: invited });
    await waitFor(() => expect(screen.getByRole('button', { name: 'Disable n@example.com' })).toBeEnabled());
    fireEvent.click(screen.getByRole('button', { name: 'Disable n@example.com' }));
    expect(screen.getByRole('alertdialog', { name: 'Disable n@example.com?' })).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    await waitFor(() => expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument());
    expect(updateSpy).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: 'Disable n@example.com' }));
    fireEvent.click(screen.getByRole('button', { name: 'Disable account' }));
    await waitFor(() => expect(updateSpy).toHaveBeenCalledWith('u2', { disabled: true }));
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument();
  });

  it('VisualDiffViewer switches across Split Slider & Onion Skin, displays Web Vitals/Masks/Flaky, and enforces RBAC on review decisions', async () => {
    const approveSpy = vi.spyOn(api, 'approveBaseline').mockResolvedValue({
      approved: true,
      baselineS3Key: 'baselines/s1/pro__desktop.png',
      version: 2,
    });
    const onReviewed = vi.fn();
    const job = {
      id: 'job-1',
      runId: 'run-1',
      suiteId: 's1',
      shardKey: 'pro__desktop',
      rowIndex: 0,
      rowName: 'Pro + SAVE20',
      rowVars: { plan: 'pro', coupon: 'SAVE20' },
      viewportName: 'desktop',
      viewportWidth: 1280,
      viewportHeight: 800,
      status: 'visual_diff' as const,
      durationMs: 740,
      attemptCount: 2,
      isFlaky: true,
      assertions: [{ stepIndex: 1, action: 'goto', target: '/demo-target', passed: true, durationMs: 210 }],
      consoleErrors: [],
      networkErrors: [],
      metrics: { ttfbMs: 22, domContentLoadedMs: 140, loadMs: 260, resourceCount: 3 },
      maskedBoxes: [{ x: 10, y: 20, width: 120, height: 24, selector: "[data-testid='live-clock']" }],
      baselineS3Key: 'baselines/s1/pro__desktop.png',
      actualS3Key: 'runs/run-1/pro__desktop/actual.png',
      diffS3Key: 'runs/run-1/pro__desktop/diff.png',
      baselineUrl: '/v1/artifacts/baselines/s1/pro__desktop.png?exp=1900000000&sig=aa',
      actualUrl: '/v1/artifacts/runs/run-1/pro__desktop/actual.png?exp=1900000000&sig=bb',
      diffUrl: '/v1/artifacts/runs/run-1/pro__desktop/diff.png?exp=1900000000&sig=cc',
      diffPixels: 1500,
      totalPixels: 100000,
      diffRatioPct: 1.5,
      errorMessage: 'Page size changed from 1280x800 to 1280x900',
      workerId: 'worker-1',
    };

    const { rerender, container } = render(
      <VisualDiffViewer job={job} userRole="reviewer" onClose={vi.fn()} onReviewed={onReviewed} />,
    );

    // Images are loaded through the signed URLs the API handed out, never from a guessable key.
    const srcs = Array.from(container.querySelectorAll('img')).map((img) => img.getAttribute('src') || '');
    expect(srcs.length).toBeGreaterThan(0);
    for (const src of srcs) {
      expect(src).toContain('/v1/artifacts/');
      expect(src).toMatch(/[?&]sig=[a-c]{2}$/);
    }

    expect(screen.getByText(/FLAKY \(passed on retry\)/i)).toBeInTheDocument();
    expect(screen.getByText('Page size changed from 1280x800 to 1280x900')).toBeInTheDocument();
    expect(screen.getByText(/Load: 260ms/i)).toBeInTheDocument();
    expect(screen.getByText(/Masks \(1\)/i)).toBeInTheDocument();

    // The split slider works from the keyboard and only ever clips the baseline.
    const slider = screen.getByRole('slider', { name: 'Split slider position' });
    fireEvent.keyDown(slider, { key: 'ArrowRight' });
    expect(slider).toHaveAttribute('aria-valuenow', '51');
    fireEvent.keyDown(slider, { key: 'End' });
    fireEvent.keyDown(slider, { key: 'PageUp' });
    expect(slider).toHaveAttribute('aria-valuenow', '100');
    expect(screen.getByText('Right: Actual (0%)')).toBeInTheDocument();

    // Switch to Onion Skin mode
    fireEvent.click(screen.getByRole('button', { name: /Onion Skin/i }));
    expect(screen.getByLabelText('Onion skin opacity')).toBeInTheDocument();

    // Reviewer clicks Approve as New Baseline
    fireEvent.click(screen.getByRole('button', { name: /Approve as New Baseline/i }));
    await waitFor(() => expect(approveSpy).toHaveBeenCalledWith('job-1', ''));
    expect(onReviewed).toHaveBeenCalledTimes(1);

    // Viewer role has Approve disabled
    rerender(<VisualDiffViewer job={job} userRole="viewer" onClose={vi.fn()} onReviewed={onReviewed} />);
    expect(screen.getByRole('button', { name: /Approve as New Baseline/i })).toBeDisabled();

    // A job whose functional steps failed is not offered for approval at all, whatever its pixel diff.
    rerender(
      <VisualDiffViewer job={{ ...job, status: 'failed' }} userRole="owner" onClose={vi.fn()} onReviewed={onReviewed} />,
    );
    expect(screen.queryByRole('button', { name: /Approve as New Baseline/i })).not.toBeInTheDocument();
    expect(screen.getByText(/cannot become a baseline/i)).toBeInTheDocument();

    // A refusal from the server is shown instead of being swallowed.
    approveSpy.mockRejectedValueOnce(new Error('only a visual_diff job can be approved'));
    rerender(<VisualDiffViewer job={job} userRole="reviewer" onClose={vi.fn()} onReviewed={onReviewed} />);
    fireEvent.click(screen.getByRole('button', { name: /Approve as New Baseline/i }));
    expect(await screen.findByRole('alert')).toHaveTextContent('only a visual_diff job can be approved');
    expect(onReviewed).toHaveBeenCalledTimes(1);
  });

  it('VisualDiffViewer needs a reason to reject, sends it, and shows the decision in force', async () => {
    const rejectSpy = vi.spyOn(api, 'rejectDiff').mockResolvedValue({ rejected: true });
    const onReviewed = vi.fn();
    const job = {
      id: 'job-1',
      shardKey: 'pro__desktop',
      status: 'visual_diff',
      actualS3Key: 'runs/r/pro__desktop/actual.png',
      baselineVersion: 3,
      diffPixels: 10,
      totalPixels: 100,
      diffRatioPct: 10,
    } as JobExecution;
    const { rerender } = render(<VisualDiffViewer job={job} userRole="reviewer" onClose={vi.fn()} onReviewed={onReviewed} />);

    const reject = screen.getByRole('button', { name: 'Reject' });
    const note = screen.getByLabelText('Review note');
    expect(reject).toBeDisabled();
    fireEvent.change(note, { target: { value: '  logo is cut off ' } });
    fireEvent.click(reject);
    await waitFor(() => expect(rejectSpy).toHaveBeenCalledWith('job-1', 'logo is cut off'));
    expect(onReviewed).toHaveBeenCalledTimes(1);

    // A half-written note must not end up on another shard.
    fireEvent.change(note, { target: { value: 'for job 1 only' } });
    rerender(<VisualDiffViewer job={{ ...job, id: 'job-2' }} userRole="reviewer" onClose={vi.fn()} onReviewed={onReviewed} />);
    expect(screen.getByLabelText('Review note')).toHaveValue('');

    const review = { decision: 'approved' as const, reviewer: 'qa@example.com', note: 'new brand', createdAt: '2026-12-26T10:00:00Z' };
    rerender(<VisualDiffViewer job={{ ...job, status: 'passed', review }} userRole="reviewer" onClose={vi.fn()} onReviewed={onReviewed} />);
    expect(screen.getByTestId('review-decision')).toHaveTextContent(/Approved by qa@example.com on .*: new brand/);
    expect(screen.queryByRole('button', { name: 'Reject' })).not.toBeInTheDocument();
  });

  it('CiSnippetModal shows a new token once, lists tokens, and offers no token controls to non-admins', async () => {
    const item = { id: 't1', name: 'GitHub Actions', createdBy: 'o@example.com', createdAt: '2026-12-26T10:00:00Z', lastUsedAt: null };
    vi.spyOn(api, 'listCiTokens').mockResolvedValueOnce({ tokens: [] }).mockResolvedValue({ tokens: [item] });
    const createSpy = vi.spyOn(api, 'createCiToken').mockResolvedValue({ token: 'swci_shown_once', ciToken: item });
    const suite = { id: 's1', name: 'Checkout' } as SuiteItem;

    const { unmount } = render(<CiSnippetModal suite={suite} canManageTokens onClose={vi.fn()} />);
    await waitFor(() => expect(screen.getByRole('button', { name: 'Create token' })).toBeEnabled());
    fireEvent.click(screen.getByRole('button', { name: 'Create token' }));
    expect(await screen.findByTestId('new-ci-token')).toHaveTextContent('swci_shown_once');
    expect(createSpy).toHaveBeenCalledWith('s1', 'GitHub Actions');
    expect(await screen.findByRole('button', { name: 'Revoke GitHub Actions' })).toBeInTheDocument();
    unmount();

    const listSpy = vi.spyOn(api, 'listCiTokens').mockClear();
    render(<CiSnippetModal suite={suite} canManageTokens={false} onClose={vi.fn()} />);
    expect(screen.queryByRole('button', { name: 'Create token' })).not.toBeInTheDocument();
    expect(screen.getByText(/secrets\.SPECWATCH_TOKEN/)).toBeInTheDocument();
    expect(listSpy).not.toHaveBeenCalled();
  });

  it('SuiteBuilderModal creates a new suite with dynamic maskSelectors', async () => {
    const createSpy = vi.spyOn(api, 'createSuite').mockResolvedValue({
      suite: {
        id: 's-new',
        name: 'Pricing Guard',
        slug: 'pricing-guard-abc123',
        description: '',
        targetBaseUrl: 'http://localhost:8080',
        steps: [],
        dataset: [],
        viewports: [],
        maskSelectors: ["[data-testid='live-clock']"],
        diffThresholdPct: 0.5,
        maxDiffPixels: 20,
        maxRetries: 1,
        scheduleIntervalMin: 0,
        webhookUrl: '',
        webhookFormat: 'generic',
        createdAt: new Date().toISOString(),
      },
    });
    const onSaved = vi.fn();

    render(
      <SuiteBuilderModal
        open={true}
        editingSuite={null}
        defaultBaseUrl="http://localhost:8080"
        onClose={vi.fn()}
        onSaved={onSaved}
      />,
    );

    fireEvent.change(screen.getByPlaceholderText('Checkout Visual Guard'), {
      target: { value: 'Pricing Guard' },
    });
    const submitBtn = screen.getByRole('button', { name: /Create Suite/i });
    fireEvent.submit(submitBtn.closest('form')!);

    await waitFor(() => expect(createSpy).toHaveBeenCalledTimes(1));
    expect(createSpy.mock.calls[0]?.[0].name).toBe('Pricing Guard');
    expect(createSpy.mock.calls[0]?.[0].maskSelectors).toEqual(["[data-testid='live-clock']"]);
    expect(onSaved).toHaveBeenCalledTimes(1);
  });

  it('BaselinesView renders version history and triggers S3 Rollback to v1', async () => {
    vi.spyOn(api, 'listBaselines').mockResolvedValue({
      baselines: [
        {
          shardKey: 'pro__desktop',
          s3Key: 'baselines/s1/pro__desktop.png',
          url: '/v1/artifacts/baselines/s1/pro__desktop.png?exp=1900000000&sig=dd&v=2-1',
          width: 1280,
          height: 800,
          currentVersion: 2,
          updatedAt: new Date().toISOString(),
          versions: [
            { id: 'v2', versionNum: 2, s3Key: 'baselines/s1/pro__desktop/v2.png', approvedBy: 'reviewer@specwatch.dev', note: 'Approved redesign', createdAt: new Date().toISOString() },
            { id: 'v1', versionNum: 1, s3Key: 'baselines/s1/pro__desktop/v1.png', url: '/v1/artifacts/v1.png?sig=v1', approvedBy: 'auto-bootstrap', note: 'Initial', createdAt: new Date().toISOString() },
          ],
        },
      ],
    });
    const rbSpy = vi.spyOn(api, 'rollbackBaseline').mockResolvedValue({
      rolledBack: true,
      currentVersion: 1,
    });

    render(
      <BaselinesView
        suites={[
          {
            id: 's1',
            name: 'Checkout Matrix',
            slug: 'checkout-matrix',
            description: '',
            targetBaseUrl: 'http://localhost:8080',
            steps: [],
            dataset: [],
            viewports: [],
            maskSelectors: [],
            diffThresholdPct: 0.5,
        maxDiffPixels: 20,
            maxRetries: 1,
            scheduleIntervalMin: 0,
            webhookUrl: '',
            webhookFormat: 'generic',
            createdAt: new Date().toISOString(),
          },
        ]}
        userRole="reviewer"
        onUpdated={vi.fn()}
      />,
    );

    await waitFor(() => expect(screen.getByText('pro__desktop')).toBeInTheDocument());
    expect(screen.getByText('ACTIVE')).toBeInTheDocument();

    expect(screen.getByRole('img')).toHaveAttribute('src', expect.stringContaining('sig=dd'));
    // The version in force has nothing to roll back to; picking an old one shows its own picture first.
    expect(screen.queryByRole('button', { name: /Rollback/i })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'v1' }));
    expect(screen.getByRole('img')).toHaveAttribute('src', expect.stringContaining('sig=v1'));
    expect(screen.getByText('Initial')).toBeInTheDocument();
    expect(screen.queryByText('ACTIVE')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Rollback to v1' }));
    await waitFor(() => expect(rbSpy).toHaveBeenCalledWith('s1', 'pro__desktop', 1));
  });

  it('SuiteBuilderModal shows the inputs an action has and saves nothing it does not', async () => {
    const createSpy = vi.spyOn(api, 'createSuite').mockResolvedValue({ suite: {} as SuiteItem });
    render(<SuiteBuilderModal open editingSuite={null} defaultBaseUrl="http://localhost:8080" onClose={vi.fn()} onSaved={vi.fn()} />);
    fireEvent.change(screen.getByPlaceholderText('Checkout Visual Guard'), { target: { value: 'Steps' } });

    // Step 3 checks a text. As an attribute check it keeps the selector and gains the attribute's name.
    fireEvent.change(screen.getByLabelText('Step 3 action'), { target: { value: 'assertAttribute' } });
    fireEvent.change(screen.getByLabelText('Step 3 attribute'), { target: { value: 'aria-checked' } });
    fireEvent.change(screen.getByLabelText('Step 3 expected'), { target: { value: 'true' } });
    fireEvent.click(screen.getByLabelText('Step 3 exact'));
    // Step 2 becomes a fill, then a click: the text typed for the fill must not be saved with the click.
    fireEvent.change(screen.getByLabelText('Step 2 action'), { target: { value: 'fill' } });
    fireEvent.change(screen.getByLabelText('Step 2 value'), { target: { value: 'gone' } });
    fireEvent.change(screen.getByLabelText('Step 2 action'), { target: { value: 'click' } });
    expect(screen.queryByLabelText('Step 2 value')).not.toBeInTheDocument();

    fireEvent.change(screen.getByLabelText('Dynamic mask selectors'), { target: { value: ':is(.a, .b)\n\n #clock ' } });
    fireEvent.change(screen.getByLabelText('Max Changed Pixels (0=off)'), { target: { value: '0' } });
    fireEvent.submit(screen.getByRole('button', { name: /Create Suite/i }).closest('form')!);

    await waitFor(() => expect(createSpy).toHaveBeenCalledTimes(1));
    const saved = createSpy.mock.calls[0]![0];
    expect(saved.steps[1]).toEqual({ action: 'click', target: "[data-testid='plan-title']" });
    expect(saved.steps[2]).toEqual({
      action: 'assertAttribute', target: "[data-testid='final-price']", attribute: 'aria-checked', expected: 'true', exact: true,
    });
    expect(saved.maskSelectors).toEqual([':is(.a, .b)', '#clock']);
    expect(saved.maxDiffPixels).toBe(0);
  });

  it('SuiteBuilderModal saves an existing suite unchanged when nothing was edited', async () => {
    const updateSpy = vi.spyOn(api, 'updateSuite').mockResolvedValue({ suite: {} as SuiteItem });
    const suite = {
      id: 's1', name: 'Existing', description: 'd', targetBaseUrl: 'https://shop.example.com', dataset: [{ name: 'a', vars: { x: '1' } }],
      steps: [{ action: 'goto', target: '/', expected: '404' }, { action: 'assertText', target: 'h1', expected: 'Hi', exact: true }],
      viewports: [{ name: 'tablet', width: 768, height: 1024 }], maskSelectors: [':is(.a, .b)', '#c'], diffThresholdPct: 1.5, maxDiffPixels: 0,
      maxRetries: 2, scheduleIntervalMin: 30, webhookUrl: 'https://hooks.example.com/x', webhookFormat: 'slack' as const,
    };
    render(<SuiteBuilderModal open editingSuite={suite as unknown as SuiteItem} defaultBaseUrl="" onClose={vi.fn()} onSaved={vi.fn()} />);
    fireEvent.submit(screen.getByRole('button', { name: /Save Changes/i }).closest('form')!);
    const { id, ...fields } = suite;
    await waitFor(() => expect(updateSpy).toHaveBeenCalledWith(id, fields));
  });

  it('BaselinesView never lists the baselines of one suite under another', async () => {
    let answerB: (v: { baselines: [] }) => void = () => {};
    vi.spyOn(api, 'listBaselines').mockImplementation((id) =>
      id === 's1'
        ? Promise.resolve({ baselines: [{ shardKey: 'default__desktop', s3Key: '', url: '', width: 1, height: 1, currentVersion: 1, updatedAt: '', versions: [] }] })
        : new Promise((resolve) => (answerB = resolve)),
    );
    const suites = [{ id: 's1', name: 'A' }, { id: 's2', name: 'B' }] as SuiteItem[];
    render(<BaselinesView suites={suites} userRole="reviewer" onUpdated={vi.fn()} />);
    expect(await screen.findByText('default__desktop')).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText('Select suite for baselines'), { target: { value: 's2' } });
    expect(screen.queryByText('default__desktop')).not.toBeInTheDocument();
    answerB({ baselines: [] });
    expect(await screen.findByText(/No baselines recorded/)).toBeInTheDocument();
  });

  it('views say that loading failed instead of looking empty', async () => {
    const suites = [{ id: 's1', name: 'Checkout' } as SuiteItem];
    vi.spyOn(api, 'listBaselines').mockRejectedValue(new Error('storage is down'));
    const { unmount } = render(<BaselinesView suites={suites} userRole="reviewer" onUpdated={vi.fn()} />);
    expect(await screen.findByRole('alert')).toHaveTextContent('storage is down');
    expect(screen.queryByText(/No baselines recorded/)).not.toBeInTheDocument();
    unmount();

    vi.spyOn(api, 'getSuiteAnalytics').mockRejectedValue(new Error('database is down'));
    render(<AnalyticsView suites={suites} />);
    expect(await screen.findByRole('alert')).toHaveTextContent('database is down');
  });

  it('AnalyticsView shows the newest run first and the details of the bar the user picks', async () => {
    const pt = { totalJobs: 4, flakyJobs: 0, createdAt: '2026-12-26T10:00:00Z' };
    vi.spyOn(api, 'getSuiteAnalytics').mockResolvedValue({
      suiteId: 's1',
      trend: [
        { ...pt, runId: 'bbbbbbbb-2', status: 'failed', passRatePct: 50, visualDiffs: 2, gitBranch: 'feat/x' },
        { ...pt, runId: 'aaaaaaaa-1', status: 'passed', passRatePct: 100, visualDiffs: 0, gitBranch: 'main' },
      ],
      shards: [],
    });
    render(<AnalyticsView suites={[{ id: 's1', name: 'Checkout' } as SuiteItem]} />);
    const bars = await screen.findAllByRole('button', { name: /^Run / });
    expect(bars.map((b) => b.getAttribute('aria-label'))).toEqual(['Run aaaaaaaa: passed, 100% passed', 'Run bbbbbbbb: failed, 50% passed']);
    expect(screen.getByText(/run bbbbbbbb · feat\/x · 4 shards · 2 visual diffs/)).toBeInTheDocument();
    fireEvent.click(bars[0]!);
    expect(screen.getByText(/run aaaaaaaa · main/)).toBeInTheDocument();
  });

  it('QueueBar gives no number until a shard is done, then the share that is', () => {
    const { rerender } = render(<QueueBar status="queued" done={0} total={4} />);
    expect(screen.getByRole('progressbar')).not.toHaveAttribute('aria-valuenow');
    rerender(<QueueBar status="running" done={3} total={4} />);
    expect(screen.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '3');
    expect(screen.getByText('3/4 shards done')).toBeInTheDocument();
  });

  it('CopyButton says "Copied" only when the clipboard took the text', async () => {
    const writeText = vi.spyOn(navigator.clipboard, 'writeText').mockRejectedValueOnce(new Error('denied')).mockResolvedValue();
    render(<CopyButton text="swci_1" label="Copy token" />);
    fireEvent.click(screen.getByRole('button', { name: 'Copy token' }));
    await waitFor(() => expect(writeText).toHaveBeenCalledTimes(1));
    expect(screen.queryByText('Copied')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Copy token' }));
    expect(await screen.findByText('Copied')).toBeInTheDocument();
    expect(writeText).toHaveBeenLastCalledWith('swci_1');
  });

  it('formatDiffPct does not round a real difference down to zero', () => {
    expect([0, 0.0049, 0.01, 4.256].map(formatDiffPct)).toEqual(['0.00%', '<0.01%', '0.01%', '4.26%']);
  });
});
