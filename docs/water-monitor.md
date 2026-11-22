# Water monitor

Use the [disabled instance manifest](examples/water-monitor-instance.json) to import the `CWaterMonitor` instance into AppDGo. It uses the entity IDs and limits from the legacy `water_monitor` configuration. Enable PageFire in AppDGo settings before enabling the instance.

| Input | How the app uses it |
| --- | --- |
| `sensor.water_total` | Nonnegative whole-liter cumulative meter. It must also report while idle, for example through attribute updates. |
| `group.device_tracker` | The source that fed the legacy `at_home` event. Only `not_home` with usable data enables away checks. |
| `switch.wbi_p1`, `switch.wbi_p2`, `switch.wbi_p3` | A confirmed ON or a recent confirmed shutoff qualifies for the irrigation allowance. Away checks require all configured taps to be known off and past grace. |
| `sun.sun` | Home Assistant’s prediction for the sunset report. |
| `variable.water_bursts`, `variable.water_leak_detector` | Outputs. The app calls `variable.set_variable` and schedules a return to zero one second after the request completes. It leaves restored values as found at startup. |

## Flow transitions

| Observation | Result |
| --- | --- |
| Startup with a valid meter | Seed the baseline and start a quiet interval. Keep any existing PageFire alert open until a fresh reading confirms quiet. |
| Positive change while observing | Add the full difference to the burst and sunset usage, rearm the quiet timer, and check volume and elapsed continuous flow thresholds. |
| Quiet timer expires | Wait for a fresh meter update. An unchanged reading completes the burst and resolves any open PageFire incidents. A positive change keeps the burst open and restarts continuous-duration measurement. |
| Meter is invalid or unavailable | Cancel the quiet check and hold the burst open. Start a fresh quiet interval on recovery. A positive difference across the gap is counted only toward usage. |
| Meter decreases | Log the decrease and rebase. Keep the already measured burst volume and restart the quiet interval and duration measurement. |
| Sunset | Log one usage report, flag usage above the daily limit, and reset the usage accumulator. Flow can span sunset. |

At burst completion, the app publishes the measured volume. An entirely unexplained one-liter burst while away also pulses the leak variable. The default tolerance is three such bursts in one away period. The fourth logs a warning and resets the count. The app also logs larger unexplained away bursts. Returning home or losing usable presence resets the one-liter count.

## PageFire

`water` is a high-severity incident for threshold-crossing volume. The app measures the volume outside irrigation separately, so switching a tap off does not retroactively apply the lower limit to the water already attributed to irrigation. `water-total` is a separate high-severity incident for sustained flow. A positive reading at or beyond the duration threshold provides the evidence for starting it.

AppDGo prefixes these keys with the instance ID. Each triggered key gets a high-severity `start` with the measured value, configured limit, meter, and burst totals. When a fresh reading confirms quiet, the app submits a `stop` for each incident it opened or may have opened. The start and stop share the incident key and use distinct event IDs. PageFire handles notification delivery, reminders, acknowledgement, and resolution. The app logs usage, meter decreases, and completed away bursts locally.

The first confirmed quiet interval after app startup also reconciles both keys in case PageFire still holds an incident from an earlier run. PageFire ignores reconciliation stops for inactive keys. AppDGo logs submission and ingestion failures. If a stop fails, the app waits for another confirmed quiet interval and retries with the same stop event ID. Flow, usage and leak counts restart from a new meter baseline on app recreation.

## Live tunables

| Setting | Default | Applies |
| --- | ---: | --- |
| Daily limit | 2,000 L | At the next sunset |
| Normal and irrigation burst limits | 400 L and 800 L | At the next positive meter change |
| Away burst limit | 50 L | At the next positive meter change |
| Sustained-flow duration | 50 min | At the next positive meter change |
| One-liter burst tolerance | 3 | At the next eligible completed burst |
| Quiet interval | 180 s | The next time the timer is armed |
| Irrigation shutoff grace | 120 s | At the next positive meter change |

The legacy timer closed a burst after one empty two-minute tick, which meant about two to four minutes of quiet depending on tick alignment. The new three-minute default requires the next fresh unchanged reading and can therefore take up to one additional reporting interval. The timed irrigation grace replaces the five-reading allowance that could extend across unrelated bursts. Set the quiet interval longer than the normal meter reporting interval so ordinary sampling gaps preserve duration detection.

The local `mytasmota` integration writes `_m_state` in its expiry callback, while its `state` property reads `_state`. Silence can therefore leave a numeric value in Home Assistant. The post-timeout reading requirement keeps a cached value alone from clearing the flow alarm. For `sensor.water_total`, an update to `uptime_sec` qualifies as fresh telemetry.
