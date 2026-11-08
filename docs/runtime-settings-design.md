# Runtime settings, connection status and timer-wheel reuse

Date: 2026-11-03. Status: requirements and proposed API/UX contracts.

The newer [HA reconnect recovery and command queue capacity design](ha-recovery-and-command-capacity-design.md) specifies fresh automation execution after connection loss. It is implemented; the ordinary reconnect timer-survival policy below describes the earlier contract and is superseded.

The first settings, connection-status and entity-control implementation is now available; see [README](../README.md) and [implementation phases](implementation-phases.md). Runtime settings and entity registrations are persisted. The `app_settings` table/editor below remains a broader requirement for configurable automation instances, beyond the first entity-control slice.

This extends the [Go API conversion design](appdaemon-api-conversion-design.md). “SQLL” is interpreted as SQLite, consistently with the previous project discussions. Each service image has one Home Assistant connection profile and a persistent local SQLite database. App callbacks, cache and timers remain owned by G1; storage and network work remain asynchronous.

## Required settings

| Setting | Requirement | Validation / presentation |
|---|---|---|
| `hass_url` | HA base HTTP(S) URL, for example `http://homeassistant.local:8123` | Require an absolute `http` or `https` URL with a host. Support port and reverse-proxy path prefixes. Reject embedded user/password, query strings and fragments. Derive the websocket and REST endpoints centrally. |
| `access_token` | HA long-lived access token used for websocket authentication and authorized HTTP requests | Required on initial setup. Mask the input. Editing uses “Replace token”; omitting the field keeps the stored token, while an explicitly empty value is invalid. A masked placeholder is never sent as a replacement. |
| `timezone` | IANA timezone name, for example `Asia/Jerusalem` | Validate using Go's timezone loader. Prefill the browser timezone, falling back to UTC, and save the explicit selection. Show the current date/time in the selected zone. Package timezone data with the binary/image so minimal containers work. |

The base URL is the user setting; the user need not enter `/api/websocket`. Derive `ws` from `http` and `wss` from `https`, append the API path once, and preserve an optional proxy prefix. TLS certificate validation stays enabled for HTTPS/WSS. Validation of shape does not imply that the target is reachable or credentials are accepted; the connection test checks those separately.

The database path, persistent volume mount and HTTP listen address are deployment/bootstrap settings, because they are needed before the settings editor can run. Proposed database path: `/data/appdgo.sqlite` on a mounted persistent volume. The three settings above must be editable through the UX without rebuilding an image or editing a file.

Per-app configuration is also stored in SQLite, separately from the connection profile. For `SimpleTimerOff`, that includes `input_start`, `input_time`, `switchs`, and the enabled state of the configured instance. Core connection settings apply to the service; app settings apply to the named app instance.

## Settings UX

Expose a service-level **Settings → Home Assistant** page. On a new installation it shows “Not configured”; apps that require HA remain inactive until setup completes. The settings UI and diagnostic status remain available during connection failures.

```text
Home Assistant settings

Server URL        [ http://homeassistant.local:8123          ]
Access token      [ ************************************** ]  [Replace token]
Timezone          [ Asia/Jerusalem                       v ]
Local time          <current time rendered in this zone>

[Test connection]                         [Save and connect]

Live connection:    Ready
Server:             http://homeassistant.local:8123
HA version:         <reported version>
Connected since:    <timestamp>
Last heartbeat:     <timestamp and age>
State sync:         Complete     Subscriptions: Active
Settings:           Saved revision 3 / Applied revision 3

[Reconnect]         Last error: none
```

The token stars are a visual placeholder, not a copy of the actual token. A read-only response reports `token_configured: true/false` and never returns the stored token. Settings reads, operation status, SSE, error messages and logs must all redact credentials. The settings routes use the service's owner/admin access boundary.

**Test connection** submits the current draft to a temporary worker connection. It checks endpoint reachability, TLS where applicable, websocket authentication and a ping/pong exchange. It performs no device actions, does not change SQLite, and does not replace the running session. When editing, the backend may reuse the existing stored token if the user has not entered a replacement. Label the result “Draft connection test passed — not saved”; this is distinct from the live runtime badge. Associate the result with the exact form version and invalidate it when the form changes. A successful auth/ping test does not establish that every requested subscription is authorized or an app's entities are usable.

**Save and connect** validates the form, submits an asynchronous durable save and shows progress: `Saving → Saved → Connecting → Authenticating → Synchronizing → Ready`. Show field errors, storage errors, invalid-token errors and network/TLS errors where they occur. A connection failure after a successful save must read “Saved; connection failed,” and retain the saved configuration for correction. The app must not report the HA session ready merely because SQLite accepted the settings.

After initial setup, the same button may read **Save and apply**. **Reconnect** retries the saved/applied profile without changing settings. Show the current connection badge in the shared service header as well as on the settings page, with a link to the diagnostic detail. The page receives status through SSE or polls the copied status endpoint.

## SQLite persistence and async save/apply

Use a dedicated SQLite worker. G1 owns the in-memory settings and revisions; HTTP handlers send requests to G1; the worker receives a copied candidate and returns a committed revision or error through a result channel. Reuse the boundary from the [dns_monitor SQL writer design]($HOME/scratch/dns_monitor/docs/async-sql-write-design.md), with acknowledged transactions for configuration. Coalescing reconstructable snapshots must not silently discard an accepted settings save.

Proposed minimal schema:

```sql
CREATE TABLE runtime_settings (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    revision INTEGER NOT NULL CHECK (revision >= 1),
    hass_url TEXT NOT NULL,
    access_token TEXT NOT NULL,
    timezone TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE app_settings (
    app_id TEXT PRIMARY KEY NOT NULL,
    revision INTEGER NOT NULL CHECK (revision >= 1),
    enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    config_json TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
```

Store timestamps in UTC. Version schema migrations and validate typed app configuration before enqueueing it. The token must remain recoverable so the service can authenticate after restart; hashing it would not meet that requirement. The baseline schema stores it as a secret value in SQLite. SQLite does not encrypt it automatically: restrict the database/volume and backups, including journal files, to the service owner. Application-managed encryption would need a separate external key-management decision and is not implied by this schema.

The save sequence is:

1. Read the redacted settings and current saved revision into the form. First setup uses expected revision 0.
2. HTTP decodes the candidate and asks G1 to admit it. G1 validates it and returns an operation ID immediately after admission; the HTTP response is `202 Accepted`.
3. The SQLite worker checks the expected revision and writes the complete candidate in one transaction using prepared statements. Compare-and-swap must be enforced in the transaction; two requests based on the same revision must not both succeed.
4. After the commit result returns to G1, advance `saved_revision`. Only now show “Saved.” A conflict or failed write leaves the saved and active settings unchanged.
5. G1 installs the committed settings and advances `applied_revision`, then tells the connection supervisor to apply them. “Applied” means selected by the local runtime, not authenticated/ready in HA. The following connection phases have their own status.
6. Publish save, apply and connection progress through the operation/status API. A failed connection does not roll back the committed settings or silently reconnect to an older server.

On restart, load the last committed settings before activating apps and reconnect automatically. A synchronous load before G1 begins live processing is acceptable. Empty settings lead to setup mode. A database read/migration failure is a storage fault, not a fresh installation; surface it rather than quietly replacing the database. All runtime saves go through the worker. The durable settings/configuration do not by themselves persist v1 timer-wheel state.

### Behavior when settings change

| Change | Proposed behavior |
|---|---|
| First setup | Commit, install settings, connect/authenticate, hydrate subscriptions/cache, then initialize HA-dependent apps |
| Token replacement at the same URL | Reconnect with a new session generation; invalidate old observation continuity and reset stable-for qualification timers; ordinary delay timers can continue under the existing disconnect policy |
| HA URL change | Fence the old session, reject unsent old-target commands, stop/reinitialize HA-dependent app generations and cancel their old in-memory timers; activate them against the new target only after synchronization |
| Timezone only | Update G1's location, recompute pending calendar occurrences and suppress superseded firings; elapsed-duration timers keep their deadlines and HA stays connected |
| Save failure | Keep the existing running configuration; show the failed operation |

Inform the user beside the URL field that changing servers reinitializes apps and cancels their in-memory timers. Actions already handed to the old HA server can still execute and may have unknown outcomes; they are never replayed automatically against the new target. Calendar recalculation follows the existing DST/missed-run policy and must not duplicate an occurrence already fired.

## Connection status contract

Status is live runtime state, not a persisted `connected` boolean. After restart it is recomputed from the new session. Expose at least these phases:

| Phase | UX meaning |
|---|---|
| `unconfigured` | Required settings have not been saved |
| `connecting` | Resolving/dialing/TLS handshake in progress |
| `authenticating` | Socket is open, authentication is pending |
| `synchronizing` | Authenticated; required subscriptions and observation-cache bootstrap are pending |
| `ready` | Authenticated, recent heartbeat, active subscriptions and initial cache reconciliation complete |
| `reconnecting` | A previous usable session was lost; retry is scheduled |
| `auth_error` | HA rejected the token; user correction or an explicit retry is needed |
| `connection_error` | Endpoint/TLS/network/protocol failure; show the last redacted cause and retry plan |

Track `transport_connected`, `authenticated` and `ready` separately. The badge “Connected — synchronizing” must not look identical to “Ready.” Core synchronization can be complete while particular entities are missing/unknown/unavailable; show affected app/input readiness separately rather than treating every unavailable sensor as a broken websocket.

The copied status includes the selected URL, reported HA version, session generation, saved/applied revisions, connected-at time, last received message, last successful heartbeat, subscription/cache-sync state, reconnect attempt/next retry time, and last redacted error. Track storage health separately from network health. A quiet event stream is healthy if its heartbeat succeeds.

Proposed internal defaults are a heartbeat every 30 seconds, a 10-second response deadline, and bounded reconnect backoff from 1 to 30 seconds with jitter. These are defaults for implementation review, not extra required form fields. Network failures retry automatically; an explicitly rejected token remains visibly actionable instead of repeatedly trying the same credential at high frequency. **Reconnect** can trigger a new attempt.

Connection workers report events through channels; only G1 changes the public status/cache validity and dispatches callbacks. A worker cannot set `ready` directly. On detected disconnect, G1 immediately clears live readiness, invalidates observation continuity and applies the existing reconnect rules. UI changes are delivered without requiring a page reload.

## HTTP contract for the UX

| Endpoint proposal | Purpose / result |
|---|---|
| `GET /api/settings/runtime` | Redacted saved settings and revision, plus applied revision and whether a token is configured |
| `PUT /api/settings/runtime` | Candidate with expected revision; `202` and operation ID after admission; saved/apply result follows later |
| `POST /api/settings/runtime/test` | Draft-connection test; `202` and test operation ID; draft is neither saved nor activated |
| `GET /api/runtime/status` | Copied live connection, sync and storage health |
| `POST /api/runtime/reconnect` | Admit a reconnect request for the selected profile; return operation ID |
| `GET /api/operations/{id}` | Redacted operation progress/result for save, test or reconnect |
| `GET /api/runtime/events` | SSE status/operation updates; polling is an acceptable initial UI implementation |

Immediate validation and admission failures return errors directly. A revision conflict discovered during commit settles the accepted operation as a conflict; the UI reloads the current revision and preserves the user's unsaved edits for review. A browser disconnect does not cancel a save that may already have committed. After reconnecting the page, read the saved revision and live status rather than assuming its last operation was lost. All endpoints operate through G1 request/reply admission/snapshots rather than reading its state from HTTP goroutines.

## Required reuse of the dns_monitor timer wheel

Reuse the existing pure-Go implementation at [`internal/timerwheel/timerwheel.go`]($HOME/scratch/dns_monitor/internal/timerwheel/timerwheel.go). Its inspected public boundary is `New`, `Start`, `Stop`, `OnTick`, `ActiveTimers`, and `Timer.IsRunning`. The SDK facade supplies `RunIn`, `RunAt`, repeating schedules, cancellation and reset on top of it.

Use a pinned source copy in this project's `internal/timerwheel` initially, retaining applicable licensing and recording source revision/content provenance. The current source lives in another module's `internal` tree, so it is not a normal cross-module import. Extracting it into a small shared module is a later distribution option. Do not copy the inventory/DNS service or introduce a replacement scheduler as part of this requirement.

- G1 alone calls the wheel. A worker sends a plain tick event every 100 milliseconds; the G1 tick handler advances the wheel once and dispatches bounded batches of due and deferred callbacks.
- The wheel resolution is 100 milliseconds, with 1024 slots and the existing hierarchical levels. These are internal runtime parameters, not required user settings. Review the resolution/horizon against the SDK's accepted durations.
- Map immutable SDK timer handles to private wheel timer objects and exact monotonic deadlines. Wheel callbacks enqueue G1-owned due records; invoke app callbacks only through the regular G1 dispatcher after checking app/timer generations.
- `RunIn` maps to `Start`; cancel maps to `Stop`; reset invalidates the old firing generation and performs stop/start; absolute and calendar schedules first compute the next deadline. Timezone affects calendar conversion, not elapsed-minute timers.
- Per the 2026-11-04 decision, advance once per received tick without elapsed-time catch-up. Ordinary events and HTTP requests do not advance the wheel. Timers can run late if G1 falls behind. Bound app dispatch work and total admitted timers; `OnTick` itself drains its active buckets.
- Check the exact stored deadline before dispatch so hierarchy/resolution rounding cannot cause an early callback. Keep a deadline pending/rearm it if a wheel wake occurs early.
- The source converts durations to `uint32` ticks and clamps larger values. The SDK must reject unsupported durations or chain them against their full stored deadline; it must not silently fire a clamped long timer early. Guard duration-rounding arithmetic from overflow.
- Timer registrations are in memory. Settings and app definitions survive restart in SQLite; restoring a running automation countdown requires explicit application-level durable deadlines, as in the alarm design.

## Acceptance requirements

1. On a fresh persistent volume, the UI requests URL, token and timezone, with clear validation and draft connection-test results.
2. Saving persists the full profile atomically; a restart restores it and reconnects without asking for the token again. Per-app configuration also survives restart.
3. A slow/failed SQLite write does not block G1 or produce a false “Saved”; conflicting revisions cannot overwrite each other silently.
4. API responses, events and logs never expose the token. An unchanged edit preserves it; replacing it reconnects with the new credential.
5. The header/page distinguish socket-open, authenticated, syncing and ready; wrong credentials, a dropped connection and successful reconnect produce visible live state changes.
6. Relative timers keep their deadlines when only timezone changes. Calendar schedules use the saved timezone, including the defined DST behavior.
7. `SimpleTimerOff` runs on the reused wheel: start once on on, cancel on off, and fire in G1 after the configured duration. Ticker delays, queued stale firings and reconnects obey the API design.

These requirements describe the broader contract. The initial implementation reuses the wheel and provides settings persistence, entity registration/control and status polling; the implementation phases document records verified behavior and remaining scope.
