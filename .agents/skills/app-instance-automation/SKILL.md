---
name: app-instance-automation
description: Build, simplify, or review one AppDGo app-instance automation under apps/. Use the existing SDK and app patterns; do not redesign or implement the runtime engine.
---

# App-instance automation

Build one small automation that runs as an app instance in the existing AppDGo runtime. Keep changes in `apps/<app-name>/` and its app docs. Do not change the engine, SDK, shared UI, simulator, or deployment unless the user separately asks or a concrete SDK gap blocks the app; explain such a gap before proposing engine work.

## Start from the PIR timer-off app

Read `apps/pirtimeroff/main.go`, `type.go`, `config.meta.yaml`, and `docs/pir-timer-off.md` first. Check `docs/sdk-api-reference.md` and the nearest app when an API detail is unclear. Treat PIR timer-off as a working example, not a requirement to copy every field or behavior.

Keep the app package self-contained:

- `main.go`: app instance state and callbacks.
- `type.go`: config decoding, validation, dependencies, and app registration.
- `config.meta.yaml`: user-facing fields and tunable metadata.
- `grafana.json`: per-type Grafana tab definition when the app has useful long-term metrics.
- Add app-specific docs only when they clarify behavior or operation.

Use existing AppContext methods, timers, listeners, schedules, service calls, tunables, and persistence. Keep mutable app state and callbacks in the runtime's serialized callback context. Never add engine features just to avoid a small app-level decision.

## Design the smallest state machine

Write the behavior as a few explicit transitions before coding. Keep only state that changes a later decision and cannot be read from the current HA cache or derived from an owned timer. Prefer one named phase and one owned timer over overlapping booleans, phase-specific controllers, or duplicate state copies.

Represent app phases with a named Go type and a single `const` block that lists every phase. Use typed constants in assignments and comparisons. When a status API already exposes phase strings, preserve those values with string-backed constants or explicit conversion at the API boundary.

For a timer-off automation, a compact model is typically:

```text
idle --output active--> countdown
countdown --PIR edge--> countdown [activity=true]
countdown --expiry + activity--> countdown [clear activity, rearm]
countdown --expiry, no activity--> verifying_off [request OFF, arm verification]
verifying_off --observed OFF--> idle
verifying_off --still active--> retry within the stated budget, otherwise failed
```

Add or remove states only when they represent a distinct decision or recovery policy. Check that every state has a clear entry event, exit event, timer ownership rule, and failure outcome. Ignore stale timer events by matching the callback handle. Re-read observed HA state before commands and retries; an accepted service call is not proof that the device changed.

## Resolve startup and crash behavior explicitly

Initialization after an app or process restart is a new startup, not a continuation of a lost in-memory timer. Before implementing reconciliation, list the specific controlled entities and ask what to do for each entity if it is active, inactive, unknown, or unavailable at initialization. Ask when the user has not specified the policy. Useful choices to present are:

- request OFF and verify it;
- preserve the current state and wait for a new user transition;
- start a fresh timer/reconciliation cycle;
- enter a failed/held state and report it.

Do not infer a restart policy from a safety label or from the PIR example. Record the user's chosen policy in the app design and implement it separately from live state-change handling. Respect read-dependency hydration and distinguish an unusable state from a confirmed OFF state.

## Read Sabbath/Hebcal state through the SDK

When behavior depends on Shabbat, declare `appdgo.HebcalEntity` in `ReadDependencies` and call `AppContext.IsSaturday()` in `Initialize` to establish the startup policy. Before a later Shabbat-dependent action, call it again to read the SDK's latest cached value; do not keep a duplicate app flag or add a listener just to mirror the SDK cache. Do not parse dates or duplicate calendar logic. Define what to do if the initial read errors or is unusable rather than silently treating it as Saturday or non-Saturday.

## Define notification and log cases

Before implementation, identify the exact conditions that send Telegram, open a high-severity PageFire incident, or write an app-specific log. Ask the user which cases to cover when the requirements are unclear. When PageFire already delivers an incident to Telegram, use that delivery path. Use the configured Home Assistant notification service for direct Telegram messages. See [SDK notifications](../../../docs/sdk-api-reference.md#9-notifications).

Keep Telegram messages and PageFire summaries to one short sentence naming the affected device or automation and what happened. “Boiler is still on after shutdown attempts” is enough. Include an action only when the recipient needs to take one. Put retry counts and diagnostic detail in the app logs.

## Make logs useful during diagnosis

Log decisions and outcomes, not every callback. Include the app/entity, transition or reason, phase, relevant observed state/usability, timer duration/deadline where useful, and retry number/budget. Cover:

- initialization and the chosen startup reconciliation;
- meaningful input edges and why activity was accepted or ignored;
- timer arm, restart, cancellation, expiry, and stale callback suppression when it helps diagnose races;
- an OFF request separately from observed OFF confirmation;
- retry, Shabbat skip, and terminal failure.

Use `LogError` for failures with the error value. Avoid vague messages, repeated logs on unchanged state, and logging sensitive config. Do not claim a service command succeeded until HA state confirms it.

## Verify PageFire incident pairs

For every PageFire incident producer, trace the triggering observation through confirmed recovery:

- Verify one logical `start` with `Severity: "high"` per triggered `IncidentKey`, followed by one `stop` for the same key when observations confirm the condition cleared. Check that a condition which never opened an incident sends no routine `stop`. Give the start and stop different event IDs, and reuse an event ID when retrying that same event.
- Let PageFire handle notification delivery, reminders, and acknowledgement. Keep `mid` or `info` events out of the incident lifecycle. Review standalone reports against the app's requirements.
- Check both SDK submission errors and PageFire ingestion receipts. Review restart, reconnect, and uncertain delivery explicitly so a condition that is still active stays open and an incident that has cleared can be resolved. Call out any deliberate reconciliation stop whose start predates the current app instance.

## Design Grafana panels and counters together

During app design or review, identify what the operator should be able to answer over time for each instance. Pick the panels and the smallest set of existing or new counters that answer those questions. For each counter, define the exact event, the increment point, and how retries, duplicate observations, and recovery affect it. For example, count a confirmed timer shutoff once when OFF is observed after a request, even if the request was retried. Track attempts or terminal failures separately when they answer an operational question.

Use the existing app counter API (`Counters` with `appdgo/counters`, or `AddCount`/`Inc` from an active callback). Give counters stable `_total` names and clear HELP text. The runtime supplies the `app` and `app_type` labels. Keep instance IDs and entity IDs out of metric names. Verify the exported names, labels, and increments on `/metrics` when implementing or changing instrumentation. See [Counters and Grafana](../../../docs/sdk-api-reference.md#10-counters-and-grafana).

When implementing the Grafana panels, keep one `apps/<app-name>/grafana.json` definition shared by all instances of that type. Match query metric names to `/metrics`, filter by `app_type`, and keep one series per instance with the `{{app}}` legend. Use `increase()` for totals over the selected range and `rate()` for trends. Give each rate a clear unit and window. App counters reset when the app object is replaced. VictoriaMetrics collects and retains samples, and the publishing skill merges the definitions into one Grafana dashboard with a tab per app type. Follow the [definition format](../../../docs/app-dashboards.md#grafana-dashboard-definition-format) and see the [PIR Timer Off example](../../../apps/pirtimeroff/grafana.json).

## Add a dashboard for complex automations

Add an app-owned AppDGo dashboard when understanding the automation requires several pieces of state together, such as the active phase, the reason it is waiting, its next deadline, and the last confirmed outcome or failure. Use the existing `AppType.Dashboard` and `AppSpec.HTTP` hooks. Verify that the dashboard is registered and shows live state for the correct instance. See the [app dashboard guide](../../../docs/app-dashboards.md).

When the dashboard needs history, cap both the time window and stored sample count. Use about 24 hours for dense transitions and up to seven days for sparse events or daily summaries. Use VictoriaMetrics for long-term event totals and rates. A historical sensor value needs its own time series.

## Add unit tests and full app simulations

When implementing or changing app behavior, add focused unit tests for decision logic and full simulation scenarios for the main use cases under `apps/<app-name>/tests/`. Use `internal/testsupport` to run the real AppDGo runtime with simulated Home Assistant and the controlled clock. Cover the normal path and the recovery or failure paths that matter to the app. Verify observed device state after commands, alert triggers, and PageFire incident recovery where applicable. Run `go test ./apps/<app-name>/tests`. See the [system testing guide](../../../docs/system-testing.md).

## Finish with an app-level review

Review the resulting transitions against startup, active/inactive input changes, unknown/unavailable values, timer cancellation/stale events, command acknowledgement versus observed state, retry exhaustion, and configuration replacement. Check dashboard behavior and history bounds where applicable, whether Grafana queries match exported counters per instance, and the agreed notification and log cases. Prefer a short table or diagram in the review. Keep the diff app-scoped.
