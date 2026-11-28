import assert from "node:assert/strict";
import test from "node:test";
import { bindDesktopLaunch } from "../../web/hosted-invite/desktop-launch.mjs";

function fixture({ secure = true, nested = false, blocked = false } = {}) {
  const handlers = [], attempts = [], help = { hidden: true };
  const button = { disabled: true, addEventListener(name, fn) {
    assert.equal(name, "click"); handlers.push(fn);
  } };
  const doc = { getElementById(id) {
    return { "open-desktop": button, "desktop-launch-help": help }[id];
  } };
  let locationReads = 0;
  const win = { isSecureContext: secure,
    get location() { locationReads++; throw Error("must not read or replace the invitation page"); },
    open(...args) {
      if (help.hidden) throw Error("no guidance before launch");
      attempts.push(args); if (blocked) throw Error("browser blocked handler");
      return null; // No opener and no reliable installation / cancellation status.
    },
  };
  win.self = win; win.top = nested ? {} : win;
  bindDesktopLaunch({ win, doc });
  return { button, help, attempts, handlers, locationReads: () => locationReads, click(isTrusted) {
    for (const fn of handlers) fn({ isTrusted });
  } };
}

test("no launch on mount or untrusted click; explicit click sends exactly the fixed URI", () => {
  const f = fixture();
  assert.equal(f.button.disabled, false);
  assert.deepEqual(f.attempts, []);
  assert.equal(f.help.hidden, true);
  f.click(false);
  assert.deepEqual(f.attempts, []);
  assert.equal(f.help.hidden, true);
  f.click(true);
  assert.deepEqual(f.attempts, [["opengv://open", "_blank", "noopener,noreferrer"]]);
  assert.equal(f.locationReads(), 0);
  assert.equal(f.help.hidden, false);
});

test("blocked or missing protocol leaves guidance and a retryable button in the viewer", () => {
  const f = fixture({ blocked: true });
  assert.doesNotThrow(() => f.click(true));
  assert.equal(f.help.hidden, false);
  assert.equal(f.button.disabled, false);
  f.click(true);
  const fixed = ["opengv://open", "_blank", "noopener,noreferrer"];
  assert.deepEqual(f.attempts, [fixed, fixed]);
  assert.equal(f.locationReads(), 0);
});

test("a disabled, embedded or insecure viewer cannot start the OS protocol", () => {
  for (const options of [{ secure: false }, { nested: true }]) {
    const f = fixture(options);
    assert.equal(f.handlers.length, 0);
    f.click(true);
    assert.deepEqual(f.attempts, []);
    assert.equal(f.button.disabled, true);
    assert.equal(f.help.hidden, true);
  }
  const f = fixture(); f.button.disabled = true; f.click(true);
  assert.deepEqual(f.attempts, []);
  assert.equal(f.help.hidden, true);
});
