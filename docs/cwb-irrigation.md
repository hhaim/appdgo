# Weather-based irrigation

The `cwb-irrigation` app type ports `CWBIrrigation` from AppDaemon. The [disabled instance manifest](examples/cwb-irrigation-instance.json) shows a three-tap configuration. Replace the sample entities, times, and weekdays with your own settings. Disable the AppDaemon instance before enabling the AppDGo instance so each switch has one controller. Keep the Home Assistant `wb_irrigation` and `variable` integrations for the weather queues and usage totals.

## Inputs and tunables

| Tap | Scheduled starts in the AppDGo timezone | Manual helper range | Weekly helper range |
| --- | --- | --- | --- |
| `switch.wbi_p1` | Monday and Thursday, 05:45 | 5–15 min | 0–400 min |
| `switch.wbi_p2` | Sunday, Tuesday and Thursday, 05:00 | 5–25 min | 0–60 min |
| `switch.wbi_p3` | Sunday through Friday, 04:00 | 5–25 min | 0–120 min |

The schedule numbers weekdays from Sunday (`1`) to Saturday (`7`). `input_boolean.wbi_enabled` gates scheduled starts. Manual runs can start with this helper OFF, and changing the gate does not interrupt an active run. Each tap reads `sensor.wb_irrigation_pN` for its weather queue. The manifest reads the existing Home Assistant duration helpers at run time, preserving the values set on the Home Assistant dashboard.

The reference weekly evaporation is `7 × daylight hours × (0.46 × daytime temperature in °C + 8.13)`. The migrated defaults of 13 h and 31 °C yield a reference of 2037.49. With a negative queue, the scheduled run length is `weekly reference duration × min(-queue / reference, 1)`. A nonnegative queue, a weekly duration of zero, or a run shorter than the minimum of 0.2 min skips the start.

The dashboard helpers and the AppDGo duration overrides apply to the next run. In AppDGo an override row matches a tap by name and can supply either duration or both. A supplied override takes priority over its helper. Hottest-month inputs, minimum run length, and the start notification toggle also apply live. Entity bindings and weekly schedules require an app restart.

With **Notify on irrigation start** enabled, a scheduled run sends a one-time PageFire info event after the app calculates the duration and queues the ON request. The event includes the tap, its scheduled local start time, and the calculated duration rounded to the nearest second. Manual runs notify when Home Assistant reports ON.

## Dashboard

Open **Dashboards** in AppDGo to see every configured tap. The EV queue is green for a water surplus and red for a deficit. The dashboard uses the same duration calculation, settings, and schedule as the app. Each tap shows the current estimate or the observed outcome for today's scheduled slot.

![Live Weather-based irrigation dashboard showing the plan for each tap, the water surplus, and seven days of rainfall and watering](screenshots/weather-irrigation-dashboard.jpg)

The optional **Daily evaporation sensor** defaults to `sensor.wb_irrigation_fao56`. With that integration, the `fao56` attribute shows the accumulation so far today, and the entity state supplies the last completed daily rate. A custom sensor can supply today's rate directly in its state in EV per day. The optional **Rain total sensor** defaults to `sensor.wb_irrigation_rain_day`. The app uses its `rain_total` attribute, or the state of a custom sensor reporting an accumulated total in mm. Both sensors can be missing or unavailable while irrigation continues. [Weather-based irrigation sensor reference](https://github.com/hhaim/hass/wiki/Weather-based-irrigation)

The resume estimate uses the daily EV rate and the first scheduled slot expected to meet the tap's minimum run time, assuming no additional rain. The dashboard attributes a surplus to rain when the queue rises after rainfall observed by the app. It displays water surplus when no such rise was observed.

The dashboard keeps the last seven local calendar days of rainfall, EV queues, and completed watering. It resumes from hourly SQLite checkpoints after AppDGo restarts and carries forward in-memory history on reconnect. A tap's bars sum timed runs with observed ON and OFF, split across midnight when needed. The last-run label shows its local start and measured duration. The rain chart counts changes after an initial baseline and uses a new baseline after a counter reset or an observation gap. Hatched bars mark missing observations and an asterisk marks partial days.

## Tap transitions

| Phase | Event | Action |
| --- | --- | --- |
| Startup | Switch reports ON | Request OFF and verify it. |
| Startup | Switch reports OFF | Leave it idle. |
| Startup | A required read dependency is unknown, unavailable or missing | Wait for AppDGo hydration before initializing the instance. |
| Idle | Observed OFF → ON | Start a manual timer using the current duration. Request OFF if that duration cannot be read or is invalid. |
| Idle | Scheduled time and valid gate, deficit and duration | Request ON and wait up to five seconds for observed ON. |
| Starting | Observed ON | Begin the run timer and record the opening. |
| Starting | No observed ON by the deadline | Report the failed start and request OFF in case the command arrived late. |
| Running | Early OFF | Cancel the deadline and record elapsed time and eligible water use. Retain the weather queue. |
| Running | Deadline | Request OFF and verify it. A scheduled run is eligible to reset its original deficit if the switch is still observed ON at the deadline. |
| Stopping | Observed OFF | Finalize once. Request a weather queue reset only for an eligible scheduled run whose queue still matches the start value. |
| Stopping | OFF unconfirmed | Retry every five seconds, up to three retries. On exhaustion report the failure, retain the queue and hold that tap until OFF is observed. |

A scheduled start skips a tap that already has a run or shutdown in progress. An idle tap that recovers to ON enters OFF verification. While HA is connected, the app continues handling shutdown timers after inputs become unavailable. On app restart or HA rehydration it applies the startup policy again. Disabling or removing the app cancels its timers, so close running taps before taking it out of service.

## Accounting

`variable.wbi_last_duration_pN` remains a cumulative total. It now adds elapsed minutes between observed ON and OFF, including early manual stops. `sensor.example_irrigation_meter` provides a shared meter reading. Each `variable.wbi_water_pN` gets the meter delta only when no other configured tap overlaps the run or loses observation during it. The shared meter also measures any other draw on that line. Unusable readings and negative deltas are skipped. App logs and counters expose observed runs, confirmed closures, OFF retries and failures.
