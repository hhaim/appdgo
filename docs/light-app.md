# Scheduled light control

The `light-app` type converts the AppDaemon `LightApp` instance. The [disabled import manifest](examples/light-automation-instance.json) uses sample entities and a sample schedule. Replace them before enabling the instance.

| Input | Example setting | Apply |
| --- | --- | --- |
| Illuminance sensor | `sensor.example_room_illuminance` | Restart |
| Controlled output | `group.example_room_lights` | Restart |
| Operating schedule | 07:00–15:00 local time on dates supplied by `hebcal.event` | Restart |
| Turn on below | 700 lx | Live, next check |
| Turn off above | 950 lx | Live, next check |

The two sliders define the hysteresis band. The ON threshold must be nonnegative and lower than the OFF threshold. A check uses the latest numeric lux reading, including decimals, and the currently observed group, light or switch state.

| Event | Behavior |
| --- | --- |
| Startup or reconnect in the example | Leave the output as observed and wait for a new schedule window. The dated schedule needs another Hebcal `pre` event after an execution restart. |
| Window opens | Check immediately and arm one 30-minute polling timer. |
| Poll while open | Request ON if the output is OFF and lux is below the ON threshold. Request OFF if the output is ON and lux is above the OFF threshold. Hold at either threshold and throughout the band. |
| Invalid or unavailable reading or output | Skip the check and try again at the next scheduled poll, even when an input was unavailable at startup. |
| Window closes or Hebcal sends `off` | Cancel polling and leave the output in its current state. |

The example uses a day-zero rule, so the shared schedule controller expands the dates from each Hebcal `pre` event. The rule can open before the retained Shabbat state turns on. The shared controller handles timezone, late event delivery and overlapping rules. [Schedule SDK](schedule-sdk.md#hebcal-event-templates)

Home Assistant acknowledges requests separately from observed output changes. The next poll reads the output again and can request a change if the conditions still call for it. Runtime logs distinguish queued requests and failures. App counters record lux checks, unusable-input skips and queued light requests.
