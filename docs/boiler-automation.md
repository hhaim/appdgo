# Boiler automation

Create **Boiler automation** (`boiler-automation`) from App instances. It is a Go port of the `boiler_automation` / `CBoilerAutomation` Home Assistant app.

The [Boiler monitor design](boiler-monitor-design.md) covers electric and solar heating measurements and the proposed evening notification.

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
