# Notes: AppDaemon-inspired Go automation runtime

## Initial implementation completed (2026-11-03)

- Added the Go backend, SQLite settings/entity persistence, channel-based HA websocket I/O, G1 cached-state callbacks and relative timer APIs, and embedded settings/entity controls based on copied dns_monitor HTML/CSS and wheel source.
- Added executable Docker helpers: `./b build` and `./b run` (build/start/wait), plus stop/logs/status. The local container is healthy at `http://127.0.0.1:8080` with a persistent named SQLite volume and no configured real HA profile yet.
- See `README.md` for actual implemented API signatures and `docs/implementation-phases.md` for all completed phases/check evidence. Earlier design snippets describe a broader proposed API. Calendar APIs and other listed extensions remain later work.

## Service settings and timer-wheel decision (2026-11-03)

- Require HA base URL, long-lived access token and an explicit IANA timezone. Provide setup/edit/test/save/reconnect UX and live connection/authentication/sync/readiness status.
- Persist runtime settings and app-instance configuration in SQLite. Save completion requires transaction acknowledgement; saved/applied revisions remain distinct from live HA readiness. This replaces the older optional configuration-file baseline. Stored tokens are write-only to the UI and must be redacted in logs/status.
- Reuse the actual dns_monitor timer-wheel source via a pinned copy and G1-owned SDK adapter, preserving source provenance/licensing. Its current API includes New/Start/Stop/OnTick/ActiveTimers and Timer.IsRunning; duration conversion clamps to uint32 ticks, so the facade must handle horizon and overflow explicitly.
- Details, schema, UX, status endpoints and acceptance requirements are in `docs/runtime-settings-design.md`, linked from the API conversion design and project skill.

## Latest clarification: G1-local reads and timers (2026-11-03)

- All automation initialization, event, timer and completion handlers execute serially in G1. The websocket reader posts immutable state events through a channel; G1 updates its own cache and dispatches app callbacks.
- `GetState` reads the G1-owned cache immediately inside an app callback. It returns a copied snapshot and explicit validity/session/revision metadata. It neither waits for a worker nor enqueues a deferred read. This supersedes the previous callback-only cache-query proposal.
- Timer registration, cancellation, reset, inspection and advancement all execute locally in G1 without application locks. Timers fire asynchronously in G1. Remote websocket/REST/storage work is submitted to workers and completes later through G1 callbacks.
- The light example enqueues turn-on, starts a ten-minute local timer, then reads the latest processed cache value in the timer callback and enqueues turn-off if it is valid and on. Its deadline starts at registration; acknowledgement-relative or observed-on-relative timing must be selected explicitly.
- API review covers public names/properties in upstream ADAPI (109), Hass (68) and Entity (23), with overloads collapsed per class/file. These counts overlap across inheritance and are not a count of distinct SDK features. Reviewed implementation bodies for state, service, scheduling, worker and websocket behavior. See `docs/appdaemon-api-conversion-design.md` for scope, sources and conversion decisions.
- The inspected AppDaemon HA plugin uses websocket service commands and REST state writes. Preserve `TurnOn`/`TurnOff` versus `SetState` semantics. Python callback threading, coroutines and dynamic reload are not directly portable to the selected Go runtime.

## Latest clarification: asynchronous API and static distribution

- Follow-up comparison: native plugins can supply factories, input/timer callbacks, typed HTTP commands and UI assets to a host registry. Public APIs remain fully async. This does not change the selected static baseline.
- Separate packaging from runtime linking: a plugin host can run in Docker; a static service image contains its own app/core build. Related alarm objects should still share one process, while unrelated automations use independent images.
- Native app upgrades should conservatively restart the host; logical stop cannot unload a library. Static images preserve the same SDK/core reuse with standard image distribution and a smaller custom deployment surface.
- A dynamically supplied page needs a frontend/API contract and asset routing; an independently built page is simpler than injecting arbitrary components into a prebuilt SPA. Cross-service tabs require ordinary HTTP UI routing, not a shared HA runtime.
- Docker primary source for per-service update: https://docs.docker.com/compose/how-tos/production/#deploying-changes
- Added a coding-complexity comparison covering shared core/API effort, plugin installation/build/upgrade lifecycle, debugging and tracing, failure exposure, per-app pages/tabs, UI/backend pairing and optional external UI assets. Ratings are qualitative design estimates; no native-plugin effort number is asserted without a defined loader/deployment scope.

- Remote runtime commands/queries return an immutable handle with immediate local admission status and later G1 completion. Under the newer G1-local-read decision, cached queries return copied values directly; timer/listener registration returns a local resource handle and error immediately, with recurring callbacks delivered later.
- No await or blocking result wrappers in the app API. G1-local cached reads are immediate under the newer decision above. Actor-owned deferred commands avoid blocking G1 on its own bounded input channel; deferred callbacks are budgeted to preserve event/timer responsiveness.
- Service outcomes distinguish queued/sending/sent, HA acknowledged, known failure, prevented cancellation and unknown remote outcome. HA acknowledgement and observed device state are separate signals; observations can arrive first.
- Cancellation after transport handoff cannot promise to undo a remote action. App generations suppress old callbacks; the core retains final/uncertain operation status within bounded retention.
- HTTP mutations return 202 + operation ID after admission; UI progress comes through status polling or SSE. SQLite config saves complete after transaction acknowledgement, with saved/active revisions shown independently.
- User considered dynamic native Go app binaries with bundled pages, then selected static app packages and UI pages distributed through Docker images. Compile the chosen app factories and view descriptors into the service; shared shell presents a tab per exposed app. Configured app instances can still be enabled/stopped without replacing code.
- Reviewed official Go plugin documentation: native loading exists, but requires exact toolchain/shared-source compatibility and libraries cannot be closed. The chosen static distribution avoids that additional lifecycle; no plugin implementation is proposed.
- Go embed supports bundling HTML/JS/CSS into the binary. Rebuild/tag/deploy only the affected service image for code/page changes; all related objects in that container restart together and restore persisted intent/configuration.
- Existing core and first-app estimate ranges remain unchanged under the scoped async contract and simple tab shell. Native hot loading, a durable operation log and a general visual editor remain separate scope.

Sources checked for this clarification:

- https://pkg.go.dev/plugin
- https://go.dev/src/plugin/plugin.go
- https://go.dev/src/plugin/plugin_dlopen.go
- https://pkg.go.dev/embed
- https://developers.home-assistant.io/docs/api/websocket/

## Sources

- AppDaemon Home Assistant plugin (`dev`): https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassplugin.py
- AppDaemon API implementation (`dev`): https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py
- AppDaemon API guide: https://appdaemon.readthedocs.io/en/dev/APPGUIDE.html
- AppDaemon API reference: https://appdaemon.readthedocs.io/en/latest/AD_API_REFERENCE.html
- AppDaemon scheduler internals: https://appdaemon.readthedocs.io/en/latest/internals/scheduler.html
- Home Assistant WebSocket API: https://developers.home-assistant.io/docs/api/websocket/

## Local dns_monitor

- `AGENTS.md` marks this as design/plan territory; do not modify implementation without explicit request.
- It is a mature mixed service rather than a blank slate: Go collector/inventory service, embedded vanilla JS UI, HTTP API, SQLite and other integrations. Therefore copy the ownership/concurrency pattern, not whole project composition.
- `docs/inventory-service-single-gr-processing-design.md` specifies one processing goroutine owns mutable state and timer wheel; TCP/HTTP/timer readers forward actions through channels and wait on replies. Worker goroutines are allowed for I/O and storage.
- `internal/timerwheel/timerwheel.go` provides a multi-level timer wheel (`New`, `Start`, `Stop`, `OnTick`); API objects are not concurrency-safe by design and should stay under the actor owner.
- `cmd/inventory-service/main.go` shows standalone service startup/shutdown, configuration, state construction, APIs, and context cancellation, but contains existing DNS/inventory concerns that should not be ported.
- UI patterns live in `internal/api/static/`; APIs and UI should be considered a distinct product layer over the core runtime.

## AppDaemon websocket and API

- HA WebSocket session: connect `/api/websocket`, receive `auth_required`, send long-lived access token auth, wait for `auth_ok`; each command uses a unique integer `id`, and responses/events carry the originating ID.
- `subscribe_events` can subscribe to all events or one event type (multiple event types require multiple commands). `state_changed` data carries `entity_id`, `old_state`, and `new_state`; unsubscribe uses the subscription command's ID.
- `call_service` carries domain/service, optional `target` and `service_data`; HA acknowledges through the correlated result. `get_states`, `get_services`, `ping`, and unsubscribe are useful minimum supporting commands.
- AppDaemon's own plugin subscribes after auth, correlates pending request futures, routes incoming results separately from event frames, has timeouts, and initializes/reinitializes service/config data around connection lifecycle. This is a behavioral reference, not a reason to clone AppDaemon's entire plugin architecture.
- Current AppDaemon state callback contract is `entity, attribute, old, new, **kwargs`; `listen_state` supports entity/new/old/attribute/duration/immediate/oneshot and callback handles. The shorthand `onevent(id,new,old)` is not the current AppDaemon API signature; it should be a Go-native state-change registration/callback facade if that ergonomic API is desired.
- AppDaemon `run_at` is one-shot at a specified time; its broader scheduler has recurring calendar and interval calls. HA and AppDaemon distinguish a sustained state duration from a timer started by any state transition.

## Architecture comparison

- Latest clarification: each Docker hosts multiple related registered app objects and one shared UX controlling them. One embedded core instance per container shares the HA connection, entity cache, router, timer wheel and SQLite worker.
- Input specs are indexed by entity/event type; HA subscriptions are deduplicated over all app read/watch dependencies. Update cached state before serial matched callbacks. Cache snapshots are initialization/reconciliation, not live motion replay.
- No per-app goroutine/input channel is required. G1 owns cache, app object state and dispatcher; expensive work returns via worker result channels. App-owned timers/results carry app ID + generation and are cancelled/ignored when stopped/replaced.
- Alarm group example: AlarmApp is the authoritative state machine; PresencePolicyApp/ScheduleApp submit mode proposals, PathLearningApp reports evidence, NotificationApp handles incident notices. Internal messages use the local dispatcher, not a cross-container protocol.
- Shared UX routes commands/configuration/status by app ID. Restarting a Docker affects all objects in that group; separate services restart independently. Stopping dependent apps must expose effects on readiness/policy.

- Final user requirement: all reusable Go runtime pieces are a library compiled/copied into each complex automation image. Each image connects directly to HA and serves its own UX.
- The previous centralized runtime/worker protocol proposal was unnecessary for the user's independent image release goal and has been superseded.
- Library responsibilities: timer wheel, actor loop, websocket reader/writer/lifecycle workers, server-side subscription registration, OnEvent/OnHAEvent, RunAt/delay/repeat scheduling, cancellation and asynchronous service calls.
- One goroutine per application process owns application state, registration handles, pending command correlation and the timer wheel. I/O workers submit immutable messages over bounded channels.
- Use HA subscribe_trigger for entity/from/to/attribute matching. subscribe_events only filters event type. Trigger payload from_state/to_state can be normalized into the desired entityID/new/old callback.
- With duration timers owned by the local wheel, server filters must include leaving the target state so a pending timer can be cancelled. For state-only changes, from:null on a state trigger excludes attribute-only updates.
- Restore subscriptions and selected state after reconnect; v1 resets stable-for timers when observation is interrupted.
- Pin a module version or copied source revision per image; a core update takes effect when that image is rebuilt and deployed.
- Each image uses one HA connection; monitor connection/event volume for the intended scale. No central runtime service is required.
- Revised estimate: core 14–23 engineer-days; core plus sample automation, UI and integration 22–37, planning buffer 25–40.

## Estimate assumptions and risks

- Estimate assumes one experienced Go engineer, one HA instance, one deployable Docker image, a simple locally hosted responsive UI, one user, no multi-tenant permissions, and a deliberately small AppDaemon-inspired API.
- Core demo uses an entity-scoped HA subscribe_trigger subscription, one light.turn_on action, and a local timer-wheel stable-for duration. It does not promise full AppDaemon compatibility.
- Main scope includes reconnect/backoff, auth, request correlation/timeouts, subscription restoration, service call acknowledgement, initial entity snapshot, UI CRUD, validation, config persistence, health/status, Docker packaging, and operational docs.
- Full AppDaemon feature parity (Python apps, arbitrary callbacks/code, all scheduler astronomy/calendar features, plugin/namespace system, state API parity, dashboards, distributed operation) is out of scope.
- Effort ranges include implementation and normal developer verification/hardening but exclude production deployment, HA ecosystem certification, and prolonged soak testing.
- Highest estimate risks: HA gap/outage semantics for duration timers; repeating local time and DST rules; UI editor scope; persistence/restart requirements; whether callbacks are user-authored Go code versus declarative automation definitions.

## Filtering sources checked during design correction

- https://developers.home-assistant.io/docs/api/websocket/#subscribe-to-trigger
- https://www.home-assistant.io/triggers/state/
- https://github.com/home-assistant/core/blob/dev/homeassistant/components/websocket_api/commands.py

## Alarm case review

- User emphasized independent restart: only the alarm service restarts; HA, AppDaemon and other apps keep running. It registers selected inputs and sends alarm/countdown-buzzer commands directly through HA.
- Disarm code UX lives in this service. Backend verification authorizes actor disarm; hashed code storage, attempt limits and asynchronous verification keep the actor responsive.
- Added buzzer/countdown/disarm sequence and persistent phase/deadline recovery so restarting the service does not silently clear an incident or restart the entry-delay allowance.

- User confirmed that the app owns the alarm logic and calls HA services, rather than controlling an existing alarm panel's state machine.
- Treat sqll as SQLite. Use an asynchronous writer with acknowledged configuration transactions; expose saved/active revisions and prevent silent overwritten edits. Input history/audit/model tables are local and bounded.
- One actor processes ten PIRs, selected persons, time windows and manual commands. Separate control policy, protected mode, alarm phase, health and actuator confirmation.
- Manual disarm must latch until Resume Auto or explicit arm; silence is a distinct output command. PIR clear does not cancel an entry countdown; generations suppress stale timers.
- Person raw states include home, not_home and named zones; unknown/unavailable is not away. Room-level identity is not established by PIR + person home/away data alone.
- User requested historical path training and immediate triggering for an unexpected vector such as second-floor window entry. Preserve timestamp/order/session/quality metadata. Train off the live event loop, publish immutable versioned models, exclude gaps and quarantined incidents, and evaluate on later held-out data.
- A window contact can directly establish opening. A rare/missing-stair PIR sequence cannot prove window entry. Qualified intrusion rules may bypass entry delay; learned immediate escalation needs explicit armed/always-on policy and commissioning against false alarms/ambiguity.
- SQLite config saves and history training do not block actor callbacks. Runtime executes disarm promptly; persistence and physical siren-stop acknowledgements are tracked separately.
- Estimated reusable core + alarm/SQLite/UX: 31–50 days. Add scoped path learning and immediate-policy commissioning: total 43–72 days. Does not promise individual indoor attribution or a guaranteed detection/false-alarm rate.
- Deliverable: alarm-automation-review.md with Mermaid worker architecture, state machine and durable-save sequence.

### Alarm sources

- https://www.home-assistant.io/integrations/person/
- https://www.home-assistant.io/integrations/binary_sensor/
- https://developers.home-assistant.io/docs/api/rest/
- https://www.home-assistant.io/integrations/recorder/
- https://sqlite.org/wal.html
- $HOME/scratch/dns_monitor/docs/async-sql-write-design.md

## Event driven SDK extension — 2026-11-04

- User confirmed multiple independent app objects share G1 and retain private Go fields; durable app-state storage is unnecessary.
- Existing GetState already returns a deep copied cache entry synchronously. Existing ListenState filters exact old/new transitions and ignores hydration/attribute-only changes in its default mode.
- Add per-event-type HA subscriptions with local owner-scoped callbacks, copied payloads, status inspection, cancellation and restoration after reconnect.
- Generic service commands use HA call_service domain/service/target/service_data and optional return_response; operations and completions remain G1-owned.
- Official protocol: https://contributors.home-assistant.io/core/internals/websocket-api/ (subscribe_events, unsubscribe_events, call_service).
- RunAt is one-shot at the next HH:MM[:SS] in saved timezone; RunIt repeats daily. Skip nonexistent DST clock times; use the first repeated clock time once per date. After delay deliver once, then skip missed daily occurrences. Recompute pending clock schedules on timezone edits; preserve relative timer deadlines.
- Found app generation reuse when stopping and re-registering an ID; use globally increasing app generations to fence callbacks already deferred for an old instance.

## App-owned HTTP API and UX (2026-11-05)

- Apps now have main.go, api.go and embedded ux/index.html/app.js/app.css. A shared host registers independent objects; /api/apps/{id}/... dispatches handlers in G1 and /apps/{id}/... serves immutable assets.
- JSON serialization occurs before app data leaves G1. App routes inherit auth, mutation-header/origin guards and 64 KiB body limits. App discovery is linked from the shared UI.
- SimpleTimerOff API supports status/start/cancel; EventService supports status/trigger. Two timer instances were verified to keep separate countdowns. Private state remains in Go fields; runtime settings/entities use SQLite.
- Full Go race/integration suite, vet, builds, JS syntax and desktop/mobile fake-HA browser checks passed. See docs/app-packaging.md and README.md.

## Resource sample — 2026-11-05

Docker was stopped. Equivalent native one-app/five-entity measurements on M4 Pro: idle 0.15% of one core / 16.0 MiB average RSS; 1 state update/s with UI polling 0.23% / 14.7 MiB; 10/s with polling 0.44% / 15.8 MiB. Linux ARM64 stripped host is 10.4 MiB. Estimate Docker runtime 20–40 MiB and final image 20–30 MiB uncompressed; use 64 MiB budget, 128 MiB memory cap and 0.25 CPU cap as starting headroom. See docs/resource-estimate.md for measurement limits. No production processes or HA devices were used.

## App platform additions — 2026-11-05

- User requested dns_monitor CDB/CDBV and Prometheus per app, PageFire notifications with SQLite settings, and a generic app metadata/configuration/instance UX. Reused public counters/ with provenance/license; all sampling/rendering remains G1-owned.
- SQLite version 2 adds revisioned app_instances and PageFire settings. Definitions are compiled; validated JSON instances persist and restore. Generic fields include entity/list, string, numeric/integer, boolean, time, select and JSON, with labels/descriptions/help/defaults.
- PageFire worker posts copied start/stop/info events to the locally reviewed ingestion contract, with app-namespaced IDs, redacted settings, no redirects/retries and later G1 receipts. Tests only use fake receivers.
- heat_app.py review only, explicitly reconfirmed by user: 32 classes, 16 pass and 16 fail. Table includes why. No Python code changed or apps ported/deployed. Blockers are publication, state writes, sun, weekly/dated-window scheduling and domain-wide listeners.
- Full go test -race ./..., go vet, both host builds and browser flow passed. Browser exercised typed form/JSON saves, instance lifecycle, counters/metrics and fake PageFire configuration/test; screenshots /private/tmp/appdgo-platform-ui.
- Patch context mismatches during editing were resolved against the formatted source. Initial source class estimate of 33 was corrected by AST inventory to 32.


## Schedule/HA SDK support — 2026-11-05

- User authorized all missing-support families except domain-wide subscriptions. Shared ada.schedule support belongs in the SDK; Python apps remain review-only.
- Added pure ada rule/config model with legacy JSON shape and Sunday=1 … Saturday=7 numbering, correct hour/week comparisons, start-inclusive/end-exclusive windows, first-rule priority and DST gap/fold handling.
- Added RunDaily, RunAtTime, Now and owned RegisterSchedule/InfoSchedule/CancelSchedule. Controllers reconcile effective rule/mode at startup, boundaries, timezone edits and HA reconnection; Hebcal templates use supplied calendar dates and preserve offsets. Dated periods/timers are process-local.
- Added FireHAEvent/FireEvent on HA's bus and asynchronous ordered SetState via REST. Inputs/results are bounded copies; no optimistic cache updates, redirects or automatic replay. State-write jobs are cancelled on owner/session change; in-flight execution remains uncertain.
- Added cached SunDown/SunUp/Sunset/Sunrise and recurring offset RunAtSunset/RunAtSunrise. Require exact sun.sun read dependency. Use actual HA predictions; hold pending positive offsets when HA advances to tomorrow, and wait for real next predictions after missed/fired occurrences.
- Added per-app publication/state-write counters. GetState stays synchronous/cache-only; callbacks and mutable app fields stay in G1.
- Full race suite, vet, host/example builds and desktop/mobile browser checks passed against local fake services. Updated heat_app.py review to 31 pass/1 fail (excluded broad tracker subscription). No Python ports, real HA operations or deployment changes. See docs/schedule-sdk.md for contracts and examples.


## Post-infrastructure heat_app.py re-review — 2026-11-05

- Independently inspected all 32 class definitions and direct/helper framework calls, including ada.temp_sensor, ada.schedule, ada.temp and ada.util; accounted for all 24 used framework API names. 29/30 app classes and both helpers can be rewritten under the current SDK contract. TrackerNotification's broad watcher remains excluded; an explicit tracker list removes that obstacle.
- apps.yaml textual inventory: 38 uncommented heat_app blocks using 27 supported classes; 37 unique names because track_alarm is duplicated at lines 172/398. TrackerNotification is commented out. Current runtime admits 32 instances, so the full configuration needs a capacity change or multiple hosts.
- Recorded exact startup/failure differences: all declared read dependencies gate initialization; there is no optional-dependency flag; TurnOn/Off require tracked targets while CallService accepts untracked outputs; transient Hebcal state/previous-sunset offsets need deliberate startup/recovery policy; cached variable increments and water value/zero pulses need explicit sequencing.
- Source issues: disabled AlarmNotificationHighPriorty early return, shutter enable entity treated as truthy, tracker timer clearing/cancellation, heater sanity counter and undefined exception-log variable. These need normal app-level fixes, not more core API families. External HA services/event producers are still prerequisites; new app types/helper math/state machines/HTTP/UX are still ordinary porting work.
- Relevant existing SDK/platform race tests passed against local fake services. Updated docs/heat-app-conversion-review.md has one verified row per class and a behavior/API/deployment audit. No Python app rewrites, new runtime implementation, live HA actions or deployment changes.

## Configuration metadata and live tuning — 2026-11-05

- App packages embed ordered YAML field metadata; the same normalized schema drives backend validation and the generic browser form. Reusable types include shared `Schedule@1` owned by ada, with Go validation and legacy schedule-array canonicalization.
- Saved configurations carry schema_version; database v3 migrates v2 instance rows to configuration version 1 without changing IDs, revisions or JSON. Unknown configuration versions fail visibly and require an explicit migration; there is no implicit destructive conversion.
- A normal edit commits to SQLite before changing the running object. A prepared live installer only assigns independent typed configuration in G1. Structural edits remain wholly pending, compared with the active snapshot; only an explicit instance restart (or service restart) installs them.
- Restart prepares a replacement before stopping the selected instance, cancels/fences its owned work, and preserves other app objects. Saved/applied revisions and pending writes are exposed in runtime status.
- SimpleTimerOff entity wiring requires restart because its cached read dependencies are constructed at startup. EventService target/domain/action are live; event subscriptions, daily clocks and optional shared Schedule require restart.
- Water monitor metadata and a typed factory adapter are included in examples/configuration/watermonitor. This task does not port or deploy the Python water-monitor automation. Browser tests register a form-only factory for that example and use fake HA/PageFire services.
- Verification environment: work staged outside the original checkout. Initial integration tests required sandbox escalation for loopback ports; module tidy required cache write access. Corrected one unused import and a test-local host/port mismatch during development.


## Dynamic SDK counters — 2026-11-05

- Added callback-scoped AddCount(name, help) and Inc(name, delta int64). App-owned dynamic CDB records share the 256-record custom budget, reject invalid/colliding metric names and descriptions, unknown counters, negative deltas and overflow. Identical registration is idempotent; runtime and dynamic database names are reserved.
- Per-app values and metadata use existing G1 JSON snapshots and Prometheus exports with app/app_type labels. HA reconnects, target reinitialization and live edits retain values; app replacement/process restart resets them. EventService demonstrates invocations_total.
- Apps → Your apps → Counters opens the auto-refreshing debug panel with runtime/static/dynamic values and descriptions. Switching apps ignores stale responses. Desktop/mobile browser checks verify values, HELP metadata, metrics and automatic refresh after an invocation.
- Full go test -race ./..., go vet ./..., both host builds and JS syntax passed against fake HA/PageFire services. A final targeted browser race check passed after layout adjustments. Screenshots: /private/tmp/sdk-counts-ui/dynamic-counters-{desktop,mobile}.png. See docs/app-platform.md for the API and Grafana queries.
- Work was staged and source fingerprints checked before installation. No deployment or live HA actions were performed.


## Simulator implementation notes (2026-11-05)

- Existing runtime subscribes with subscribe_entities (compact initial/add/change payloads), uses websocket call_service and event subscriptions/publication, and REST POST /api/states/{entity_id} for state writes.
- Keep the runtime's normal observation pipeline. Simulator changes must publish state observations; no direct AppDGo cache edits.
- Test fake HA is test-bound and has no standalone UI/persistence. Implement the supported production-facing subset in internal/hasssim and cmd/hasssim.
- Profiles use separate databases and Compose projects. Seed demo settings/entities/apps on first sim launch; do not overwrite user edits on restart.
- Docker Desktop started for the requested validation. Existing unrelated containers left running. Simulator images build successfully with Go 1.25.
- Seeded eight entities and two ordinary configurable demo apps; startup setup uses existing async runtime APIs, waits for durable completions, and leaves an already-configured simulation database unchanged.
- UI exposes editable state/attributes, brightness, binary quick controls, custom entities, JSON event firing, a type-filtered live event viewer and pause/clear controls.

- Final staging checks: full Go race suite and vet passed; Docker images built and both services healthy; Playwright desktop/mobile passed two-way state changes, brightness, event round trip, filter/pause/resume, JSON errors and pending-edit preservation. Screenshots: /private/tmp/appdgo-simulator-screenshots.

- Simulator delivered: standalone image, separate real/sim startup profiles, ./b run_sim / kill_sim, eight editable seeded entities, two demo apps and live event fire/listen UX. Source installed and Docker stop/start persistence verified. Final browser desktop/mobile and Go race/vet checks passed. Running UIs: http://127.0.0.1:8081 and http://127.0.0.1:8124. See docs/simulator.md.


## App package placement — 2026-11-20

- User-confirmed convention: compiled app packages live under `appdgo/apps/<app-name>/` and are registered in `apps/register.go`.
- Boiler is located at `apps/bolier`; its Go package name remains `boilerautomation` via an explicit import alias. The app preserves HA inputs and hysteresis, starts with OFF, and includes the agreed same-tick safety shutdowns.


## App-instance automation skill — 2026-11-20

- Added `.agents/skills/app-instance-automation/SKILL.md` for app-instance work only, based on `apps/pirtimeroff`. It keeps app logic out of the engine, asks for per-entity crash/startup policy, reads cached Sabbath state in initialization, and uses focused logs/counters with a minimal state machine.

## Project handoff and Boiler simulation — 2026-11-20

- See [PROJECT_STATE.md](PROJECT_STATE.md) for the canonical checkout, app decisions, and simulator setup. The Boiler tab and seed entities are integrated with the retained Hebcal state and events used by PIR timer off.

## Grafana dashboard for app counters — 2026-12-06

- The **AppDGo Instances** dashboard has a tab per app type and a consistent view across its instances. Each of the 22 registered types supplies `apps/<app-name>/grafana.json` with counters, totals over the selected range, and a rate for a representative operational metric.
- The [Grafana publisher skill](.agent/skills/grafana-app-dashboards/SKILL.md) builds one schema v2 dashboard JSON and can push it to the Grafana configured in `.env`. It updates the same `appdgo-instances` dashboard UID on subsequent runs.
- VictoriaMetrics scrapes the existing authenticated `/metrics` endpoint. The [design](docs/grafana-app-counters-design.md) covers publication, configuration, retention and verification. Use the [scrape job example](examples/monitoring/appdgo-scrape.yml) on VictoriaMetrics or `vmagent`.
