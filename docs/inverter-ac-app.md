# Inverter AC

The `inverter-ac-app` type ports AppDaemon's `InverterAcApp`. It controls one Home Assistant climate entity using indoor and outdoor heat indexes, a master enable helper, a manual request helper and optional schedule windows.

## Run and recheck

| Phase | Transition |
| --- | --- |
| Idle | With the master enable ON, an active schedule or manual request selects a profile. Both heat indexes must be valid and fresh. Both above the cooling midpoint plus its deadband request cooling. Both below the heating midpoint minus its deadband request heating. |
| Starting | Send `climate.set_temperature` with the selected HVAC mode and setpoint. Start the run timer when Home Assistant reports the requested mode. An unconfirmed start is shut down and held until a new request. |
| Running | Request OFF at the configured run limit, when the schedule ends, on manual OFF, or when the master enable turns off or becomes unavailable. A direct OFF at the climate entity is respected until a new manual request or schedule window. |
| Stopping | Verify that Home Assistant reports OFF. Retry at five-second intervals with up to four total attempts. An unconfirmed shutdown holds automatic starts until OFF is observed. |
| Paused | After confirmed OFF, wait the configured minimum OFF pause. Then use the latest readings and active request to decide whether another cycle is needed. |

On app startup or Home Assistant reconnect, an already-enabled climate mode is adopted and gets a fresh run timer. A confirmed OFF starts in idle and evaluates current requests. AppDGo waits for the climate entity and control helpers before initializing. Heat-index readings and their source sensors can recover after startup. A startup schedule callback with no matching window allows an existing manual request to be evaluated. When an active schedule ends or the manual request is switched OFF, the app stops the cycle and waits for a new manual ON or schedule window.

The defaults are **60 minutes** per run and **5 minutes** minimum OFF. Midpoints, deadbands and setpoints are live tunables. Setpoints apply at the next start. Timing edits apply when the corresponding timer is next armed. Change entity IDs or the schedule through the configuration and restart the app to apply them. Schedule entries name the profile in their `mode` field.

## Dashboard

Open the instance in **Dashboards** to see the reported indoor and outdoor heat indexes, the observed indoor high and low over the last 24 hours, and when Home Assistant reported `heat` or `cool`. Readings that are too old or otherwise ineligible for automatic starts are marked. The chart guides follow the current eligible request profile or the configured manual profile. Select a run to see its observed start and end, the app's start readings and stop reason when recorded, and the next OFF-pause recheck with its decision.

![Live Inverter AC dashboard showing an active heating cycle, indoor and outdoor readings, and recent runs](screenshots/inverter-ac-dashboard.jpg)

The dashboard resumes recent history from hourly SQLite checkpoints after AppDGo restarts and carries forward in-memory history on reconnect. It shows **Unknown** for a missing reading or a heat index whose source sensors have yet to recover and produce a valid update. The chart shows gaps for unobserved periods, and the indoor high and low use the available observations. Heating and cooling durations measure the reported HVAC mode. The thermostat may cycle the compressor within either mode.

## Basement migration

The private manifest entry `inverter_ac_base_room` is staged disabled. Its legacy schedule is empty, so the basement button can continue requesting automatic heating or cooling through `input_boolean.base_ac_input`. The existing indoor and outdoor heat-index producers are still required.

| Mode | Midpoint | Deadband | Start threshold for both readings | Climate setpoint |
| --- | ---: | ---: | ---: | ---: |
| Cool | 24°C | ±0.5°C | Above 24.5°C | 22°C |
| Heat | 20.5°C | ±0.5°C | Below 20°C | 23°C |

The migrated maximum age is 240 minutes. The AppDGo heat-index producer adds an RFC3339 `sampled_at` timestamp on live updates when both source readings are valid, even if the calculated value stays the same. For producers without a timestamp, age starts at a live heat-index update after startup or reconnect. If a configured source becomes unusable or nonnumeric, its derived heat index must publish a valid update after recovery before it can start a cycle.
