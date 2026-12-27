'use client';

import { useState } from 'react';
import { KeyRound, X } from 'lucide-react';
import { MIN_PASSWORD_LENGTH, api } from '@/lib/api';

export function PasswordModal({ onClose }: { onClose: () => void }) {
  const [current, setCurrent] = useState('');
  const [next, setNext] = useState('');
  const [busy, setBusy] = useState(false);
  const [done, setDone] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await api.changePassword(current, next);
      setDone(true);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'The password was not changed');
    } finally {
      setBusy(false);
    }
  };

  const input = 'mt-1 w-full rounded-lg border border-slate-700 bg-slate-900 px-3 py-2 text-sm text-white';

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4 backdrop-blur-xs">
      <div role="dialog" aria-modal="true" aria-label="Change password" className="w-full max-w-sm space-y-4 rounded-2xl border border-slate-800 bg-slate-950 p-6">
        <div className="flex items-center justify-between font-semibold text-white">
          <span className="flex items-center gap-2">
            <KeyRound className="h-4 w-4 text-sky-400" /> Change password
          </span>
          <button type="button" aria-label="Close" onClick={onClose} className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-white">
            <X className="h-5 w-5" />
          </button>
        </div>
        {done ? (
          <p role="status" className="text-sm text-emerald-300">
            Password changed. Your other browsers have been signed out.
          </p>
        ) : (
          <form onSubmit={(e) => void submit(e)} className="space-y-3 text-xs text-slate-400">
            <label className="block">
              Current password
              <input type="password" required autoComplete="current-password" value={current} onChange={(e) => setCurrent(e.target.value)} className={input} />
            </label>
            <label className="block">
              New password (at least {MIN_PASSWORD_LENGTH} characters)
              <input type="password" required minLength={MIN_PASSWORD_LENGTH} autoComplete="new-password" value={next} onChange={(e) => setNext(e.target.value)} className={input} />
            </label>
            {error && (
              <p role="alert" className="text-rose-300">
                {error}
              </p>
            )}
            <button type="submit" disabled={busy} className="w-full rounded-lg bg-sky-500 py-2 text-sm font-semibold text-slate-950 hover:bg-sky-400 disabled:opacity-40">
              {busy ? 'Saving...' : 'Change password'}
            </button>
          </form>
        )}
      </div>
    </div>
  );
}
