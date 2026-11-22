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

## Add a small set of debug counters

Expose a few event totals that answer likely operational questions, for example `countdowns_started_total`, `pir_activity_accepted_total`, `off_requests_total`, `off_confirmed_total`, `off_retries_total`, `off_failures_total`, and `shabbat_skips_total`. Select only counters relevant to the app; avoid counters for every helper or callback. Use the existing app counter API (`Counters` with `appdgo/counters`, or `AddCount`/`Inc` from an active callback), increment at the event's actual decision point, and use clear HELP text. Counters are per app instance and reset when the app object is replaced. Avoid entity IDs or other high-cardinality labels; the runtime already identifies the app instance.

## Finish with an app-level review

Review the resulting transitions against startup, active/inactive input changes, unknown/unavailable values, timer cancellation/stale events, command acknowledgement versus observed state, retry exhaustion, and configuration replacement. Prefer a short table or diagram in the review. Keep the diff app-scoped. Do not add or run tests unless the user asks; if they do ask for verification, use focused app-level tests with fake HA state and timers.
