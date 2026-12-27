import http from 'node:http';
import net from 'node:net';
import type { AddressInfo } from 'node:net';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import {
  assertNavigableUrl,
  EGRESS_BLOCK_HEADER,
  EgressBlockedError,
  EgressPolicy,
  isPublicAddress,
  startEgressProxy,
  type EgressProxy,
} from '../src/egress.js';

describe('isPublicAddress', () => {
  it.each([
    '127.0.0.1',
    '127.8.9.10',
    '10.0.0.5',
    '172.16.0.1',
    '172.31.255.255',
    '192.168.1.1',
    '169.254.169.254', // cloud metadata
    '100.64.0.1',
    '0.0.0.0',
    '198.18.0.1',
    '224.0.0.1',
    '255.255.255.255',
    '::1',
    '::',
    '[::1]',
    'fe80::1',
    'fe80::1%eth0',
    'fd00::1',
    'ff02::1',
    '::ffff:127.0.0.1',
    '::ffff:a00:1', // 10.0.0.1 written as hex groups
    '64:ff9b::a9fe:a9fe', // NAT64 of 169.254.169.254
    'not-an-ip',
    '',
  ])('refuses %s', (ip) => {
    expect(isPublicAddress(ip)).toBe(false);
  });

  it.each(['1.1.1.1', '8.8.8.8', '93.184.216.34', '172.32.0.1', '2606:4700:4700::1111', '::ffff:8.8.8.8'])(
    'accepts %s',
    (ip) => {
      expect(isPublicAddress(ip)).toBe(true);
    },
  );
});

describe('EgressPolicy.resolve', () => {
  const dnsTable: Record<string, string[]> = {
    'public.example': ['93.184.216.34'],
    'internal.example': ['10.1.2.3'],
    'mixed.example': ['93.184.216.34', '127.0.0.1'],
    'staging.internal': ['10.9.9.9'],
    'control-plane': ['172.18.0.5'],
  };
  const lookup = async (host: string) => {
    const hit = dnsTable[host];
    if (!hit) throw new Error('ENOTFOUND');
    return hit;
  };

  it('lets public hosts through and returns the validated address', async () => {
    const policy = new EgressPolicy([], lookup);
    await expect(policy.resolve('public.example', 443)).resolves.toBe('93.184.216.34');
    await expect(policy.resolve('8.8.8.8', 53)).resolves.toBe('8.8.8.8');
  });

  it('refuses internal literals, internal names, and names with any internal record', async () => {
    const policy = new EgressPolicy([], lookup);
    for (const host of ['127.0.0.1', '[::1]', '169.254.169.254', 'internal.example', 'mixed.example', 'nope.example']) {
      await expect(policy.resolve(host, 80)).rejects.toBeInstanceOf(EgressBlockedError);
    }
  });

  it('honours the allow-list by host, by IP and by host:port only', async () => {
    const policy = new EgressPolicy(['Staging.Internal', '127.0.0.1', 'control-plane:8080'], lookup);
    await expect(policy.resolve('staging.internal', 443)).resolves.toBe('10.9.9.9');
    await expect(policy.resolve('127.0.0.1', 9000)).resolves.toBe('127.0.0.1');
    await expect(policy.resolve('control-plane', 8080)).resolves.toBe('172.18.0.5');
    // Same host, other port: not what the operator allowed.
    await expect(policy.resolve('control-plane', 9000)).rejects.toBeInstanceOf(EgressBlockedError);
    // Allow-listing 127.0.0.1 says nothing about other names for the same machine.
    await expect(policy.resolve('127.0.0.2', 80)).rejects.toBeInstanceOf(EgressBlockedError);
    await expect(policy.resolve('internal.example', 80)).rejects.toBeInstanceOf(EgressBlockedError);
  });

  it('parses the environment format', () => {
    expect(EgressPolicy.fromEnv(' a.internal , ,B:8080,').allowList).toEqual(['a.internal', 'b:8080']);
    expect(EgressPolicy.fromEnv(undefined).allowList).toEqual([]);
  });
});

describe('assertNavigableUrl', () => {
  it('accepts http and https', () => {
    expect(assertNavigableUrl('https://example.com/a?b=1').hostname).toBe('example.com');
    expect(assertNavigableUrl('http://127.0.0.1:8080/').port).toBe('8080');
  });

  it.each([
    'file:///etc/passwd',
    'chrome://version',
    'data:text/html,<h1>x</h1>',
    'javascript:alert(1)',
    'view-source:http://example.com',
    'ftp://example.com/',
    '/relative/path',
    '',
    'http://user:pass@example.com/',
  ])('refuses %s', (raw) => {
    expect(() => assertNavigableUrl(raw)).toThrow(EgressBlockedError);
  });
});

describe('egress proxy', () => {
  let target: http.Server;
  let targetPort = 0;
  let targetHits = 0;
  let hangingClosed: Promise<void>;
  let proxy: EgressProxy;
  const logs: string[] = [];

  function viaProxy(url: string, method = 'GET'): Promise<{ status: number; headers: http.IncomingHttpHeaders; body: string }> {
    const p = new URL(proxy.url);
    return new Promise((resolve, reject) => {
      const req = http.request(
        { host: p.hostname, port: Number(p.port), method, path: url, headers: { host: new URL(url).host } },
        (res) => {
          let body = '';
          res.setEncoding('utf8');
          res.on('data', (c: string) => (body += c));
          res.on('end', () => resolve({ status: res.statusCode || 0, headers: res.headers, body }));
        },
      );
      req.on('error', reject);
      req.end();
    });
  }

  function connectVia(authority: string): Promise<string> {
    const p = new URL(proxy.url);
    return new Promise((resolve, reject) => {
      const socket = net.connect(Number(p.port), p.hostname, () => {
        socket.write(`CONNECT ${authority} HTTP/1.1\r\nHost: ${authority}\r\n\r\n`);
      });
      let buf = '';
      socket.setEncoding('utf8');
      socket.on('data', (c: string) => {
        buf += c;
        if (buf.includes('\r\n\r\n')) {
          resolve(buf.split('\r\n')[0]!);
          socket.destroy();
        }
      });
      socket.on('error', reject);
      socket.on('end', () => resolve(buf.split('\r\n')[0] || ''));
    });
  }

  beforeAll(async () => {
    let hangingClosedResolve: () => void = () => {};
    hangingClosed = new Promise<void>((resolve) => (hangingClosedResolve = resolve));
    target = http.createServer((req, res) => {
      if (req.url === '/hang') {
        // Never answers; the test watches for the proxy dropping the connection.
        res.on('close', () => hangingClosedResolve());
        return;
      }
      targetHits++;
      res.writeHead(200, { 'content-type': 'text/plain', [EGRESS_BLOCK_HEADER]: 'blocked' });
      res.end(`hello ${req.url} host=${req.headers.host}`);
    });
    await new Promise<void>((resolve) => target.listen(0, '127.0.0.1', resolve));
    targetPort = (target.address() as AddressInfo).port;
    // Only this exact host:port is allowed.
    proxy = await startEgressProxy(new EgressPolicy([`127.0.0.1:${targetPort}`]), { log: (_level, msg, fields) => void logs.push(`${msg} ${fields?.target}`) });
  });

  afterAll(async () => {
    await proxy.close();
    await new Promise<void>((resolve) => target.close(() => resolve()));
  });

  it('forwards an allowed plain-HTTP request and does not let the target forge the block marker', async () => {
    const res = await viaProxy(`http://127.0.0.1:${targetPort}/page?x=1`);
    expect(res.status).toBe(200);
    expect(res.body).toBe(`hello /page?x=1 host=127.0.0.1:${targetPort}`);
    expect(res.headers[EGRESS_BLOCK_HEADER]).toBeUndefined();
  });

  it('refuses the same server under a name that is not allow-listed, without contacting it', async () => {
    const before = targetHits;
    const res = await viaProxy(`http://localhost:${targetPort}/page`);
    expect(res.status).toBe(403);
    expect(res.headers[EGRESS_BLOCK_HEADER]).toBe('blocked');
    expect(res.body).toContain('Blocked by SpecWatch egress policy');
    expect(targetHits).toBe(before);
  });

  it('refuses metadata and private destinations', async () => {
    const before = proxy.blockedCount();
    expect((await viaProxy('http://169.254.169.254/latest/meta-data/')).status).toBe(403);
    expect((await viaProxy('http://10.0.0.1:9000/minio/health/live')).status).toBe(403);
    expect((await viaProxy('http://[::1]:8222/varz')).status).toBe(403);
    expect(proxy.blockedCount()).toBe(before + 3);
    expect(logs.some((l) => l.includes('169.254.169.254'))).toBe(true);
  });

  it('drops the upstream request when the client disconnects before the answer', async () => {
    const p = new URL(proxy.url);
    const url = `http://127.0.0.1:${targetPort}/hang`;
    const req = http.request({ host: p.hostname, port: Number(p.port), method: 'GET', path: url, headers: { host: new URL(url).host } });
    req.on('error', () => {});
    req.end();
    await new Promise((resolve) => setTimeout(resolve, 150));
    req.destroy();

    const outcome = await Promise.race([
      hangingClosed.then(() => 'closed'),
      new Promise<string>((resolve) => setTimeout(() => resolve('still open'), 2000)),
    ]);
    expect(outcome).toBe('closed');
  });

  it('tunnels CONNECT to an allowed destination and refuses the rest', async () => {
    expect(await connectVia(`127.0.0.1:${targetPort}`)).toBe('HTTP/1.1 200 Connection Established');
    expect(await connectVia('127.0.0.1:1')).toBe('HTTP/1.1 403 Forbidden');
    expect(await connectVia('169.254.169.254:443')).toBe('HTTP/1.1 403 Forbidden');
    expect(await connectVia('localhost:' + targetPort)).toBe('HTTP/1.1 403 Forbidden');
    expect(await connectVia('example.com:99999')).toBe('HTTP/1.1 400 Bad Request');
  });
});
