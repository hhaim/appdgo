# Shared schedule and HA SDK

Implemented 2026-11-05 from the local `ada/schedule.py` model and its consumers. This adds reusable APIs; it does not port or deploy the Python apps. App code stays in each app's `main.go` and optional helpers, with its existing `api.go` and `ux/` assets.

All calls below use the callback's `*appdgo.AppContext`. Immediate cache queries and timer registration stay in G1. HTTP/WebSocket workers perform network I/O using copied requests, and completion callbacks return to G1. Private app fields remain ordinary Go object fields.

## Weekly and dated timers

```go
_, err := c.RunDaily("07:00", []time.Weekday{
    time.Sunday, time.Monday, time.Tuesday, time.Wednesday, time.Thursday,
}, func(c *appdgo.AppContext, event appdgo.TimerEvent) {
    c.Log("weekday morning")
})

now, err := c.Now() // configured timezone, no I/O
if err != nil { return err }
_, err = c.RunAtTime(now.AddDate(0, 0, 2), callback)
```

`RunAt` remains one-shot at the next local `HH:MM[:SS]`. `RunIt` repeats daily; `RunDaily` adds selected weekdays. `RunAtTime` requires a future instant and keeps that instant across timezone edits. `Now` supplies the configured timezone for weekday/date calculations. Go weekdays use Sunday=0; `ada.DayOfWeek` converts the legacy schedule numbering.

Clock schedules skip nonexistent DST times and use the first occurrence of an ambiguous clock. An overdue repeating boundary runs once and moves to its next future occurrence. Timers are owned, cancellable and in memory. A 100 ms tick and prompt G1 callbacks determine latency; there is no real-time guarantee. Relative wheel advancement retains the existing one-step-per-received-tick policy.

## Shared ada.schedule controller

Import `appdgo/ada` for the model and use `RegisterSchedule` on the runtime context:

```go
handle, err := c.RegisterSchedule(ada.ScheduleConfig{
    Rules: []ada.Rule{
        {
            Start: ada.Point{Time: "22:00", Day: 7}, // Saturday
            End:   ada.Point{Time: "06:00", Day: 2}, // Monday
            Mode:  "night",
        },
    },
}, func(c *appdgo.AppContext, event appdgo.ScheduleEvent) {
    c.Log("schedule %s mode=%s", event.State, event.Mode)
    // Choose an HA service or update this app's private fields here.
})
```

Keep `handle` in the app's fields for `InfoSchedule(handle)` or `CancelSchedule(handle)`. Stopping/replacing an app also removes its controllers, underlying timers, event listeners and queued controller callbacks. App generations prevent callbacks from entering a replacement instance.

The model supports both the original JSON array and a typed object:

```json
[
  {"global_cfg": true, "disable_startup": false},
  {"start": {"t": "22:00", "d": 7}, "end": {"t": "06:00", "d": 2}, "mode": "night"}
]
```

```json
{
  "disable_startup": false,
  "event_type": "hebcal.event",
  "rules": [
    {"start": {"t": "22:00", "d": 7}, "end": {"t": "06:00", "d": 2}, "mode": "night"}
  ]
}
```

Weekly rules intentionally use **Sunday=1 through Saturday=7**. Both endpoints must use 1–7, or both must use zero for an event template. A weekly end earlier in the week wraps into the following week; a same-weekday end earlier on the clock also means the following week. Equal start/end is rejected. There are 1–64 rules per controller; mode defaults to `default`. Unknown JSON fields and invalid clocks/days are rejected.

Intervals include the start and exclude the end. The first configured matching rule wins. Startup reconciliation is deferred until the registering callback returns; `DisableStartup` suppresses that initial callback. Each boundary evaluates the current effective rule and emits a changed rule/state/mode, rather than blindly forwarding a stale on/off edge. Pending deliveries coalesce to the latest effective phase. Reconnect reconciles the current phase again after HA/cache readiness, allowing the app to restore outputs when a boundary occurred during downtime.

Timezone edits regenerate local boundaries and reevaluate the current phase; absolute instants stay fixed. Whole weekly occurrences with a nonexistent DST endpoint are skipped.

## Hebcal event templates

An event-template rule has `d: 0` at both endpoints. The controller shares an HA subscription to `hebcal.event` by default; override `EventType` if needed. The event producer must send:

```json
{"state":"pre","start":"2026-11-13T17:00:00+02:00","end":"2026-11-14T19:00:00+02:00"}
```

Template windows use the supplied period's local calendar dates, including its final date, up to 31 dates. Each date receives the configured clock window; an earlier end clock means overnight. Windows are capped at the period's end. As in the legacy helper, the first date may include configured clocks before the period's start clock. An already-active window starts after 30 seconds only when more than 10 minutes remain; shorter missed windows are skipped. Timezone recalculation reconciles current windows without inserting a new late-start delay.

RFC3339 offsets are preserved as instants. Legacy timestamps without offsets use the configured timezone, reject DST gaps and choose the first ambiguous occurrence. Repeated `pre` events for the same period are idempotent; older periods cannot replace a newer period. `{"state":"off"}` cancels the current dated windows and reconciles any remaining weekly rule. A duplicate `pre` cannot reopen a closed period during the same process lifetime. Invalid events leave existing windows intact and appear in `InfoSchedule.Error` and the runtime log.

Event delivery is transient. After process restart, dated templates need another `pre` event from the producer. HA recovery recreates the controller and discards old dated windows; a fresh producer event is required. Events missed while disconnected are not replayed. Domain-wide state subscriptions are not needed by this adapter.

### Hebcal start offsets

Declare `appdgo.HebcalEntity` in the app's read dependencies and use `c.RunAtHebcalStart(-2*time.Hour, callback)` to run two hours before each start published in the retained `hebcal.hebcal` entity's `start` attribute. Hebcal supplies the dates for Shabbat and holidays. The offset must be strictly between -24h and +24h. RFC3339 timestamps preserve their instant, and timestamps without an offset use the configured timezone.

The owned timer handle waits for a usable prediction, updates when the retained start changes, and fires at most once per start timestamp. An offset missed at registration or on a prediction update is skipped. `InfoTimer` reports whether the handle is waiting and `CancelTimer` removes the registration. The live `hebcal.event` transitions and `IsSaturday()` remain the inputs for app shutdown and recovery decisions.

## HA event publication

```go
_, err := c.FireHAEvent("alarm.water", map[string]any{
    "state": "on", "source": "water-monitor",
}, func(c *appdgo.AppContext, result appdgo.OperationResult) {
    c.Log("publication %s", result.Status)
})
```

`FireEvent` is an alias with the same HA-bus scope. Inputs are copied; nil data becomes an empty JSON object. Publication uses the official HA `fire_event` command. Acknowledgement and event reception are separate; no local event is fabricated. The result contains HA's returned JSON. Disconnection or timeout can leave an unknown remote outcome, and the runtime does not replay the publication.

## HA representation-state writes

```go
_, err := c.SetState("sensor.effective_power", appdgo.StateWrite{
    State: "1250",
    Attributes: map[string]any{"unit_of_measurement": "W"},
}, func(c *appdgo.AppContext, result appdgo.OperationResult) {
    c.Log("state write %s", result.Status)
})
```

This uses `POST /api/states/<entity_id>` and changes HA's representation. Physical actions continue to use `CallService`, `TurnOn` or `TurnOff`. Nil attributes omit the field; a nonnil empty map sends `{}` explicitly. `ForceUpdate` is supported. State strings are limited to 255 bytes and complete requests/results to 64 KiB.

One ordered HTTP worker processes state writes under the shared default 1,024-command admission budget with a 10-second request timeout. Successful 200/201 receipts are acknowledged after validation. Only subscribed HA state observations update `GetState`; the receipt never changes the cache. Write-only targets need not be cached. App stop/replacement and HA session changes cancel queued/in-flight work and suppress obsolete callbacks. An in-flight request can already have executed, so cancellation/transport loss can have an unknown outcome. There are no automatic retries or credential-bearing redirects.

## Cached sun API and offset timers

Declare `sun.sun` in the app's `ReadDependencies`. HA's sun integration supplies the state and `next_setting`/`next_rising` attributes using HA's configured location. There is no separate astronomy engine or location configuration in this runtime.

```go
down, err := c.SunDown() // cached below_horizon; SunUp is the inverse
setting, err := c.Sunset() // next cached setting, in runtime timezone
_, err = c.RunAtSunset(-15*time.Minute, callback)
_, err = c.RunAtSunrise(30*time.Minute, callback)
```

Queries reject unusable states, missing/invalid attributes and past next-event timestamps. Offset timers accept signed offsets strictly between -24h and +24h. Handles recur and remain cancellable with `CancelTimer`. `InfoTimer.Waiting` means the next usable prediction has not arrived; its deadline is zero. A missed negative-offset occurrence waits for a later actual HA prediction.

When HA advances `next_setting` before a positive-offset callback is due, today's pending callback is retained. New predictions for the same occurrence rearm the timer and fence obsolete queued firings. A fired occurrence is not repeated. The scheduler never calculates tomorrow by adding 24 hours. A temporary unavailable sun observation does not itself reset execution. HA session loss replaces the entire execution, discards old solar timers and rebuilds predictions after synchronization; network actions require HA readiness. App code must handle admission failures and choose its own output recovery policy.

## Limits and exclusions

Controllers share the existing budget of 1,792 app-admissible timers, with additional system reserve, and the 1,024 combined listener limit. There are at most 128 controllers. Registration failures roll back owned resources; dated-period quota checks preserve the previously installed period. Domain-wide subscriptions are explicitly excluded; all read dependencies use exact entity IDs. Template/history APIs and persistence of live timers/periods are outside this addition.

Protocol references: [HA WebSocket API](https://contributors.home-assistant.io/core/internals/websocket-api/), [HA REST API](https://contributors.home-assistant.io/core/internals/rest-api/), [HA sun integration](https://www.home-assistant.io/integrations/sun/).
