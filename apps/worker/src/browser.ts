import { chromium, type Browser } from 'playwright';
import { type EgressPolicy, type EgressProxy, startEgressProxy } from './egress.js';
import type { Log } from './log.js';

export interface GuardedBrowser {
  browser: Browser;
  proxy: EgressProxy;
  close(): Promise<void>;
}

/**
 * Launches Chromium so that the egress proxy is its only route to the network.
 *
 * `<-loopback>` removes Chromium's built-in rule that sends localhost/127.0.0.1 around the proxy; without it
 * a page could still reach services on the worker's own host. WebRTC is restricted to proxied transports so
 * it cannot open UDP sockets that bypass the proxy.
 */
export async function launchGuardedBrowser(
  policy: EgressPolicy,
  opts: { executablePath?: string; log?: Log } = {},
): Promise<GuardedBrowser> {
  const proxy = await startEgressProxy(policy, { log: opts.log });
  try {
    const browser = await chromium.launch({
      headless: true,
      executablePath: opts.executablePath || undefined,
      proxy: { server: proxy.url, bypass: '<-loopback>' },
      args: [
        '--no-sandbox',
        '--disable-setuid-sandbox',
        '--force-webrtc-ip-handling-policy=disable_non_proxied_udp',
        '--disable-quic',
      ],
    });
    return {
      browser,
      proxy,
      close: async () => {
        await browser.close().catch(() => {});
        await proxy.close().catch(() => {});
      },
    };
  } catch (err) {
    await proxy.close().catch(() => {});
    throw err;
  }
}
