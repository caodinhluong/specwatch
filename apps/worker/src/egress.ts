/**
 * Egress policy for the browser.
 *
 * A worker opens URLs written by users, so everything Chromium requests is attacker-influenced: the
 * navigation itself, every redirect it follows, and every subresource or fetch() the page makes. Playwright's
 * `context.route` cannot enforce a destination policy because its handler is not called again for redirected
 * requests, so the worker instead runs a small forward proxy and launches Chromium with that proxy as its
 * only way out. The proxy resolves each destination itself, refuses anything that is not a public address
 * (unless the operator allow-listed the host), and connects to exactly the address it validated, which also
 * closes the DNS-rebinding gap.
 *
 * The rules mirror `internal/netguard` in the control plane; both read ALLOWED_TARGET_HOSTS.
 */
import dns from 'node:dns';
import http from 'node:http';
import net from 'node:net';
import type { Duplex } from 'node:stream';
import type { Log } from './log.js';

export const EGRESS_BLOCK_HEADER = 'x-specwatch-egress';

export class EgressBlockedError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'EgressBlockedError';
  }
}

const reserved = new net.BlockList();
// IPv4
reserved.addSubnet('0.0.0.0', 8, 'ipv4'); // "this network"
reserved.addSubnet('10.0.0.0', 8, 'ipv4'); // private
reserved.addSubnet('100.64.0.0', 10, 'ipv4'); // carrier-grade NAT
reserved.addSubnet('127.0.0.0', 8, 'ipv4'); // loopback
reserved.addSubnet('169.254.0.0', 16, 'ipv4'); // link-local, cloud metadata
reserved.addSubnet('172.16.0.0', 12, 'ipv4'); // private
reserved.addSubnet('192.0.0.0', 24, 'ipv4'); // IETF protocol assignments
reserved.addSubnet('192.0.2.0', 24, 'ipv4'); // TEST-NET-1
reserved.addSubnet('192.168.0.0', 16, 'ipv4'); // private
reserved.addSubnet('198.18.0.0', 15, 'ipv4'); // benchmarking
reserved.addSubnet('198.51.100.0', 24, 'ipv4'); // TEST-NET-2
reserved.addSubnet('203.0.113.0', 24, 'ipv4'); // TEST-NET-3
reserved.addSubnet('224.0.0.0', 4, 'ipv4'); // multicast
reserved.addSubnet('240.0.0.0', 4, 'ipv4'); // reserved + broadcast
// IPv6
reserved.addAddress('::', 'ipv6'); // unspecified
reserved.addAddress('::1', 'ipv6'); // loopback
reserved.addSubnet('64:ff9b::', 96, 'ipv6'); // NAT64, maps onto IPv4 space
reserved.addSubnet('64:ff9b:1::', 48, 'ipv6'); // local-use NAT64
reserved.addSubnet('2001:db8::', 32, 'ipv6'); // documentation
reserved.addSubnet('fc00::', 7, 'ipv6'); // unique local
reserved.addSubnet('fe80::', 10, 'ipv6'); // link-local
reserved.addSubnet('fec0::', 10, 'ipv6'); // deprecated site-local
reserved.addSubnet('ff00::', 8, 'ipv6'); // multicast

/** Reports whether `ip` is a globally routable unicast address. */
export function isPublicAddress(ip: string): boolean {
  let addr = ip.trim();
  if (addr.startsWith('[') && addr.endsWith(']')) addr = addr.slice(1, -1);
  const zone = addr.indexOf('%');
  if (zone >= 0) addr = addr.slice(0, zone);

  // IPv4-mapped IPv6 (::ffff:10.0.0.1 or ::ffff:a00:1) is judged by the IPv4 address it carries.
  const mapped = /^::ffff:(.+)$/i.exec(addr);
  if (mapped) {
    const rest = mapped[1]!;
    if (net.isIPv4(rest)) {
      addr = rest;
    } else {
      const groups = rest.split(':');
      if (groups.length === 2) {
        const hi = Number.parseInt(groups[0]!, 16);
        const lo = Number.parseInt(groups[1]!, 16);
        if (Number.isNaN(hi) || Number.isNaN(lo)) return false;
        addr = `${hi >> 8}.${hi & 0xff}.${lo >> 8}.${lo & 0xff}`;
      }
    }
  }

  const family = net.isIP(addr);
  if (family === 4) return !reserved.check(addr, 'ipv4');
  if (family === 6) return !reserved.check(addr, 'ipv6');
  return false;
}

type LookupFn = (host: string) => Promise<string[]>;

const systemLookup: LookupFn = async (host) => {
  const records = await dns.promises.lookup(host, { all: true, verbatim: true });
  return records.map((r) => r.address);
};

function normalizeEntry(raw: string): string {
  return raw.trim().toLowerCase().replace(/\.$/, '');
}

function stripBrackets(host: string): string {
  return host.startsWith('[') && host.endsWith(']') ? host.slice(1, -1) : host;
}

/**
 * Allow-list entries are a hostname ("staging.internal"), an IP literal ("127.0.0.1", "::1") or host:port
 * ("control-plane:8080"); matching is case-insensitive and exact. Same format as the control plane's.
 */
export class EgressPolicy {
  private readonly allowed = new Set<string>();
  private readonly lookup: LookupFn;

  constructor(allowedHosts: string[] = [], lookup: LookupFn = systemLookup) {
    for (const entry of allowedHosts) {
      const n = normalizeEntry(entry);
      if (n) this.allowed.add(n);
    }
    this.lookup = lookup;
  }

  static fromEnv(raw: string | undefined, lookup?: LookupFn): EgressPolicy {
    return new EgressPolicy((raw || '').split(','), lookup);
  }

  get allowList(): string[] {
    return [...this.allowed].sort();
  }

  hostAllowed(host: string, port: number | string): boolean {
    const h = normalizeEntry(stripBrackets(host));
    if (this.allowed.has(h)) return true;
    if (this.allowed.has(`${h}:${port}`)) return true;
    if (h.includes(':') && (this.allowed.has(`[${h}]`) || this.allowed.has(`[${h}]:${port}`))) return true;
    return false;
  }

  /**
   * Returns the single address the caller must connect to. A host that resolves to any non-public address
   * is refused entirely, so a name with one public and one internal record cannot be used to pick the
   * internal one.
   */
  async resolve(host: string, port: number): Promise<string> {
    const bare = stripBrackets(host.trim());
    if (!bare) throw new EgressBlockedError('empty host');

    const allowListed = this.hostAllowed(bare, port);
    if (net.isIP(bare)) {
      if (!allowListed && !isPublicAddress(bare)) {
        throw new EgressBlockedError(`${bare} is not a public address`);
      }
      return bare;
    }

    let addresses: string[];
    try {
      addresses = await this.lookup(bare);
    } catch (err) {
      throw new EgressBlockedError(`cannot resolve ${bare}: ${err instanceof Error ? err.message : String(err)}`);
    }
    if (addresses.length === 0) throw new EgressBlockedError(`${bare} has no addresses`);
    if (!allowListed) {
      const internal = addresses.find((a) => !isPublicAddress(a));
      if (internal) throw new EgressBlockedError(`${bare} resolves to non-public address ${internal}`);
    }
    return addresses[0]!;
  }
}

/** Only http(s) pages without embedded credentials may be opened; file:, chrome:, data: etc. are refused. */
export function assertNavigableUrl(raw: string): URL {
  let url: URL;
  try {
    url = new URL(raw);
  } catch {
    throw new EgressBlockedError(`"${raw}" is not an absolute URL`);
  }
  if (url.protocol !== 'http:' && url.protocol !== 'https:') {
    throw new EgressBlockedError(`scheme ${url.protocol.replace(/:$/, '')} is not allowed, only http and https`);
  }
  if (url.username || url.password) {
    throw new EgressBlockedError('URLs with embedded credentials are not allowed');
  }
  return url;
}

export interface EgressProxy {
  /** e.g. "http://127.0.0.1:41233", to pass to Chromium as its proxy server. */
  readonly url: string;
  /** Number of requests refused so far. */
  readonly blockedCount: () => number;
  close(): Promise<void>;
}

const HOP_BY_HOP = new Set([
  'connection',
  'keep-alive',
  'proxy-authenticate',
  'proxy-authorization',
  'proxy-connection',
  'te',
  'trailer',
  'transfer-encoding',
  'upgrade',
]);

function splitHostPort(authority: string, defaultPort: number): { host: string; port: number } | null {
  const m = /^(\[[^\]]+\]|[^:]+)(?::(\d+))?$/.exec(authority.trim());
  if (!m) return null;
  const port = m[2] ? Number(m[2]) : defaultPort;
  if (!Number.isInteger(port) || port < 1 || port > 65535) return null;
  return { host: m[1]!, port };
}

/**
 * Starts the forward proxy on a loopback port. It handles plain-HTTP requests (absolute-form request line)
 * and CONNECT tunnels (HTTPS, WebSocket).
 */
export async function startEgressProxy(
  policy: EgressPolicy,
  opts: { log?: Log; connectTimeoutMs?: number } = {},
): Promise<EgressProxy> {
  const log = opts.log ?? (() => {});
  const connectTimeoutMs = opts.connectTimeoutMs ?? 15_000;
  let blocked = 0;
  const sockets = new Set<Duplex>();

  const refuse = (target: string, reason: string) => {
    blocked++;
    log('WARN', 'egress blocked', { target, reason });
  };

  const server = http.createServer((req, res) => {
    void (async () => {
      let url: URL;
      try {
        url = new URL(req.url || '');
        if (url.protocol !== 'http:') throw new Error('not http');
      } catch {
        res.writeHead(400, { 'content-type': 'text/plain' }).end('SpecWatch egress proxy: absolute http URL required');
        return;
      }
      const port = url.port ? Number(url.port) : 80;
      let address: string;
      try {
        address = await policy.resolve(url.hostname, port);
      } catch (err) {
        const reason = err instanceof Error ? err.message : String(err);
        refuse(`${url.hostname}:${port}`, reason);
        res
          .writeHead(403, { 'content-type': 'text/plain; charset=utf-8', [EGRESS_BLOCK_HEADER]: 'blocked' })
          .end(`Blocked by SpecWatch egress policy: ${reason}`);
        return;
      }

      const headers: http.OutgoingHttpHeaders = {};
      for (const [name, value] of Object.entries(req.headers)) {
        if (value !== undefined && !HOP_BY_HOP.has(name.toLowerCase())) headers[name] = value;
      }
      headers.host = url.host;

      const upstream = http.request(
        {
          host: address,
          port,
          method: req.method,
          path: `${url.pathname}${url.search}`,
          headers,
          timeout: connectTimeoutMs,
        },
        (upstreamRes) => {
          const outHeaders: http.OutgoingHttpHeaders = {};
          for (const [name, value] of Object.entries(upstreamRes.headers)) {
            if (value !== undefined && !HOP_BY_HOP.has(name.toLowerCase())) outHeaders[name] = value;
          }
          // A target must not be able to impersonate the proxy's own verdict.
          delete outHeaders[EGRESS_BLOCK_HEADER];
          res.writeHead(upstreamRes.statusCode || 502, outHeaders);
          upstreamRes.pipe(res);
        },
      );
      upstream.on('timeout', () => upstream.destroy(new Error('upstream timeout')));
      upstream.on('error', () => {
        if (!res.headersSent) res.writeHead(502, { 'content-type': 'text/plain' });
        res.end('SpecWatch egress proxy: upstream unreachable');
      });
      // The browser went away (job aborted, context closed) before the answer was
      // complete: stop talking to the target instead of holding the connection open.
      res.on('close', () => {
        if (!res.writableFinished) upstream.destroy();
      });
      req.pipe(upstream);
    })();
  });

  server.on('connect', (req, clientSocket: Duplex, head: Buffer) => {
    void (async () => {
      clientSocket.on('error', () => {});
      const target = splitHostPort(req.url || '', 443);
      if (!target) {
        clientSocket.end('HTTP/1.1 400 Bad Request\r\n\r\n');
        return;
      }
      let address: string;
      try {
        address = await policy.resolve(target.host, target.port);
      } catch (err) {
        refuse(`${target.host}:${target.port}`, err instanceof Error ? err.message : String(err));
        clientSocket.end(`HTTP/1.1 403 Forbidden\r\n${EGRESS_BLOCK_HEADER}: blocked\r\nConnection: close\r\n\r\n`);
        return;
      }

      const upstream = net.connect({ host: address, port: target.port });
      upstream.setTimeout(connectTimeoutMs, () => upstream.destroy());
      upstream.once('connect', () => {
        upstream.setTimeout(0);
        clientSocket.write('HTTP/1.1 200 Connection Established\r\n\r\n');
        if (head.length > 0) upstream.write(head);
        upstream.pipe(clientSocket);
        clientSocket.pipe(upstream);
      });
      upstream.on('error', () => {
        if (clientSocket.writable) clientSocket.end('HTTP/1.1 502 Bad Gateway\r\nConnection: close\r\n\r\n');
      });
      clientSocket.on('close', () => upstream.destroy());
      upstream.on('close', () => clientSocket.destroy());
    })();
  });

  server.on('connection', (socket) => {
    sockets.add(socket);
    socket.on('close', () => sockets.delete(socket));
  });
  server.on('clientError', (_err, socket) => socket.destroy());

  await new Promise<void>((resolve, reject) => {
    server.once('error', reject);
    server.listen(0, '127.0.0.1', () => resolve());
  });
  const address = server.address();
  if (!address || typeof address === 'string') throw new Error('egress proxy failed to bind');

  return {
    url: `http://127.0.0.1:${address.port}`,
    blockedCount: () => blocked,
    close: () =>
      new Promise<void>((resolve) => {
        for (const s of sockets) s.destroy();
        server.close(() => resolve());
      }),
  };
}
