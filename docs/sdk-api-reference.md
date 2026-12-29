# Application SDK quick reference

[View the reference with Go syntax highlighting](sdk-api-reference.html).

Public **AppContext methods**, with app configuration, UX metadata and registration helpers.

Use `c *appdgo.AppContext` only in the active callback. Store handles and private data in your app object, then use the fresh context passed to each callback. Callbacks run serially in G1: return promptly and keep network/file I/O outside them. Examples are independent fragments; table examples omit error handling for brevity.

## 1. App registration

```go
// Imports: "context", "appdgo". runtime is a running *appdgo.Runtime.
err := runtime.RegisterAppFactory(context.Background(), func() (appdgo.AppSpec, error) {
    return appdgo.AppSpec{
    ID: "kitchen", Title: "Kitchen automation",
    ReadDependencies: []string{"binary_sensor.motion", "light.kitchen", "sun.sun"},
    Initialize: func(c *appdgo.AppContext) error {
        c.Log("kitchen initialized")
        return nil
    },
    }, nil
})
```

Declare exact entity IDs you read/listen to. Write-only targets need not be dependencies. Initialization waits for HA readiness and usable inputs, and runs on a fresh object after HA recovery. Stopping/replacing an app removes its timers, listeners and schedules.

`AppSpec` also supports `PrepareConfig` (live configuration), `HTTP` (app API), `UX` (immutable `fs.FS` rooted at `index.html`) and `Counters` (optional prebuilt counter vector).

## 2. Logs and cached state

| API | Example | Meaning |
|---|---|---|
| `Log` | `c.Log("state=%s", state.Value)` | Formatted log; no level parameter. |
| `LogError` | `c.LogError("turn on failed", err)` | Logs at ERROR with app instance ID; `Log` uses INFO. Both redact stored credentials. |
| `GetState` | `state, err := c.GetState("light.kitchen")` | Immediate copied cache snapshot; no HA request. |

```go
state, err := c.GetState("light.kitchen")
if err != nil { return err }
if state.Usable && state.Value == "on" {
    c.Log("brightness=%v", state.Attributes["brightness"])
}
```

`StateSnapshot` contains `EntityID`, `Value`, `Attributes`, `Usable`, `Revision`, `Session` and `ReceivedAt`. Check `Usable` before acting on the value.

## 3. Entity change callbacks

```go
listener, err := c.ListenState(appdgo.StateSpec{
    Entity: "binary_sensor.motion", Old: "off", New: "on", UsableOnly: true,
}, func(c *appdgo.AppContext, change appdgo.StateChange) {
    c.Log("%s: %s -> %s", change.EntityID, change.Old.Value, change.New.Value)
    if _, err := c.TurnOn("light.kitchen", nil); err != nil {
        c.LogError("turn on", err)
    }
})
```

`ListenState` returns `(ListenerHandle, error)`. Empty `Old`/`New` means no filter. `Attribute: ""` or `"state"` observes value changes; `Attribute: "all"` also delivers attribute changes. Named individual attributes are unsupported: inspect `change.New.Attributes` in an `"all"` callback. Use `GetState` for the initial value.

`UsableOnly` requires a usable old and new snapshot. `ListenPower(entity, edge, callback)` accepts `PowerOnEdge`, `PowerOffEdge` or `PowerBothEdges`. It applies `PowerState(snapshot)` to the old and new states. Only a known ON-to-OFF or OFF-to-ON change matches. Enabled climate modes count as ON, including when the HVAC action is idle. Recovery from an unusable state and changes between enabled modes produce no power edge.

| API | Example |
|---|---|
| `InfoListener` | `info, err := c.InfoListener(listener)` — `Ready` and `Error`. |
| `CancelListener` | `removed, err := c.CancelListener(listener)` — state or event listener. |

## 4. Timers, dates and selected weekdays

Scheduling methods return `(TimerHandle, error)`. Import `time` and use this callback shape:

```go
callback := func(c *appdgo.AppContext, event appdgo.TimerEvent) {
    c.Log("timer fired: %s", event.Handle)
}
```

| API and example | Behavior |
|---|---|
| `timer, err := c.RunIn(10*time.Minute, callback)` | Once after a relative delay. |
| `timer, err := c.RunAt("18:30", callback)` | Once at the next local clock occurrence. |
| `timer, err := c.RunIt("07:00", callback)` | Every day at this local time. |
| `timer, err := c.RunDaily("07:00", []time.Weekday{time.Sunday, time.Monday, time.Tuesday, time.Wednesday, time.Thursday}, callback)` | Selected weekdays; nil/empty means every day. |
| `now, err := c.Now()` | Current time in the configured IANA timezone. |
| `timer, err := c.RunAtTime(now.AddDate(0, 0, 2), callback)` | Once at a future absolute instant. |
| `info, err := c.InfoTimer(timer)` | Copied `Handle`, `EntityID`, `Deadline`, `Waiting`. |
| `err := c.ResetTimer(timer, 20*time.Minute)` | Reset an existing relative `RunIn` timer. |
| `removed, err := c.CancelTimer(timer)` | Cancel any owned relative/calendar/sun timer. |

An app field of type `OneShotTimer` owns a single relative timer. Its zero value is ready to use. `Start(c, delay, callback)` replaces any armed deadline and clears the handle before calling `callback(c)` at expiry. `Reset`, `Cancel`, `Active` and `Info` inspect or control that timer. Keep the field at a stable address while armed.

Clocks accept `HH:MM[:SS]`; Go weekdays use Sunday=0. Calendar schedules follow the configured timezone; timezone edits preserve absolute instants and relative deadlines. DST gaps are skipped; ambiguous clocks use the first occurrence. Cancel/recreate calendar and sun timers to change them. Timers are in memory and use a 100 ms tick.

## 5. Sun queries and schedules

Include `"sun.sun"` in `ReadDependencies`. Queries use HA's sun integration and location.

| API and example | Behavior |
|---|---|
| `down, err := c.SunDown()` | Cached sun is below the horizon. |
| `up, err := c.SunUp()` | Cached sun is above the horizon. |
| `at, err := c.Sunset()` | Next cached sunset in the runtime timezone. |
| `at, err := c.Sunrise()` | Next cached sunrise in the runtime timezone. |
| `timer, err := c.RunAtSunset(-15*time.Minute, callback)` | Repeat 15 minutes before sunset. |
| `timer, err := c.RunAtSunrise(30*time.Minute, callback)` | Repeat 30 minutes after sunrise. |

Offsets must be strictly between -24h and +24h. Timers follow actual HA predictions; `InfoTimer.Waiting` means the next usable prediction has not arrived. Queries return errors for missing, unusable or stale sun data.

Simulation hosts can call `runtime.SetSimulationTimerFactor(ctx, 10)` before registering apps. Subsequent app `RunIn`/relative `ResetTimer` delays are divided by 10, including verification/retries; saved config and existing deadlines are unchanged. Calendar/sun/absolute schedules, UI timers, transport timeouts and `Now()` are unscaled. The main host exposes this as `-profile sim -timer-factor 10`; production-profile startup rejects a non-default factor. Default factor is 1. See [simulation setup](simulator.md#speed-up-app-timers).

## 6. Weekly on/off windows and calendar events

```go
// Additional import: "appdgo/ada".
schedule, err := c.RegisterSchedule(ada.ScheduleConfig{
    Rules: []ada.Rule{{
        Start: ada.Point{Day: 7, Time: "22:00"}, // Saturday
        End:   ada.Point{Day: 1, Time: "06:00"}, // Sunday
        Mode: "night",
    }},
}, func(c *appdgo.AppContext, event appdgo.ScheduleEvent) {
    c.Log("schedule=%s mode=%s", event.State, event.Mode) // on/off
})
```

| API | Example |
|---|---|
| `RegisterSchedule` | Above; returns `(ScheduleHandle, error)`. |
| `InfoSchedule` | `info, err := c.InfoSchedule(schedule)` — config, state, mode, timers, error. |
| `CancelSchedule` | `removed, err := c.CancelSchedule(schedule)` — removes its timers/listener. |

Schedule days use **Sunday=1 through Saturday=7**, unlike Go weekdays. Weekly end points wrap into the next week when needed. The first matching rule wins; start is inclusive, end exclusive. Startup emits the effective state after initialization returns unless `DisableStartup: true`. Each controller accepts 1–64 rules.

For dated event-template windows, set both rule days to `0`. `EventType` defaults to `hebcal.event`. A producer sends `{"state":"pre","start":"2026-11-13T17:00:00+02:00","end":"2026-11-14T19:00:00+02:00"}`; `{"state":"off"}` closes the period. See [schedule behavior details](schedule-sdk.md) for late starts/reconnect behavior.

`active, err := c.IsSaturday()` reads the SDK's cached Shabbat/holiday flag. Declare `appdgo.HebcalEntity` (`hebcal.hebcal`) in `ReadDependencies` so the engine loads it before app initialization. Initial hydration and subsequent entity updates set the flag from the integration's authoritative on/off state. Missing/unusable calendar state returns an error. The query does not parse dates, schedule work, publish events or control devices. Apps choose their own action; [PIR timer off](pir-timer-off.md) checks it only in its turn-off callback to skip OFF and timer rearming during Shabbat.

`timer, err := c.RunAtHebcalStart(-2*time.Hour, callback)` schedules a recurring offset from the retained Hebcal start timestamp. It waits for a usable prediction and skips missed offsets. See [Hebcal start offsets](schedule-sdk.md#hebcal-start-offsets).

Apps that must finish deadlines or observe OFF while another input is unavailable can opt into `AppSpec.ObserveUnavailable`. Startup still waits for required read dependencies to be usable. After initialization, callbacks and app HTTP remain admitted while HA is connected, and the app must inspect each state's `Usable` flag. The default is to suspend dispatch while a required dependency is unusable. A disconnected HA session suspends and recreates the execution.

`AppSpec.AllowUnavailableInputs` lets an app initialize and process callbacks after HA synchronizes even when a tracked input is missing or unavailable. The app remains responsible for validating each input before acting. Use this when an input can legitimately be unavailable at startup, such as a TV that needs Wake-on-LAN.

Use `AppSpec.AllowUnavailableReadDependencies` for specific entries in `ReadDependencies` whose missing or unusable states may be handled by the app. Those entities remain tracked while the other read dependencies still gate startup.

The runtime logs the name and ID of each enabled app instance when it starts. While startup is blocked, it logs the current blocker once per change.

## 7. Event callbacks and firing events

```go
listener, err := c.ListenEvent(appdgo.EventSpec{
    Type: "alarm.water", Data: map[string]any{"state": "on"},
}, func(c *appdgo.AppContext, event appdgo.Event) {
    c.Log("%s source=%v", event.Type, event.Data["source"])
})
operation, err := c.FireHAEvent("alarm.water", map[string]any{
    "state": "on", "source": "water-monitor",
}, nil)
```

`ListenEvent` selects an explicit event type and optional exact top-level data matches. Events contain `Type`, `Data`, `Origin` and `TimeFired`. Use `InfoListener` for subscription readiness and `CancelListener` to unsubscribe.

`FireHAEvent(type, data, done)` returns `(OperationHandle, error)` and publishes to HA's bus. `FireEvent` is an alias: `operation, err := c.FireEvent("custom.ready", nil, nil)`. Publication acknowledgement and received event callbacks occur separately.

## 8. Service calls, state writes and completion

```go
done := func(c *appdgo.AppContext, result appdgo.OperationResult) {
    c.Log("operation=%s status=%s error=%s", result.ID, result.Status, result.Error)
    // result.Result contains returned JSON, when available.
}
operation, err := c.CallService(appdgo.ServiceCall{
    Domain: "light", Service: "turn_on",
    Target: map[string]any{"entity_id": "light.kitchen"},
    Data: map[string]any{"brightness": 128},
    ReturnResponse: false, // true only for services supporting responses
}, done)
```

| API | Example |
|---|---|
| `TurnOn` | `operation, err := c.TurnOn("light.kitchen", done)` |
| `TurnOff` | `operation, err := c.TurnOff("light.kitchen", nil)` |
| `CallEntityService` | `operation, err := c.CallEntityService("climate.room", "turn_off", nil)` targets `climate/turn_off` with the entity ID. |
| `GetOperation` | `result, err := c.GetOperation(operation)` |
| `SetState` | Below; returns `(OperationHandle, error)`. |

```go
operation, err := c.SetState("sensor.water_bursts", appdgo.StateWrite{
    State: "12", Attributes: map[string]any{"unit_of_measurement": "L"},
    ForceUpdate: true,
}, done)
```

`SetState` changes HA's state representation; use a service call to operate a device. Nil attributes omit that field; an empty map supplies `{}` explicitly. Only HA observations update the cache.

Commands return immediately with admission status; completion arrives later through `done` or `GetOperation`. `done` may be nil. Handle immediate errors such as `ErrBusy`, `ErrNotReady`, `ErrNotFound` and `ErrStopped`. Disconnects/timeouts can leave an unknown remote outcome; commands are not automatically replayed. JSON command payloads are limited to 64 KiB.

Configure repeated shutdowns with `NewOffVerification(entity, options, done)` during app initialization. `verifier.TurnOff(c)` starts a cycle with a temporary state listener and retry timer. Calling it while verification is active keeps the current cycle and retry budget. Use `ForceTurnOff(c)` when an earlier ON may still be in flight and the first OFF command must be sent even if the cache shows OFF.

Set a retry delay, attempt limit, and a `Request` function that decides whether to submit OFF for each observation. A usable OFF edge or a timed check that finds usable OFF confirms the cycle. `ConfirmOnRecovery` accepts a usable OFF update immediately after an outage. `BeforeRetry` runs before every timed check, including the final one. The app guards initial entry.

The SDK logs observed confirmation and terminal errors and invokes `done` once per settled cycle. Immediate confirmation can invoke `done` before `TurnOff` returns. Setup failures return an error directly. `OffVerification` exposes `Active`, `Attempts`, `Info` and `Cancel`. Cancellation removes the listener and timer without calling `done`. `c.EnsureOff` remains available for one-off verification.

## 9. Notifications

```go
c.HANotify("Water usage before sunset: 250 L.")
```

`HANotify` submits to Home Assistant's `notify.notify` service. It returns an operation handle and submission error, and logs submission and completion failures. Pass an optional callback as `HANotify(message, done)` to receive the HA result. Home Assistant controls the destination. An acknowledgement confirms that HA handled the service call. Use `CallService` to select a different HA notification service.

```go
operation, err := c.Notify("Water monitor started", done)
operation, err = c.NotifyHigh("Water shutoff failed", "The valve is still open after three attempts.", done)
operation, err = c.NotifyPageFire(appdgo.PageFireEvent{
    IncidentKey: "water-leak", Event: "start", Severity: "high",
    Summary: "Continuous water flow", Details: "Flow exceeded the configured limit.",
    RepeatIntervalSeconds: 300,
}, done)
```

`Notify` sends low-severity info. `NotifyHigh` sends a one-shot `info` event with severity `high` and optional details. `NotifyPageFire` supports `start`, `stop`, and `info` events with `low`, `mid`, or `high` severity. It lets you set the incident key and optionally the event ID. AppDGo prefixes both with the app instance ID.

In **Settings → PageFire notifications**, enable notifications and save the PageFire base URL and event ingestion key. Calls submit directly to PageFire using these shared settings. Pass `nil` if you do not need a completion callback. Completion reports PageFire ingestion, which is separate from delivery to the recipient.

```go
operation, telegramQueued, err := c.NotifyWithFrigateSnapshots(appdgo.FrigateNotification{
    Event: appdgo.PageFireEvent{IncidentKey: "motion", Event: "info", Summary: "Unexpected motion"},
    PageFire: true, Telegram: true,
}, 10*time.Minute, done)
```

`NotifyWithFrigateSnapshots` returns immediately. A bounded worker searches every Frigate camera for completed `person` events with saved JPEGs within the lookback window. It sends snapshots newest first and includes the camera name and event time. The primary PageFire event carries the first available JPEG. Additional images use low-severity `info` events on the same incident key. Completion reports the primary PageFire receipt and lets the app continue its incident lifecycle while additional photos are sent. In Telegram-only mode, completion reports the bot delivery result.

In **Settings → Frigate**, save the Frigate base URL as reached from AppDGo. Enable Telegram photo delivery by saving a Telegram chat ID and bot token there. `telegramQueued` tells the caller whether the worker owns Telegram delivery. A caller can use its existing text route when the flag is false. The PageFire worker sends a text alert if the first photo takes longer than two seconds to arrive. Later photos can go out as follow-ups. A blank Frigate URL or a full snapshot queue uses the text notification path.

## 10. Counters and Grafana

```go
// Define in Initialize; increment in any active app callback.
if err := c.AddCount("leaks_total", "Leak incidents detected."); err != nil {
    return err
}
if err := c.Inc("leaks_total", 1); err != nil { return err }
```

`AddCount(name, help)` defines an app-owned counter; `Inc(name, delta int64)` adds a nonnegative value. Names start with a lowercase letter, use lowercase letters/digits/single underscores, end in `_total`, and fit in 64 characters. Identical redefinitions preserve values within an execution; HA recovery, app replacement and process restart reset app counters. The service restart counter survives HA recovery. There can be 256 custom counters per app, including prebuilt counters.

The shared UX shows per-app debug counters. `GET /api/apps/kitchen/counters?meta=1` returns values/descriptions; `GET /api/counters?app=kitchen&meta=1` is equivalent. Prometheus scrapes `GET /metrics`; Grafana can query:

```promql
rate(appdgo_app_dynamic_leaks_total{app="kitchen"}[5m])
```

Optional `AppSpec.Counters` accepts a prebuilt vector for numeric app fields; see the [SimpleTimerOff constructor](../apps/simpletimeroff/main.go). Runtime counters for reads, callbacks, services, notifications, state writes and event publications are automatic.

## 11. Configuration UX metadata

Each app ships typed Go config plus embedded `config.meta.yaml`. Metadata describes the generated configuration form; SQLite stores each instance's normalized values and revision. The catalogue is `GET /api/app-types`; saved instances are `GET /api/app-instances`.

Example `config.meta.yaml`:

```yaml
id: water-example
schema_version: 1
label: Water example
description: Monitor a water meter against a daily limit.
config_description: Select the meter and tune its daily limit.
fields:
  meter:
    type: entity
    label: Water meter
    help: Cumulative water sensor to observe.
    required: true
    apply: restart
    ui: {widget: entity_picker, domains: [sensor], group: Connections}
  max_day:
    type: integer
    label: Daily limit
    help: Limit used by subsequent checks.
    required: true
    default: 2000
    minimum: 100
    maximum: 3000
    unit: L
    apply: live
    ui: {widget: slider, step: 1, show_number_input: true, group: Limits}
  schedule:
    type: Schedule@1
    label: Operating schedule
    help: Optional weekly or calendar-event operating windows.
    apply: restart
    ui: {widget: schedule_editor, group: Schedule}
```

| Metadata | Purpose / supported values |
|---|---|
| `id`, `schema_version`, `label`, `description`, `config_description` | Type identity/version, catalogue title, form guidance. |
| Field `label`, `help` | Required display name and guidance for every field. |
| `type` | `string`, `entity`, `entity_list`, `integer`, `number`, `boolean`, `time`, `select`, `json`, `object`, `array`, or a named reusable type. |
| `required`, `default` | Presence validation and materialized saved defaults. |
| `minimum`, `maximum`, `unit` | Numeric validation and displayed unit. |
| `options` | Allowed strings for `select`, e.g. `[eco, normal]`. |
| `fields`, `items`, `min_items`, `max_items` | Nested object fields and array element/count constraints. |
| `apply` | `live` or `restart` (default). Dependency/schedule changes should require restart. |
| `ui.widget` | `slider`, `number_input`, `entity_picker`, `entity_multi_picker`, `time_picker`, `weekday_picker`, `schedule_editor`. Other types use default controls. |
| `ui.step`, `ui.show_number_input` | Numeric step and accompanying number box for sliders. Sliders require numeric type plus both bounds. |
| `ui.group`, `ui.domains` | Form grouping and entity picker suggestions; domains do not impose backend domain validation. |
| Top-level `types` | Shared object definitions referenced by name, e.g. `type: Limits@1`. `Schedule@1` is built in and reserved. |

Optional objects/arrays remain absent until enabled in the UX. Add `required: true` to the example schedule to require it. Nested/reusable types use the same field metadata. The backend enforces types, bounds and schedule invariants for form and JSON edits.

A reusable object definition looks like this (merge `types` and the field into the same metadata document):

```yaml
types:
  Limits@1:
    fields:
      daily:
        type: integer
        label: Daily limit
        help: Maximum daily volume in liters.
        minimum: 100
        maximum: 3000
        default: 2000
fields:
  limits:
    type: Limits@1
    label: Limits
    help: Shared volume limits.
```

## 12. Read configuration and apply live edits

```go
// Imports: "appdgo", "appdgo/ada", _ "embed", "encoding/json".
//go:embed config.meta.yaml
var metadata []byte

type Config struct {
    Meter    string              `json:"meter"`
    MaxDay   int                 `json:"max_day"`
    Schedule *ada.ScheduleConfig `json:"schedule,omitempty"`
}
type app struct { config Config }

func Type() (appdgo.AppType, error) {
    return appdgo.LoadAppType(metadata, func(id string, raw json.RawMessage) (appdgo.AppSpec, error) {
        var cfg Config
        if err := appdgo.DecodeConfig(raw, &cfg); err != nil {
            return appdgo.AppSpec{}, err
        }
        a := &app{config: cfg}
        return appdgo.AppSpec{
            ID: id, ReadDependencies: []string{cfg.Meter},
            Initialize: func(c *appdgo.AppContext) error {
                c.Log("meter=%s limit=%d", a.config.Meter, a.config.MaxDay)
                return nil // Register automation listeners/schedules here.
            },
            PrepareConfig: func(raw json.RawMessage) (func(), error) {
                var next Config
                if err := appdgo.DecodeConfig(raw, &next); err != nil { return nil, err }
                return func() { a.config = next }, nil
            },
        }, nil
    })
}
```

Host registration: `typ, err := Type()`, then `err = runtime.RegisterType(ctx, typ)`. Create an instance through the shared UX or:

```go
operation, err := runtime.SaveInstance(ctx, appdgo.InstanceInput{
    ID: "water1", Type: typ.ID, Name: "Water", Enabled: true,
    Config: json.RawMessage(`{"meter":"sensor.water_total","max_day":2000}`),
}, true)
```

Updates use `create=false`, the complete config and `ExpectedRevision` from the saved instance. `LoadAppType` validates metadata and supplies `Schedule@1`; `DecodeConfig` rejects unknown JSON fields.

`PrepareConfig` prepares independent config without I/O/mutation; its installer only assigns it after SQLite commits. Callbacks read `a.config` so future work uses live values. Live edits preserve app fields/timers and existing deadlines. If a changed field requires restart or the hook is absent, the saved candidate waits for `runtime.RestartInstance(ctx, id, revision)`.

The UX displays saved `revision`, `applied_revision`, `restart_required` and `config_pending`. Unsupported schema versions require an explicit migration. See the [complete metadata example](../examples/configuration/watermonitor/config.meta.yaml) and [configuration lifecycle](configuration-metadata.md).

Configured instances can use `LoadAppState(callback)` and `SaveAppState(payload, completion)` for one private JSON record of up to 16 KiB. Both use the SQLite worker. A missing record loads as `nil`. A `completed` save means SQLite has committed the record. The record belongs to the calling instance and is removed when that instance is deleted. Persist the data needed to rebuild app state, such as a mask deadline, and recreate timer handles in `Initialize`.

An app with registered dashboard history can call `CheckpointDashboardHistory()` to request a snapshot after the current callback. Repeated calls within a callback share one snapshot. The SQLite worker saves the latest pending snapshot, and apps recover the last committed one on restart.

## 13. App HTTP API and custom screen

```go
handler := func(c *appdgo.AppContext, req appdgo.AppRequest) (appdgo.AppResponse, error) {
    if req.Method == "GET" && req.Path == "status" {
        return appdgo.JSONResponse(200, map[string]any{"status": "ready"})
    }
    return appdgo.AppResponse{}, appdgo.ErrNotFound
}
// Assign handler to AppSpec.HTTP. Request: GET /api/apps/kitchen/status.
```

`AppRequest` contains `Method`, relative `Path` and copied JSON `Body`. Handlers receive an active context. `JSONResponse(status, value)` serializes the response; requests/responses are limited to 64 KiB. Embed assets with `//go:embed ux/*`, take `fs.Sub(assets, "ux")` and set `AppSpec.UX` to serve `/apps/kitchen/`. Metadata drives the shared configuration form; `UX` supplies the custom app screen.

## 14. Host lifecycle and schedule helpers

These calls sit outside app callbacks:

| API | Example / purpose |
|---|---|
| `New` / `Runtime.Run` / `Runtime.Done` | `runtime, err := appdgo.New("appdgo.db")`; `go runtime.Run(ctx)`; cancel `ctx`, then `<-runtime.Done()` to stop. |
| `Runtime.RegisterApp` / `StopApp` | Register the spec above; `err := runtime.StopApp(ctx, "kitchen")`. |
| `Runtime.RegisterType` | Register metadata/factory for saved app instances. |
| `Runtime.AppTypes` / `AppInstances` | `catalogue, err := runtime.AppTypes(ctx)`; `instances, err := runtime.AppInstances(ctx)` return JSON. |
| `Runtime.SaveInstance` / `RestartInstance` / `DeleteInstance` | Save as above; `operation, err := runtime.RestartInstance(ctx, "water1", revision)`; `operation, err := runtime.DeleteInstance(ctx, "water1", revision)`. |
| `Runtime.RequestApp` / `AppUX` | `response, err := runtime.RequestApp(ctx, "kitchen", appdgo.AppRequest{Method: "GET", Path: "status"})`; `assets, err := runtime.AppUX(ctx, "kitchen")`. |
| `Runtime.Operation` / `Snapshot` | `result, err := runtime.Operation(ctx, operation)`; `snapshot, err := runtime.Snapshot(ctx)` inspect host operations/status. |
| `Runtime.Counters` / `Metrics` | `values, err := runtime.Counters(ctx, "kitchen", true, true)` includes metadata/zero values; `text, err := runtime.Metrics(ctx)`. |
| `ada.ScheduleConfig.Validated` | `normalized, err := config.Validated()` validates/defaults a copied schedule. |
| `ada.ParseClock` / `DayOfWeek` | `clock, err := ada.ParseClock("07:30")`; `day, err := ada.DayOfWeek(1)` converts legacy Sunday=1. |
| `ada.CivilDate` / `ClockOnDate` | `date := ada.CivilDate(now)`; `at, valid := ada.ClockOnDate(date, clock, now.Location())` resolves a local clock with DST handling. |

Source: [SDK](../sdk.go), [calendar](../calendar.go), [sun](../sun.go), [schedules](../schedule.go), [events](../events.go), [services](../services.go), [state writes](../state_write.go), [counters](../app_counters.go), [configuration schema](../config_schema.go).
