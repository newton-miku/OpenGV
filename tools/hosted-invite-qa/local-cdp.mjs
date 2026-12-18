// Isolated QA primitives. A page here is always the disposable CDP target, never a user browser.
import { setTimeout as delay } from 'node:timers/promises';

export class CheckFailure extends Error {}
export function check(condition, message) { if (!condition) throw new CheckFailure(message); }
export async function waitFor(probe, label, timeoutMs = 8000) {
  const end = performance.now() + timeoutMs;
  do { const result = await probe(); if (result) return result; await delay(35); } while (performance.now() < end);
  throw new CheckFailure('timed out: ' + label);
}
export async function stopChild(child) {
  const exited = () => child.exitCode !== null || child.signalCode !== null;
  if (!child?.pid || exited()) return;
  // Only stop the process spawned by this harness. On Windows, kill() terminates that specific child.
  child.kill();
  try {
    await waitFor(exited, 'private subprocess exit', 3500);
  } catch (error) {
    if (!(error instanceof CheckFailure)) throw error;
    if (exited()) return;
    // On Unix a wedged Chromium can ignore SIGTERM. Do not signal a process group.
    child.kill('SIGKILL');
    await waitFor(exited, 'private subprocess exit after SIGKILL', 3500);
  }
}
export async function point(page, selector) {
  const pos = await page.evaluate(sel => {
    const el = document.querySelector(sel); if (!el) return null;
    el.scrollIntoView({ block: 'nearest', inline: 'nearest', behavior: 'instant' });
    const r = el.getBoundingClientRect(), x = r.x + r.width / 2, y = r.y + r.height / 2;
    return r.width > 0 && r.height > 0 && el.contains(document.elementFromPoint(x, y)) ? {x,y} : null;
  }, selector);
  check(pos && Number.isFinite(pos.x) && Number.isFinite(pos.y), 'not an unobscured target: ' + selector);
  return pos;
}
export async function clickAt(page, {x, y}) {
  await page.call('Input.dispatchMouseEvent', {type:'mousePressed', x, y, button:'left', buttons:1, clickCount:1});
  await page.call('Input.dispatchMouseEvent', {type:'mouseReleased', x, y, button:'left', buttons:0, clickCount:1});
}
export async function click(page, selector) { await clickAt(page, await point(page, selector)); }
export async function key(page, letter, pressed) {
  check(/^[A-Z]$/.test(letter), 'unknown synthetic test key');
  await page.call('Input.dispatchKeyEvent', {type:pressed?'rawKeyDown':'keyUp', key:letter.toLowerCase(), code:'Key'+letter,
    windowsVirtualKeyCode:letter.charCodeAt(0), nativeVirtualKeyCode:letter.charCodeAt(0), modifiers:0});
}
