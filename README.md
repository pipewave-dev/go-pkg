## Run as a container

`pipewave-server` (`cmd/pipewave-server`) packages the pipewave realtime core
as a standalone container: a REST admin API replaces direct Go method calls,
and signed HTTP webhooks replace the injected `types.Fns` hooks, so
non-Go backends (Node, Python, PHP, Java, ...) can integrate without writing a
Go host. See the design doc for the full rationale and REST mapping table:
[`docs/feats/2026-07-17-rest-api-container-design.md`](docs/feats/2026-07-17-rest-api-container-design.md).

### Config

Copy [`server-config.example.yaml`](server-config.example.yaml) and point
`SERVER.CALLBACKS.BASE_URL` at your application backend's callback endpoint.
**Note:** env-var overrides (e.g. `APP_SERVER__ADMIN_ADDR`) are currently non-functional due to a known `pkg/koanf` bug; use additional YAML override files passed via the comma-separated `-config` flag instead (as the docker-compose service does).

### Metrics

Set `METRICS.ENABLED: true` to expose Prometheus metrics on a dedicated
listener (`METRICS.PORT`, default `9090`, path `METRICS.PATH`, default
`/metrics`). The listener is separate from the client (`:8080`) and admin
(`:8081`) listeners and requires no API key, so Prometheus can scrape it
without admin credentials — keep the port unexposed to the internet.

```bash
curl -s localhost:9090/metrics | grep pipewave_
```

Exported metrics: connection lifecycle
(`pipewave_connections_active`, `pipewave_users_active`,
`pipewave_connections_accepted_total`, `pipewave_connections_rejected_total`,
`pipewave_connection_duration_seconds`), inbound client messages
(`pipewave_client_messages_total`,
`pipewave_client_message_duration_seconds`), outbound callbacks
(`pipewave_callback_duration_seconds`, `pipewave_callback_errors_total`,
`pipewave_callback_retries_total`, `pipewave_callback_dropped_total`,
`pipewave_callback_breaker_open`), and `pipewave_build_info`.

`msg_type` is client-controlled, so only values listed in
`METRICS.MSG_TYPE_ALLOWLIST` get their own label; everything else is
reported as `other`.

Go embedders: `pipewave` never installs a global OTEL `MeterProvider`. Set
your own before calling `pipewave.New()` and pipewave's instruments flow into
your registry; set none and every metric call is a no-op.

### Callback transport modes (webhook / pubsub)

Events fall into two classes:

| Class | Events | Transport |
|-------|--------|-----------|
| Class-1 (sync, response required) | `inspect_token`, `handle_message`, `on_new_connection` | **always webhook** |
| Class-2 (async, fire-and-forget) | `on_new_connection_established`, `on_close_connection`, `on_read_error`, `on_write_error`, `message_received` | `webhook` (default) or `pubsub` |

Set `SERVER.CALLBACKS.TRANSPORT: pubsub` to route Class-2 events through a NATS JetStream broker instead of HTTP webhooks. Each event publishes to subject `{SUBJECT_PREFIX}.{event_type}` (e.g., `pipewave.events.on_close_connection`); backends can subscribe to the wildcard `pipewave.events.>`. The event envelope is **identical** to the webhook envelope, so existing parsing code can be reused without modification. Note that `SERVER.CALLBACKS.BASE_URL` is still **required** in pubsub mode because Class-1 (sync) events continue to use HTTP webhooks.

#### Which transport should you pick?

| | `webhook` (default) | `pubsub` |
|---|---|---|
| **Extra infrastructure** | none | a NATS JetStream broker to run |
| **Durability of Class-2 events** | in-memory retry — events are **lost** when the queue fills (>1024 pending), when retries are exhausted, or on restart/crash | persisted by the broker before ack; survives a server restart |
| **Consumers** | one HTTP endpoint | many independent consumers; per-event-type subjects allow routing |
| **Back-pressure** | server pushes at its own pace | consumer controls its own pace (explicit ack/nak) |
| **Effect on `/healthz`** | none | returns 503 while the broker connection is down |

Pick **`webhook`** for the simplest deployment, when your backend already exposes an HTTP endpoint with a single consumer, and losing the occasional async event is acceptable.

Pick **`pubsub`** when Class-2 events must not be lost (audit trails, billing, state synchronisation), when several independent services need the same event stream, or when consumers need to control their own consumption rate.

Switching transports does **not** change the payload format — the envelope is identical in both modes, so backend parsing code carries over unchanged.

In `pubsub` mode:
- **Ed25519 signatures do not apply** to Class-2 events (authentication belongs to the broker layer); Class-1 events remain signed.
- **Ping and circuit breaker** only affect Class-1 (webhook) health probing and retries.
- `meta.id` is set as the NATS `Nats-Msg-Id` header so JetStream can deduplicate.
- **`/healthz` reflects broker health**: losing the NATS connection makes the admin `/healthz` endpoint return 503. If you wire that endpoint to a Kubernetes readiness/liveness probe, a broker outage will take the pod out of service — which also drops live WebSocket connections, even though Class-1 traffic would still work over webhook.

See `examples/pubsub-backend` for a working example backend.

### Push notifications (FCM)

FCM only accepts **device tokens** — it has no notion of sending to a user, and
Google is explicit that maintaining the user→token mapping is the application
server's job. Pipewave implements that layer and can optionally push when the
target user has no active connection.

Enable with `PUSH.ENABLED: true` and point `PUSH.FCM.SERVICE_ACCOUNT_JSON` at
the service account key file.

**`SERVICE_ACCOUNT_JSON` is a file path, not the JSON body.** It has to be:
env-var overrides are currently non-functional (the known `pkg/koanf` bug noted
under [Config](#config) above), so the credential must come from a mounted
file. The container also needs network egress to `fcm.googleapis.com`.

Push is **disabled by default**: with no `PUSH` block, nothing is ever
pushed. That said, a deployment does **not** behave exactly as it did before
this feature existed — the device-registration routes below (`POST
/api/v1/devices`, `DELETE /api/v1/devices/{token}`) are mounted on the client
listener **unconditionally**, regardless of `PUSH.ENABLED`, and are throttled
by `RATE_LIMITER.DEVICE_IP_*` (details below) rather than gated behind push
being on.

**Registering a device** (client-facing, authenticated with the end user's own
token — served on the *client* listener, not the admin one):

```bash
curl -X POST https://your-host/api/v1/devices \
  -H "Authorization: Bearer <user-token>" \
  -d '{"fcm_token":"<token-from-firebase-js-sdk>","platform":"web"}'
```

```bash
curl -X DELETE https://your-host/api/v1/devices/<fcm_token> \
  -H "Authorization: Bearer <user-token>"
```

`user_id` is **always** taken from the inspected token and never read from the
request body, so a caller cannot register a device against someone else's user
id.

These two routes carry no admin API key, and each request triggers one
synchronous `inspect_token` webhook to your backend — so they are throttled per
client IP via `RATE_LIMITER.DEVICE_IP_RATE` / `DEVICE_IP_BURST` (defaults `2`
and `10`), returning **429** when exceeded. Behind a proxy, also set
`EXTRACT_HEADER.IP_HEADER`, otherwise every client shares the proxy's bucket and
the whole fleet throttles as a single caller.

**Sending with a push fallback:**

```bash
curl -X POST https://your-host:8081/api/v1/messages/user \
  -H "Authorization: Bearer <admin-api-key>" \
  -d '{"user_id":"alice","msg_type":"chat","payload":"aGVsbG8=",
       "push":{"title":"New message","body":"You have 1 message"}}'
```

No `push` field → **never** pushes. That is the default.

#### Known limitations — read before enabling

These are real constraints, not caveats to skim:

- **"Offline" means `CountActiveConnections == 0`, nothing more.** Pipewave
  cannot distinguish "closed the app" from "briefly lost signal", so a user who
  is mid-reconnect may receive **both** the websocket message and a push. This
  is a deliberate trade-off: a duplicate notification beats a missed one.
- **A tab that is open but frozen by the browser will NOT get a push.** Its
  connection still counts as active, so the offline condition is not met.
- **Push is best-effort.** A push failure never fails `SendToUser`.
- **Only `UNREGISTERED` reaps a token.** `INVALID_ARGUMENT` is never treated as
  a dead token, because FCM also returns it for a malformed payload — reaping on
  it would delete every recipient's token on a single bad message.
- **FCM caps 240 messages/minute/device.** Do not mirror every realtime event to
  push.
- **`push` combined with `ack_timeout_ms` is rejected with 400.** Waiting for an
  ack from a user who is offline is a contradiction.
- **Stale devices are only swept when you trigger a cleanup.** Registrations
  unseen for longer than `PUSH.STALE_AFTER` (default `720h`) are deleted by
  `POST /api/v1/maintenance/cleanup` on the admin listener (Go embedders:
  `Services().CleanUp(ctx)`). Pipewave does not schedule this itself — call it
  periodically, e.g. from a cron job, or stale device rows accumulate.

**Web client requirements:** HTTPS, `firebase-messaging-sw.js` served from the
**root** of the domain, a VAPID key, and `Notification.requestPermission()`.
**iOS Safari requires 16.4+ AND Add to Home Screen** — a normal Safari tab
cannot receive push at all.

### Callback contract

Every webhook is an HTTP POST to `SERVER.CALLBACKS.BASE_URL` with a signed
JSON envelope:

```json
{"data": {...}, "meta": {"sent_at": 1737100000000, "id": "cb_...", "event_type": "..."}}
```

The `X-Pipewave-Signature` header carries the base64 Ed25519 signature over
the raw request body; verify it against the container's public key
(`GET /api/v1/webhook/public-key`). Reject stale deliveries (`meta.sent_at`
too far in the past) to guard against replay.

Note: for `inspect_token`, the `token` field the callback receives is the raw
`Authorization` header value verbatim, scheme prefix included (e.g.
`"Bearer alice"`, not `"alice"`) — the container does not strip `Bearer `
for you. Production receivers should strip that prefix themselves before
treating the remainder as the credential.

Event types:

| `event_type`        | Class            | Expected response                                                          |
| -------------------- | ---------------- | --------------------------------------------------------------------------- |
| `inspect_token`       | sync, fail-closed | `{"user_id","is_anonymous","metadata"}`                                     |
| `handle_message`      | sync (or async in `forward`/`disabled` mode) | `{"output_type","data"}` (`data` is base64 in JSON)     |
| `on_new_connection`   | sync, fail-closed | any 2xx admits the connection; non-2xx rejects it                          |
| `on_new_connection_established`, `on_close_connection`, `on_read_error`, `on_write_error`, `message_received` (forward mode) | async, retried | any 2xx acknowledges receipt |

A minimal reference receiver implementing this contract, in Go, using only
the standard library HTTP/crypto APIs (portable to any language), lives at
[`examples/rest-backend/main.go`](examples/rest-backend/main.go).

### Build and run

```bash
docker build -t pipewave-server:dev .
```

A `pipewave-server` service is included in [`docker-compose.yml`](docker-compose.yml),
wired to the same `valkey`/`postgres` services used for local development.

### Smoke test

```bash
# terminal 1: infra
docker compose up -d valkey postgres

# terminal 2: stub backend
go run ./examples/rest-backend -addr :9000

# terminal 3: the server (config points BASE_URL at localhost:9000)
go run ./cmd/pipewave-server -config server-config.example.yaml

# terminal 4: drive it
# 4a. health
curl -s localhost:8081/healthz                                # {"healthy":true}
# 4b. admin auth
curl -s localhost:8081/api/v1/webhook/public-key              # 401
curl -s -H "Authorization: Bearer change-me-123" localhost:8081/api/v1/webhook/public-key
# 4c. websocket roundtrip (Authorization: "Bearer alice" -> inspect_token callback
#     receives token "Bearer alice" verbatim -> stub backend echoes it as the
#     user id, i.e. user "Bearer alice", not "alice")
#     issue-tmp-token then connect; easiest with the playground web client or websocat.
#     Non-anonymous callers must also pass X-Pipewave-ID (client-chosen instance/session id).
curl -s -X POST -H "Authorization: Bearer alice" -H "X-Pipewave-ID: alice-device-1" \
  localhost:8080/issue-tmp-token                               # -> {"connToken":"..."}
websocat "ws://localhost:8080/gw?tk=<connToken>"
#     send a frame; expect the echo response produced by the stub backend,
#     and handle_message / on_new_connection lines in terminal 2's log.
# 4d. REST send while the socket is open
curl -s -X POST -H "Authorization: Bearer change-me-123" -H "Content-Type: application/json" \
  -d '{"user_id":"Bearer alice","msg_type":"NEWS","payload":"aGVsbG8="}' \
  localhost:8081/api/v1/messages/user                          # {"sent":true}
#     the frame appears on the websocket.
# 4e. presence
curl -s -H "Authorization: Bearer change-me-123" "localhost:8081/api/v1/presence/Bearer%20alice"  # {"online":true}
# 4f. close the socket -> on_close_connection appears in terminal 2's log.
```

Note: the WebSocket wire frame on `/gw` is a custom binary format (wire protocol
v1), not JSON or msgpack — see [`docs/wire-protocol-v1.md`](docs/wire-protocol-v1.md)
for the byte layout and [`docs/wire-vectors-v1.json`](docs/wire-vectors-v1.json)
for conformance vectors. Frames must be sent as binary WebSocket messages; text
messages are not supported. The frame's `msgType` is the same string as
`handle_message`'s `input_type`/`output_type` in the callback contract above.
