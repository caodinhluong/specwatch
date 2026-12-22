'use client';

import { useState } from 'react';
import { Check, Copy, GitBranch, X } from 'lucide-react';
import { API_BASE } from '@/lib/api';

interface Props {
  open: boolean;
  suiteSlug: string;
  onClose: () => void;
}

export function CiSnippetModal({ open, suiteSlug, onClose }: Props) {
  const [copied, setCopied] = useState(false);
  if (!open) return null;

  const snippet = `# .github/workflows/visual-regression.yml
- name: Trigger SpecWatch Data-Driven Matrix
  env:
    SPECWATCH_URL: "${API_BASE}"
    SPECWATCH_SECRET: \${{ secrets.SPECWATCH_HMAC_SECRET }}
  run: |
    PAYLOAD='{"suiteSlug":"${suiteSlug}","gitSha":"'"$GITHUB_SHA"'","gitBranch":"'"$GITHUB_REF_NAME"'"}'
    SIG="sha256=$(printf '%s' "$PAYLOAD" | openssl dgst -sha256 -hmac "$SPECWATCH_SECRET" | awk '{print $2}')"
    curl -sS -X POST "$SPECWATCH_URL/v1/webhooks/ci" \\
      -H "Content-Type: application/json" \\
      -H "X-SpecWatch-Signature-256: $SIG" \\
      -d "$PAYLOAD"`;

  const handleCopy = async () => {
    await navigator.clipboard.writeText(snippet);
    setCopied(true);
    setTimeout(() => setCopied(false), 1800);
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4 backdrop-blur-xs">
      <div className="w-full max-w-2xl rounded-2xl border border-slate-800 bg-slate-950 p-6 space-y-4">
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-2 text-white font-semibold">
            <GitBranch className="h-4 w-4 text-sky-400" />
            GitHub Actions HMAC Webhook Trigger
          </div>
          <button
            type="button"
            onClick={onClose}
            className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-white"
          >
            <X className="h-5 w-5" />
          </button>
        </div>
        <p className="text-xs text-slate-400">
          Signs the matrix run request with HMAC-SHA256 verified by the Go Control Plane at{' '}
          <code className="text-sky-300">POST /v1/webhooks/ci</code>.
        </p>
        <pre className="overflow-x-auto rounded-xl border border-slate-800 bg-slate-900 p-4 font-mono text-xs text-emerald-300">
          {snippet}
        </pre>
        <div className="flex justify-end">
          <button
            type="button"
            onClick={() => void handleCopy()}
            className="inline-flex items-center gap-1.5 rounded-lg bg-sky-500 px-3.5 py-2 text-xs font-semibold text-slate-950 hover:bg-sky-400"
          >
            {copied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
            {copied ? 'Copied' : 'Copy Workflow Step'}
          </button>
        </div>
      </div>
    </div>
  );
}
