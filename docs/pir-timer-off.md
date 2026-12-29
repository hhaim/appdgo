# PIR timer off

Create **PIR timer off** (`pir-timer-off`) from App instances. It turns off one or more lights, switches, climate entities, groups or input booleans with a shared countdown.

| Setting | Control | Apply |
| --- | --- | --- |
| Outputs | Single `entity` or ordered `entities` list | Restart |
| PIR sensors | Optional binary sensors or PIR groups | Restart |
| Turn-off interval | Persisted slider, default range 15–30 min, default value 15 | Live, next interval |
| Timer and PIR active times | Optional shared weekly schedule | Restart |
| Shabbat protection | Fixed on; SDK cached Hebcal flag | Automatic |

## Logic

- A genuine OFF-to-active transition starts a full interval when the timer window is open and Shabbat is inactive. During a countdown, another output turning on while an output is already active keeps the same deadline. Recovery from an unusable state and changes between enabled climate modes do not themselves restart the timer.
- A configured weekly window gates both the countdown and PIR activity. Closing the window or entering Shabbat cancels the countdown or pending verification and clears accumulated activity. Window openings include the start time and exclude the end time. Omit the schedule to remove the weekly gate.
- When both gates allow operation, a window opening or Shabbat ending starts a fresh interval if any output is active and there is no running cycle. Observing all outputs OFF clears the pause. If none is known active and an output state is unusable at reopening, the app waits for a usable reading.
- While a countdown is active, each PIR on or off transition sets the activity bit. At expiry, accepted activity or a usable PIR still ON extends the countdown by a full interval if an output is active. When the last active output transitions to OFF and all outputs are observed OFF, the countdown stops.
- At shutdown, the app visits outputs in configuration order. It skips an output observed OFF and otherwise verifies OFF with up to three retries at five-second intervals. If a target exhausts its retries, the app records its error and proceeds to the next output. A failure is latched when the sequence ends with an unresolved target. A genuine active-to-OFF transition that leaves all outputs OFF clears the failure.
- Startup or reconnect waits for the declared inputs to hydrate and starts a fresh interval if any output is active and both gates allow it. Entering a blocked period cancels the sequence. A fresh interval after reopening starts at the first output again.

For climate, `heat`, `cool`, `heat_cool`, `auto`, `dry` and `fan_only` count as active. Lights, switches, climate entities and input booleans use their domain's `turn_off` service. A `group.*` output uses `homeassistant/turn_off` and starts and confirms shutdown using the group's aggregate `on` and `off` states. [Home Assistant group behavior](https://www.home-assistant.io/integrations/group/#old-style-groups)

For an AC switch and its request helper, put the helper first so HeatApp can act on the cleared request before the timer checks the switch.

```yaml
config:
  entities:
    - input_boolean.example_ac_request
    - switch.example_ac
  duration_minutes: 30
  pir_entities:
    - binary_sensor.example_room_motion
```

The duration slider uses the existing configuration/SQLite lifecycle. Its 15–30 minute range is only the initial default; Add/Settings can choose any numeric minimum below maximum, such as 1–120 minutes. The app does not cap the duration at 15 or 30. Save applies a new duration to the next interval without moving the current deadline.

## Shabbat in the SDK

The app declares `appdgo.HebcalEntity` (`hebcal.hebcal`) as a read dependency, so startup waits for its usable state. The engine caches its on/off state as one Shabbat flag. `ctx.IsSaturday()` reads that flag and returns an error when calendar data is unavailable. The integration's state is authoritative, including any holidays it represents; start/end attributes are not reinterpreted by this automation.

AppDGo reacts to changes in the retained Hebcal state and checks it again before countdown expiry or an OFF retry. Unknown or unavailable Hebcal state pauses an active cycle until the gate is usable again. A blocked period prevents new OFF requests. A command already submitted before the gate closed can still complete.

Opening one gate while the other is blocked leaves the cycle paused. For example, if a Sunday–Friday window is closed at the end of Shabbat, an active output starts its fresh countdown on Sunday morning. A latched verification failure still requires a genuine active-to-OFF transition to clear it.

The app opts into `AppSpec.ObserveUnavailable` so its verification deadline can finish even when a dependency becomes unavailable after initialization. Startup still waits for usable dependencies.

## Status and example

The app writes INFO logs for initialization, output activation, timer deadlines, accepted PIR activity, timer restarts at interval expiry, OFF requests/retries, observed OFF and Shabbat skips. Failures use ERROR. Each SDK log includes `app=<instance-id>`; messages include the output entity and the triggering PIR when relevant. Follow the simulation using `./b logs_sim` or `docker logs -f --tail=100 appdgo-sim-appdgo-1`. Changing app log code requires rebuilding the image.

The [Grafana row](../apps/pirtimeroff/grafana.json) shows one lane per instance. A marker requires a matching Home Assistant context on the observed OFF and on a successful timer OFF command from the same verification cycle. A match after retries counts once. Some integrations report state without a matching context, leaving those shutoffs unmarked. `off_confirmed_total` and `off_verification_failures_total` remain available for diagnosing timer verification.

`GET /api/apps/{id}/status` returns the config, phase, activity bit, SDK Shabbat state/readiness, schedule gate, countdown or verification deadline, and observed states for the outputs and inputs. During verification it shows the current output, its attempts, and any errors from earlier outputs in the sequence.

Import [the disabled example manifest](examples/pir-timer-off-instance.json), choose your entities and enable it when ready. Existing SimpleTimerOff instances are unchanged.

## Automated tests

The [app's tests](../apps/pirtimeroff/tests/) include fixed-date scenarios for auto-off, motion extension and runtime restart. Run the suite from the project root:

```sh
go test -v ./apps/pirtimeroff/tests
```
