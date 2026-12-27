'use client';

import { useCallback, useEffect, useState } from 'react';
import { Cpu, History, RefreshCw, Send, Webhook } from 'lucide-react';
import {
  api,
  canRole,
  type AuditLogItem,
  type SuiteItem,
  type UserRole,
  type WebhookDeliveryItem,
  type WorkerHeartbeatItem,
} from '@/lib/api';

interface Props {
  suites: SuiteItem[];
  userRole?: UserRole;
}

export function FleetWebhooksView({ suites, userRole }: Props) {
  const [workers, setWorkers] = useState<WorkerHeartbeatItem[]>([]);
  const [suiteId, setSuiteId] = useState(suites[0]?.id || '');
  const [deliveries, setDeliveries] = useState<WebhookDeliveryItem[]>([]);
  const [logs, setLogs] = useState<AuditLogItem[]>([]);
  const [notice, setNotice] = useState<string | null>(null);
  const [testing, setTesting] = useState(false);

  const canAdmin = canRole(userRole, 'admin');

  useEffect(() => {
    if (!suiteId && suites[0]) setSuiteId(suites[0].id);
  }, [suites, suiteId]);

  const loadAll = useCallback(async () => {
    try {
      // The audit trail lists every operator's e-mail address, so the API only serves it to admins.
      const [wRes, lRes] = await Promise.all([
        api.listWorkers(),
        canAdmin ? api.listAuditLogs() : Promise.resolve({ logs: [] as AuditLogItem[] }),
      ]);
      setWorkers(wRes.workers);
      setLogs(lRes.logs);
      if (suiteId) {
        const dRes = await api.listWebhookDeliveries(suiteId);
        setDeliveries(dRes.deliveries);
      }
    } catch (err) {
      setNotice(err instanceof Error ? err.message : 'Worker and webhook data could not be loaded');
    }
  }, [suiteId, canAdmin]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const handleTestPing = async () => {
    if (!suiteId || !canAdmin) return;
    setTesting(true);
    setNotice(null);
    try {
      const res = await api.testWebhook(suiteId);
      setNotice(
        res.status === 'delivered'
          ? `HMAC-SHA256 test webhook delivered (HTTP ${res.httpStatus}, ${res.latencyMs}ms).`
          : `Test webhook failed: ${res.error}`,
      );
      await loadAll();
    } catch (err) {
      setNotice(err instanceof Error ? err.message : 'Test webhook error');
    } finally {
      setTesting(false);
    }
  };

  return (
    <div className="space-y-5">
      {notice && (
        <div className="rounded-xl border border-sky-500/30 bg-sky-950/30 px-4 py-2.5 text-xs text-sky-200">
          {notice}
        </div>
      )}

      {/* Playwright Worker Fleet */}
      <div className="rounded-xl border border-slate-800 bg-slate-900/60 p-5 space-y-4">
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-2 text-sm font-semibold text-white">
            <Cpu className="h-4 w-4 text-emerald-400" />
            Live Playwright Chromium Worker Fleet ({workers.filter((w) => w.online).length} online)
          </div>
          <button
            type="button"
            onClick={() => void loadAll()}
            className="inline-flex items-center gap-1 rounded-lg border border-slate-700 px-2.5 py-1 text-xs text-slate-300 hover:bg-slate-800"
          >
            <RefreshCw className="h-3 w-3" /> Refresh
          </button>
        </div>

        {workers.length === 0 ? (
          <p className="text-xs text-slate-500">
            No worker heartbeats received yet. Start a Playwright worker to see live nodes.
          </p>
        ) : (
          <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-3">
            {workers.map((w) => (
              <div
                key={w.workerId}
                data-testid={`worker-card-${w.workerId}`}
                className="rounded-xl border border-slate-800 bg-slate-950/70 p-4 space-y-2"
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="font-mono text-xs font-semibold text-white truncate">
                    {w.workerId}
                  </span>
                  <span
                    className={`rounded-full px-2 py-0.5 font-mono text-[10px] font-semibold ${
                      w.online
                        ? 'bg-emerald-500/15 text-emerald-300 border border-emerald-500/30'
                        : 'bg-slate-800 text-slate-400'
                    }`}
                  >
                    {w.online ? 'ONLINE' : 'STALE'}
                  </span>
                </div>
                <div className="font-mono text-[11px] text-slate-400 space-y-0.5">
                  <div>Chromium: {w.chromiumVersion || 'headless'}</div>
                  <div>
                    Active slots: {w.inFlight} / {w.concurrency} · Done: {w.completedJobs}
                  </div>
                  <div className="text-slate-500">
                    Seen: {new Date(w.lastSeenAt).toLocaleTimeString()}
                  </div>
                </div>
              </div>
            ))}
          </div>
        )}
      </div>

      {/* Outgoing Webhook Deliveries + Audit Logs */}
      <div className="grid grid-cols-1 lg:grid-cols-12 gap-5">
        <div className="lg:col-span-7 rounded-xl border border-slate-800 bg-slate-900/60 overflow-hidden">
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-800 px-4 py-3">
            <div className="flex items-center gap-2 text-sm font-semibold text-white">
              <Webhook className="h-4 w-4 text-sky-400" />
              Outgoing HMAC Webhook Deliveries
            </div>
            <div className="flex items-center gap-2">
              <select
                value={suiteId}
                onChange={(e) => setSuiteId(e.target.value)}
                className="rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1 text-xs text-white"
              >
                {suites.map((s) => (
                  <option key={s.id} value={s.id}>
                    {s.name}
                  </option>
                ))}
              </select>
              {canAdmin && (
                <button
                  type="button"
                  disabled={testing}
                  onClick={() => void handleTestPing()}
                  className="inline-flex items-center gap-1 rounded-lg bg-sky-500/20 border border-sky-500/40 px-2.5 py-1 text-xs font-semibold text-sky-200 hover:bg-sky-500/30 disabled:opacity-40"
                >
                  <Send className="h-3 w-3" /> Test Ping
                </button>
              )}
            </div>
          </div>

          <div className="divide-y divide-slate-800/80 max-h-72 overflow-y-auto">
            {deliveries.length === 0 ? (
              <div className="p-6 text-center text-xs text-slate-500">
                No outgoing webhook deliveries yet. Edit a suite to attach a Slack/Discord/JSON URL.
              </div>
            ) : (
              deliveries.map((d) => (
                <div key={d.id} className="flex items-center justify-between gap-3 px-4 py-2.5 text-xs">
                  <div className="min-w-0">
                    <div className="font-mono text-slate-200">{d.eventType} ({d.format})</div>
                    <div className="truncate text-[11px] text-slate-500">{d.targetUrl}</div>
                  </div>
                  <div className="shrink-0 font-mono text-right">
                    <span
                      className={`rounded px-1.5 py-0.5 text-[10px] font-semibold ${
                        d.status === 'delivered'
                          ? 'bg-emerald-500/15 text-emerald-300'
                          : 'bg-rose-500/15 text-rose-300'
                      }`}
                    >
                      {d.status} ({d.httpStatus || 'ERR'})
                    </span>
                    <div className="text-[10px] text-slate-500 mt-0.5">{d.latencyMs}ms</div>
                  </div>
                </div>
              ))
            )}
          </div>
        </div>

        <div className="lg:col-span-5 rounded-xl border border-slate-800 bg-slate-900/60 overflow-hidden">
          <div className="border-b border-slate-800 px-4 py-3 flex items-center gap-2 text-sm font-semibold text-white">
            <History className="h-4 w-4 text-violet-400" />
            Governance Audit Trail ({logs.length})
          </div>
          <div className="divide-y divide-slate-800/80 max-h-72 overflow-y-auto">
            {logs.length === 0 ? (
              <div className="p-6 text-center text-xs text-slate-500">No audit events yet.</div>
            ) : (
              logs.map((l) => (
                <div key={l.id} className="px-4 py-2.5 text-xs">
                  <div className="flex items-center justify-between">
                    <span className="font-mono font-semibold text-emerald-300">{l.action}</span>
                    <span className="text-[10px] text-slate-500">
                      {new Date(l.createdAt).toLocaleTimeString()}
                    </span>
                  </div>
                  <div className="text-[11px] text-slate-400">by {l.actorEmail}</div>
                </div>
              ))
            )}
          </div>
        </div>
      </div>
    </div>
  );
}
