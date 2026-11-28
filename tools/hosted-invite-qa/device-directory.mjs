// Test-only directory. The real account daemon owns the HTTP port and sees sealed envelopes
// only. The private host's stdout is a narrow protocol, never a service log or a secret dump.
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { createInterface } from 'node:readline';
import { fileURLToPath } from 'node:url';
import { check, CheckFailure, stopChild, waitFor } from './local-cdp.mjs';

const root = fileURLToPath(new URL('../../', import.meta.url));
const suffix = process.platform === 'win32' ? '.exe' : '';
function loopbackOrigin(s) {
  const m = typeof s === 'string' && /^http:[/][/]127[.]0[.]0[.]1:([1-9][0-9]{0,4})$/.exec(s);
  return !!m && m[0] === s && Number(m[1]) <= 65535;
}
const alive = child => !!child?.pid && child.exitCode === null && child.signalCode === null;

async function build(dir) {
  // -o names an existing private directory: one offline build emits the two current main packages.
  const child = spawn('go', ['build', '-trimpath', '-o', dir, './cmd/ogv-accountd', './tools/hosted-invite-qa/device-directory'], {
    cwd: root, env: { ...process.env, GOENV: 'off', GOFLAGS: '', GOWORK: 'off', GOTOOLCHAIN: 'local',
      GOPROXY: 'off', GOSUMDB: 'off', GONOPROXY: 'none', GOVCS: '*:off' },
    stdio: 'ignore', windowsHide: true, timeout: 120000
  });
  try { const [code] = await once(child, 'close'); check(code === 0, 'offline build of directory fixtures failed'); }
  finally { await stopChild(child); }
}

export async function startDirectory(siteOrigin) {
  check(loopbackOrigin(siteOrigin), 'directory requires the private viewer origin');
  // Do not propagate deployment settings, accounts, proxies or keys to either running service.
  const env = Object.fromEntries(Object.entries(process.env).filter(([k]) => /^(SystemRoot|WINDIR|TMP|TEMP|TMPDIR)$/i.test(k)));
  const dir = await mkdtemp(join(tmpdir(), 'ogv-invite-directory-'));
  let accountd, host, origin, deviceID, expected = null, invalid = false, cleanup;
  let counts = { claimed: 0, delivered: 0, declined: 0 };
  const lines = [];
  const fault = () => { invalid = true; };
  function listen(stream, handle) {
    stream.on('error', fault);
    const rl = createInterface({ input: stream, crlfDelay: Infinity });
    rl.on('error', fault); rl.on('line', line => { try { handle(line); } catch { fault(); } }); lines.push(rl);
  }
  function launch(name, args, stdio) {
    const child = spawn(join(dir, name + suffix), args, { cwd: dir, stdio, env, windowsHide: true });
    child.on('error', fault); return child;
  }
  function health() {
    check(!cleanup && !invalid && alive(accountd) && (!host || alive(host)), 'private device directory fixture failed');
    return { ...counts };
  }
  function close() {
    return cleanup ??= (async () => {
      try {
        host?.stdin.end(); // EOF allows DELETE of the guest lease before stopping accountd.
        if (alive(host)) { try { await waitFor(() => !alive(host), 'private host lease release', 2600); } catch {} }
      } finally {
        try { await stopChild(host); } finally {
          try { await stopChild(accountd); } finally {
            for (const rl of lines) rl.close();
            await rm(dir, { recursive: true, force: true, maxRetries: 8, retryDelay: 100 });
          }
        }
      }
    })();
  }
  try {
    await build(dir);
    accountd = launch('ogv-accountd', ['serve', '-dev-http', '-listen', '127.0.0.1:0', '-data-dir', join(dir, 'empty-db'),
      '-enable-guest-desktop=true', '-allow-registration=false'], ['ignore', 'pipe', 'pipe']);
    listen(accountd.stdout, fault);
    listen(accountd.stderr, line => {
      const m = /^OpenGV account listening on (http:[/][/]127[.]0[.]0[.]1:[0-9]+) [(]loopback development[)]$/.exec(line);
      if (!origin && m && loopbackOrigin(m[1]) && m[1] !== siteOrigin) origin = m[1]; else fault();
    });
    await waitFor(() => { health(); return origin; }, 'literal loopback accountd binding', 8500);
    host = launch('device-directory', [origin, siteOrigin], ['pipe', 'pipe', 'pipe']);
    host.stdin.on('error', fault); listen(host.stderr, fault);
    listen(host.stdout, line => {
      check(line.length <= 128, 'invalid directory IPC'); const e = JSON.parse(line);
      if (!deviceID) {
        check(e && Object.keys(e).length === 1 && typeof e.deviceID === 'string' && /^[1-9][0-9]{8}$/.test(e.deviceID) && e.deviceID.length === 9, 'invalid guest lease ID');
        deviceID = e.deviceID; return;
      }
      check(expected && e && Object.keys(e).length === 3 && counts.claimed + 1 === e.claimed &&
        ['claimed', 'delivered', 'declined'].every(k => e[k] === expected[k]), 'unexpected host counters');
      counts = { ...expected };
    });
    await waitFor(() => { health(); return deviceID; }, 'server-issued synthetic receiver ID', 9000);
    return { requestURL: origin + '/v1/web-id/request', deviceID, health, close, async answer(link) {
      health(); check(!expected, 'only one private receiver request can be answered at a time');
      const base = siteOrigin + '/assist/', fragment = typeof link === 'string' && link.startsWith(base) && link.slice(base.length);
      check(link === null || (fragment && ((fragment.length === 46 && fragment.startsWith('#2.')) ||
        (fragment.length === 117 && fragment.startsWith('#r=')))), 'expected the existing private worker link or null');
      expected = { claimed: counts.claimed + 1, delivered: counts.delivered + Number(link !== null), declined: counts.declined + Number(link === null) };
      try {
        host.stdin.write(JSON.stringify(link) + '\n'); // pipe only; never argv, files, broker metadata or evidence
        await waitFor(() => { health(); return counts.claimed === expected.claimed; }, 'private host answer to a real pending request', 12000);
        return health();
      } catch { fault(); throw new CheckFailure('private host did not answer its directory request'); }
      finally { expected = null; }
    } };
  } catch (e) {
    await close(); throw e instanceof CheckFailure ? e : new CheckFailure('private directory startup failed');
  }
}
