---
name: appdaemon-to-appdgo
description: Port a legacy AppDaemon Python automation and its apps.yaml configuration to the existing AppDGo Go app model, including tunables, per-instance counters, and startup reconciliation after crashes or reconnects. Use for conversion reviews and implementations that start from legacy behavior.
---

# Convert AppDaemon to AppDGo

Use the active AppDGo checkout as the source of truth. Repository paths below are relative to its root. For a conversion review, deliver the behavior mapping, startup policy, and any gaps. Implement only when the user requests a port.

## Recover the behavior

1. Read the Python class, relevant helpers, and the effective instance entries in `apps.yaml`. Follow defaults, enabled flags, units, entity IDs, event filters, edge conditions, timers and cancellation, schedules, and service/notification payloads. Establish which behavior runs during initialization and which requires a new observation.
2. Map the behavior to the installed SDK. Check `docs/sdk-api-reference.md`, `docs/appdaemon-api-inventory.md`, and the closest registered app. For an already reviewed class, check `docs/heat-app-conversion-review.md`. Look for a configurable existing type before adding a new one. Report the exact missing capability or required behavior change before expanding into runtime work.
3. Write a short behavior contract for normal operation, expiry, and startup with relevant inputs active, inactive, or unusable. Preserve the established startup policy. If the legacy source and user intent leave a consequential startup action ambiguous, ask which action to take before implementing that decision. Read [Startup after a crash or reconnect](references/app-lifecycle.md#startup-after-a-crash-or-reconnect).

## Build the port

- Use a named Go struct for private instance state and named methods for initialization, state/event callbacks, and timers. Follow `apps/pirtimeroff/main.go` for the shape. Keep behavior in `apps/<app-name>/main.go`, typed configuration and the factory in `type.go`, field definitions in embedded `config.meta.yaml`, and register the type in `apps/register.go`.
- Declare every observed entity in `AppSpec.ReadDependencies`. Use `ListenState` for explicit state edges and `ListenEvent` for HA bus events. Read current observations with `GetState`, use owned `OneShotTimer` or `RunIn` timers, and reuse `RegisterSchedule` with `ada.ScheduleConfig` for shared schedule behavior. Treat HA service admission, acknowledgement, and observed state as separate outcomes.
- Keep callbacks and private state in G1. Create fresh state in the factory and rebuild owned listeners, timers, and schedules during initialization. Use current observations to reconstruct only what the app's startup policy requires.
- Select user-facing thresholds and modes from the existing configuration and add useful decision counters. Follow the [tunables and counters recipes](references/app-lifecycle.md) for metadata, live application, and Grafana names.

## Verify and hand off

- Match the requested scope. When verification is requested or needed for a specific regression, use app tests in `apps/<app-name>/tests/` with `internal/testsupport` and a controlled clock. Check legacy edge/filter parity, timer cancellation, the documented startup decision, and config/counter behavior where applicable. Use `docs/system-testing.md` for the harness.
- For converted instance settings, map the legacy values to the new type's exact JSON keys. Use placeholders in shared examples and keep real IDs and secrets in the user's private manifest. Use disabled entries when preparing a cutover. Follow `docs/heat-app-conversion-review.md#import-the-converted-instances` and `docs/app-platform.md#bulk-instance-import` when deployment is requested. Avoid running the legacy and new app against the same output at cutover.
- Report any intentional behavior change, when edits take effect, and the startup action the app takes with usable and unavailable state.
