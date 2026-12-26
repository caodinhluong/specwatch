// @vitest-environment happy-dom
import '@testing-library/jest-dom/vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { AuthGate } from '@/components/AuthGate';
import { VisualDiffViewer } from '@/components/VisualDiffViewer';
import { SuiteBuilderModal } from '@/components/SuiteBuilderModal';
import { BaselinesView } from '@/components/BaselinesView';
import { api, tokenStore } from '@/lib/api';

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

  it('VisualDiffViewer switches across Split Slider & Onion Skin, displays Web Vitals/Masks/Flaky, and enforces RBAC on Approve', async () => {
    const approveSpy = vi.spyOn(api, 'approveBaseline').mockResolvedValue({
      approved: true,
      baselineS3Key: 'baselines/s1/pro__desktop.png',
      version: 2,
    });
    const onApproved = vi.fn();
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
      errorMessage: '',
      workerId: 'worker-1',
    };

    const { rerender, container } = render(
      <VisualDiffViewer job={job} userRole="reviewer" onClose={vi.fn()} onApproved={onApproved} />,
    );

    // Images are loaded through the signed URLs the API handed out, never from a guessable key.
    const srcs = Array.from(container.querySelectorAll('img')).map((img) => img.getAttribute('src') || '');
    expect(srcs.length).toBeGreaterThan(0);
    for (const src of srcs) {
      expect(src).toContain('/v1/artifacts/');
      expect(src).toMatch(/[?&]sig=[a-c]{2}$/);
    }

    expect(screen.getByText(/FLAKY \(passed on retry\)/i)).toBeInTheDocument();
    expect(screen.getByText(/Load: 260ms/i)).toBeInTheDocument();
    expect(screen.getByText(/Masks \(1\)/i)).toBeInTheDocument();

    // Switch to Onion Skin mode
    fireEvent.click(screen.getByRole('button', { name: /Onion Skin/i }));
    expect(screen.getByLabelText('Onion skin opacity')).toBeInTheDocument();

    // Reviewer clicks Approve as New Baseline
    fireEvent.click(screen.getByRole('button', { name: /Approve as New Baseline/i }));
    await waitFor(() => expect(approveSpy).toHaveBeenCalledWith('job-1', 'Approved via Visual Diff Inspector'));
    expect(onApproved).toHaveBeenCalledTimes(1);

    // Viewer role has Approve disabled
    rerender(<VisualDiffViewer job={job} userRole="viewer" onClose={vi.fn()} onApproved={onApproved} />);
    expect(screen.getByRole('button', { name: /Approve as New Baseline/i })).toBeDisabled();

    // A job whose functional steps failed is not offered for approval at all, whatever its pixel diff.
    rerender(
      <VisualDiffViewer job={{ ...job, status: 'failed' }} userRole="owner" onClose={vi.fn()} onApproved={onApproved} />,
    );
    expect(screen.queryByRole('button', { name: /Approve as New Baseline/i })).not.toBeInTheDocument();
    expect(screen.getByText(/cannot become a baseline/i)).toBeInTheDocument();

    // A refusal from the server is shown instead of being swallowed.
    approveSpy.mockRejectedValueOnce(new Error('only a visual_diff job can be approved'));
    rerender(<VisualDiffViewer job={job} userRole="reviewer" onClose={vi.fn()} onApproved={onApproved} />);
    fireEvent.click(screen.getByRole('button', { name: /Approve as New Baseline/i }));
    expect(await screen.findByRole('alert')).toHaveTextContent('only a visual_diff job can be approved');
    expect(onApproved).toHaveBeenCalledTimes(1);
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
            { id: 'v1', versionNum: 1, s3Key: 'baselines/s1/pro__desktop/v1.png', approvedBy: 'auto-bootstrap', note: 'Initial', createdAt: new Date().toISOString() },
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

    fireEvent.click(screen.getByRole('button', { name: /Rollback/i }));
    await waitFor(() => expect(rbSpy).toHaveBeenCalledWith('s1', 'pro__desktop', 1));
  });
});
