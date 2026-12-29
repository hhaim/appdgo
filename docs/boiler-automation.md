# Boiler

Create **Boiler** (`boiler-automation`) from App instances. It is a Go port of the `boiler_automation` / `CBoilerAutomation` Home Assistant app.

The [Boiler monitor](boiler-monitor-design.md) measures electric and solar heating and can send an evening notification.

| Setting | Control | Apply |
| --- | --- | --- |
| Boiler switch | Existing HA switch entity | Restart |
| Temperature | Existing HA sensor entity | Restart |
| Automatic control | Existing HA input_boolean entity | Restart |
| Minimum and maximum temperature | Existing HA input_number entities | Restart |
| Solar power | Optional HA sensor entity | Restart |
| Solar power limit for starts | Slider, 1000–4000 W in 100 W steps, default 3000 W | Live, next check |
| Efficiency output | Existing HA variable entity | Restart |

The legacy `sensor_eff_solar` variable remains an optional compatibility field. The Python app does not read or write it.

## Operation

- Every app start commands the boiler switch OFF, matching the legacy automation.
- The app checks its inputs once per minute. Below the minimum temperature, a usable solar reading above the configured limit blocks automatic starts. A missing, unavailable or invalid solar reading bypasses the limit. Above the maximum temperature the boiler stops. Between the thresholds it holds its current state.
- Turning off the HA automatic-control input pauses these normal heating decisions. Safety checks continue.
- A `hebcal.event` `pre` or `on` event commands OFF and blocks automatic heating until `off`. The cached `hebcal.hebcal` state also blocks heating during the active period. If the Hebcal state is unusable, the app requests OFF and skips normal control.
- Above 100°C, the app requests OFF whenever the observed boiler state is not confirmed off. The notification is rate-limited to about two per hour and sent through HA's `notify.notify` service, matching the existing default notification target.
- The watchdog requests OFF at the first minute check after four hours of elapsed runtime, sends a notification and enters a four-hour cooldown. An unavailable switch reading does not clear elapsed runtime. A confirmed OFF clears the runtime. Turning automatic control on clears cooldown and restarts the runtime calculation when the switch state is known.
- When an observed boiler state changes to OFF, the app calculates temperature rise per hour from the observed ON duration and writes it to the configured efficiency variable through HA's state-write API.
- Two hours before sunset, the app sends the current temperature through HA's `notify.notify` service.

Startup OFF and Shabbat protection can run while the temperature sensor is unavailable. Automatic heating starts require a valid temperature reading. The runtime waits for the other required inputs, including `hebcal.hebcal` and `sun.sun`, to have usable cached state before initialization. The solar sensor remains tracked and can recover while the app runs. After startup, missing or unusable Hebcal state causes a safety OFF request and skips normal control.

The app logs solar-gate changes, service requests, and observed switch transitions. The per-instance counters `boiler_starts_total` and `boiler_stops_total` increment when Home Assistant reports an OFF-to-ON or ON-to-OFF transition.

## Hebcal boost

The SDK enables boost two hours before the period start published by `hebcal.hebcal`. The same rule applies to Shabbat and holidays on any day of the week. The existing one-minute temperature check applies the boost target while the mode is active.

During boost, the target is the existing HA maximum plus 15°C. The boiler starts below that target and stops at or above it. Automatic control, valid temperature readings, and the watchdog still apply. A target at or above the 100°C watchdog limit keeps the boiler OFF during boost. The normal lower threshold and solar start limit are bypassed during boost.

Hebcal `pre` clears boost and requests OFF immediately. Its shutdown block lasts until Hebcal `off`, including during multi-day holidays. On startup, the app requests OFF and begins with boost inactive. Missed boost callbacks are skipped. The retained Hebcal state controls whether a restart can resume normal heating.

## Dashboard

The **Boiler** dashboard shows the last 24 hours of tank temperature and high and low settings, with aligned timelines for the observed boiler switch and Shabbat boost. The live boost indicator stays active while the switch is off at the boost target. Scrub the chart to see readings and heating rates at a selected time.

Red marks a temperature rise while the electric switch reported ON. Yellow marks a likely solar rise, inferred from the switch being OFF, daylight, and a positive reading from the optional solar power sensor. Each rate is the observed temperature change divided by the elapsed hours over a run of at least five minutes. Rates split at source changes, observation gaps, and abrupt temperature drops. The dashboard shows observed tank warming. The [Boiler monitor](boiler-monitor-design.md#measurement-windows) uses separate measurement windows with stronger checks for isolating the heat source.

The app samples each minute and records switch and boost changes as they happen. History starts when the updated app runs and checkpoints hourly. The dashboard shows gaps where observations were unavailable.

## Example instance values

Replace these example entity IDs with your Home Assistant entities:

```json
{
  "switch": "switch.example_boiler",
  "temp": "sensor.example_boiler_temperature",
  "input_automation": "input_boolean.boiler_auto_enable",
  "input_temp_min": "input_number.boiler_temp_min",
  "input_temp_max": "input_number.boiler_temp_max",
  "sensor_eff_power": "variable.boiler_eff_power0",
  "sensor_eff_solar": "variable.boiler_eff_solar0",
  "input_sensor": "sensor.solaredge_current_power",
  "input_min": 3000
}
```

HA's input_number entities remain the source of the temperature limits. `input_min` is now an app tunable, so the solar threshold can be changed from the AppDGo form without adding another HA helper.

For the simulator, create the instance with these seeded entity IDs:

```json
{
  "switch": "switch.boiler",
  "temp": "sensor.boiler_temperature",
  "input_automation": "input_boolean.boiler_auto_enable",
  "input_temp_min": "input_number.boiler_temp_min",
  "input_temp_max": "input_number.boiler_temp_max",
  "sensor_eff_power": "variable.boiler_eff_power0",
  "sensor_eff_solar": "variable.boiler_eff_solar0",
  "input_sensor": "sensor.solaredge_current_power",
  "input_min": 3000
}
```
