import assert from 'node:assert/strict';
import childProcess from 'node:child_process';
import { EventEmitter } from 'node:events';
import { existsSync } from 'node:fs';
import { PassThrough } from 'node:stream';
import test from 'node:test';
import { launchPrivate } from './chromium.mjs';
import { stopChild } from './local-cdp.mjs';

// Exercise the real CDP framing, profile lifetime and startup deadline without
// launching a browser or changing the timeout of a real page operation.
function simulate(t, ...attempts) {
  const previous = process.env.OGV_QA_CHROME;
  process.env.OGV_QA_CHROME = process.execPath;
  t.after(() => {
    if (previous === undefined) delete process.env.OGV_QA_CHROME;
    else process.env.OGV_QA_CHROME = previous;
  });
  const schedule = setTimeout;
  t.mock.method(globalThis, 'setTimeout', fn => schedule(fn, 10));
  const children = [];
  t.mock.method(childProcess, 'spawn', (_, args) => {
    if (children.length) assert.equal(existsSync(children.at(-1).profile), false);
    const mode = attempts[children.length];
    const child = Object.assign(new EventEmitter(), {
      pid: 1, exitCode: null, signalCode: null, methods: [],
      profile: args.find(x => x.startsWith('--user-data-dir=')).slice('--user-data-dir='.length),
      stdio: [null, null, null, new PassThrough(), new PassThrough()],
      kill(signal = 'SIGTERM') { this.signalCode = signal; this.emit('exit'); },
    });
    children.push(child);
    child.stdio[3].on('data', raw => {
      const { id, method } = JSON.parse(raw.toString().slice(0, -1));
      child.methods.push(method);
      if (mode === 'hang' || (mode === 'page-hang' && method === 'Page.enable')) return;
      const reply = mode === 'fail' ? { error: {} } : { result: { product: 'Chrome/123.0' } };
      child.stdio[4].write(JSON.stringify({ id, ...reply }) + '\0');
    });
    return child;
  });
  return children;
}

test('only a stalled handshake starts a fresh browser and profile', async t => {
  const children = simulate(t, 'hang', 'ready');
  const browser = await launchPrivate();
  try { assert.equal(browser.major, 123); } finally { await browser.close(); }
  assert.equal(children.length, 2);
  assert.notEqual(children[0].profile, children[1].profile);
  assert.deepEqual(children[0].methods, ['Browser.getVersion']);
  assert.deepEqual(children[1].methods, ['Browser.getVersion', 'Browser.close']);
  for (const child of children) {
    assert.ok(child.signalCode);
    assert.equal(existsSync(child.profile), false);
  }
});

test('repeated startup stalls fail with the original CDP method', async t => {
  const children = simulate(t, 'hang', 'hang');
  await assert.rejects(launchPrivate(), /private CDP timeout: Browser.getVersion/);
  assert.equal(children.length, 2);
  assert.ok(children.every(c => c.signalCode && !existsSync(c.profile)));
});

test('a CDP protocol error is never retried', async t => {
  const children = simulate(t, 'fail');
  await assert.rejects(launchPrivate(), /private CDP failed: Browser.getVersion/);
  assert.equal(children.length, 1);
});

test('a page timeout after startup is returned to the caller without a retry', async t => {
  const children = simulate(t, 'page-hang');
  const browser = await launchPrivate();
  try {
    await assert.rejects(browser.pipe.send('Page.enable'), /private CDP timeout: Page.enable/);
  } finally { await browser.close(); }
  assert.equal(children.length, 1);
  assert.deepEqual(children[0].methods, ['Browser.getVersion', 'Page.enable', 'Browser.close']);
});

test('a stuck child is stopped after the grace period without signalling it again', async t => {
  let now = 0;
  t.mock.method(performance, 'now', () => now += 4000);
  const signals = [];
  const child = { pid: 1, exitCode: null, signalCode: null, kill(signal = 'SIGTERM') {
    signals.push(signal);
    if (signal === 'SIGKILL') this.signalCode = signal;
  }};
  await stopChild(child);
  await stopChild(child);
  assert.deepEqual(signals, ['SIGTERM', 'SIGKILL']);
});
