# Boiler monitor design

The `boiler-monitor` app measures how quickly the tank warms during normal electric and solar heating. It observes Home Assistant and publishes measurements for Grafana. The [Boiler automation](boiler-automation.md) controls the heater.

## Measurement windows

| Measurement | Window | Conditions |
| --- | --- | --- |
| Electric (`EF-power`) | First 30 minutes after a confirmed `switch.b0` OFF-to-ON edge | Heater stays on through the window, sun elevation stays at or below −6°, and tank temperature starts at 25–45°C. |
| Solar (`EF-sun`) | One hour centered on local solar noon | Heater stays off for 30 minutes before the window and throughout it, sun elevation stays at or above 10°, cloud cover stays at or below 20%, and tank temperature starts at 25–50°C. |

Use `sensor.btemp0` for tank temperature, `sun.sun` for sun position, and `sensor.openweathermap_cloud_coverage` for the solar sky check. A missing weather reading only affects solar measurements. The inverter's `sensor.solaredge_i1_ac_power` is a possible future check for local sunlight once calibrated.

Both measurements require fresh, unchanged readings from `sensor.water_total` through the window and a two-minute grace period for delayed meter updates. Discard a window after a meter increase, reset, stale input, or abrupt temperature drop greater than 0.6°C within five minutes. A flat or slowly falling temperature remains a valid result when the meter confirms quiet. The whole-home meter may also exclude a window when cold water is used. [Water meter behavior](water-monitor.md)

The monitor requires a water-meter report at or after the measurement end and before the grace period expires. At the start and end, temperature must have reported within five minutes and sun elevation within 15 minutes. During the window, the maximum gaps are five minutes for water, 15 minutes for temperature, 25 minutes for sun elevation, and three hours for cloud cover. App startup waits for live observations before treating cached readings as fresh.

Compute each score as the end temperature minus the start temperature, divided by elapsed hours. This gives °C/h. If a dedicated boiler energy meter becomes available, also record electric temperature rise per measured kWh as a separate series.

The app waits for an eligible start, collects one window, and finalizes it after checking the water-meter grace period. A restart, disconnect, or replacement of measurement inputs discards a partial window. If the heater is already on at startup, wait for the next observed OFF-to-ON edge.

## Historical baseline

The replay used roughly one year of VictoriaMetrics history ending December 8, 2026, in the `Asia/Jerusalem` timezone.

| Window | Accepted | Mean |
| --- | ---: | ---: |
| Electric, 30 minutes | 32 across 30 dates | 16.58°C/h |
| Electric, 60 minutes | 11 | 18.31°C/h |
| Solar, 1 hour | 7 | 8.67°C/h |
| Solar, 2 hours | 4 | 7.55°C/h |
| Solar, 4 hours | 2 | 5.49°C/h |

The water meter recorded activity in 53 of the 85 nighttime electric windows that otherwise passed the checks. The winter training set had 13 runs with a mean of 14.20°C/h and a sample standard deviation of 2.66°C/h, giving a low limit of 8.89°C/h. All nine later winter runs cleared that limit. Solar eligibility was limited by household water use and gaps in cloud-cover data.

Store validated baselines in the instance YAML by measurement mode and local month. Each entry records the mean, sample standard deviation, distinct measurement dates counted, and the measurement-rules version. Use at least 20 independent dates and a later validation period as the initial qualification rule. The winter estimate above is provisional, and the solar history is too sparse to set a baseline. Record outdoor temperature to test whether it improves comparisons within a month.

## Low thresholds and evening notification

| AppDGo tunable | Unit | Default | Apply |
| --- | --- | --- | --- |
| Electric low threshold (`electric_low_threshold`) | °C/h | Unset | Live at the next evening check |
| Solar low threshold (`solar_low_threshold`) | °C/h | Unset | Live at the next evening check |

Both tunables accept a finite number. A configured value is the alert limit for that mode in every month. When the field is unset, use the validated baseline for the sample's local start month, with an alert limit of mean minus two sample standard deviations. If neither source provides a limit, that mode records measurements without alerting. A score must be strictly below the limit to qualify.

At **20:00 in the AppDGo runtime timezone**, check all valid windows accepted from the previous evening cutoff up to but excluding the current cutoff. Use the tunable values saved by the time the check runs. For each mode, include its lowest qualifying score and the limit it was compared with. If both modes qualify, send one combined message through Home Assistant's `notify.notify`. If neither qualifies, the evening is silent. A window accepted at or after the cutoff is eligible the following evening. Persistent low readings can produce a new notice each evening with a fresh qualifying sample.

Keep the lowest accepted score per mode and sample-start month for each reporting interval, so a month boundary uses the correct baseline. Persist those minima and the local date of the last notification attempt. Record the attempt date before calling Home Assistant to avoid duplicate notices across restarts. Log submission and acknowledgement failures. After a missed check, resume at the next evening check with that evening's interval.

Example notification

> Boiler heating was below its limits (electric 7.4 vs 9.0°C/h and solar 3.2 vs 4.0°C/h).

## Grafana and app status

The monitor publishes one numeric Home Assistant sensor per mode. The example prefix creates `sensor.boiler_monitor_home_electric` and `sensor.boiler_monitor_home_solar`. Each published value includes its measurement timestamp and the limit and baseline available at the time. The evening check evaluates the saved tunable at 20:00.

Use the [Boiler monitor row definition](../apps/boilermonitor/grafana.json) in the AppDGo Instances dashboard to see window counts and acknowledged notifications. Import the [heating rates dashboard](../apps/boilermonitor/grafana-heating-rates.json) with the VictoriaMetrics Prometheus data source to see scores in °C/h, the applicable monthly baseline and alert limit, and last measurement age. Set **Output entity prefix** to match your instance without the `sensor.` domain. The AppDGo instance dashboard shows the active window, last rejection, latest samples, and next evening check.

The counters increment once when a window is accepted or discarded, and once when Home Assistant acknowledges an evening message. [SDK state writes, notifications, and counters](sdk-api-reference.md#8-service-calls-state-writes-and-completion)

## Instance YAML

The [home instance example](../examples/apps/boiler-monitor.yaml) uses the installed boiler, water meter, and weather entities. It starts disabled and configures an optional provisional electric floor of 8.9°C/h from the winter replay. The solar floor is unset so solar measurements can accumulate before you choose a limit. Clear the electric floor to observe both modes without alerts while no validated baseline is configured.

## Implementation checks

- Replay identical eligibility rules against historical and live-format inputs, including water use hidden by a rising temperature, stale weather, and a valid flat temperature.
- Verify strictly below versus equal to the threshold, independent tunables, live edits before 20:00, and baseline selection across month boundaries.
- Simulate low readings in both modes, repeated readings in one interval, a day with no qualifying data, an evening cutoff, and restart or reconnect around notification submission.
- Verify the Home Assistant entities appear in VictoriaMetrics and Grafana, and check the per-instance counters on `/metrics`.
