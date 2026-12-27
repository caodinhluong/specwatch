'use client';

import { useCallback, useEffect, useState } from 'react';
import { Check, Copy, KeyRound, UserPlus, Users } from 'lucide-react';
import { ROLE_RANK, api, type AccountItem, type UserRole } from '@/lib/api';

const ROLES = Object.keys(ROLE_RANK) as UserRole[];

const STATUS_CLS: Record<AccountItem['status'], string> = {
  active: 'border-emerald-500/40 text-emerald-300',
  invited: 'border-amber-500/40 text-amber-300',
  disabled: 'border-slate-600 text-slate-400',
};

interface Props {
  currentUserId: string;
  /** The signed-in owner has changed their own account. */
  onSelfChanged: () => void;
}

export function TeamView({ currentUserId, onSelfChanged }: Props) {
  const [users, setUsers] = useState<AccountItem[]>([]);
  const [email, setEmail] = useState('');
  const [name, setName] = useState('');
  const [role, setRole] = useState<UserRole>('viewer');
  const [link, setLink] = useState<{ email: string; url: string; expiresAt: string } | null>(null);
  const [copied, setCopied] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const attempt = useCallback(async (action: () => Promise<void>) => {
    setBusy(true);
    setError(null);
    try {
      await action();
      setUsers((await api.listUsers()).users);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'The request failed');
    } finally {
      setBusy(false);
    }
  }, []);

  useEffect(() => {
    void attempt(async () => {});
  }, [attempt]);

  const update = (id: string, change: { role?: UserRole; disabled?: boolean }) =>
    attempt(async () => {
      await api.updateUser(id, change);
      if (id === currentUserId) onSelfChanged();
    });

  // The token sits behind the "#", which browsers do not send to any server.
  const showLink = (forEmail: string, l: { token: string; expiresAt: string }) => {
    setCopied(false);
    setLink({ email: forEmail, url: `${window.location.origin}/#setup=${l.token}`, expiresAt: l.expiresAt });
  };

  const invite = () =>
    attempt(async () => {
      const res = await api.inviteUser({ email, name, role });
      showLink(res.user.email, res.passwordLink);
      setEmail('');
      setName('');
      setRole('viewer');
    });

  const input = 'min-w-0 rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-white';

  return (
    <div className="space-y-5">
      <section className="space-y-3 rounded-xl border border-slate-800 bg-slate-900/60 p-5">
        <h2 className="flex items-center gap-2 text-sm font-semibold text-white">
          <UserPlus className="h-4 w-4 text-sky-400" /> Invite a colleague
        </h2>
        <form
          className="flex flex-wrap gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            void invite();
          }}
        >
          <input aria-label="Email" type="email" required placeholder="name@company.com" value={email} onChange={(e) => setEmail(e.target.value)} className={`${input} flex-1 basis-52`} />
          <input aria-label="Full name" required minLength={2} maxLength={100} placeholder="Full name" value={name} onChange={(e) => setName(e.target.value)} className={`${input} flex-1 basis-40`} />
          <select aria-label="Role" value={role} onChange={(e) => setRole(e.target.value as UserRole)} className={input}>
            {ROLES.map((r) => (
              <option key={r}>{r}</option>
            ))}
          </select>
          <button type="submit" disabled={busy} className="rounded-lg bg-sky-500 px-3.5 py-2 text-xs font-semibold text-slate-950 hover:bg-sky-400 disabled:opacity-40">
            Create invitation
          </button>
        </form>
        {link && (
          <div className="space-y-2 rounded-xl border border-emerald-500/40 bg-emerald-950/30 p-3">
            <p className="text-xs text-emerald-200">
              Send this link to {link.email}. It lets them choose a password, works once and expires on{' '}
              {new Date(link.expiresAt).toLocaleString()}. It is not shown again.
            </p>
            <div className="flex flex-wrap items-center gap-2">
              <code data-testid="password-link" className="min-w-0 flex-1 break-all font-mono text-xs text-white">
                {link.url}
              </code>
              <button
                type="button"
                onClick={() => void navigator.clipboard.writeText(link.url).then(() => setCopied(true))}
                className="inline-flex shrink-0 items-center gap-1.5 rounded-lg bg-sky-500 px-3 py-1.5 text-xs font-semibold text-slate-950 hover:bg-sky-400"
              >
                {copied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
                {copied ? 'Copied' : 'Copy link'}
              </button>
            </div>
          </div>
        )}
        {error && (
          <p role="alert" className="text-xs text-rose-300">
            {error}
          </p>
        )}
      </section>

      <section className="overflow-x-auto rounded-xl border border-slate-800 bg-slate-900/60">
        <h2 className="flex items-center gap-2 border-b border-slate-800 px-5 py-3 text-sm font-semibold text-white">
          <Users className="h-4 w-4 text-sky-400" /> Accounts ({users.length})
        </h2>
        <table className="w-full text-left text-xs">
          <thead className="text-slate-400">
            <tr>
              {['User', 'Role', 'Status', 'Last sign-in', ''].map((h) => (
                <th key={h} className="px-5 py-2 font-medium">
                  {h}
                </th>
              ))}
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-800">
            {users.map((u) => (
              <tr key={u.id}>
                <td className="px-5 py-2.5">
                  <div className="font-medium text-slate-100">
                    {u.name}
                    {u.id === currentUserId && <span className="text-slate-400"> (you)</span>}
                  </div>
                  <div className="font-mono text-[11px] text-slate-400">{u.email}</div>
                </td>
                <td className="px-5 py-2.5">
                  <select
                    aria-label={`Role of ${u.email}`}
                    value={u.role}
                    disabled={busy}
                    onChange={(e) => void update(u.id, { role: e.target.value as UserRole })}
                    className="rounded-lg border border-slate-700 bg-slate-950 px-2 py-1 text-slate-200 disabled:opacity-40"
                  >
                    {ROLES.map((r) => (
                      <option key={r}>{r}</option>
                    ))}
                  </select>
                </td>
                <td className="px-5 py-2.5">
                  <span className={`rounded-md border px-2 py-0.5 text-[11px] font-semibold ${STATUS_CLS[u.status]}`}>{u.status}</span>
                </td>
                <td className="whitespace-nowrap px-5 py-2.5 text-slate-400">
                  {u.lastLoginAt ? new Date(u.lastLoginAt).toLocaleString() : 'never'}
                </td>
                <td className="whitespace-nowrap px-5 py-2.5 text-right">
                  {u.status !== 'disabled' && (
                    <button
                      type="button"
                      disabled={busy}
                      aria-label={`New password link for ${u.email}`}
                      onClick={() => void attempt(async () => showLink(u.email, (await api.createPasswordLink(u.id)).passwordLink))}
                      className="mr-3 inline-flex items-center gap-1 text-slate-300 hover:text-white disabled:opacity-40"
                    >
                      <KeyRound className="h-3.5 w-3.5" /> Password link
                    </button>
                  )}
                  <button
                    type="button"
                    disabled={busy}
                    aria-label={`${u.status === 'disabled' ? 'Enable' : 'Disable'} ${u.email}`}
                    onClick={() => {
                      const disabled = u.status !== 'disabled';
                      if (disabled && !window.confirm(`Disable ${u.email}? They are signed out at once.`)) return;
                      void update(u.id, { disabled });
                    }}
                    className="font-semibold text-rose-300 hover:text-rose-200 disabled:opacity-40"
                  >
                    {u.status === 'disabled' ? 'Enable' : 'Disable'}
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </section>
    </div>
  );
}
