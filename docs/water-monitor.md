# Water monitor

Use the [disabled instance manifest](examples/water-monitor-instance.json) to import the `CWaterMonitor` instance into AppDGo. Replace the sample entity IDs and review the limits before enabling it. Enable PageFire in AppDGo settings and configure `notify.notify` in Home Assistant for direct notices.

## Live dashboard

Open an enabled water monitor instance in **Dashboards**. The dashboard refreshes every two seconds and uses the applied instance limits. The duration bar shows elapsed time while the meter is reporting. A fresh positive reading must confirm the threshold before a sustained-flow issue opens. The dashboard holds locally detected issues open until a fresh reading confirms quiet, and shows the last observed values during a meter outage.

![Live Water monitor dashboard showing threshold progress, issue counts, and recent meter notifications](screenshots/water-monitor-dashboard.jpg)

The **Today** and **Last 7 days** counts use calendar days in the timezone configured when the instance started. A volume issue counts once per burst whether the normal, irrigation, or away limit triggered it. Start attempts and retries share one history entry per issue. Confirmed quiet records a separate all-clear for an alerted burst. The notification feed shows the latest 50 entries within the seven-day window and reports each channel's submission or acknowledgement status. An acknowledgement means the service accepted the request. The dashboard resumes counts and notifications from hourly SQLite checkpoints after AppDGo restarts, carries forward in-memory history on reconnect, and shows the latest observation gap. PageFire keeps its own incident and delivery history.

| Input | How the app uses it |
| --- | --- |
| `sensor.water_total` | Nonnegative whole-liter cumulative meter. It must also report while idle, for example through attribute updates. |
| `group.example_presence` | The source that fed the legacy `at_home` event. Only `not_home` with usable data enables away checks. |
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
| Meter decreases | Log and send an HA notice, rebase, and restart the quiet interval and duration measurement. Keep the already measured burst volume. |
| Sunset | Log and send one HA usage report, flag usage above the daily limit, and reset the usage accumulator. Flow can span sunset. |

At burst completion, the app publishes the measured volume. An entirely unexplained one-liter burst while away also pulses the leak variable. The default tolerance is three such bursts in one away period. The fourth sends an HA warning and resets the count. The app also sends an HA notice for larger unexplained away bursts. Returning home or losing usable presence resets the one-liter count.

## PageFire

`water` is a high-severity incident for threshold-crossing volume. The app measures the volume outside irrigation separately, so switching a tap off does not retroactively apply the lower limit to the water already attributed to irrigation. `water-total` is a separate high-severity incident for sustained flow. A positive reading at or beyond the duration threshold provides the evidence for starting it.

AppDGo prefixes these keys with the instance ID. Each triggered key gets a high-severity `start` with the measured value, configured limit, meter, and burst totals. When a fresh reading confirms quiet, the app submits a `stop` for each incident it opened or may have opened. The start and stop share the incident key and use distinct event IDs. PageFire handles notification delivery, reminders, acknowledgement, and resolution.

The first confirmed quiet interval after app startup also reconciles both keys in case PageFire still holds an incident from an earlier run. PageFire ignores reconciliation stops for inactive keys. AppDGo logs submission and ingestion failures. If a stop fails, the app waits for another confirmed quiet interval and retries with the same stop event ID. Flow, usage and leak counts restart from a new meter baseline on app recreation.

## Home Assistant notices

The app also submits one direct HA start notice per triggered incident key in a burst and one all-clear when that burst ends. The all-clear requires at least one queued HA start for the burst. These notices use the recipient configured for `notify.notify` in Home Assistant and are submitted independently of PageFire.

## Xiaomi all-clear ringtone

Set **Xiaomi gateway MAC** (`xiaomi_gateway_mac`) in the instance's Connections settings to enable the ringtone. Leave the field blank to disable it. The setting applies live and uses the configured gateway when the burst completes. After a burst crosses a volume or duration alert threshold, a fresh unchanged meter reading after the quiet interval triggers one Home Assistant `xiaomi_aqara.play_ringtone` call with ringtone ID `23`. A burst that crosses both thresholds still rings once. The request is independent of HA notification and PageFire delivery.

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
