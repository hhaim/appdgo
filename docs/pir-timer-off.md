# PIR timer off

Create **PIR timer off** (`pir-timer-off`) from App instances. It turns off one light, switch, climate entity or group.

| Setting | Control | Apply |
| --- | --- | --- |
| Entity to turn off | One light, switch, climate entity or group | Restart |
| PIR sensors | Optional binary sensors or PIR groups | Restart |
| Turn-off interval | Persisted slider, default range 15–30 min, default value 15 | Live, next interval |
| PIR active times | Optional shared weekly schedule | Restart |
| Shabbat protection | Fixed on; SDK cached Hebcal flag | Automatic |

## Logic

- A genuine OFF-to-active transition starts a full interval and clears the activity bit. Both old and new states must be usable; unknown/unavailable recovery and enabled climate mode changes are ignored.
- Each individual PIR off-to-on or on-to-off transition sets the bit during a countdown if the schedule permits it. Omit the schedule to allow PIR at any time. The shared weekly schedule model checks start-inclusive/end-exclusive windows at the PIR event's time.
- At expiry, the turn-off callback checks `ctx.IsSaturday()` once. During Shabbat it clears the bit, skips OFF and returns without rearming any timer.
- For an active output, accepted activity starts a fresh interval even if the schedule closed since the event. A usable PIR that is still ON also starts a fresh interval if the schedule permits PIR at expiry. This protects occupancy pulses that span one or more full countdowns. When OFF is needed, the SDK verifier requests it and checks again five seconds later. Only the countdown or the verifier has an armed timer, so they never overlap.
- Observed OFF stops the timer immediately. Otherwise retry at five-second intervals, with one initial request and at most three retries. After the last verification, stop and log a latched error. A genuine active-to-OFF transition clears the failure.
- Startup/reconnect starts a fresh interval if the synchronized output is active. The same Shabbat guard applies when that interval expires. Entering Shabbat never forces the device off.

For climate, `heat`, `cool`, `heat_cool`, `auto`, `dry` and `fan_only` count as active. Lights, switches and climate entities use their domain's `turn_off` service. A `group.*` output uses `homeassistant/turn_off` and starts and confirms shutdown using the group's aggregate `on` and `off` states. [Home Assistant group behavior](https://www.home-assistant.io/integrations/group/#old-style-groups)

The duration slider uses the existing configuration/SQLite lifecycle. Its 15–30 minute range is only the initial default; Add/Settings can choose any numeric minimum below maximum, such as 1–120 minutes. The app does not cap the duration at 15 or 30. Save applies a new duration to the next interval without moving the current deadline.

## Shabbat in the SDK

The app declares `appdgo.HebcalEntity` (`hebcal.hebcal`) as a read dependency, so startup waits for its usable state. The engine caches its on/off state as one Shabbat flag. `ctx.IsSaturday()` reads that flag and returns an error when calendar data is unavailable. The integration's state is authoritative, including any holidays it represents; start/end attributes are not reinterpreted by this automation.

There are no app-owned Shabbat flags, calendar listeners, boundary timers, date parsing or replay events. The single turn-off callback checks the SDK flag before either extending an interval or issuing/retrying OFF. If Shabbat begins during verification, the next check stops the retry cycle without another OFF request.

Once skipped, no timer remains. A later calendar update alone does not restart the app; a new genuine output activation or app restart starts a new interval.

The app opts into `AppSpec.ObserveUnavailable` so its verification deadline can finish even when a dependency becomes unavailable after initialization. Startup still waits for usable dependencies.

## Status and example

The app writes INFO logs for initialization, output activation, timer deadlines, accepted PIR activity, timer restarts at interval expiry, OFF requests/retries, observed OFF and Shabbat skips. Failures use ERROR. Each SDK log includes `app=<instance-id>`; messages include the output entity and the triggering PIR when relevant. Follow the simulation using `./b logs_sim` or `docker logs -f --tail=100 appdgo-sim-appdgo-1`. Changing app log code requires rebuilding the image.

The [Grafana row](../apps/pirtimeroff/grafana.json) shows one lane per instance. A marker requires a matching Home Assistant context on the observed OFF and on a successful timer OFF command from the same verification cycle. A match after retries counts once. Some integrations report state without a matching context, leaving those shutoffs unmarked. `off_confirmed_total` and `off_verification_failures_total` remain available for diagnosing timer verification.

`GET /api/apps/{id}/status` returns the config, phase, activity bit, SDK Shabbat state/readiness, schedule gate, countdown or verification deadline, attempts and last error.

Import [the disabled example manifest](examples/pir-timer-off-instance.json), choose your entities and enable it when ready. Existing SimpleTimerOff instances are unchanged.

## Automated tests

The [app's tests](../apps/pirtimeroff/tests/) include fixed-date scenarios for auto-off, motion extension and runtime restart. Run the suite from the project root:

```sh
go test -v ./apps/pirtimeroff/tests
```
