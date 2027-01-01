# Task Plan: AppDaemon-inspired Go automation runtime review

## Goal
Implement the agreed first Go runtime/backend and entity-control UX. The earlier design review is complete. Track current implementation progress in [implementation phases](docs/implementation-phases.md).

## Follow-up tasks

- [x] Add a [Hebcal boiler boost](docs/boiler-automation.md#hebcal-boost). It starts two hours before Shabbat or a holiday and ends when Hebcal sends `pre`.
- [ ] Move alarm notifications to PageFire.
  - [x] Implement PageFire routing for alarm alerts and arm/disarm messages, with dashboard controls and a test action. [Alarm notification controls](docs/alarm-policy-design.md#notification-controls)
  - [ ] Enable and verify alarm delivery through PageFire. The checked-in `home-alarm-review` instance enables Telegram and sets `notifications.pagefire: false`. [Instance manifest](examples/apps/appdgo-instances.yaml)
- [x] Add Frigate support for alarm notifications. L2 and confirmed L3 can send recent `person` snapshots, and the alarm dashboard exposes **Test Image**. [Alarm notification controls](docs/alarm-policy-design.md#notification-controls)
- [x] Support JPEG attachments in PageFire notifications for Pushover delivery. [Notification SDK](docs/sdk-api-reference.md#9-notifications)
- [ ] Change AC/light auto-off timers to stop them after one hour, all day.
  - The instance manifest includes 60-minute Neta AC and basement light timers. Neta AC still has daytime schedule gates, basement AC uses 30 minutes, and PIR motion can extend a timer. The current working copy adds ordered downstairs AC shutdown with a 30-minute timer. [PIR timer behavior](docs/pir-timer-off.md) · [Instance manifest](examples/apps/appdgo-instances.yaml)
- [ ] Split YAML configuration by subject.
- [x] Configure two water leak sensors, `water_2` and `water_5`, in `home-safety-monitor`. The manifest scenario exercises both sensors and their incident recovery. [Instance manifest](examples/apps/appdgo-instances.yaml) · [Safety monitor tests](apps/generalmonitornotification/tests/scenario_test.go)
- [x] Configure bedroom AC control with the `inverter_ac_parent_room` instance, including overnight and Hebcal comfort windows. [Inverter AC behavior](docs/inverter-ac-app.md) · [Instance manifest](examples/apps/appdgo-instances.yaml)
- [ ] When someone becomes `not_home`, send a PageFire notification and close all windows.
  - The alarm publishes Day and Night armed sensors through MQTT. A working-copy design proposes using the Day armed transition to close shutters and notify. The shutdown app remains to be implemented. [MQTT entity support](docs/mqtt-published-entities-design.md) · [Day armed shutdown design](docs/day-armed-shutdown-design.md)
- [ ] Add a watchdog that reports any operation taking more than 1 second on the G1 event loop. Treat overruns as bugs and split the work into smaller jobs when needed.
- [x] Implement the [Completion Mailbox](docs/ha-recovery-and-command-capacity-design.md#completion-mailbox-follow-up) for MQTT and Frigate connection probes, then PageFire and Frigate notification results. Home Assistant and SQLite keep their dedicated paths.
- [x] Add the **AppDGo Instances** Grafana dashboard with a shared view per app type and a skill that builds and publishes one dashboard JSON. Live publication is unverified here. [Dashboard design](docs/grafana-app-counters-design.md) · [Publishing skill](.agent/skills/grafana-app-dashboards/SKILL.md)
- [x] Add the General Monitor Notification app and configure high-severity PageFire incidents for water leaks, smoke, and carbon monoxide. [Monitor behavior](docs/general-monitor-notification.md) · [Instance manifest](examples/apps/appdgo-instances.yaml)
- [x] Add the local SolarEdge Monitor app for inverter, grid, and telemetry issues. The instance manifest starts with production alerts muted for commissioning. [SolarEdge Monitor](docs/solaredge-monitor-plan.md)
- [x] Deliver the [Home Assistant MCP bridge](docs/home-assistant-mcp-bridge-design.md) through AppDGo using its saved HA URL and token.
  - [x] Add bounded, read-only AppDGo API queries and register the tools in `appdgo-mcp`.
  - [x] Install the AppDGo Home Assistant skill with browser use as the last resort.
  - [x] Verify Codex can list the SolarEdge sensor registry and read recorded history through the bridge against a fixture.
  - [x] Verified live through Codex MCP and the deployed AppDGo server. Queried both SolarEdge integrations, found 50 registered sensors, and checked a 24-hour history window for every sensor.
- [ ] Create a skill for publishing a new app, using YAML as the source of truth, merging its configuration, adding tunables, and asking the user what changes they want.
  - [x] Add the `push-appdgo-instance` skill to deploy registered types from the canonical YAML and sync saved tunables back into it. [Instance publishing skill](.agents/skills/push-appdgo-instance/SKILL.md)
  - [ ] Cover publishing a new app type and guiding the user through configuration and tunable choices.
- [ ] Add a shared secret store with explicit YAML references such as `url_ref: secure_frigate_url` and `token_ref: secure_frigate_token`. Resolve only the references assigned to each app instance. Keep resolved values out of YAML exports, dashboards, and logs. Start with mounted Docker secrets and support Vault behind the same reference format.
- [ ] Finish Day L3 snapshot selection and overnight policy.
  - [x] Deliver recent `person` snapshots through Telegram or PageFire and fall back to text when photos are unavailable. The worker searches all cameras over the preceding ten minutes. [Alarm notification controls](docs/alarm-policy-design.md#notification-controls)
  - [ ] Prefer the triggering zone’s camera and match its snapshot to the L3 confirmation time. Decide whether Day-policy L3 events should send photos during the overnight window.

## Phases
- [x] Phase 1: Plan and setup
- [x] Phase 2: Inspect dns_monitor and research AppDaemon
- [x] Phase 3: Compare architecture, dependencies, risks, and effort
- [x] Phase 4: Write and review the estimate document
- [x] Phase 5: Review alarm state, SQLite UX configuration, path learning and immediate anomaly triggers
- [x] Phase 6: Define registered app objects, process-local cache and input-based dispatch
- [x] Phase 7: Specify fully asynchronous APIs and static app/UI packaging
- [x] Phase 8: Compare native plugin registration/UI with standard Docker image releases
- [x] Phase 9: Review current AppDaemon APIs and classify conversion to the G1/worker model
- [x] Phase 10: Update the project skill and reconcile cached-read semantics in previous designs
- [x] Phase 11: Write and review the API conversion design, including the ten-minute light example
- [x] Phase 12: Define SQLite-backed service settings, setup/status UX and explicit dns_monitor timer-wheel reuse

## Key Questions
1. Which AppDaemon websocket and event semantics are needed for a compact Go baseline?
2. How well do timer wheel, one-thread/no-lock, worker-channel, and simple-UX patterns transfer?
3. What are the phases, complexity, assumptions, and person-day estimates for the four requested capabilities?

## Decisions Made
- The earlier review was design-only; the user authorized backend/UI implementation on 2026-11-03. Calendar APIs remain deferred.
- Estimate a minimal but usable version and identify scope that would change the estimate.
- Embed the reusable Go core in each automation image. Every image connects directly to HA and owns its timer wheel, state, callbacks and UX; no cross-container runtime protocol.
- Alarm app owns its own state machine and uses HA services for outputs. Interpret sqll as SQLite. Review historical PIR/presence path learning with explicit limits on identity attribution and anomaly evidence.
- Preserve AppDaemon-style app objects inside each process: one shared HA cache, registered input dependencies, a dispatcher, and app-owned timers/state managed in the same actor goroutine.
- Each Docker groups multiple related apps behind one shared UX and embedded core instance; AlarmApp owns alarm state while other objects submit policy/evidence through local dispatch events.
- Runtime commands and remote operations return without waiting; completion and resource callbacks run later in G1. As clarified on 2026-11-03, G1 callbacks read the actor-owned cache directly, and create/cancel timers locally without locks or network waits.
- Compile app packages and per-app UI assets into each image. The user considered native dynamic plugins, then chose static packaging and Docker image updates.
- Require HA URL, long-lived token and explicit IANA timezone, managed through a settings/test/save/reconnect UX. Persist runtime settings and per-app configuration in SQLite; report durable save, local apply and HA readiness separately.
- Reuse the dns_monitor timer-wheel implementation behind a G1-owned SDK adapter; initially use a pinned source copy with provenance/licensing and explicit deadline/horizon handling.

## Errors Encountered
- None.

## Current implementation status

**Complete for the initial backend/UI slice** — see [implementation phases](docs/implementation-phases.md) for completed phases, checks and remaining scope. `./b build` and `./b run` are implemented and verified. The Docker service is running on localhost:8080 with persistent SQLite, ready for HA setup. Calendar APIs remain deferred.

## Prior design status
**Complete** - added `docs/runtime-settings-design.md` with required settings, SQLite schema and acknowledged save/apply, setup/status UX, connection phases, HTTP contracts, timezone behavior and mandatory dns_monitor wheel reuse. Linked it from the API design and skill and reconciled the earlier optional-file persistence baseline. Parsed the proposed schema in an in-memory SQLite database and checked Markdown fences/local links. These remain design requirements; no live HA connection, runtime source copy or production database was created.

## Event driven SDK extension — 2026-11-04

Goal: share one G1 runtime across independent Go app objects; preserve immediate copied cache reads; add HA event listeners, generic asynchronous service calls and local time-of-day RunAt/RunIt schedules.

- [x] Inspect the current SDK, ownership, worker protocol and user decisions.
- [x] Implement event registration/restoration/cancellation and generic service commands.
- [x] Implement one-shot RunAt and daily RunIt schedules with timezone/DST behavior.
- [x] Verify multi-app ownership, private object state and lifecycle fencing.
- [x] Document API examples and run focused and full checks.

Decisions: private app fields are sufficient; no durable per-app state requested. RunAt runs once at the next local clock occurrence. RunIt repeats daily at that clock time. GetState never performs I/O. State old/new transition filters already exist. Existing tick policy remains one wheel advancement per received tick.

Working copies: /private/tmp/appdgo-api-work (implementation) and /private/tmp/appdgo-api-base (unchanged baseline). Copy reviewed changes back to the checkout after checks.

Additional decisions: user requests one folder per app with main.go plus optional helpers. Move SimpleTimerOff to apps/simpletimeroff/main.go; add apps/eventservice/main.go and a shared-runtime examples/multiapp host. A preliminary full test run compiled but loopback socket creation was denied by the sandbox; rerun integration checks with sandbox approval for local fake-HA sockets.

Checks: full `go test -race ./...` passed after updating the existing test to expect no resubscription when the entity union is unchanged. `go vet ./...` passed. Review found and corrected unsubscription of a rejected event stream. Final checks and installation remain.

## App backend/API/UX packaging extension

The user requests each app to own backend code, an HTTP API and a UX folder. Extend AppSpec with an owner-dispatched JSON handler and immutable embedded UX filesystem. Route /api/apps/{id}/... through G1 and serve /apps/{id}/... from embedded files under the existing HTTP auth/origin boundary. Add app discovery/navigation, migrate SimpleTimerOff to main.go + api.go + ux/, and give the event-service example the same structure. The app API exposes status/start/cancel for SimpleTimerOff, and status/trigger for event-service. Compiled app registration/config remains explicit; mutable app fields never escape to HTTP goroutines.

- [x] Implement the G1 app HTTP bridge and embedded app UX routing.
- [x] Move example backend/API/UX into app folders and add shared app navigation.
- [x] Verify app API ownership, auth, cancellation, assets and browser UI.

Final app checks (2026-11-05): `go test -race ./...`, `go vet ./...`, both host builds and JavaScript syntax checks passed. The Playwright fake-HA flow passed settings, entity controls, app discovery, app start/cancel, service trigger and mobile layout. Screenshots are in /private/tmp/appdgo-app-ui. GPU-disabled browser capture resolved duplicated screenshot tiles after viewport changes; DOM headings/layout checks also passed. A temporary unused test import was corrected; Python Pillow was unavailable, so screenshot dimensions were read using sips. No real HA devices were used and the existing Docker deployment was not changed.

Additional request: estimate Docker resources for one simple app and five entities. Docker daemon is stopped; measure an isolated native equivalent and stripped Linux binary, report Docker figures as estimates.

Resource check complete: native one-app/five-entity/active-timer samples at idle, 1 update/s + UI polling and 10 updates/s + polling; Docker is stopped. Results and explicit Docker estimates recorded in docs/resource-estimate.md. Implementation installed into the checkout and changed source/assets byte-checked against the reviewed working copy.

## Counters, notifications, configured app types and conversion review — 2026-11-05

Goal: reuse dns_monitor cdb/cdbv infrastructure per app and expose Prometheus metrics; add asynchronous PageFire notifications with SQLite settings; register typed app metadata, create/edit/delete/enable instances with JSON configuration persisted to SQLite and generated UX; review all classes in heat_app.py and its schedule/temperature dependencies.

- [x] Inspect local sources, APIs, ownership and prior app packaging.
- [x] Add counter infrastructure, app metrics and counter inspection.
- [x] Add SQLite migration, typed app catalogue and persisted instance lifecycle.
- [x] Add PageFire settings, bounded HTTP worker and callback API.
- [x] Build generic app forms/JSON editor, saved instance UX and notification settings.
- [x] Produce per-class conversion matrix and explicit unsupported API list.
- [x] Verify migrations, secrets, app isolation/restart/config conflicts, metrics, worker behavior and browser UX; install reviewed changes.

Decisions: interpret SQLL as SQLite and promotes as Prometheus. Persist configuration/instance identity, not private app-object fields. Use copied worker jobs; all app callbacks and counters stay in G1. Test notifications only against fake receivers. Item 4 is a review, not an automatic rewrite/deployment of all legacy automations. Work in /private/tmp/appdgo-platform-work against /private/tmp/appdgo-platform-base and preserve concurrent source edits on installation.

Verification in progress: the full Go race suite passed for the new platform. Browser checks cover catalogue metadata, form/JSON save, enable/disable/delete, app-owned counters and fake PageFire delivery. The reviewed source actually contains 32 classes (30 apps + 2 helpers), with 16 pass and 16 fail. No legacy Python applications are ported in this task. Counters are copied from dns_monitor with Apache provenance; metrics and snapshots execute in G1.

Final checks passed: full race suite, vet, both host builds and desktop/mobile browser flow. Source conflict check found none. The pending install copies only reviewed changed files; the existing Docker deployment and live HA/PageFire services are untouched.

Status: implementation and heat_app.py conversion review complete; installed into the checkout.

## Remaining SDK support except domain-wide subscriptions — 2026-11-05

Goal: implement the shared ada.schedule SDK adapter, weekday and dated timers, HA event publication, async HA representation-state writes, and sun/sunset queries/scheduling. Domain-wide subscriptions are explicitly excluded; use explicit entity IDs. This extends the user's earlier schedule request to all missing-support families except domains. Existing Python apps remain review-only.

- [x] Inspect ada/schedule.py, ada/util.py, its consumers/config shapes, and current scheduler/transport ownership.
- [x] Add weekly/date rule library and SDK weekday/absolute timer primitives.
- [x] Add owner-scoped schedule registration, startup/mode reconciliation and Hebcal date templates.
- [x] Add copied HA event publication and session-fenced HTTP state-write jobs.
- [x] Add cached sun queries and G1-owned offset schedules driven by sun.sun updates.
- [x] Verify boundary/DST/reconnect/cancellation/ownership and transport behavior; update API/docs/conversion matrix.
- [x] Install reviewed changes while preserving concurrent source edits.

Decisions: preserve local G1 callbacks and immediate cached GetState. Keep the legacy schedule JSON shape, correct arithmetic/Sunday/wrap bugs, use start-inclusive/end-exclusive intervals and first configured matching rule priority. Reconcile effective state/mode instead of replaying stale boundaries. Sun data comes from the explicitly declared sun.sun cache dependency; do not invent next-day astronomical times. HA state writes are representation writes, never physical service commands or optimistic cache changes. Test only with fake HA. References: local ada/*.py and official HA REST/Websocket/Sun documentation. Initial staging command used its not-yet-created working directory; retried from the existing home directory.


Verification complete: full `go test -race ./...`, `go vet ./...`, native host and multi-app builds, targeted sun attribute-delta regression and Playwright desktop/mobile fake-HA flow passed. Tests cover date boundaries, Sunday-first mapping, week wrapping, DST gaps/folds, rule priority, startup/mode reconciliation, Hebcal supplied dates/offsets/idempotency/closure, cancellation/ownership/quotas, reconnect, real cached sun predictions, HA publication copying/non-replay, and ordered state-write I/O/cache isolation/cancellation/redirect refusal. Documentation fences/links passed. One DST test fixture originally put its end inside the spring gap; corrected it to test the intended valid previous-week window.

User clarification: Sunday-first numbering (Sunday=1 … Saturday=7) is intentional and retained. The Python arithmetic `isoweekday()+1` specifically produces 8 on Sunday; the Go model uses the requested 1–7 convention directly. No Python source changed.

Updated conversion matrix: 31 pass, one failure as written (TrackerNotification's excluded domain-wide watcher). These are feasibility results, not completed Python ports. Browser captures: /private/tmp/appdgo-support-ui. No live HA/PageFire requests or deployment changes.

Installation: source comparison found no concurrent conflicts. Copy only reviewed changed source/tests/docs from the staging worktree into the checkout, then byte-verify.


## Post-infrastructure heat_app.py re-review — 2026-11-05

Goal: independently inspect every legacy app/helper against installed SDK behavior, verify almost-all feasibility, and update the conversion table with remaining blockers and porting caveats. Review only; no Python app rewrites or live HA operations.

- [x] Inventory all classes and helper/dependency calls from the current Python sources.
- [x] Map each behavior to installed SDK contracts/tests, including cache ordering, schedules, events, sun, state writes and notification services.
- [x] Update per-class feasibility, hard blockers versus ordinary porting work, source defects and validation limits.
- [x] Verify table coverage and relevant existing checks; install reviewed documentation with a concurrent-edit check.

Re-review completed in a temporary checkout.

Findings: all 32 class definitions and ada.schedule/temp_sensor/temp/util were inspected. 29/30 app classes plus both helpers remain feasible under the installed SDK contract. The excluded domain tracker needs an explicit configured list. apps.yaml has 38 uncommented heat_app blocks using 27 classes, but repeats track_alarm at lines 172/398; 37 distinct names, all using supported classes. One runtime admits only 32 app instances. Additional documented porting conditions: strict readiness of declared dependencies, transient Hebcal events, command/read separation, pulse writes, source early-return/timer/enable/sanity issues and required external HA services.

Verification: all 24 distinct direct/helper framework API names were accounted for as SDK, Go helper or host-management adaptations. AST/table count/name/source-line checks passed (32 total; 29/30 app classes plus both helpers pass). The initial relative-link check mistakenly used the partial staging folder; checking link destinations in the actual repository resolved it. Relevant existing race tests passed in appdgo, ada and internal/hass; no automation implementation changes or live service calls were made. The documentation will be copied only if unchanged since its snapshot and then byte-verified.

## Config metadata and instance lifecycle — 2026-11-05
- [x] Embedded YAML schemas and reusable configuration types
- [x] Persisted schema versions, live apply and isolated restart
- [x] Generated forms, Schedule editor and lifecycle status
- [x] Lifecycle, persistence and browser verification; documentation

Work is staged in a temporary copy; copy back only changed files after checking source fingerprints.

Verification status: existing suite and new lifecycle/schema/storage tests pass. Browser and final race/vet checks in progress. Development corrections: unused fmt import, test-local HTTP host without port; loopback tests and dependency-cache writes required escalation.

Browser verification caught new array objects being treated as optional blocks; array rows now enable their required item controls immediately.

Final verification: full Go race suite, vet and Playwright desktop/mobile configuration flow passed. Screenshots: /private/tmp/appdgo-config-ui. Source conflicts are limited to concurrent additions in notes.md and task_plan.md; installation will append only this task's sections to preserve them. No production databases or running services were used.


## Dynamic SDK counters — 2026-11-05

Goal: callback-scoped dynamic counter definitions/increments with per-app CDBV, Prometheus export and debug UX.

- [x] Inspect SDK ownership, counter/export infrastructure and existing app counter panel.
- [x] Implement AddCount/Inc, bounded validation, idempotent registration and EventService example.
- [x] Verify validation, capacity, isolation, reconnect/target change, replacement, HTTP/metrics and desktop/mobile auto-refreshing debug UX.
- [x] Document and install checked changes with source fingerprints and original-file backups.

Verification: full Go race suite, vet, host/example builds and JS syntax passed. Final desktop/mobile browser race check passed after UI refinement. Screenshots: /private/tmp/sdk-counts-ui.

Errors resolved: missing configured workspace; restricted Go cache and fake-HA loopback sockets (temporary cache and escalated test run). Isolated staging was restored to preserve static CDBV compatibility after unrelated staging edits were detected. Corrected lifecycle test to distinguish ordinary reconnect from HA target reinitialization.

Status: complete. No deployment or live HA commands.


## HASS simulator (2026-11-05)

Goal: a standalone Docker HASS simulator with editable entities and event tools; isolated real/sim AppDGo startup profiles and ./b run_sim / kill_sim.

- [x] Inspect connection protocol, Docker helpers, SDK and UI.
- [x] Build persistent simulator, seeded entities, state/service/event API and UI.
- [x] Add startup profiles, demo setup, Docker builds and helper commands.
- [x] Verify protocol/runtime integration, browser flows and Docker startup.
- [x] Document commands, behavior and verification.

Decisions: PageFire unchanged. Sim uses separate SQLite/volume/ports. Startup profile selects deployment configuration; saved settings remain editable. Changes staged in /private/tmp/appdgo-simulator-work before copying reviewed files into source.

Errors: Docker daemon initially unavailable; check whether Docker Desktop can start for end-to-end validation.

Simulator progress: core/API/UI and profiles/Compose/helpers implemented. Protocol and runtime round-trip tests pass; both Docker images build. Full race/vet and browser checks underway.
Errors resolved: default PATH Go is 1.18; use /opt/homebrew/opt/go@1.26/bin/go on host (Docker uses Go 1.25). Removed two unused imports found during initial compilation. Corrected bootstrap operation terminal status to existing runtime's completed value.
Full Go race suite and go vet passed. Docker run_sim started both containers healthy. Browser check found Discard returning early while a refresh was already running; refresh now returns the in-flight promise so callers can await the rendered saved state. Numeric sensor fields accept textual HA states as well as numbers.

Browser desktop/mobile passed and screenshots reviewed. Full race tests and vet passed with a temporary GOCACHE and elevated loopback access. Sandbox-only reruns initially blocked cache access/listening; no code failure. Browser selector was scoped to the event Clear button to distinguish it from the motion sensor control. Pending: install, kill/start persistence check, final ready status.

Status: complete. Installed 22 reviewed files with source fingerprints and original backups in /private/tmp/appdgo-simulator-originals. Actual ./b kill_sim and ./b run_sim passed from the source repository; all eight persisted entity states/attributes matched exactly across stop/start, settings revision stayed at 1, both demo apps and HA were ready. Final installed Go race checks/vet and desktop/mobile browser check passed. Both simulation containers remain running at localhost ports 8081/8124. Unrelated services and real HA configuration were not changed.
