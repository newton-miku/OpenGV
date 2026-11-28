# Private device-ID directory fixture

The QA harness calls `await startDirectory(siteOrigin)` instead of launching the bridge by hand.
It builds this checkout’s `ogv-accountd` and the bridge offline, gives accountd a fresh temporary data directory, and enrolls one temporary receive-only guest. No account, desktop grant or invite is created by the bridge.

## Node contract

- `siteOrigin` must be exactly `http://127.0.0.1:<port>`, with a nonzero decimal port and no path. Use the disposable viewer site’s origin.
- Configure the test viewer with `requestURL` and enter `deviceID` only after its explicit user action. The account service has a separate loopback port.
- After a real viewer request, call `await answer(null)` when no invite is active. To deliver, pass **only** `link.href` already published by the independent private worker. The caller owns that live-link decision, not this bridge. One call handles one pending request; ambiguous multiple requests fail the fixture.
- `answer` returns a copy of cumulative `{claimed, delivered, declined}` after the real host operation succeeds. `health()` returns the same counters synchronously or throws if the private process/protocol failed.
- Always `await close()` in `finally`. It ends the bridge input, allows lease release, stops the dedicated children and removes the temporary directory.

## Private bridge protocol

```text
device-directory DIRECTORY_ORIGIN VIEWER_ORIGIN
```

Both arguments must be distinct, canonical HTTP origins on literal `127.0.0.1`. After the real server issues the guest lease, stdout emits one JSON line, `{"deviceID":"<nine digits>"}`. Each subsequent stdin line is **one JSON value**: `null` for decline, or a string containing the exact worker URL (`VIEWER_ORIGIN/assist/` plus its compact or legacy fragment). Never pass the URL as an argument, put it in a file, print it, or include it in evidence.

The bridge polls with its own guest token. On delivery, the production account client validates the fragment, normalizes it to the deployed legacy payload and seals it to the request’s P-256 viewer key. It sends only the sealed envelope to accountd. A successful operation emits one counter object; EOF requests shutdown. Protocol/HTTP failures exit nonzero with a generic error. No token, invite, envelope, or native authorization result is returned on the pipe.
