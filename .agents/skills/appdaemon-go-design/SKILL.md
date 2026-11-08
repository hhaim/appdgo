---
name: appdaemon-go-design
description: Design or revise the AppDaemon-inspired Go automation runtime in this project, including actor ownership, Home Assistant integration, asynchronous APIs, app packaging, persistence, and service UX. Use for architecture decisions and design documents; implementation requests remain in scope only when explicitly requested.
---

# AppDaemon Go Design

Help shape this project's Go automation runtime from its current decisions, using the local `dns_monitor` project as a source of transferable architecture patterns. Work at the design level by default. Do not change runtime implementation unless the user explicitly asks for implementation.

## Before proposing a design

1. Read the relevant parts of `appdaemon-go-runtime-estimate.md`, `notes.md`, and, for alarm work, `alarm-automation-review.md`.
   For API shape, cached reads, timers, or converting AppDaemon functions, read `docs/appdaemon-api-conversion-design.md`; its 2026-11-03 execution contract supersedes the earlier callback-only cached-read proposal.
   For service setup, connection health, persistence, timezone or timer-wheel integration, read `docs/runtime-settings-design.md`.
   An initial implementation now exists. Read `README.md`, `docs/implementation-phases.md`, and the relevant source before proposing SDK changes; older fenced snippets contain proposed types/signatures. The compiling SimpleTimerOff example is in `examples/simpletimeroff/simple_timer_off.go`. Calendar APIs remain deferred until requested.
2. Treat user-confirmed decisions in those documents as the current baseline. Distinguish settled choices from estimates, examples, and open questions. Update the relevant Markdown design document when the user asks for a written design or the request implies a durable project decision.
3. For concurrency or lifecycle details, consult the `dns_monitor` single-processing-goroutine design and the relevant implementation only as evidence for reusable patterns. Do not assume all `dns_monitor` choices apply to this runtime.
4. State any new assumptions and show how a proposal affects the existing baseline, failure behavior, deployment boundary, and user-visible API.

## Architectural principles to carry forward

- **One owner for mutable runtime state.** Keep the HA cache, app-object state, input registrations, pending command correlation, and timer wheel in one actor goroutine per service process. Other goroutines perform I/O or storage work and communicate through immutable messages and bounded channels.
- **Automation code executes in G1.** All app initialization, event handlers, timer handlers, and completion callbacks run serially in the owner goroutine. “Main thread” means this Go goroutine; OS-thread pinning is unnecessary. Workers send events/results through channels; G1 applies cache changes before dispatching app callbacks. Workers never mutate the cache or app objects.
- **Immediate cache reads are part of the nonblocking API.** Inside a G1 callback, `GetState(entity)` reads the existing owner-held cache immediately, returning a copied value with validity/session/revision metadata. It performs no channel round trip or network request. Missing/unavailable/stale data is explicit. Remote refreshes remain asynchronous. This replaces the older requirement that every cached read needs a deferred completion.
- **Timers live entirely in G1.** Create, cancel, reset, inspect, and advance timers locally without application locks or worker goroutines per timer. Return a handle/admission error immediately; deliver timer callbacks later in G1. Preserve ordering and generation checks for queued firings. Account for elapsed monotonic time rather than assuming every ticker wakeup is delivered.
- **Reuse the existing timer wheel.** Base the runtime on `dns_monitor/internal/timerwheel/timerwheel.go`, initially as a pinned source copy with provenance and applicable licensing. Wrap its Start/Stop/OnTick API for SDK handles, exact deadlines and generation-safe dispatch. Account for its uint32 tick horizon and rounding overflow rather than silently accepting shortened long delays.
- **Route reads and writes through the owner.** HTTP handlers, websocket readers, and workers must not directly access actor-owned objects. Send an action and reply channel, or return an asynchronous operation handle and deliver its result later. Return copied snapshots across the boundary.
- **Keep the owner responsive.** Do not make an actor callback wait on its own input channel or perform slow I/O. Defer actor-owned follow-up work safely; run blocking storage, model training, and network activity in workers and send results back to the actor.
- **Make lifecycle and stale work explicit.** Use context cancellation and a clear startup/shutdown sequence. Tag app-owned callbacks, timers, and worker results with app identity and generation so stopped or replaced apps can ignore late results. Keep timer-wheel mutation under its owner.
- **Specify asynchronous outcomes precisely.** Separate local admission, transport progress, Home Assistant acknowledgement, and observed device state. A timeout after a remote action may mean the outcome is unknown; cancellation after handoff does not undo it. Avoid automatic retries that could duplicate an action unless the operation is safe to retry.
- **Separate device commands from state writes.** `TurnOn`/`TurnOff` enqueue HA service calls to a websocket worker. AppDaemon-compatible `SetState` writes HA's state representation and uses the supported state-write transport, currently REST in the inspected HA plugin. Both return immediately; neither optimistically changes the observed cache. Do not imply that setting an HA state controls a physical device.
- **Honor Home Assistant connection semantics.** A service connects directly to HA over one websocket, correlates command IDs, routes results separately from event frames, and restores subscriptions and selected state after reconnect. Prefer entity-scoped trigger subscriptions where they fit; include transitions needed to cancel local duration timers. The current v1 policy resets stable-for timers after an observation gap.
- **Preserve deployment independence.** The reusable core is compiled or copied into each service image. Each image hosts related app objects, one core instance, one HA connection, and its own UX. App code and page assets ship with that image; unrelated services deploy and restart independently. Do not introduce a central runtime or cross-container protocol without a new user decision.
- **Treat storage completion as a contract.** For configuration changes, acknowledge the SQLite transaction before presenting the revision as saved. Keep expensive history processing or model training off the actor, then publish immutable results back through it.
- **Provide persisted service setup and live status.** Require HA URL, a write-only long-lived token and an explicit IANA timezone. Save runtime/app settings in SQLite through the worker. Provide setup/edit/test/save/reconnect UX with saved/applied revisions and separate connecting/authenticating/synchronizing/ready states. Never return stored tokens to the UI. Connection status is recomputed at runtime, not restored from a saved boolean. Timezone edits affect calendar schedules while relative timers retain their deadlines.
- **Keep the product layer distinct.** App-specific domain behavior, configuration, and UX sit above the core. Route API actions through the owner and report operation IDs/status asynchronously; do not make UI shape dictate core ownership.

## Git and local-data hygiene

Before staging project work, inspect both tracked changes and untracked files for credentials, personal names or home-directory paths, and machine-specific server addresses. Keep real values in ignored `.env` configuration, load them from project scripts that need them, and commit only `.env.example` with blank or safe placeholder values. Keep fake credentials synthetic and limited to tests.

Keep SQLite databases and runtime state out of commits. Preserve ignore rules for `.env`, `data/`, database files and their WAL/SHM sidecars; never stage databases, backups, generated state or runtime logs. Before staging, check `git status --short --untracked-files=all`, verify local secret/data paths with `git check-ignore`, and review the staged file list and diff. If sensitive or database files are already staged, remove them from the index before committing; do not rewrite published history without an explicit request.

## Scope boundary

Transfer ownership, bounded-channel backpressure, timer ownership, lifecycle sequencing, and useful UI/API patterns from `dns_monitor`. Do not import its DNS, collector, inventory, packet capture, nmap, or ClickHouse domain concerns into this project. Likewise, use AppDaemon and HA as behavioral references without promising full AppDaemon compatibility.

## Delivering design work

Use the light example as the basic ergonomics check: enqueue `TurnOn(light)`, locally register `RunIn(10 minutes, handler)`, and in the later G1 handler read cached state immediately and enqueue `TurnOff(light)` if its valid state is on. The ten minutes starts at local timer registration; starting from acknowledgement or an observed on transition requires explicit chaining. Distinguish this from a stable-for timer that cancels when the entity leaves its target state.

For an architecture question, give the recommendation first, then the main alternatives and tradeoffs, operational behavior, and any decisions still needed. For a requested durable artifact, make the scoped edit in the project's Markdown design or plan files. Keep estimates tied to explicit assumptions, and distinguish engineering estimates from committed scope. Do not run implementation tests for a design-only request.

Read [the project baseline](references/project-baseline.md) when you need the consolidated decisions, source documents, or specific `dns_monitor` references.
