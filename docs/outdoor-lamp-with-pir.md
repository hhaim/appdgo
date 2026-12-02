# Outdoor lamp with PIR

The `outdoor-lamp-with-pir` app ports `OutdoorLampWithPir` from the legacy
`heat_app.py`. It controls one group, light, switch or input_boolean output. The
schedule owns the output during its active windows. Outside those windows,
PIR motion can control it only after sunset and while the SDK reports that
Shabbat is inactive.

## State transitions

| Current condition | Input | Action | Next condition |
| --- | --- | --- | --- |
| Startup | Sun, Hebcal and all configured PIR sensors hydrated | Register the schedule and request output OFF | Deferred schedule callback selects scheduled or PIR mode |
| PIR mode | PIR stays ON for three seconds after a usable `off → on`, dark, Shabbat inactive | Arm the off timer, then request ON if enabled | PIR timer running |
| PIR timer running | Another accepted PIR edge | Restart the off timer with a full delay, then request ON if enabled | PIR timer running |
| PIR timer running | Current timer expires while schedule is off | Request OFF | PIR mode |
| Any condition | Schedule turns on | Cancel timer; request ON; suppress PIR | Schedule mode |
| Any condition | Schedule turns off | Cancel timer; request OFF; enable PIR override | PIR mode |

Each configured sensor or group has its own three-second confirmation timer.
An OFF or unusable state during that interval cancels confirmation. The
schedule, Shabbat, and darkness checks run when the pulse is confirmed.
For a group, the timer measures the group's aggregate ON state.

The owned timers ignore obsolete callbacks. Repeated sensor IDs use one
listener each. App logs distinguish a queued request from an asynchronous
failure. As in the Python app, timer expiry sends one OFF request. The
output is write-only and service acknowledgement confirms receipt only.

The schedule keeps the legacy `ada.schedule` representation. Weekly rules use
days 1–7. Rules with day 0 are Hebcal event windows and need a `hebcal.event`
`pre` event to open after a process restart. A schedule with
`disable_startup: true` does not reconcile its current phase at startup.

## Legacy configuration mapping

| Legacy field | AppDGo field | Mapping |
| --- | --- | --- |
| `switch` | `output` | Preserve the entity ID; groups use `homeassistant.turn_on/off`. |
| `sensor` | `sensors` | Convert the single entity to a one-item entity list. |
| `delay` | `delay_minutes` | Preserve minutes. Missing legacy values use 15. |
| `disable_auto_on` | `auto_turn_on` | Invert the value. Missing legacy values mean `true`. |
| `schedule` | `schedule` | Preserve rules, mode, day values and `global_cfg` startup setting. |

The delay tunable accepts 1–120 minutes. A saved change applies on the next
accepted PIR edge and an existing timer keeps its deadline. The `auto_turn_on`
tunable changes immediately and controls PIR ON requests. Scheduled windows
request ON, including the legacy Sunday AC windows. The schedule and
entity selections require a restart when edited.

## Review findings carried into the port

- The Python callback treated every valid state change as motion. A sensor
  `on → off` edge could therefore turn on the output. The port accepts only
  `off → on`.
- The Python Shabbat flag was process-local and changed only on transient
  `pre`/`off` events. It could be wrong on startup or after a missed event. The
  port reads `AppContext.IsSaturday()` for every PIR decision and ignores that
  motion if the cache is unavailable. The legacy PIR block began at `pre`.
  The retained Hebcal state changes to `on` later, so PIR can remain eligible
  between `pre` and `on` if the schedule is idle and it is already dark.
- The Python timer callback did not check which timer fired. A stale callback
  could issue OFF after a schedule transition. The port checks the owned timer
  handle and invalidates it when cancelling.
- The Python schedule helper's startup time matching used incorrect hour
  arithmetic. The port uses the shared Go schedule implementation.

The restart policy is the legacy unconditional OFF request. The scheduler's
startup reconciliation requests ON afterward if its current phase is active,
or sends a second OFF outside a window. `disable_startup` suppresses this
initial reconciliation. An unavailable sensor delays initialization. If the
sun or calendar becomes unavailable after startup, the app ignores motion
until the input becomes usable. The Shabbat check gates new motion only, so an
already armed countdown can still expire during Shabbat.
