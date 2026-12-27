// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { SIGNED_OUT_EVENT, api, openEventStream, tokenStore } from '@/lib/api';

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status });

/** A server that accepts one access token; `onRefresh` answers /v1/auth/refresh. */
function serve(valid: () => string, onRefresh: () => Response) {
  const calls: Array<{ path: string; auth: string | null }> = [];
  vi.stubGlobal('fetch', async (url: string, init?: RequestInit) => {
    const path = new URL(url).pathname;
    const auth = new Headers(init?.headers).get('Authorization');
    calls.push({ path, auth });
    await Promise.resolve();
    if (path === '/v1/auth/refresh') return onRefresh();
    return auth === `Bearer ${valid()}` ? json(200, { suites: [] }) : json(401, { error: 'expired' });
  });
  return calls;
}

function countSignOuts() {
  const seen = vi.fn();
  window.addEventListener(SIGNED_OUT_EVENT, seen);
  return seen;
}

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

describe('session renewal', () => {
  it('renews an expired access token once for parallel requests and repeats them', async () => {
    tokenStore.set('old', 'refresh-1');
    const calls = serve(() => 'new', () => json(200, { accessToken: 'new', refreshToken: 'refresh-2' }));
    await Promise.all([api.listSuites(), api.listSuites(), api.listSuites()]);
    expect(calls.filter((c) => c.path === '/v1/auth/refresh')).toHaveLength(1);
    expect(tokenStore.getRefresh()).toBe('refresh-2');
  });

  it('uses the token another tab has renewed instead of refreshing again', async () => {
    tokenStore.set('old', 'refresh-1');
    const calls = serve(
      () => {
        tokenStore.set('from-other-tab', 'refresh-2');
        return 'from-other-tab';
      },
      () => json(500, {}),
    );
    await api.listSuites();
    expect(calls.map((c) => c.path)).toEqual(['/v1/suites', '/v1/suites']);
  });

  it('does not overwrite a sign-in that happened in another tab during the refresh', async () => {
    tokenStore.set('old', 'refresh-1');
    serve(
      () => 'other-user',
      () => {
        tokenStore.set('other-user', 'other-refresh');
        return json(200, { accessToken: 'late', refreshToken: 'late-refresh' });
      },
    );
    await api.listSuites();
    expect(tokenStore.getRefresh()).toBe('other-refresh');
  });

  it('stays signed in while the server is unavailable, and signs out when it refuses the session', async () => {
    const signedOut = countSignOuts();
    tokenStore.set('old', 'refresh-1');
    serve(() => 'new', () => json(503, { error: 'restarting' }));
    await expect(api.listSuites()).rejects.toThrow();
    expect(tokenStore.getRefresh()).toBe('refresh-1');
    expect(signedOut).not.toHaveBeenCalled();

    serve(() => 'new', () => json(401, { error: 'session expired' }));
    await expect(api.listSuites()).rejects.toThrow();
    expect(tokenStore.getAccess()).toBeNull();
    expect(signedOut).toHaveBeenCalledTimes(1);
  });
});

describe('live event stream', () => {
  it('sends the token as a header, reports events split across chunks, and reconnects', async () => {
    vi.useFakeTimers();
    tokenStore.set('acc', 'ref');
    const requests: Array<{ url: string; auth: string | null }> = [];
    vi.stubGlobal('fetch', async (url: string, init?: RequestInit) => {
      requests.push({ url, auth: new Headers(init?.headers).get('Authorization') });
      const chunks = ['event: connec', 'ted\ndata: {}\n\nevent: job.comp', 'leted\ndata: {"a":1}\n\n'];
      return new Response(
        new ReadableStream({
          start(c) {
            for (const chunk of chunks) c.enqueue(new TextEncoder().encode(chunk));
            c.close();
          },
        }),
      );
    });
    const events: string[] = [];
    const states: boolean[] = [];
    const close = openEventStream((e) => events.push(e), (s) => states.push(s));
    await vi.advanceTimersByTimeAsync(500);
    expect(events).toEqual(['job.completed']);
    expect(states).toEqual([true, false]);
    expect(requests).toEqual([{ url: expect.not.stringContaining('acc'), auth: 'Bearer acc' }]);

    await vi.advanceTimersByTimeAsync(1000);
    expect(events).toEqual(['job.completed', 'reconnected', 'job.completed']);
    close();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(requests).toHaveLength(2);
    vi.useRealTimers();
  });
});
