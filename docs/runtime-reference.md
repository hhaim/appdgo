# AppDGo runtime reference

A Go automation backend and embedded Home Assistant control UI. A single owner goroutine (G1) owns cached entity state, application callbacks, command correlation and the timer wheel. Websocket and SQLite workers exchange copied messages with G1 through bounded channels.

## Go automation API

See the [complete SDK quick reference](sdk-api-reference.md) ([Go syntax highlighting](sdk-api-reference.html)) for application API examples and configuration UX metadata.

The service now includes a typed app catalogue, generated configuration forms and a JSON editor under **Apps**. Create, edit, enable/disable or delete instances there; their validated configuration and revisions are saved in SQLite and restored on startup. **Settings → PageFire notifications** configures the optional notification sink. Per-app counters are available in the Apps screen and at `/metrics`. See [the app platform API and ownership guide](app-platform.md) and [embedded YAML configuration metadata, live tuning and instance restart](configuration-metadata.md).

Use **App instances → Bulk import YAML** to deploy converted AppDaemon instances from a private manifest. The import appends new IDs and skips saved IDs. [Conversion workflow](heat-app-conversion-review.md#import-the-converted-instances) · [Bulk import API](app-platform.md#bulk-instance-import)

Register an app with declared read dependencies and an initialization callback. The runtime initializes it after its dependencies have usable cached state. All callbacks run in G1; they must return promptly.

```go
err := runtime.RegisterAppFactory(ctx, func() (appdgo.AppSpec, error) {
    return appdgo.AppSpec{
    ID: "desk-light",
    ReadDependencies: []string{"light.desk"},
    Initialize: func(c *appdgo.AppContext) error {
        _, err := c.ListenState(appdgo.StateSpec{Entity: "light.desk"},
            func(c *appdgo.AppContext, event appdgo.StateChange) {
                c.Log("%s: %s -> %s", event.EntityID, event.Old.Value, event.New.Value)
            })
        return err
    },
    }, nil
})
```

The compiling [SimpleTimerOff example](../apps/simpletimeroff/main.go) implements the user's Python automation with `GetState`, `ListenState`, `RunIn`, `CancelTimer` and asynchronous `TurnOff`. Register it using `simpletimeroff.New(id, config)`. State-only listeners do not fire on initial hydration or attribute-only updates. `Attribute: "all"` also reports attribute changes. Exact old/new state filters are available in `StateSpec`.

The catalogue also includes [PIR timer off](pir-timer-off.md): one light, switch or climate output; an optional list of individual PIRs; a persisted duration slider with a default 15–30 minute range; a positive weekly PIR gate; fixed Shabbat protection through the retained `hebcal.hebcal` entity; and verified asynchronous shutdown with at most three retries. `AppContext.IsSaturday()` is available to any app declaring `appdgo.HebcalEntity` as a read dependency and needs no event replay.

`GetState` and `GetOperation` return copied G1-owned values immediately. `TurnOn`/`TurnOff` return an operation handle plus an admission error; an optional completion callback runs later in G1. `RunIn` registers a relative timer; `ResetTimer` and `CancelTimer` modify it locally. The SDK context is valid only inside its callback and must never be handed to another goroutine. App stop and server-URL changes suppress stale owned timers/listeners/completions. A disconnected session never replays uncertain service commands.

### Separate app packages sharing one runtime

Each app has a folder with a `main.go` source file and optional helpers, using its own Go package name. The host executable stays in `cmd/` or `examples/`; it creates one runtime and registers app constructors. Each call to a constructor creates an independent object with private fields. Those fields survive between callbacks. HA reconnection creates fresh app objects from retained factories and discards private fields, listeners, schedules and timers. They are not persisted across process restarts. Only G1 callbacks may access mutable app fields.

```text
apps/
  simpletimeroff/
    main.go          # package simpletimeroff; private app fields and callbacks
    api.go           # app HTTP handler, dispatched in G1
    ux/
      index.html
      app.js
      app.css
  eventservice/
    main.go
    api.go
    ux/              # this app's embedded screen and assets
examples/
  multiapp/
    main.go          # host executable; registers both apps on one runtime
```

The runnable [multi-app host](../examples/multiapp/main.go) shares the cache, HA connection, timer wheel and UI between both app packages:

```sh
go run ./examples/multiapp \
  -start input_boolean.start -minutes input_number.minutes -switch switch.desk
```

Configure HA at `http://127.0.0.1:8080`; the example uses a separate `data/multiapp.sqlite` settings file. The timer app responds to the configured input. The event-service app calls `homeassistant.turn_on` for the selected switch when HA emits `appdgo_activate`. Add `-at 20:00` to make that app also call the service daily at 20:00 in the saved timezone.

The example needs port 8080 free; stop the regular Docker service with `./b stop` first if it is running. The regular `cmd/appdgo` executable registers the app type catalogue and restores instances created in the generic UX. `examples/multiapp` also constructs two programmatic sample instances. App type code and assets are compiled into the same binary; instance configurations are saved in SQLite.

Open **Apps** in the shared UI to enter each app's own screen. A constructor returns an `AppSpec` containing its `Initialize` callback, `HTTP` handler, and `UX` filesystem, rooted at the app's embedded `ux/` folder. `api.go` defines the app's routes. The shared server handles authentication, body limits and same-origin request protections, then sends copied method/path/JSON data to G1. App HTTP handlers receive a callback-scoped `AppContext` and can use the same private fields and runtime APIs as event/timer handlers. `JSONResponse` serializes results before returning them to HTTP goroutines. App handlers must return promptly; remote work returns operation IDs and finishes asynchronously.

| App route | Behavior |
|---|---|
| `GET /api/apps` | Registered apps, readiness, errors and screen links |
| `GET /apps/timer-off/` | SimpleTimerOff screen and its own assets |
| `GET /api/apps/timer-off/status` | This instance's config, cached inputs, switches and private countdown |
| `POST /api/apps/timer-off/start` | Request input on; the observed on transition starts its countdown. If already on, install the countdown locally. |
| `POST /api/apps/timer-off/cancel` | Cancel only this instance's countdown; keep inputs and switches as observed |
| `GET /apps/event-service/` | Event-service screen and its own assets |
| `GET /api/apps/event-service/status` | This instance's event, schedule, private attempt counter and last command status |
| `POST /api/apps/event-service/trigger` | Submit the configured HA service call and return `202` plus its operation ID |

The path contains the instance ID, so another `simpletimeroff.New("bedroom", config)` gets its own `/apps/bedroom/` screen and `/api/apps/bedroom/...` API with independent private fields. App IDs use lowercase letters, digits, underscores and hyphens, start with a letter, and are at most 64 characters. App screens are available before HA is configured; app JSON handlers return `503` until their app initializes. Stopping an app removes its API and screen routes. Mutating requests require `X-AppdGo: 1`, including app routes.

Runtime capabilities are available through the callback's `*AppContext`:

| API | Contract |
|---|---|
| `GetState(entity)` | Immediate copied cache read; no network, SQL or channel round trip. Check `Usable` before acting. |
| `ListenState(StateSpec{Entity, Old, New}, callback)` | G1 callback for matching transitions; omitted old/new filters accept any state transition. Declare the entity in this app's read dependencies. |
| `ListenEvent(EventSpec{Type, Data}, callback)` | HA event callback, with optional exact top-level data matches and a separate copied payload for each listener. |
| `CancelListener(handle)` / `InfoListener(handle)` | Cancel or inspect this app's state/event listener. Event readiness follows the HA subscription acknowledgement; rejection appears in listener/app status. |
| `CallService(ServiceCall{Domain, Service, Target, Data, ReturnResponse}, done)` | Copy inputs, enqueue the HA service call and return an operation handle immediately. Completion runs later in G1; `OperationResult.Result` contains HA's JSON result. |
| `FireHAEvent(type, data, done)` / `FireEvent(...)` | Publish a copied payload on HA's event bus; acknowledgement and received events are separate. |
| `SetState(entity, StateWrite{State, Attributes, ForceUpdate}, done)` | Asynchronous REST representation write. Only HA's subscription updates the cache. |
| `RunIn(delay, callback)` | One relative timer. |
| `RunAt("20:00", callback)` | Run once at the next occurrence of the local clock time. |
| `RunIt("20:00", callback)` | Repeat daily at that local clock time, retaining the same cancellable handle. |
| `RunDaily("20:00", weekdays, callback)` | Repeat on selected `time.Weekday` values; empty means every day. |
| `RunAtTime(instant, callback)` / `Now()` | One absolute future instant; read the configured local time without I/O. |
| `RegisterSchedule(ada.ScheduleConfig, callback)` | Shared weekly/event-derived schedule controller, with startup matching, rule priority and mode changes. `InfoSchedule` and `CancelSchedule` inspect/cancel owned controllers. |
| `SunDown()` / `SunUp()` / `Sunset()` / `Sunrise()` | Cached HA sun queries; explicitly declare `sun.sun` as a read dependency. |
| `RunAtSunset(offset, callback)` / `RunAtSunrise(offset, callback)` | Repeat using actual HA predictions, with signed offsets. |
| `InfoTimer(handle)` / `CancelTimer(handle)` | Inspect or cancel an owned timer. `ResetTimer` applies to relative timers; recreate a calendar schedule to change its clock time. |

For example, a state listener can submit any HA service:

```go
_, err := c.ListenState(appdgo.StateSpec{
    Entity: "binary_sensor.motion", Old: "off", New: "on",
}, func(c *appdgo.AppContext, change appdgo.StateChange) {
    state, err := c.GetState(change.EntityID) // the cache already contains change.New
    if err != nil || !state.Usable {
        return
    }
    _, err = c.CallService(appdgo.ServiceCall{
        Domain: "light", Service: "turn_on",
        Target: map[string]any{"entity_id": "light.hall"},
        Data: map[string]any{"brightness": 180},
    }, func(c *appdgo.AppContext, result appdgo.OperationResult) {
        c.Log("service outcome: %s", result.Status)
    })
    if err != nil {
        c.LogError("service not admitted", err)
    }
})
```

The shared entity filter is updated dynamically from the union of app read dependencies and the UI watch list. Adding/removing an app with unchanged dependencies keeps the HA session. A changed entity filter currently reconnects the shared session and hydrates its cache; every enabled app is reconstructed after HA synchronization, and in-flight service outcomes may become unknown. Event types use shared, reference-counted subscriptions and update incrementally without reconnecting. Fresh app initialization recreates event subscriptions after reconnect. Events during synchronization are not replayed; use `ListenState` for transitions that must read the newly applied entity cache.

Clock schedules accept `HH:MM` or `HH:MM:SS`. They use the saved IANA timezone and check wall time on each owner tick. A nonexistent DST clock time is skipped; an ambiguous time uses its first occurrence once per local date. A late repeating timer fires once and then schedules the next future day, skipping missed occurrences. Saving a new timezone recalculates pending clock schedules and fences old queued firings; relative deadlines remain unchanged. Schedules are in memory. Callbacks must still return promptly, so the 100 ms tick is not a real-time guarantee.

Stopping an app removes its listeners, timers, schedule controllers and pending completion registrations, and cancels its queued REST state writes. Already submitted HA commands may execute; stopping cannot undo them. Re-registering the same app ID uses a fresh generation, so old deferred callbacks cannot enter the replacement object. Each app owns only its own registration handles. Current limits are 256 apps, 512 watched entities, 1024 combined state/event listeners, 64 event types, 128 schedule controllers, a shared default 1,024 outstanding command budget and 64 KiB JSON command/event/result payloads. Targets of generic service calls and state writes do not have to be watched; read dependencies control cached observations.

See the [schedule and HA SDK guide](schedule-sdk.md) for the shared `ada.schedule` model, Hebcal templates, Sunday-first day numbering, sun scheduling, state writes and publication examples. Absolute timers retain their instant across timezone edits; relative timers retain their elapsed delay.

The service and event wire formats follow the [official Home Assistant websocket API](https://contributors.home-assistant.io/core/internals/websocket-api/).

The existing dns_monitor wheel, tests, shared stylesheet and adapted HTML shell are recorded in [reuse provenance](reused-assets.md). Application timer callbacks are dispatched by G1 after the wheel's own traversal. A worker sends a plain tick event every 100 ms. The G1 select loop routes tick, HTTP request, websocket, database and probe messages to their handlers. Each received tick advances the wheel once and dispatches bounded batches of due and deferred callbacks; ordinary events do not advance it. There is no elapsed-time catch-up. Exact deadlines and timer generations prevent early/stale callbacks. Timers can run late if G1 falls behind. Unsupported long durations fail admission instead of silently shortening the timer.

## HTTP API

| Endpoint | Behavior |
|---|---|
| `GET /api/snapshot` | Redacted settings, connection health, entity states, operations and UI timers |
| `GET /api/settings/runtime` | Saved settings/revision, applied revision and token-present flag |
| `PUT /api/settings/runtime` | Save `expected_revision`, `hass_url`, `timezone`, and optionally `access_token`; return `202` + operation ID |
| `POST /api/settings/runtime/test` | Test the draft without saving or replacing the live session |
| `POST /api/runtime/reconnect` | Request a reconnect; inspect live status for readiness |
| `GET /api/runtime/status` | Live connection, cache readiness and storage status |
| `GET /api/operations/{id}` | Inspect admission/progress/terminal outcome |
| `GET /api/entities` / `POST /api/entities` | List or save manual watch entries `{entity_id, name}` in SQLite |
| `DELETE /api/entities/{id}` | Remove the tracked entity after durable commit |
| `POST /api/entities/{id}/action` | `{action: "turn_on"}` or `{action: "turn_off"}`; return `202` + operation ID |
| `POST /api/entities/{id}/timer` | `{seconds: 600}`; admit a relative off timer and return its handle/deadline |
| `DELETE /api/timers/{handle}` | Cancel a UI relative timer |
| `GET /api/apps` | List registered apps and their own screen links |
| `/api/apps/{id}/{path...}` | Dispatch an app-owned JSON API request in G1 |
| `GET /apps/{id}/{path...}` | Serve that app's embedded UX assets |

`GET /api/snapshot` includes the manual watch list in `entities` and app read dependencies in `app_entities`. Each automatic entry includes its observed state and the IDs and names of the apps that track it. **Your entities** shows one row per entity with its tracking source and app names. Manual watch entries provide controls where supported.

The dashboard's **Active timers** count comes from `status.active_timers` and includes scheduled app timers and manual turn-offs. Supervisor timeouts and timers waiting for a deadline are excluded. The snapshot's `timers` list contains manual turn-offs that can be cancelled from the **Entities** tab. **Recent activity** shows the latest 20 operations.

**HA off → on** (`ha_off_to_on_events_total`) counts live `off` to `on` updates from Home Assistant for tracked entities, once per transition. **HA service calls** (`ha_service_calls_total`) counts requests queued for Home Assistant from automations and manual controls, including calls Home Assistant later rejects. Both are totals since the AppDGo process started and are available in the snapshot status and `GET /api/runtime/status`.

Omitting `access_token` while editing keeps the existing token; an explicit empty replacement is rejected. Failed saves do not change the running profile. Schema version 2 adds saved app instances and PageFire settings; version-1 databases are migrated transactionally while preserving their runtime settings and entity registrations. A newer unsupported schema is rejected. Revision conflicts require reloading/reconciling the form; background UI polling preserves the revision associated with unsaved edits.

## Checks

See [controlled-clock system tests](system-testing.md) for fast week/year simulations, DST cases and local HA WebSocket failure scenarios.

Each app in the [catalogue](../apps/register.go) keeps its code, metadata and tests together under `apps/<app-name>/`. Run all app suites with `./b test_all` or run one directly, for example `go test -v ./apps/pirtimeroff/tests`.

```sh
go test -race ./...
go vet ./...
go build ./cmd/appdgo
node --check internal/web/static/app.js
```

Tests use temporary SQLite databases and a local fake HA websocket server. They cover authentication, initial state versus live callbacks, copied nested cache values, async on/off results, no replay after an unknown outcome, settings/entity persistence, revision conflicts, write failures, migration safeguards, relative deadlines, queued cancellation/reset, origin/auth protection and the SimpleTimerOff example.

An optional Playwright browser check exercises setup/test/save, entity control, relative scheduling/cancellation, token redaction and mobile layout:

```sh
APPDGO_BROWSER_NODE="$(command -v node)" \
NODE_PATH=/path/to/playwright/node_modules \
APPDGO_SCREENSHOT_DIR=./data/browser-screenshots \
go test -run TestBrowserSmoke -v .
```

It uses installed Chrome (`APPDGO_BROWSER_CHANNEL` can select another Playwright channel). These local integration checks do not establish compatibility with a particular real HA installation; configure your own profile in Settings to connect it.

## Current scope and progress

The [HA reconnect recovery and command queue capacity design](ha-recovery-and-command-capacity-design.md) is implemented: reconnect replaces one execution object, workers skip obsolete queued commands by epoch, and fresh apps start after HA synchronization. Service configuration, HTTP/UI and supervisor scheduling remain alive.

See [implementation phases](implementation-phases.md) for completed work and check results. Time-of-day/weekday/absolute timers, the shared weekly/Hebcal schedule SDK, cached sun APIs and offset timers, HA event listeners/publication, asynchronous HA state writes, generic service calls, per-app counters, PageFire notifications and persisted configurable app instances are available. Domain-wide listeners remain explicitly excluded. Full listener duration/oneshot options, template/history adapters and running-timer recovery remain later work. The [heat_app.py review](heat-app-conversion-review.md) lists each legacy app's conversion status.


## HA recovery and command admission

A detected HA disconnect, explicit reconnect or dependency-filter replacement ends the current execution. Recovery authenticates, validates a heartbeat and hydrates a fresh cache before initializing new app objects. The runtime replaces one execution container containing app state, timers, calendars, schedules, listeners and deferred callbacks; apps do not need termination hooks or timer cleanup loops. Supervisor deadlines and durable configuration writes survive.

Register direct apps through `RegisterAppFactory(ctx, func() (AppSpec, error) { ... })`, or provide `AppSpec.Recreate` that constructs a fresh object from immutable configuration. A factory must not capture a previous app object. The shipped constructors already provide this factory; configured AppType instances retain their applied configuration separately. Saved edits requiring restart remain pending across an HA reconnect.

The default shared admission limit is 1,024 outstanding app commands and 16 MiB of retained serialized request payloads, across HA REST, HA websocket and app notifications. `NewWithCommandLimits` changes these bootstrap limits. Queue-full returns an empty handle and `ErrBusy` immediately, without a callback or automatic retry. Protocol control has reserved capacity. Obsolete queued work retains its budget until the worker discards it; previously sent actions may still execute. The 16 MiB request bound is not a total process-memory limit.

The main UI reports suspension/recovery, restart time/reason and running/waiting/failed counts. `GET /api/snapshot` exposes `automation_restarts_total`, `execution_epoch`, `last_restart_at`, `recovery_phase` and `recovery_notification_error`. Prometheus exports the process-lifetime service counter `appdgo_automation_restarts_total`; it survives execution replacement and resets on process restart. Failed connection retries during one suspended recovery do not increment it again. Initial process startup is not counted as an automation restart.

When PageFire is enabled, the runtime sends one service-owned info notification after each recovery initialization pass, with running/waiting/failed counts. Notification failures appear in status/logs and never block recovery. Tests use local fake receivers and no live notifications.

SimpleTimerOff uses an explicit fresh-start policy: if its start input is already on when initialization runs, it starts a new countdown using the configured duration. It does not recover the old elapsed deadline. Event-derived calendar windows require a fresh authoritative template after recovery; missed transient events are not replayed.
