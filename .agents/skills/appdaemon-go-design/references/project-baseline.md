# Project architecture baseline

This skill supports the AppDaemon-inspired Go automation runtime documented in the project root. The linked design documents remain the current detailed source of truth; check them before relying on this summary.

## Current product and deployment decisions

- The reusable Go core is included in each automation's Docker image. Each image connects directly to Home Assistant and serves its own UX.
- A process hosts one or more related registered app objects behind one core instance, one HA connection, one selected-state cache, and one timer wheel. Docker images define independent deployment and restart boundaries.
- App packages and their UI assets are statically compiled or embedded into the image. Code/page changes roll out by rebuilding that image; configured instances remain controllable through the service UX.
- App code runs in G1 and all public calls return without waiting for I/O. `GetState` reads the existing G1-owned cache immediately; timer creation/cancellation/inspection also executes locally. Remote commands return an immutable handle plus admission error; later results and callbacks run in G1. No app-facing waits or futures block the owner. This 2026-11-03 clarification replaces the older callback-only cache-read design.
- Each service has one goroutine that owns mutable app/runtime state, registration handles, pending HA command correlation, and the timer wheel. Workers do I/O or storage and return immutable results through bounded channels.
- Input dependencies are registered per app and dispatched from a shared cache. HA subscriptions should be deduplicated across app dependencies. Update cache state before dispatching matching callbacks.
- Reconnect restores subscriptions and selected state before callbacks resume. Version or generation fields suppress stale work. The initial policy resets stable-for timers when observation is interrupted.
- Alarm behavior, policy proposals, event evidence, and notifications may live in separate app objects, while the alarm app owns authoritative alarm state. All communication stays in the process-local dispatcher.
- SQLite configuration writes complete on transaction acknowledgement. Saved and active revisions are distinct. Training and other expensive processing happen off the actor and publish immutable versioned results.
- HA URL, long-lived token and IANA timezone are required service settings, managed through a settings UX and persisted in SQLite alongside separate per-app configuration. Report live connection/authentication/sync readiness and redact stored credentials from all read responses.
- Reuse the existing dns_monitor timer-wheel implementation through a G1-owned adapter, initially with a pinned source copy. Keep timer-wheel state in memory unless an application explicitly persists its deadlines.

## Current app-building references

- `apps/pirtimeroff/main.go`: small event/timer automation with strict usable state edges, one timer, an activity bit, one Shabbat guard and bounded observed-state verification.
- `apps/pirtimeroff/type.go` and `config.meta.yaml`: compiled registration, typed configuration, existing slider and weekly schedule controls, and live/restart apply behavior.
- `hebcal.go` and the entity-update path in `runtime.go`: SDK-owned cached Shabbat flag from `hebcal.hebcal`, exposed by `AppContext.IsSaturday()` without app-local calendar tracking or event replay.
- `docs/pir-timer-off.md`: maintained behavior of that example. Use its structure for simple apps; each new app's requirements determine its policies, inputs, limits and timing.

## Key references in this project

- [`appdaemon-go-runtime-estimate.md`](../../../../appdaemon-go-runtime-estimate.md): runtime shape, Home Assistant API surface, packaging, scope, assumptions, and effort estimate.
- [`notes.md`](../../../../notes.md): clarified async contract, app registration, state ownership, and packaging choices.
- [`alarm-automation-review.md`](../../../../alarm-automation-review.md): alarm state, storage acknowledgement, training, and safety behavior.
- [`docs/appdaemon-api-conversion-design.md`](../../../../docs/appdaemon-api-conversion-design.md): current execution contract, light/timer example, AppDaemon API mapping, feasibility, and rollout gates.
- [`docs/runtime-settings-design.md`](../../../../docs/runtime-settings-design.md): service setup fields, SQLite schema/save/apply, settings and status UX, timezone and timer-wheel reuse requirements.

## `dns_monitor` references

Read these files from the local `dns_monitor` checkout when the design question needs implementation-level detail:

- `$HOME/scratch/dns_monitor/docs/inventory-service-single-gr-processing-design.md` — ownership boundary, bounded request/reply channels, reader/HTTP/timer flows, stale timer versions, and backpressure.
- `$HOME/scratch/dns_monitor/cmd/inventory-service/main.go` — standalone service startup, construction, and context-driven shutdown. Treat its DNS/inventory dependencies as project-specific.
- `$HOME/scratch/dns_monitor/internal/timerwheel/timerwheel.go` — timer wheel API and ownership expectations.
- `$HOME/scratch/dns_monitor/docs/async-sql-write-design.md` — asynchronous SQL write boundary. For configuration/control writes, require transaction acknowledgement; do not apply coalesced snapshot semantics to them.

The dns_monitor repository's own `AGENTS.md` labels its modes Design, Plan, Write, and Debug and asks not to edit implementation during Design or Plan. Apply the relevant distinction here: design work produces decisions/docs; runtime changes require an explicit implementation request.
