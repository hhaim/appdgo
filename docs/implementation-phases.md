# Backend and entity-control implementation phases

Started: 2026-11-03. Working directory: `$HOME/scratch/appdgo`.

## Scope

The initial slice implemented SQLite settings for HA URL/token/timezone, a persisted entity watch list with on/off controls, a channel-based HA websocket worker, G1-owned cached state/change callbacks, and relative timers using the dns_monitor wheel. Later sections record the app platform and calendar/HA SDK extensions.

## Phases

- [x] 1. Inspect project decisions and identify reusable dns_monitor wheel/CSS/HTML and existing dependency versions.
- [x] 2. Create the Go service/module, copy the wheel and UI styling with provenance, and implement SQLite persistence/worker.
- [x] 3. Implement websocket authentication, selected-entity state stream, command/result correlation, heartbeat and reconnect.
- [x] 4. Implement G1 runtime, cached state callbacks, relative timers/cancellation, settings and entity operations.
- [x] 5. Implement embedded settings/entity UX and HTTP API with async operation status.
- [x] 6. Add focused runtime/storage/websocket integration checks; run build, tests/race checks and browser/static checks where available.
- [x] 7. Document startup/use, record completed behavior and remaining work, and review the final changes.
- [x] 8. Add ./b build and ./b run with local Docker Compose packaging, persistent SQLite and localhost-only publishing; verify build/run.
- [x] 9. Add ./b kill as a stop alias preserving the SQLite volume; update wrapper help and usage documentation.

## Progress and evidence

### Phase 1 — complete

- Confirmed this repository currently contains design documents and the project skill, with no runtime implementation.
- Reviewed the G1 ownership, SQLite commit acknowledgement, URL/token/timezone, connection readiness and relative timer requirements.
- Located `dns_monitor/internal/timerwheel/timerwheel.go`, the embedded HTML shell and shared `internal/api/static/styles.css`.
- Identified existing source-project websocket and SQLite dependencies for a small pinned dependency set.

### Phases 2–5 — complete

- Added a Go module, executable, SQLite schema/startup loading and dedicated bounded SQL worker. Settings save uses transaction revision checks and is applied after commit. Entity registrations persist in the same database.
- Copied the dns_monitor wheel and existing tests, shared CSS and HTML shell; recorded source SHA-256 values in `reused-assets.md`. HTML is adapted for the AppDGo settings/entity screens.
- Added a websocket I/O worker using channel messages. G1 owns command IDs/results, entity deltas, heartbeat/reconnect timers and callbacks. Subscriptions deliver initial state and later changes; initial hydration does not replay app state-change callbacks.
- Added the callback-scoped `AppContext`, declared app read dependencies, state listeners, async on/off commands and completion callbacks, and RunIn/CancelTimer/ResetTimer APIs backed by the reused wheel.
- Added settings/test/reconnect and entity on/off/timer UX, async HTTP operation endpoints, redacted token reads, polling status, and localhost-default access with optional administrator authentication.
- Pinned cached source-project websocket/SQLite dependencies. The shell's default Go 1.18 is too old; checks use the installed `/opt/homebrew/bin/go` (Go 1.26.2).

### Phase 6 — checks completed

- `go test -race ./...` passed for the runtime, storage, reused wheel and HTTP packages. Tests verify durable restart, token redaction, revision conflict/write failure, unsupported migrations, callback/cache ordering and copying, timer deadlines/cancel/reset, uncertain-command non-replay, HTTP auth/origin protections and the compiling SimpleTimerOff example.
- The Playwright flow passed in installed Chrome: draft connection test, durable save, entity add/on, timed off, timer cancellation, redacted settings and mobile-width overflow/JavaScript checks. Desktop and mobile screenshots are captured under `/private/tmp/appdgo-ui-screenshots` for visual review.
- Browser tooling initially expected an absent bundled Chromium; switched the optional check to installed Chrome. The protected test fixture uses explicit HTTP credentials. These were test-environment fixes, with the backend authentication behavior checked separately.
- Review corrected preservation of the form's base revision during polling and blocked edits while a save is pending. Review also added schema-version guards, callback-scoped ownership checks, monotonic timer admission limits and reserved timer capacity for system heartbeat/reconnect work.
- Timezone files are loaded outside G1; the actor uses the loaded immutable location for status formatting. The process-dependent `Local` timezone is rejected in persisted settings.

### Phase 7 — complete

- Added `README.md` with Docker/native startup, setup/entity UX, real SDK/HTTP contracts, ownership rules, the compiling SimpleTimerOff example, test commands and explicit remaining scope.
- `go vet ./...`, the native binary build and JavaScript syntax checks passed. Copied wheel/tests/CSS content hashes still match the source project.
- Inspected desktop entity controls and mobile settings form screenshots and corrected status-strip contrast and table spacing. Checked documentation links/fences.
- The native preview served the UI and redacted status successfully; it was then stopped to release port 8080 for the requested Docker workflow.

### Phase 8 — complete

- Added executable `./b build`, `./b run`, `./b stop`, `./b logs` and `./b status`, plus a multistage `Dockerfile`, `compose.yml` and a build-context ignore file excluding local databases/secrets.
- `./b build` passed using the Go 1.25 Alpine builder. `./b run` rebuilt the current source and started a healthy `appdgo-appdgo-1` container with `127.0.0.1:8080` publishing.
- Verified container UID/GID 10001, writable `/data/appdgo.sqlite` with mode 0600 on the persistent `appdgo_appdgo-data` volume, and live 200 responses from health, redacted settings and runtime status endpoints.
- Docker health is process liveness and works before HA is configured. The UI/status API distinguishes actual HA readiness. The Compose local-container mode permits the localhost-only published listener; optional Basic authentication remains available.
- Final race tests, static analysis, shell syntax and Compose configuration validation passed after Docker listener/health changes.

## Remaining scope

- Domain-wide state subscriptions are explicitly excluded. Full listener duration/oneshot options, history/template adapters and recovery of running timers remain later work.
- Sunrise/sunset, weekly/dated schedules, generic services, event listeners/publication, HA representation-state writes and the persisted app-instance editor are now implemented in the extensions below.
- Real HA verification requires configured credentials; all automated integration/browser checks use a local fake HA server without operating real devices.

## Status

**Complete for the requested initial slice.** The initial Docker setup used `http://127.0.0.1:8080` and retained SQLite data through `./b stop`. That historical run does not deploy later source changes. All checks used local fake HA data; no real HA credentials or devices were used.

## Event driven multi-app SDK extension — 2026-11-04

- Keep GetState as a deep copied, immediate cache read in G1; state transitions dispatch after applying the cache update.
- Add HA event listeners with per-type shared subscriptions, exact data filters, copied payloads, owner-scoped cancellation/inspection and reconnect restoration. Subscription rejection is visible in app status.
- Add generic asynchronous service calls, copied inputs and later HA JSON results. Existing on/off wrappers use the same command path.
- Add local-time RunAt (once) and RunIt (daily), timezone recalculation, DST gap/fold policies and skipped missed occurrences. Relative timer behavior is preserved.
- Use globally increasing app generations to fence old completions after an app ID is reused. Avoid reconnecting when adding/removing an app leaves the entity filter unchanged.
- Move the SimpleTimerOff app into apps/simpletimeroff/main.go. Add apps/eventservice/main.go and a runnable examples/multiapp host. Each constructor creates an independent object with private in-memory fields.
- Verification results are recorded after final checks in task_plan.md.

## App backend/API/UX packaging — 2026-11-05

- Each example app owns main.go, api.go and embedded ux/ assets. /api/apps/{id}/... executes its handler in G1; /apps/{id}/... serves its screen. The shared UI discovers registered apps.
- SimpleTimerOff status/start/cancel and EventService status/trigger APIs use the same private app objects as event/timer/service-completion callbacks.
- Verified separate timer instances, app-route auth/header/method rules, stopped-app routing and JSON copies through the owner bridge. Full race tests, vet, host builds, JavaScript syntax and desktop/mobile browser checks passed against fake HA.

## Configured app platform — 2026-11-05

- Added public CDB/CDBV infrastructure adapted from dns_monitor, app-owned statistics, G1 counter reads and labeled Prometheus metrics.
- Added SQLite schema version 2 for revisioned JSON app instances and redacted PageFire settings. The host registers built-in app types and restores enabled instances.
- Added generated typed forms/JSON editing, descriptions/help, create/edit/enable/disable/delete and per-app counter UX.
- Added bounded worker-backed PageFire start/stop/info notifications and optional G1 completions, ingestion receipts, no credential redirects and no automatic retries. Tests use fake receivers.
- Initially reviewed all 32 heat_app.py classes (30 apps + 2 helpers): 16 pass, 16 fail. The later SDK extension changes this to 31 pass and one excluded domain-subscription case. No Python apps are rewritten/deployed. See heat-app-conversion-review.md.

## Schedule and HA SDK support — 2026-11-05

- Added the shared `ada` model with legacy JSON compatibility and Sunday=1 through Saturday=7 numbering, correct hour/week comparisons, DST-aware windows and first-rule priority.
- Added `RunDaily`, `RunAtTime`, `Now`, owner-scoped `RegisterSchedule`/inspection/cancellation, startup/current-phase reconciliation, mode changes and Hebcal date templates using supplied dates/offsets. Reconnect reconciles the active phase after cache readiness.
- Added copied HA event publication (`FireHAEvent`/`FireEvent`) and ordered, bounded, session-cancelled asynchronous REST representation writes (`SetState`). Only subscribed observations change the cache; uncertain operations are never replayed.
- Added cached sun queries and recurring signed-offset sunrise/sunset timers, requiring an explicit `sun.sun` dependency and actual HA predictions.
- Domain-wide subscriptions are excluded. The updated conversion review is 31 pass, one fail as written; no legacy apps have been ported by this addition.
- Full race suite, vet and both host builds passed. New tests cover weekly boundaries/Sunday/week wrap, DST gaps/folds, first-match modes, startup/cancellation/ownership, Hebcal dates/offsets/duplicates, quota rollback, reconnect, sun predictions, publication and ordered state-write I/O/cache isolation/cancellation. All network checks use local fake servers.


## YAML configuration metadata and live tuning — 2026-11-05

- Added embedded ordered YAML metadata, shared Schedule configuration types and backend validation for nested object/array schemas, defaults and bounds.
- Added database schema v3 configuration-version tracking, state-preserving live config assignment after SQLite commit and explicit per-instance restart with generation fencing. Structural edits remain wholly pending against the active configuration.
- Migrated existing app metadata to embedded YAML, added EventService's optional reusable Schedule block and included the CWaterMonitor metadata/typed factory adapter as an integration example.
- Generated forms include groups, units, sliders, entity suggestions/list selection, optional nested blocks and Schedule rule editors. The UI exposes saved/applied revisions, restart-required status and per-instance restart.
- Full race tests, vet, and Playwright desktop/mobile fake-service checks passed. Storage/lifecycle tests include blocked/failed SQLite writes, conflicting revisions, preserved app state, isolated restart, service restore and unsupported schema versions. The Python water automation and live deployment were not changed. See [configuration metadata](configuration-metadata.md).


## Standalone HASS simulator and startup profiles — 2026-11-05

- Added `cmd/hasssim`, a separate Docker build and persistent home state, with eight seeded entities and controls for state/attributes/brightness plus adding entities.
- Implemented the HA websocket/REST subset used by AppDGo: authentication, selected state subscriptions, event subscriptions/publication, on/off/toggle and number service calls, and REST state writes. Observations use the normal runtime pipeline.
- Added a JSON event firing form and live event viewer with exact-type filtering, pause/resume and clear.
- Added real/sim startup profiles and UI labels, automatic initial sim connection/watch list/two demo apps, separate Compose projects/ports/volumes, and `./b run_sim`, `./b kill_sim`, build/log/status helpers. PageFire implementation unchanged.
- Verified full Go race suite and vet, installed package race tests/vet, both Docker image builds, actual helper stop/start persistence (all eight saved entity states/attributes identical, settings revision preserved), and final Playwright desktop/mobile flow against the installed stack. Browser tests cover changes in both UIs, event → automation → service round trip, brightness, edits/discard, JSON errors and event filter/pause/resume.
- Screenshots: `/private/tmp/appdgo-simulator-screenshots`. Original changed-file backups: `/private/tmp/appdgo-simulator-originals`. Both sim containers remain healthy on ports 8081/8124. See [simulator usage](simulator.md).


## HA execution recovery and restart observability — 2026-11-08

- Grouped disposable app/cache/listener/completion/scheduling state in one internal execution object. HA recovery replaces the object and its timer wheel; it does not call per-app terminate hooks or traverse app timers. Supervisor scheduling, configuration saves and operation diagnostics survive.
- Added fresh-object factory registration and retained applied configuration manifests. Reconnect waits for authentication, state synchronization and heartbeat; app initialization/input/event readiness is reported separately. Pending configuration commits resolve the fresh object; saved structural edits stay pending.
- Added monotonic worker epoch mailboxes, stale-result fencing and bounded accounting across reconnects. Default command capacity is 1,024 with a 16 MiB retained-request budget; HA protocol slots are reserved in the same FIFO so command IDs stay ordered.
- Added the process-lifetime Prometheus restart counter, status/UI restart reason/time/counts, and one service-owned PageFire recovery summary when enabled. Notification failures are visible without blocking readiness. SimpleTimerOff restarts a full configured countdown if its start input is already on.
- Verified the full Go race suite, vet, both host builds, desktop/mobile Playwright smoke including recovery status/counter assertions, 600-write admission saturation, obsolete epoch ordering, configuration commit across recovery and test-only GC reachability of the old execution graph. All network checks used local fake HA/PageFire services.
- A 100-iteration benchmark replacing an execution with 1,000 pending timers measured approximately 25 microseconds per reset on the development Apple M4 Pro. This measures replacement, not construction of app objects, remote synchronization or total GC latency.
