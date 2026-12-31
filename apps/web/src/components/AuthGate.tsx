'use client';

import { useEffect, useState } from 'react';
import { Lock, ScanEye, ShieldCheck, UserPlus } from 'lucide-react';
import { MIN_PASSWORD_LENGTH, api, tokenStore, type AuthUser, type UserRole } from '@/lib/api';

interface Props {
  onAuthenticated: (user: AuthUser) => void;
  /** Token of a one-time link: the visitor chooses a password instead of signing in. */
  setupToken?: string;
}

const DEMO_ACCOUNTS = [
  {
    label: 'Owner Demo',
    role: 'Full Admin, Builder & Delete',
    demoRole: 'owner',
    email: 'owner@specwatch.dev',
    badge: 'bg-emerald-500/15 text-emerald-300 border-emerald-500/30',
  },
  {
    label: 'QA Reviewer Demo',
    role: 'Run, Approve & Rollback',
    demoRole: 'reviewer',
    email: 'reviewer@specwatch.dev',
    badge: 'bg-sky-500/15 text-sky-300 border-sky-500/30',
  },
  {
    label: 'Viewer Demo',
    role: 'Read-Only RBAC Guard',
    demoRole: 'viewer',
    email: 'viewer@specwatch.dev',
    badge: 'bg-slate-700/60 text-slate-300 border-slate-600',
  },
] as const satisfies ReadonlyArray<{ label: string; role: string; demoRole: UserRole; email: string; badge: string }>;

export function AuthGate({ onAuthenticated, setupToken }: Props) {
  const [tab, setMode] = useState<'login' | 'register'>('login');
  const mode = setupToken ? 'setup' : tab;
  const [name, setName] = useState('');
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  // What the server offers: demo sign-in and self-registration are both off unless it says otherwise.
  const [demoMode, setDemoMode] = useState(false);
  const [signupEnabled, setSignupEnabled] = useState(false);

  useEffect(() => {
    let cancelled = false;
    api
      .health()
      .then((h) => {
        if (cancelled) return;
        setDemoMode(h.demoMode === true);
        setSignupEnabled(h.signupEnabled === true);
      })
      .catch(() => {
        // Unreachable API: keep both off; the sign-in attempt will show the error.
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const authenticate = async (
    request: () => Promise<{ user: AuthUser; accessToken: string; refreshToken: string }>,
    fallbackError: string,
  ) => {
    setBusy(true);
    setError(null);
    try {
      const res = await request();
      tokenStore.set(res.accessToken, res.refreshToken);
      onAuthenticated(res.user);
    } catch (err) {
      setError(err instanceof Error ? err.message : fallbackError);
    } finally {
      setBusy(false);
    }
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (setupToken) {
      await authenticate(() => api.setPassword(setupToken, password), 'The password was not saved');
      return;
    }
    if (mode === 'login' || !signupEnabled) {
      await authenticate(() => api.login({ email, password }), 'Login failed');
      return;
    }
    await authenticate(() => api.register({ name: name.trim(), email, password }), 'Registration failed');
  };

  return (
    <div className="min-h-screen bg-slate-950 text-slate-100 flex items-center justify-center p-5">
      <div className="w-full max-w-md space-y-6">
        <div className="text-center space-y-2">
          <div className="mx-auto flex h-12 w-12 items-center justify-center rounded-2xl border border-sky-500/40 bg-sky-500/15 text-sky-400">
            <ScanEye className="h-6 w-6" />
          </div>
          <h1 className="text-2xl font-bold tracking-tight text-white">SpecWatch</h1>
          <p className="text-xs text-slate-400">
            Distributed Playwright · Dynamic Masking · Live NATS SSE · RBAC
          </p>
        </div>

        <div className="rounded-2xl border border-slate-800 bg-slate-900/70 p-6 space-y-5 shadow-2xl">
          {setupToken && (
            <div className="space-y-1">
              <h2 className="text-sm font-semibold text-white">Choose your password</h2>
              <p className="text-xs text-slate-400">
                At least {MIN_PASSWORD_LENGTH} characters. You are signed in right after.
              </p>
            </div>
          )}
          {signupEnabled && !setupToken && (
          <div className="grid grid-cols-2 rounded-xl border border-slate-800 bg-slate-950 p-1">
            <button
              type="button"
              onClick={() => setMode('login')}
              className={`rounded-lg py-2 text-xs font-semibold ${
                mode === 'login' ? 'bg-slate-800 text-white' : 'text-slate-400 hover:text-slate-200'
              }`}
            >
              Sign In
            </button>
            <button
              type="button"
              onClick={() => setMode('register')}
              className={`rounded-lg py-2 text-xs font-semibold ${
                mode === 'register'
                  ? 'bg-slate-800 text-white'
                  : 'text-slate-400 hover:text-slate-200'
              }`}
            >
              Register
            </button>
          </div>
          )}

          <form onSubmit={(e) => void handleSubmit(e)} className="space-y-3.5">
            {mode === 'register' && signupEnabled && (
              <div>
                <label className="block text-xs text-slate-400 mb-1">Full Name</label>
                <input
                  type="text"
                  required
                  minLength={2}
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder="Minh Nguyen"
                  className="w-full rounded-xl border border-slate-700 bg-slate-950 px-3.5 py-2.5 text-sm text-white focus:border-sky-500 focus:outline-none"
                />
              </div>
            )}

            {!setupToken && (
            <div>
              <label htmlFor="auth-email" className="block text-xs text-slate-400 mb-1">Email</label>
              <input
                id="auth-email"
                type="email"
                required
                autoComplete="username"
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                className="w-full rounded-xl border border-slate-700 bg-slate-950 px-3.5 py-2.5 text-sm text-white focus:border-sky-500 focus:outline-none"
              />
            </div>
            )}

            <div>
              <label htmlFor="auth-password" className="block text-xs text-slate-400 mb-1">Password</label>
              <input
                id="auth-password"
                type="password"
                required
                minLength={mode === 'login' ? 1 : MIN_PASSWORD_LENGTH}
                autoComplete={mode === 'login' ? 'current-password' : 'new-password'}
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                className="w-full rounded-xl border border-slate-700 bg-slate-950 px-3.5 py-2.5 text-sm text-white focus:border-sky-500 focus:outline-none"
              />
            </div>

            {error && (
              <div
                role="alert"
                className="rounded-lg border border-rose-500/40 bg-rose-950/40 px-3 py-2 text-xs text-rose-200"
              >
                {error}
              </div>
            )}

            {setupToken && (
              // Clearing the "#setup=" part is enough: the page listens to it.
              <a href="#" className="block text-center text-xs text-slate-400 hover:text-slate-200">
                I already have a password
              </a>
            )}

            <button
              type="submit"
              disabled={busy}
              className="w-full inline-flex items-center justify-center gap-2 rounded-xl bg-sky-500 py-2.5 text-sm font-semibold text-slate-950 hover:bg-sky-400 disabled:opacity-50"
            >
              {mode === 'login' ? <Lock className="h-4 w-4" /> : <UserPlus className="h-4 w-4" />}
              {busy ? 'Authenticating...' : mode === 'login' ? 'Sign In' : mode === 'setup' ? 'Save and sign in' : 'Create Account'}
            </button>
          </form>

          {demoMode && !setupToken && (
          <div className="border-t border-slate-800 pt-4 space-y-2.5" data-testid="demo-accounts">
            <div className="flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wider text-slate-400">
              <ShieldCheck className="h-3.5 w-3.5 text-sky-400" />
              1-Click Seeded RBAC Demo Accounts
            </div>
            <p className="text-[11px] text-amber-300/90">
              Demo mode is on (AUTO_SEED=true): anyone who can reach this server can sign in. Do not expose it.
            </p>
            <div className="space-y-2">
              {DEMO_ACCOUNTS.map((acc) => (
                <button
                  key={acc.email}
                  type="button"
                  disabled={busy}
                  onClick={() => void authenticate(() => api.demoLogin(acc.demoRole), 'Demo login failed')}
                  className="flex w-full items-center justify-between rounded-xl border border-slate-800 bg-slate-950/80 px-3.5 py-2.5 text-left hover:border-slate-700 hover:bg-slate-900 disabled:opacity-50"
                >
                  <div>
                    <div className="text-xs font-semibold text-white">{acc.label}</div>
                    <div className="font-mono text-[11px] text-slate-400">{acc.email}</div>
                  </div>
                  <span className={`rounded-md border px-2 py-0.5 text-[10px] font-semibold ${acc.badge}`}>
                    {acc.role}
                  </span>
                </button>
              ))}
            </div>
          </div>
          )}
        </div>
      </div>
    </div>
  );
}
