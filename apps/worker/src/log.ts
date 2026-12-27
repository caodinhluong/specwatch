export type LogLevel = 'INFO' | 'WARN' | 'ERROR';
export type Log = (level: LogLevel, msg: string, fields?: Record<string, unknown>) => void;

/** One JSON object per line, with the same field names as the control plane. */
export const log: Log = (level, msg, fields = {}) => {
  process.stdout.write(`${JSON.stringify({ time: new Date().toISOString(), level, msg, service: 'worker', ...fields })}\n`);
};

export function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}
