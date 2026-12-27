'use client';

import { useCallback, useEffect, useState } from 'react';
import { Check, Copy, GitBranch, KeyRound, X } from 'lucide-react';
import { API_BASE, api, type CiTokenItem, type SuiteItem } from '@/lib/api';
import { buildWorkflow } from '@/lib/ciSnippet';

interface Props {
  suite: SuiteItem;
  canManageTokens: boolean;
  onClose: () => void;
}

function CopyButton({ text, label }: { text: string; label: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <button
      type="button"
      onClick={() =>
        void navigator.clipboard.writeText(text).then(() => {
          setCopied(true);
          setTimeout(() => setCopied(false), 1800);
        })
      }
      className="inline-flex shrink-0 items-center gap-1.5 rounded-lg bg-sky-500 px-3.5 py-2 text-xs font-semibold text-slate-950 hover:bg-sky-400"
    >
      {copied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
      {copied ? 'Copied' : label}
    </button>
  );
}

export function CiSnippetModal({ suite, canManageTokens, onClose }: Props) {
  const [tokens, setTokens] = useState<CiTokenItem[]>([]);
  const [name, setName] = useState('GitHub Actions');
  const [newToken, setNewToken] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const attempt = useCallback(async (action: () => Promise<void>) => {
    setBusy(true);
    setError(null);
    try {
      await action();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'The request failed');
    } finally {
      setBusy(false);
    }
  }, []);
  const load = useCallback(async () => setTokens((await api.listCiTokens(suite.id)).tokens), [suite.id]);

  useEffect(() => {
    if (canManageTokens) void attempt(load);
  }, [canManageTokens, attempt, load]);

  const create = () =>
    attempt(async () => {
      setNewToken((await api.createCiToken(suite.id, name)).token);
      await load();
    });
  const revoke = (id: string) =>
    attempt(async () => {
      await api.revokeCiToken(suite.id, id);
      await load();
    });

  const snippet = buildWorkflow(API_BASE);

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4 backdrop-blur-xs">
      <div
        role="dialog"
        aria-modal="true"
        aria-label="CI integration"
        className="max-h-[92vh] w-full max-w-3xl space-y-5 overflow-y-auto rounded-2xl border border-slate-800 bg-slate-950 p-6"
      >
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-2 font-semibold text-white">
            <GitBranch className="h-4 w-4 text-sky-400" />
            Block merges on visual changes: {suite.name}
          </div>
          <button
            type="button"
            aria-label="Close CI integration"
            onClick={onClose}
            className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-white"
          >
            <X className="h-5 w-5" />
          </button>
        </div>

        <section className="space-y-2.5">
          <h3 className="flex items-center gap-1.5 text-sm font-semibold text-slate-200">
            <KeyRound className="h-3.5 w-3.5 text-sky-400" /> 1. Create a token for this suite
          </h3>
          {canManageTokens ? (
            <>
              <form
                className="flex gap-2"
                onSubmit={(e) => {
                  e.preventDefault();
                  void create();
                }}
              >
                <input
                  aria-label="Token name"
                  value={name}
                  maxLength={100}
                  onChange={(e) => setName(e.target.value)}
                  className="min-w-0 flex-1 rounded-lg border border-slate-700 bg-slate-900 px-3 py-2 text-xs text-white"
                />
                <button
                  type="submit"
                  disabled={busy || !name.trim()}
                  className="rounded-lg border border-slate-700 bg-slate-900 px-3.5 py-2 text-xs font-semibold text-slate-200 hover:bg-slate-800 disabled:opacity-40"
                >
                  Create token
                </button>
              </form>
              {newToken && (
                <div className="space-y-2 rounded-xl border border-emerald-500/40 bg-emerald-950/30 p-3">
                  <p className="text-xs text-emerald-200">
                    Save this as the repository secret <code>SPECWATCH_TOKEN</code>. It is not shown again.
                  </p>
                  <div className="flex items-center gap-2">
                    <code data-testid="new-ci-token" className="min-w-0 flex-1 break-all font-mono text-xs text-white">
                      {newToken}
                    </code>
                    <CopyButton text={newToken} label="Copy token" />
                  </div>
                </div>
              )}
              {tokens.length > 0 && (
                <ul className="divide-y divide-slate-800 rounded-xl border border-slate-800">
                  {tokens.map((t) => (
                    <li key={t.id} className="flex items-center justify-between gap-3 px-3 py-2 text-xs">
                      <span className="min-w-0 truncate text-slate-200">{t.name}</span>
                      <span className="ml-auto shrink-0 text-slate-400">
                        {t.lastUsedAt ? `last used ${new Date(t.lastUsedAt).toLocaleString()}` : 'never used'}
                      </span>
                      <button
                        type="button"
                        disabled={busy}
                        aria-label={`Revoke ${t.name}`}
                        onClick={() => void revoke(t.id)}
                        className="shrink-0 font-semibold text-rose-300 hover:text-rose-200 disabled:opacity-40"
                      >
                        Revoke
                      </button>
                    </li>
                  ))}
                </ul>
              )}
            </>
          ) : (
            <p className="text-xs text-slate-400">Ask an admin for a CI token of this suite.</p>
          )}
          {error && (
            <p role="alert" className="text-xs text-rose-300">
              {error}
            </p>
          )}
        </section>

        <section className="space-y-2.5">
          <div className="flex items-center justify-between gap-3">
            <h3 className="text-sm font-semibold text-slate-200">2. Add the workflow</h3>
            <CopyButton text={snippet} label="Copy workflow" />
          </div>
          <p className="text-xs text-slate-400">
            The job waits for the run and fails until every shard has passed. After a reviewer approves the
            changes, re-run it.
          </p>
          <pre className="overflow-x-auto rounded-xl border border-slate-800 bg-slate-900 p-4 font-mono text-xs text-emerald-300">
            {snippet}
          </pre>
        </section>
      </div>
    </div>
  );
}
