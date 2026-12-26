import { describe, expect, it } from 'vitest';
import { loadConfig } from '../src/config.js';

const secrets = { WORKER_TOKEN: 'tok', MINIO_ACCESS_KEY: 'ak', MINIO_SECRET_KEY: 'sk' };

describe('worker configuration', () => {
  it('refuses to start without secrets instead of falling back to well-known defaults', () => {
    expect(() => loadConfig({})).toThrow(/WORKER_TOKEN, MINIO_ACCESS_KEY, MINIO_SECRET_KEY/);
    expect(() => loadConfig({ ...secrets, WORKER_TOKEN: '  ' })).toThrow(/WORKER_TOKEN/);
    expect(() => loadConfig({ ...secrets, MINIO_SECRET_KEY: undefined })).toThrow(/MINIO_SECRET_KEY/);
  });

  it('applies defaults for everything that is not a secret', () => {
    const cfg = loadConfig({ ...secrets, CONTROL_PLANE_URL: 'http://cp:8080/' });
    expect(cfg.controlPlaneUrl).toBe('http://cp:8080');
    expect(cfg.concurrency).toBe(2);
    expect(cfg.jobDeadlineSec).toBe(300);
    expect(cfg.allowedTargetHosts).toBe('');
    expect(cfg.minio.bucket).toBe('specwatch-artifacts');
  });

  it('ignores nonsensical numeric values', () => {
    const cfg = loadConfig({ ...secrets, WORKER_CONCURRENCY: '0', JOB_DEADLINE_SEC: 'abc', SHUTDOWN_GRACE_SEC: '7.9' });
    expect(cfg.concurrency).toBe(2);
    expect(cfg.jobDeadlineSec).toBe(300);
    expect(cfg.shutdownGraceSec).toBe(7);
  });
});
