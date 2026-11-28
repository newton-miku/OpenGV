# Hosted invite signaling service

This service accepts two WebSocket routes and keeps their rendezvous in memory. It does not listen for media, dial ICE candidates, verify SDP HMACs, or control a desktop. The foreground native host verifies the proof and performs local consent; only its `approve` unlocks an offer and answer. Disconnect, timeout, refusal or shutdown ends the round. No persistent invitations or automatic reconnect.

## Run a local signaling fixture

```sh
go run ./cmd/ogv-invitesignal -viewer-origin http://127.0.0.1:8080
```

The default `-listen 127.0.0.1:0` announces just `SIGNAL_LISTEN=127.0.0.1:<actual-port>` on stdout. With an explicit listen address, the line contains the actual bound address instead. No ICE servers are configured by default. Direct plaintext is a loopback development fixture, not a public endpoint.

## Configure production WSS

- Use `-viewer-origin https://cdn.example.org`, the **origin of the page**, no path or trailing slash. Use its canonical browser serialization (lowercase host, omit default port). The native-only route expects exactly `https://opengv-host.invalid`; it is reserved and cannot be the viewer origin.
- Set `-signal-host signal.example.org` to the **incoming HTTP Host header**, not the viewer origin. Set a non-default port explicitly if that is what the client or proxy sends. The service never accepts `X-Forwarded-Host` as authority.
- For a direct service on a LAN/container interface, explicitly pass a literal IP:port via `-listen` and both PEM paths `-tls-cert` / `-tls-key`. TLS 1.2+ is required for every non-loopback listener.
- For a reverse proxy, terminate public WSS at the proxy, bind this broker to a private loopback socket (for example `-listen 127.0.0.1:8844`), preserve the allowed public Host, and forward both `/v1/host` and `/v1/viewer` with their WebSocket upgrade and the original Origin. If the proxy deliberately sets a fixed upstream Host, pin that exact value instead and enforce the public host at the proxy. Do not expose the upstream HTTP port.
- Limits count **direct TCP peer IPs**. A proxy therefore shares one source bucket across its users. Apply client-IP rate limits at the proxy and choose explicit upstream caps; spoofable `X-Forwarded-For` never grants a fresh bucket. Keep body/header logging and request capture off; never log Authorization, SDP, a ticket or TURN credentials. Configure proxy idle timeouts to allow the normal ~20s app heartbeat.

## Optional ICE and authentication

`-stun-url` and `-turn-url` are repeatable, for a total of at most eight operator-supplied URLs. They are returned **only after approval**. No automatic public STUN fallback, media relay, ICE address resolution or TURN allocation occurs at this service.

TURN requires `-host-key-file`: a private file containing the unpadded base64url encoding of 32 random bytes (43 characters; optional final LF/CRLF). Only native `/v1/host` may send `Authorization: Bearer <host key>`. Browser auth headers are rejected. Origin is a role guard, **not** authentication for non-browser callers: enable the host key for private host issuance even without TURN. Provision the host key privately to authorized native operators, not in the static viewer, public downloads or command-line values.

The TURN service and the signaling service must share a **different** high-entropy secret. Read it from a private `-turn-secret-file` or `OGV_TURN_SECRET` (only one), 32–4096 printable ASCII bytes, no whitespace; a secret file may have one final LF/CRLF. Protect secret and TLS key files with OS permissions. Both TURN-REST usernames are distinct `expiry:nonce` values; the shared key is never issued. Credential lifetime starts at approval (default 35m), must cover total negotiation + active time + 30s clock margin, and may not exceed 3h. Keep the TURN and broker clocks synchronized. There is no v1 credential refresh or renegotiation: end the active round and manually create a new invitation. A previously issued credential may remain usable at TURN until its expiry; enforce relay ACLs, quotas and permitted peers at TURN itself.

Default absolute lifetimes: first message 5s; unclaimed ticket 300s; local approval 90s; both negotiation messages together 90s; active after answer 30m. Pings never extend deadlines. `-help` lists hard-bounded duration and resource flags. Defaults are 256 rooms / 512 sockets, at most 8 rooms / 32 sockets and a 60/min upgrade token bucket per direct source. Each socket allows at most 8 app messages per sliding 5s and 1 MiB total received WebSocket bytes, 2 KiB control JSON, 256 KiB signaling JSON and 128 KiB decoded SDP. Invalid roles, message order or fields fail closed.
