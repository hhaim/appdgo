# SolarEdge Monitor implementation plan

Build a dedicated AppDGo app for the SE15K inverter. It should report what SolarEdge says went wrong, capture the measurements around a fault, and page for underproduction only when the available evidence makes it unusual. The app reads Home Assistant entities and sends notifications.

The general real-time monitor is a separate app for binary alarms, sustained numeric thresholds, and daily meter totals. VictoriaMetrics and kNN analysis belong to a separate app with its own configuration.

## Home Assistant inputs

| Purpose | Entity or source | Evidence and setup |
| --- | --- | --- |
| Fault and operating state | `binary_sensor.solaredge_i1_problem`, `sensor.solaredge_i1_status`, `sensor.solaredge_i1_status_vendor_4` | Confirmed on December 5. Use Problem as the fault trigger and use the vendor error text and code when available. |
| Output | `sensor.solaredge_i1_ac_power` in W, `sensor.solaredge_i1_ac_energy` in kWh | Confirmed on December 5. AC energy is a lifetime counter. |
| Fault context | `binary_sensor.solaredge_i1_grid_status`, `sensor.solaredge_i1_ac_voltage_an`, `_bn`, and `_cn`, `sensor.solaredge_i1_ac_frequency`, `sensor.solaredge_i1_temperature` | The inverter exposes these readings. Temperature was unavailable in the nighttime snapshot. |
| Daylight | `sun.sun` elevation and sunset | Verify the entity and its elevation attribute during setup. |
| Local weather | `sensor.openweathermap_cloud_coverage`, optional `sensor.openweathermap_precipitation_kind` | Historical records confirm both entities. Cloud cover had numeric samples through December 5. Verify their current states, units, and update cadence during setup. |
| Expected PV production | Optional measured solar irradiance or a Home Assistant solar-production forecast in W and kWh | No source was confirmed. Add a forecast input only after verifying that it represents this array’s capacity and orientations. |

The December 6 live recheck could not reach Home Assistant or VictoriaMetrics. The initial local inverter history contained two completed days, December 4 and 5. Use those observations to exercise the app during commissioning. Enable daily expected-yield alerts after comparing the expected and measured output across clear, cloudy, and mixed days. [SolarEdge SunSpec statuses](https://knowledge-center.solaredge.com/sites/kc/files/sunspec-implementation-technical-note.pdf#page=18) · [Home Assistant Sun](https://www.home-assistant.io/integrations/sun/) · [OpenWeatherMap sensors](https://www.home-assistant.io/integrations/openweathermap/#current-weather-conditions) · [Forecast.Solar outputs](https://www.home-assistant.io/integrations/forecast_solar/#supported-functionality)

## Faults and availability

1. **Inverter fault.** When Problem turns on, retain the most recent usable readings and open a short collection window for related entity updates. Use the vendor error as the headline if it is available for this fault. Otherwise check the inverter’s grid flag and configured voltage or frequency bounds, then its temperature limit. Use wording such as “Inverter fault with abnormal grid readings” and include every relevant measurement. Fall back to “SolarEdge inverter fault, cause unavailable” with whatever evidence was captured. A short fault that clears within the collection window still gets recorded. [SolarEdge fault and vendor attributes](https://github.com/WillCodeForCats/solaredge-modbus-multi/blob/main/custom_components/solaredge_modbus_multi/binary_sensor.py#L139)
2. **Grid issue.** If the inverter reports abnormal grid status for a configurable duration, report it as observed by the inverter and include the phase readings. If a fault is already open for the same episode, include grid evidence in that incident. Commission voltage, frequency, and temperature bounds before enabling those as diagnostic conditions.
3. **Telemetry unavailable.** If a core status or power input stays unavailable for 15 minutes in daylight, start one telemetry incident listing the missing inputs. Pause production checks that depend on those inputs. Recover when the required readings are usable again. Optional weather and diagnostic readings do not gate inverter fault monitoring.

Use one PageFire incident per active condition with its original start time and a confirmed recovery. A startup or reconnect snapshot that shows an active fault can reconcile the incident as already present. An unavailable state cannot clear a fault. Retain the last valid pre-fault AC sample with its timestamp to show the change in output when available. Distinguish the time the app received a reading from the provider observation time. [PageFire delivery](app-platform.md#pagefire-delivery)

### Fault escalation and recovery

- **Open at mid severity.** Use `start / mid` as soon as the fault has been recorded and the short diagnostic collection window ends. Measure persistence from the first observed fault, including the collection window.
- **Escalate after 15 minutes by default.** Make the delay configurable. Send one `info / high` when the fault has stayed active for the full observation window and the fault flag is still usable and on. Include the observed duration and the latest usable fault evidence. If observation is interrupted before escalation, start a fresh persistence window when the fault is observed again. A fault that was already active at startup begins its persistence window at the first usable observation.
- **Close on confirmed recovery.** Send one `stop` on the original incident key when a usable fault reading is off. Report the observed duration and the latest operating status or power when available. If observation started late or was interrupted, label the duration as time observed. Record that the fault escalated if a high alert was sent.

PageFire ignores a second `start` on an active incident key. A high `info` delivers the escalation while the mid incident stays open for one recovery. PageFire’s incident reminders apply to high `start` events. Pushover uses emergency delivery for high `info` events as well. [PageFire delivery](app-platform.md#pagefire-delivery)

## Weather-aware production checks

| Case | Proposed behavior |
| --- | --- |
| Near-zero output in good daylight | Start with AC below **100 W for 45 minutes**, sun elevation at least **20°**, and cloud cover at or below **25%** with usable weather evidence. Require normal grid and no active inverter fault. If precipitation is configured and reported, discard that low-output window. Reset the timer when the condition stops qualifying, including on an observation gap. |
| Overcast, rainy, near sunrise or sunset, or weather unknown | Skip the weather-aware performance warning. Show the reason in the app logs. An explicit fault or established grid issue still alerts. |
| Almost no production all day | Evaluate once about **20 minutes after sunset**. A provisional floor of **1 kWh** applies to a complete, usable production day. Include weather context when available. Include the shortfall in an active fault or grid incident’s logged evidence instead of sending a duplicate warning for the same day. |
| Partial daily underperformance | Enable only with a validated expected-energy source and adequate coverage. Compare measured kWh against the estimate for the same local date. Use a minimum expected yield and configurable relative and absolute shortfalls so small forecast values and small deviations stay quiet. Cloud percentage alone does not provide an expected kWh value. |

Prefer measured irradiance for the live production comparison if a suitable sensor becomes available. Otherwise, a verified estimated-power sensor can provide a direct comparison. The first release can use cloud cover as a coarse indication that near-zero output is unusual. Include the duration, actual output, sun elevation, weather evidence and its age when known, and expected output when available.

Check weather freshness during commissioning. Use a provider observation timestamp or a verified refresh signal where available. AppDGo’s cache receipt time on hydration and an unchanged cloud percentage alone cannot establish that the weather source refreshed. If freshness is ambiguous, keep the weather-aware rule in observe mode and continue fault and grid monitoring. [Cached-state contract](sdk-api-reference.md#2-logs-and-cached-state) · [Forecast.Solar outputs](https://www.home-assistant.io/integrations/forecast_solar/#supported-functionality)

## Example notifications

The readings below are illustrative. PageFire uses `start` for an ongoing incident, `stop` for its recovery, and `info` for a one-time finding. A `stop` uses the same incident key as its `start` and inherits that incident’s severity. PageFire adds its all-clear prefix to the supplied recovery summary. [PageFire delivery](app-platform.md#pagefire-delivery)

| Use case | Event and severity | Example summary | Example details |
| --- | --- | --- | --- |
| Fault with a decoded vendor error | `start / mid` | **SolarEdge reports grid overvoltage** | L2 was 257 V. AC output fell from 8.4 kW to 0 W. Include the actual vendor code when reported. |
| Fault with grid evidence and no decoded error | `start / mid` | **SolarEdge fault with abnormal grid readings** | The inverter reported grid status off. L1/L2/L3 measured 233/193/235 V. The vendor error text was unavailable. |
| Fault with temperature evidence and no decoded error | `start / mid` | **SolarEdge fault with elevated inverter temperature** | Inverter temperature reached 78 °C, above the configured 75 °C limit. The inverter reported normal grid status. |
| Fault without enough evidence to identify a cause | `start / mid` | **SolarEdge inverter fault, cause unavailable** | The inverter reported `I_STATUS_FAULT` and 0 W. Vendor error text and inverter temperature were unavailable. |
| Fault first seen at startup or reconnect | `start / mid` | **SolarEdge inverter fault active after reconnect** | Home Assistant reported an active fault when the connection returned. The fault start time is unknown. Include any available vendor diagnosis. |
| Fault persists past the escalation delay | `info / high` | **SolarEdge inverter fault still active after 15 minutes** | The inverter is still reporting grid overvoltage and 0 W. L2 is now 256 V. |
| Fault clears before escalation | `stop` (inherits `mid`) | **SolarEdge inverter fault cleared** | The fault flag cleared after 8 minutes. The inverter reported 3.2 kW. |
| Fault clears after escalation | `stop` (inherits `mid`) | **SolarEdge inverter fault cleared after 22 minutes** | The fault escalated at 15 minutes. Home Assistant confirmed the fault flag is off and AC output is 3.2 kW. |
| Standalone grid issue | `start / mid` | **SolarEdge reports an abnormal grid condition** | The inverter’s grid status stayed off for 5 minutes. L1/L2/L3 measured 234/191/235 V. |
| Grid recovery | `stop` | **SolarEdge grid status returned to normal** | The inverter reported normal grid status after 7 minutes. L1/L2/L3 measured 234/236/235 V. |
| Daytime telemetry unavailable | `start / mid` | **SolarEdge telemetry unavailable for 15 minutes** | Home Assistant has no usable inverter status or AC power reading. Production checks are paused. |
| Telemetry recovery | `stop` | **SolarEdge telemetry restored** | Inverter status and AC power are available again after 22 minutes. |
| Sustained near-zero output in good daylight | `start / mid` | **SolarEdge output stayed below 100 W in good daylight** | Highest output was 60 W over 45 minutes. Sun elevation at the alert was 34°, cloud cover was 12%, and the inverter reported normal grid status. |
| Daytime output recovery | `stop` | **SolarEdge daytime output recovered** | AC output reached 2.4 kW after 68 minutes below the limit. The inverter reported normal grid status. |
| Almost no production all day | `info / mid` | **SolarEdge produced only 0.4 kWh today** | Production was below the 1.0 kWh daily floor. Daylight energy readings were complete. Midday cloud cover was 18%. |
| Partial daily underperformance | `info / mid` | **SolarEdge produced 41% less than forecast today** | Actual production was 23.6 kWh against a forecast of 40.0 kWh. The shortfall was 16.4 kWh. |

Use the same fault incident key for all fault headlines. A short fault can emit its `start` followed by its confirmed `stop`, with the observed duration in the recovery details. A shift to cloudier weather pauses the daytime output check. Wait for observed power recovery before using the daytime recovery message. If the daily floor and forecast comparison both qualify, send the daily floor message once.

| Case kept in the app log | Example log message |
| --- | --- |
| Normal nighttime sleep | “SolarEdge is sleeping at 0 W. The daylight production check is paused.” |
| Overcast, rain, or low sun | “SolarEdge low-output check paused. AC power is 90 W, cloud cover is 96%, and rain was reported.” For low sun, include the elevation and configured minimum. |
| Weather missing, stale, or awaiting verification | “SolarEdge low-output check is in observe mode. The cloud-cover reading could not be verified as current.” |
| Daily energy incomplete | “SolarEdge daily yield check skipped. The lifetime energy counter reset during the day.” Use the missing baseline or data gap as the reason when applicable. |
| Low production during an open fault or grid incident | “SolarEdge produced 0.4 kWh today. An inverter fault was active at the sunset check.” |

## Dashboard

The preview shows an all-clear view and an inverter fault with expandable details, using sample data. [SolarEdge dashboard preview](../work/solaredge-dashboard-poc.html)

- **Current status.** Show the inverter name and either **All clear**, the number of open issues, or **Status unknown** when the core readings are unavailable. Keep resolved issues in the log when the current status is all clear.
- **Counters.** Show **Open now**, **Issues · 7 days**, and **Escalated · 7 days**. The weekly window includes today and the previous six calendar dates in the configured timezone. Count an incident once when it opens, and count its first escalation separately. Include daily one-time findings in the weekly issues count. Open incidents remain in the current count even if they started before the weekly window.
- **Issue log.** Show up to the **last five issues from the past week**, newest first. Each collapsed row shows the local time, issue icon and summary, priority, and open or recovered status. Escalation and recovery update the original row. With no issues in the window, keep the table headings and show **No issues in the past 7 days**.
- **Expandable details.** Click, tap, or use the keyboard to open one row at a time. Show the captured readings, thresholds, vendor code when available, and a timeline of opening, escalation, and recovery. Keep rows collapsed on first load.
- **Notification toggles.** Show the six live Boolean tunables from the instance configuration.

Use the existing app dashboard endpoint and hourly dashboard-history checkpoints. Keep compact issue records and daily counts so the weekly view survives a restart. Mark any observation gap, and use current Home Assistant readings for the live status. [AppDGo dashboards and history](app-dashboards.md#dashboard-history-recovery)

### Notification tunables

Expose all six entries under `config.notifications` as per-instance `boolean` fields with `apply: live`. Display them as toggle switches in **Tunables → Notifications** and bind the dashboard controls to the same saved values. Use `AppSpec.PrepareConfig` to install the updated settings after the save commits. Saving a notification-only edit takes effect without restarting the app or resetting timers and issue history. [AppDGo configuration metadata and live apply](configuration-metadata.md#save-and-live-apply)

- **On (`true`).** Send PageFire notifications for that issue type. Re-enabling a type applies to new issues and findings.
- **Off (`false`).** Mute new starts, escalations, and one-time findings for that type. Keep recording issues, detected priority, and recovery in the dashboard log and counters.
- **Recovery.** If a PageFire incident was opened before muting, send its matching `stop` when the condition clears. An issue that opened while muted remains in the dashboard log through recovery.

## Enabled example instance

The reviewed example is enabled in the bulk manifest. Inverter fault, grid, and telemetry notifications are on. Production notifications start muted for commissioning. The example uses the local inverter lifetime AC energy counter and provisional thresholds, including a five-minute grid delay. The app uses `sun.sun` for daylight and sunset. [Enabled instance](../examples/apps/appdgo-instances.yaml) · [Bulk instance format](app-platform.md#bulk-instance-import)

The optional daily meter and forecast accept kWh or Wh. The forecast comparison requires a value observed during the local production day. A numeric diagnostic bound applies to a live reading received within two minutes. Weather is verified through an `observation_time` timestamp or a live change in the weather value. Until data qualifies, the app leaves weather-dependent notifications quiet.

## Implementation and verification

The app is registered as `solaredge-monitor`. The simulator scenarios cover short and persistent faults, escalation, live muting with matching recovery, reconnect, weather gating, a complete low-yield day, the five-row limit and weekly expiry, and Prometheus counter export. The dashboard test covers expanding one issue at a time and saving a notification toggle against the active configuration revision.

```sh
go test -race ./apps/solaredgemonitor/tests
node --test apps/solaredgemonitor/tests/dashboard_test.cjs
```

For live commissioning, confirm the entity IDs, units, grid polarity, and observation cadence on the SE15K. Review the provisional power and daily limits with production notifications muted. Enable forecast-based daily alerts once the estimate is reliable for this array. [Home Assistant Utility Meter](https://www.home-assistant.io/integrations/utility_meter/) · [AppDGo sunset scheduling](sdk-api-reference.md#5-sun-queries-and-schedules)
