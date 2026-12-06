# Humidity switch

Create **Humidity switch** (`humidity-switch`) from App instances. This app replaces the legacy `HumiditySwitchApp` / `HumiditySwitchSensor` pair for the bathroom dehumidifier.

| Setting | Legacy value | Apply |
| --- | --- | --- |
| Ventilation switch | `switch.bathroom_vent_switch` | Restart |
| Humidity sensor | `sensor.bathroom_kids_weather_humidity` | Restart |
| Baseline sensor | `sensor.bedroom_weather_humidity` | Restart |
| Enable helper | `input_boolean.heat_app_enable` | Restart |
| Start / stop humidity | 75% / 65% | Live |
| Baseline start / stop ratios | 1.15 / 1.10 | Live |
| Maximum run / cooldown | 30 / 10 minutes | Live for the next timer |
| Quiet hours | 00:00–06:00, every day | Restart |
| Max-runtime notification service | Optional | Restart |

The old six-rule schedule disabled automation from midnight until 06:00 Sunday through Friday, with a separate Shabbat event gate. The two daily clock inputs express the same ordinary night window more simply. The added Saturday midnight–06:00 quiet window overlaps Shabbat, so it does not extend the effective disabled period. Shabbat is read from the SDK's retained `hebcal.hebcal` state, including after app restart; entering Shabbat stops ventilation and cancels an active run or cooldown. Monitoring resumes only after Shabbat ends, quiet hours end, and the enable helper is ON.

## State machine

```text
disabled --all gates clear--> monitoring
monitoring --humidity > start AND humidity > baseline × start ratio--> running
running --humidity <= stop OR humidity <= baseline × stop ratio--> monitoring
running --maximum runtime--> cooldown
cooldown --timer expires, gates clear--> monitoring
any active phase --quiet hours / Shabbat / enable OFF / unusable Hebcal--> disabled
```

At startup AppDGo waits for every declared read dependency—the switch, both sensors, enable helper, and Hebcal state—to hydrate as usable before it calls `Initialize`. The app then waits for the quiet-hours startup state, reads the current Hebcal flag, and reconciles from the cached sensor readings. A qualifying humidity condition can start a new run immediately; otherwise an already-on switch is requested OFF. Unknown, unavailable, malformed, non-finite, or out-of-range humidity values do not start or stop a run. Both sensor readings must be usable before applying thresholds. A failed calendar read holds the switch OFF until the next Hebcal state update. While startup is waiting for dependencies, the app cannot issue an OFF request; the existing runtime has no optional read dependencies or pre-hydration app callback.

The start and stop comparisons preserve the legacy strictness: start values must be above both thresholds; stop values may equal either threshold. The baseline ratios are now tunable and must preserve hysteresis (`start ratio > stop ratio`). The legacy `sensor_max_age_minutes` setting was never consulted. AppDGo's state cache does not include Home Assistant's source `last_updated` timestamp, so this setting is omitted instead of appearing to offer a freshness guarantee. Sensor usability and the maximum-run timer remain the available protections.

## Legacy review findings

- An enable-helper ON event could start monitoring without checking whether the weekly quiet-hours schedule was active. The Shabbat-end path and cooldown completion checked only the helper and Shabbat flag, so they could resume during quiet hours. The port uses the current schedule state in one shared gate check for startup and every resume path.
- Startup Shabbat state depended on receiving transient `hebcal.event` data. A restart after the `pre` event could miss the disable and run during Shabbat. The port declares `hebcal.hebcal` as a read dependency and checks `IsSaturday()` before enabling or resuming humidity control.
- A baseline sensor update changed the cached comparison value but did not reevaluate humidity. The port reevaluates on either humidity sensor update.
- The configured sensor-age limit was never enforced, and the AppDaemon helper did not reject stale data. The setting is omitted; AppDGo's cache has no source update timestamp for implementing that promise.
- If the baseline sensor could not be read at startup, the legacy helper silently substituted 50%. The port waits for usable readings from both sensors before starting, stopping, or resuming based on humidity.

The maximum-runtime notification service accepts `domain/service`. Use `notify/notify` for the default Home Assistant destination, which AppDGo calls through `HANotify`, or specify another service such as `notify/telegram`. Requests and Home Assistant operation results are logged separately from observed switch state. The app does not retry a failed service request; a later humidity or gate transition can issue a new request. Counters expose run starts/stops, max-runtime stops, completed cooldowns and gate-triggered stops.

The clock inputs are tunable in the instance editor but require restart when changed because the runtime schedule owns the registered boundaries. Threshold and baseline-ratio changes take effect on the next sensor, switch, enable or calendar callback. Maximum-run and cooldown changes apply live to the next timer of that type. Existing timer deadlines are retained.

## Dashboard

Open **Dashboards** for an enabled Humidity switch instance. The panel refreshes every five seconds and shows current humidity, the baseline, and the high and low over the observed portion of the last 24 hours. The chart aligns both humidity readings and the current configured limits with the fan's reported ON and OFF intervals. Select a run to see its observed times, duration, and any recent OFF request from the automation.

![Live Humidity switch dashboard showing current humidity, the baseline, and recent fan runs on a 24-hour chart](screenshots/humidity-switch-dashboard.jpg)

The dashboard resumes recent history from hourly SQLite checkpoints after AppDGo restarts and carries forward in-memory history on reconnect. Unobserved periods and unavailable readings appear as gaps. The fan timeline uses Home Assistant switch states, including externally initiated changes. Very frequent changes can fill the per-entity history buffer before 24 hours, in which case the oldest portion is shown as unobserved.

## Example instance

```json
{
  "id": "bathroom-dehumidifier",
  "type": "humidity-switch",
  "name": "Bathroom dehumidifier",
  "enabled": false,
  "config": {
    "switch": "switch.bathroom_vent_switch",
    "sensor": "sensor.bathroom_kids_weather_humidity",
    "base_sensor": "sensor.bedroom_weather_humidity",
    "enable": "input_boolean.heat_app_enable",
    "input_start": 75,
    "input_stop": 65,
    "baseline_start_ratio": 1.15,
    "baseline_stop_ratio": 1.1,
    "max_time_minutes": 30,
    "cooldown_minutes": 10,
    "quiet_start": "00:00",
    "quiet_end": "06:00"
  }
}
```
