'use client';

import { useEffect, useState } from 'react';
import { Plus, Trash2, X } from 'lucide-react';
import {
  api,
  type DatasetRow,
  type StepDef,
  type SuiteItem,
  type ViewportDef,
  type WebhookFormat,
} from '@/lib/api';

interface Props {
  open: boolean;
  editingSuite: SuiteItem | null;
  defaultBaseUrl: string;
  onClose: () => void;
  onSaved: () => void;
}

const ACTIONS = [
  'goto',
  'assertVisible',
  'assertText',
  'assertUrl',
  'assertAttribute',
  'assertCount',
  'click',
  'fill',
  'selectOption',
  'hover',
  'press',
  'waitForSelector',
  'waitForTimeout',
  'injectCss',
  'screenshot',
];

const DEFAULT_STEPS: StepDef[] = [
  { action: 'goto', target: '{{baseUrl}}/demo-target?variant=stable&plan={{plan}}&coupon={{coupon}}' },
  { action: 'assertVisible', target: "[data-testid='plan-title']" },
  { action: 'assertText', target: "[data-testid='final-price']", expected: '{{expectedPrice}}' },
  { action: 'screenshot', target: 'final' },
];

const DEFAULT_ROWS: DatasetRow[] = [
  { name: 'Pro Plan', vars: { plan: 'pro', coupon: 'SAVE20', expectedPrice: '$39.20/mo' } },
];

const DEFAULT_VIEWPORTS: ViewportDef[] = [
  { name: 'desktop', width: 1280, height: 800 },
  { name: 'mobile', width: 390, height: 844 },
];

export function SuiteBuilderModal({
  open,
  editingSuite,
  defaultBaseUrl,
  onClose,
  onSaved,
}: Props) {
  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [targetBaseUrl, setTargetBaseUrl] = useState(defaultBaseUrl);
  const [diffThresholdPct, setDiffThresholdPct] = useState(0.5);
  const [maxRetries, setMaxRetries] = useState(1);
  const [scheduleIntervalMin, setScheduleIntervalMin] = useState(0);
  const [maskSelectorsText, setMaskSelectorsText] = useState("[data-testid='live-clock']");
  const [webhookUrl, setWebhookUrl] = useState('');
  const [webhookFormat, setWebhookFormat] = useState<WebhookFormat>('generic');
  const [steps, setSteps] = useState<StepDef[]>(DEFAULT_STEPS);
  const [rowsText, setRowsText] = useState(JSON.stringify(DEFAULT_ROWS, null, 2));
  const [viewports, setViewports] = useState<ViewportDef[]>(DEFAULT_VIEWPORTS);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (!open) return;
    setError(null);
    if (editingSuite) {
      setName(editingSuite.name);
      setDescription(editingSuite.description);
      setTargetBaseUrl(editingSuite.targetBaseUrl);
      setDiffThresholdPct(editingSuite.diffThresholdPct);
      setMaxRetries(editingSuite.maxRetries ?? 0);
      setScheduleIntervalMin(editingSuite.scheduleIntervalMin ?? 0);
      setMaskSelectorsText((editingSuite.maskSelectors || []).join(', '));
      setWebhookUrl(editingSuite.webhookUrl || '');
      setWebhookFormat(editingSuite.webhookFormat || 'generic');
      setSteps(editingSuite.steps.length ? editingSuite.steps : DEFAULT_STEPS);
      setRowsText(JSON.stringify(editingSuite.dataset, null, 2));
      setViewports(editingSuite.viewports.length ? editingSuite.viewports : DEFAULT_VIEWPORTS);
    } else {
      setName('');
      setDescription('Custom data-driven Playwright & visual regression suite');
      setTargetBaseUrl(defaultBaseUrl);
      setDiffThresholdPct(0.5);
      setMaxRetries(1);
      setScheduleIntervalMin(0);
      setMaskSelectorsText("[data-testid='live-clock']");
      setWebhookUrl('');
      setWebhookFormat('generic');
      setSteps(DEFAULT_STEPS);
      setRowsText(JSON.stringify(DEFAULT_ROWS, null, 2));
      setViewports(DEFAULT_VIEWPORTS);
    }
  }, [open, editingSuite, defaultBaseUrl]);

  if (!open) return null;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError(null);

    let parsedRows: DatasetRow[];
    try {
      parsedRows = JSON.parse(rowsText) as DatasetRow[];
      if (!Array.isArray(parsedRows)) throw new Error('Dataset must be a JSON array');
    } catch (err) {
      setError(`Invalid Dataset JSON: ${err instanceof Error ? err.message : 'parse error'}`);
      return;
    }

    const maskSelectors = maskSelectorsText
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);

    setBusy(true);
    try {
      const payload = {
        name: name.trim(),
        description: description.trim(),
        targetBaseUrl: targetBaseUrl.trim(),
        steps,
        dataset: parsedRows,
        viewports,
        maskSelectors,
        diffThresholdPct,
        maxRetries,
        scheduleIntervalMin,
        webhookUrl: webhookUrl.trim(),
        webhookFormat,
      };
      if (editingSuite) {
        await api.updateSuite(editingSuite.id, payload);
      } else {
        await api.createSuite(payload);
      }
      onSaved();
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to save suite');
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4 backdrop-blur-xs">
      <div className="flex max-h-[92vh] w-full max-w-4xl flex-col overflow-hidden rounded-2xl border border-slate-800 bg-slate-950 shadow-2xl">
        <div className="flex items-center justify-between border-b border-slate-800 px-6 py-4">
          <h2 className="text-base font-semibold text-white">
            {editingSuite ? `Edit Suite: ${editingSuite.name}` : 'Create Data-Driven Playwright Suite'}
          </h2>
          <button
            type="button"
            aria-label="Close builder"
            onClick={onClose}
            className="rounded-lg p-1.5 text-slate-400 hover:bg-slate-800 hover:text-white"
          >
            <X className="h-5 w-5" />
          </button>
        </div>

        <form onSubmit={(e) => void handleSubmit(e)} className="flex-1 overflow-y-auto p-6 space-y-5">
          {error && (
            <div
              role="alert"
              className="rounded-lg border border-rose-500/40 bg-rose-950/40 px-3.5 py-2.5 text-xs text-rose-200"
            >
              {error}
            </div>
          )}

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3.5">
            <div>
              <label className="block text-xs text-slate-400 mb-1">Suite Name</label>
              <input
                type="text"
                required
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="Checkout Visual Guard"
                className="w-full rounded-lg border border-slate-700 bg-slate-900 px-3 py-2 text-xs text-white"
              />
            </div>
            <div>
              <label className="block text-xs text-slate-400 mb-1">Target Base URL</label>
              <input
                type="url"
                required
                value={targetBaseUrl}
                onChange={(e) => setTargetBaseUrl(e.target.value)}
                className="w-full rounded-lg border border-slate-700 bg-slate-900 px-3 py-2 font-mono text-xs text-white"
              />
            </div>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-4 gap-3">
            <div>
              <label className="block text-xs text-slate-400 mb-1">Diff Threshold (%)</label>
              <input
                type="number"
                step="0.01"
                min="0.01"
                max="50"
                value={diffThresholdPct}
                onChange={(e) => setDiffThresholdPct(Number(e.target.value))}
                className="w-full rounded-lg border border-slate-700 bg-slate-900 px-3 py-2 font-mono text-xs text-white"
              />
            </div>
            <div>
              <label className="block text-xs text-slate-400 mb-1">Flake Auto-Retries (0-3)</label>
              <input
                type="number"
                min="0"
                max="3"
                value={maxRetries}
                onChange={(e) => setMaxRetries(Number(e.target.value))}
                className="w-full rounded-lg border border-slate-700 bg-slate-900 px-3 py-2 font-mono text-xs text-white"
              />
            </div>
            <div>
              <label className="block text-xs text-slate-400 mb-1">Cron Interval (min, 0=off)</label>
              <input
                type="number"
                min="0"
                max="1440"
                value={scheduleIntervalMin}
                onChange={(e) => setScheduleIntervalMin(Number(e.target.value))}
                className="w-full rounded-lg border border-slate-700 bg-slate-900 px-3 py-2 font-mono text-xs text-white"
              />
            </div>
            <div>
              <label className="block text-xs text-slate-400 mb-1">Webhook Format</label>
              <select
                value={webhookFormat}
                onChange={(e) => setWebhookFormat(e.target.value as WebhookFormat)}
                className="w-full rounded-lg border border-slate-700 bg-slate-900 px-2.5 py-2 text-xs text-white"
              >
                <option value="generic">Generic HMAC JSON</option>
                <option value="slack">Slack Block Kit</option>
                <option value="discord">Discord Embed</option>
              </select>
            </div>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3.5">
            <div>
              <label className="block text-xs text-slate-400 mb-1">
                Dynamic Mask Selectors (comma-separated CSS selectors)
              </label>
              <input
                type="text"
                value={maskSelectorsText}
                onChange={(e) => setMaskSelectorsText(e.target.value)}
                placeholder="[data-testid='live-clock'], .avatar"
                className="w-full rounded-lg border border-slate-700 bg-slate-900 px-3 py-2 font-mono text-xs text-sky-300"
              />
            </div>
            <div>
              <label className="block text-xs text-slate-400 mb-1">
                Alert Webhook URL (optional, fires on regression)
              </label>
              <input
                type="text"
                value={webhookUrl}
                onChange={(e) => setWebhookUrl(e.target.value)}
                placeholder="https://hooks.slack.com/services/..."
                className="w-full rounded-lg border border-slate-700 bg-slate-900 px-3 py-2 text-xs text-white"
              />
            </div>
          </div>

          {/* Steps Editor */}
          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <label className="text-xs font-semibold text-slate-300">
                Playwright Steps ({steps.length})
              </label>
              <button
                type="button"
                onClick={() => setSteps([...steps, { action: 'assertVisible', target: 'body' }])}
                className="inline-flex items-center gap-1 rounded-md border border-slate-700 bg-slate-900 px-2 py-1 text-[11px] text-sky-300 hover:bg-slate-800"
              >
                <Plus className="h-3 w-3" /> Add Step
              </button>
            </div>
            <div className="space-y-2">
              {steps.map((st, idx) => (
                <div key={idx} className="grid grid-cols-12 gap-2 items-center">
                  <select
                    value={st.action}
                    onChange={(e) => {
                      const next = [...steps];
                      next[idx] = { ...st, action: e.target.value };
                      setSteps(next);
                    }}
                    className="col-span-3 rounded-lg border border-slate-700 bg-slate-900 px-2 py-1.5 font-mono text-xs text-sky-300"
                  >
                    {ACTIONS.map((a) => (
                      <option key={a} value={a}>
                        {a}
                      </option>
                    ))}
                  </select>
                  <input
                    type="text"
                    value={st.target || ''}
                    onChange={(e) => {
                      const next = [...steps];
                      next[idx] = { ...st, target: e.target.value };
                      setSteps(next);
                    }}
                    placeholder="target URL or CSS selector"
                    className="col-span-5 rounded-lg border border-slate-700 bg-slate-900 px-2.5 py-1.5 font-mono text-xs text-white"
                  />
                  <input
                    type="text"
                    value={st.expected || st.value || ''}
                    onChange={(e) => {
                      const next = [...steps];
                      next[idx] = st.action.startsWith('assert')
                        ? { ...st, expected: e.target.value }
                        : { ...st, value: e.target.value };
                      setSteps(next);
                    }}
                    placeholder="expected / value"
                    className="col-span-3 rounded-lg border border-slate-700 bg-slate-900 px-2.5 py-1.5 font-mono text-xs text-emerald-300"
                  />
                  <button
                    type="button"
                    onClick={() => setSteps(steps.filter((_, i) => i !== idx))}
                    className="col-span-1 flex justify-center text-slate-500 hover:text-rose-400"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </div>
              ))}
            </div>
          </div>

          {/* Viewports + Dataset JSON */}
          <div className="grid grid-cols-1 lg:grid-cols-12 gap-4">
            <div className="lg:col-span-5 space-y-2">
              <div className="flex items-center justify-between">
                <label className="text-xs font-semibold text-slate-300">
                  Viewports ({viewports.length})
                </label>
                <button
                  type="button"
                  onClick={() =>
                    setViewports([...viewports, { name: 'tablet', width: 768, height: 1024 }])
                  }
                  className="inline-flex items-center gap-1 rounded-md border border-slate-700 bg-slate-900 px-2 py-1 text-[11px] text-sky-300"
                >
                  <Plus className="h-3 w-3" /> Add Viewport
                </button>
              </div>
              {viewports.map((vp, idx) => (
                <div key={idx} className="grid grid-cols-10 gap-1.5 items-center">
                  <input
                    type="text"
                    value={vp.name}
                    onChange={(e) => {
                      const next = [...viewports];
                      next[idx] = { ...vp, name: e.target.value };
                      setViewports(next);
                    }}
                    className="col-span-4 rounded-lg border border-slate-700 bg-slate-900 px-2 py-1.5 text-xs text-white"
                  />
                  <input
                    type="number"
                    value={vp.width}
                    onChange={(e) => {
                      const next = [...viewports];
                      next[idx] = { ...vp, width: Number(e.target.value) };
                      setViewports(next);
                    }}
                    className="col-span-2 rounded-lg border border-slate-700 bg-slate-900 px-2 py-1.5 font-mono text-xs text-white"
                  />
                  <input
                    type="number"
                    value={vp.height}
                    onChange={(e) => {
                      const next = [...viewports];
                      next[idx] = { ...vp, height: Number(e.target.value) };
                      setViewports(next);
                    }}
                    className="col-span-3 rounded-lg border border-slate-700 bg-slate-900 px-2 py-1.5 font-mono text-xs text-white"
                  />
                  <button
                    type="button"
                    onClick={() => setViewports(viewports.filter((_, i) => i !== idx))}
                    className="col-span-1 flex justify-center text-slate-500 hover:text-rose-400"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </div>
              ))}
            </div>

            <div className="lg:col-span-7 space-y-1.5">
              <label className="text-xs font-semibold text-slate-300">
                Dataset Rows JSON (Cartesian product × Viewports)
              </label>
              <textarea
                rows={6}
                value={rowsText}
                onChange={(e) => setRowsText(e.target.value)}
                className="w-full rounded-lg border border-slate-700 bg-slate-900 p-3 font-mono text-xs text-emerald-300"
              />
            </div>
          </div>

          <div className="flex items-center justify-end gap-2 pt-3 border-t border-slate-800">
            <button
              type="button"
              onClick={onClose}
              className="rounded-lg border border-slate-700 px-4 py-2 text-xs text-slate-300 hover:bg-slate-800"
            >
              Cancel
            </button>
            <button
              type="submit"
              disabled={busy}
              className="rounded-lg bg-emerald-500 px-4 py-2 text-xs font-semibold text-slate-950 hover:bg-emerald-400 disabled:opacity-50"
            >
              {busy ? 'Saving...' : editingSuite ? 'Save Changes' : 'Create Suite'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
