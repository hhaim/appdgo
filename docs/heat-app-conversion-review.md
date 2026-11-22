# heat_app.py conversion review

Re-reviewed: 2026-11-05, after installing the schedule/sun/event-publication/state-write infrastructure. Inspected every class and its calls in heat_app.py, ada/schedule.py, ada/temp_sensor.py, ada/temp.py and ada/util.py, plus the uncommented entries in apps.yaml. Compared them with installed Go source and existing behavioral tests. No Python apps were rewritten or deployed. The PageFire migration decision was updated on 2026-11-20.

**Pass** means the app can be rewritten in Go using the installed SDK capabilities and normal app/helper code. **Fail** means required runtime behavior is currently missing; it does not mean the app is impossible to port. HA services/entities and external event producers must still exist in the target HA installation. The table excludes proposed APIs from its pass decision.

Of the **30 app classes**, **27 can be converted** using existing infrastructure and normal Go app/helper code, **two are omitted** (`EventManager` and `SabbathEventTest`), and **one is blocked as written** (`TrackerNotification`). Both helper classes can be converted. TrackerNotification can use an explicit configured tracker list if that change is accepted.

Pass means feasibility under the installed runtime's readiness/lifecycle contract, with the app-level adaptations below. It does not assert identical startup/failure semantics, completed Go ports, or availability of the legacy integrations on a live HA server.

The reviewed Python configuration contains **38 uncommented heat_app entry blocks using 27 distinct classes**, including `eventm1`, which the Go port omits. TrackerNotification's configuration is commented out. There are **37 distinct entry names** because track_alarm appears twice. See the deployment findings below.

## Import the converted instances

Keep the private `appdgo-instances.yaml` beside the checkout and add the instance settings there as each port lands. The file has one `instances` list with a stable, unique `id` per AppDaemon instance. Use the registered Go `type` and that type's `config` fields. Preserve the target Home Assistant entity IDs, schedule rules, and values documented for the port.

The initial manifest contains 13 instances covering these app types. Add `event-action` instances from [Event action](event-action.md) when migrating the button handlers, and add `shabbat-notices` when replacing the legacy `sabbath_manager` instance.

`boiler_timer_off` and `cam6_timer_off` are not needed; do not import these legacy `simple-timer-off` instances.

| AppDGo type | Legacy instances |
|---|---|
| `heat-app` | `heater_ac1` |
| `inverter-ac-app` | `inverter_ac_base_room` |
| `simple-timer-off-v2` | `bath_room1_parent_auto_off`, `bath_kids_switch_auto_off` |
| `boiler-automation` | `boiler_automation` |
| `shabbat-notices` | `sabbath_manager` |
| `event-action` | `doorbell_button`, `room0_button` |
| `outdoor-lamp-with-pir` | `enter_lamp`, `garden_lamp`, `room0`, `acroom0off`, `acroom0off1`, `bath_lamp` |
| `water-monitor` | `water_monitor`, imported as `water-monitor` |
| `cwb-irrigation` | `wb_irrigation`, imported as `wb-irrigation` |

1. Deploy an AppDGo build with the converted types registered. Confirm that the target Home Assistant instance has the required entities, helpers, integrations, and event producers. Configure PageFire before enabling apps that use it.
2. Open **App instances → Bulk import YAML**, choose the private file, then select **Review file** and **Append instances**. The initial manifest stages each instance disabled. [Bulk import API and manifest format](app-platform.md#bulk-instance-import)
3. For each instance, verify the settings, stop the corresponding Python app, enable the Go instance, and check its readiness and behavior on the target.

Use the same ID when adding further conversions to the file. AppDGo skips IDs already saved on the target. Make changes to an existing instance through the instance editor or the revision-checked update API.

## Class conversion feasibility

| App / class | Answer | Why / issue |
|---|---|---|
| [SimpleSwitch]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:14) | pass – can be converted | RegisterSchedule plus enable/switch cached reads, a state listener and services cover ada.temp_sensor.SimpleSwitch. The helper still needs ordinary Go code. |
| [ShuttersApp]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:24) | pass – can be converted | Shared schedule support is available. During a port, fix its enabled check if the configured value is an entity ID. |
| [HeatApp]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:63) | pass – can be converted | ScheduleEvent.Mode/Rule selects thresholds; cache, dynamic ListenState/CancelListener and services cover HeaterSensor. Declare all sensor dependencies up front and port its state machine/correct its sanity counter. |
| [InverterAcApp]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:75) | ported as `inverter-ac-app` | Timed heat and cool cycles with live profile bands, confirmed OFF and a pause before rechecking. See [Inverter AC](inverter-ac-app.md). |
| [CalcHeatIndexApp]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:74) | pass – can be converted | Cached temperature/humidity, two state listeners, normal Go arithmetic for ada.temp's formula and asynchronous SetState cover the app. The formula is app/helper work, not already a Go SDK function. |
| [CTestDays]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:103) | pass – can be converted | RunDaily provides weekday constraints; Now and ada.DayOfWeek support timezone-aware guards. |
| [SimpleTimerOff]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:126) | pass – can be converted | Already ported as apps/simpletimeroff using cached reads, state callbacks and owned timers. |
| [TrackerNotification]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:161) | fail – cannot be converted yet | Uses a domain-wide device_tracker listener. Current subscriptions require explicit entity IDs; discovery/domain-wide registration is missing. |
| [CPolicer]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:175) | pass – can be converted | Pure rate-limiter helper; ordinary Go fields and monotonic elapsed time. Not a standalone app. |
| [HassBase]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:203) | pass – can be converted | Helper services, notifications, variable writes and toggles can use CallService. Fix the existing undefined s in call_alarm error logging. Not a standalone app. |
| [AlarmNotification]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:310) | pass – can be converted | FireHAEvent publishes at_home; event listeners and notification services are already supported. |
| [PowerDownNotification]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:398) | pass – can be converted | HA event listener plus notification service; PageFire can be selected as the notification destination. |
| [SabbathEvent]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:411) | replace with `shabbat-notices` | Read `hebcal.hebcal` for Shabbat state and notify on its on/off transitions. Do not recreate a second sunset-based calendar or publish the obsolete `sabbath_day` event. |
| [SabbathEventTest]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:475) | omit – diagnostic only | Its only consumer is the test listener below; it only logs `sabbath_day`. If diagnostics are needed, inspect `hebcal.hebcal` directly. |
| [OutdoorLampWithPir]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:484) | pass – can be converted | SunDown, RegisterSchedule, Hebcal/PIR listeners, owned delay timers and services cover the behavior. Keep PIR override flags and handles in the instance; initialize/recover Hebcal state explicitly. |
| [SabbathHandler]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:566) | pass – can be converted | Event-driven HA service/on/off calls; assumes the hebcal event producer and Xiaomi ringtone service exist. |
| [GatewayRingtone]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:584) | pass – can be converted | Cached numeric input, state transition and generic Xiaomi service call. |
| [GatewayWakeup]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:602) | pass – can be converted | RunDaily supports Sunday–Thursday constraints in the configured timezone. |
| [AutoTurnAVR130]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:615) | pass – can be converted | State listeners, relative retry timers and media_player service calls are supported. |
| [HomeButtonClick]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:709) | ported as `event-action` | The configured entity filter, notification, Xiaomi ringtone, repeated gateway-light toggle and final OFF action are in [the doorbell instance](examples/doorbell-button-instance.json). |
| [Room0ButtonClick]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:723) | ported as `event-action` | Configured click-type rules map single/double/long press to group actions in [the Room 0 instance](examples/room0-button-instance.json). |
| [AlarmNotificationHighPriorty]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:685) | pass – can be converted | Intended alarm behavior uses supported listeners, cached friendly_name attributes, notifications and a Go rate limiter. Source initialize immediately returns, so the current Python app is disabled; decide whether to preserve that or enable the port. Name matches source spelling. |
| [CBoilerAutomation]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:722) | ported as `apps/bolier` | Preserves HA inputs and hysteresis; the 3000 W solar threshold is a live 1000–4000 W slider. Startup OFF and same-tick over-temperature/watchdog shutdowns are explicit. See [Boiler automation](boiler-automation.md). |
| [CWaterMonitor]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:949) | pass – can be converted | RunIn, cached totals/taps, state/home-event listeners, sunset timers and SetState cover monitoring. Send burst and long-running flow alerts directly to PageFire. Preserve the intended pulse/event semantics for sensors that write a value then zero. Declare sun.sun. |
| [CFollowState]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:1152) | pass – can be converted | Cached startup read plus on/off state mirroring through callbacks and HA services. |
| [CCube]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:1174) | pass – can be converted | Event dispatch, media-player services and toggle services are supported. |
| [CMiiButton]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:1215) | pass – can be converted | Only subscribes to and logs Xiaomi button events. |
| [CWBIrrigation]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:1226) | pass – can be converted | RunDaily, per-tap closures/fields, state listeners, RunIn/CancelTimer and cached reads cover scheduling/manual overrides/verification. Custom variable and wb_irrigation services must exist in HA; sequence counter increments instead of assuming synchronous cache writes. |
| [CTrackerNeta]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:1377) | pass – can be converted | State listener, eight-hour timer and variable/set_variable service. Omit AppDaemon's global set_production_mode management call in a compiled Go host, and fix timer cancellation before clearing/replacing the handle. |
| [EventManager]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:1417) | omit from the Go port | Use [direct PageFire alerts](#direct-pagefire-alerts) from the producers. PageFire owns reminders and acknowledgement. |
| [AlarmNotificationHigh]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:1516) | pass – can be converted | Listen to the smoke and leak sensors and submit high-severity PageFire incident starts and matching stops directly. |
| [LightApp]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:1574) | pass – can be converted | Shared RegisterSchedule supports its weekly/event-based rules; cached lux, hysteresis and delay timers remain ordinary app logic. |
| [RhasspyEvents]($HOME/scratch/hass/cfg/hass/apps/heat_app.py:1656) | pass – can be converted | Named event payload dispatch and HA on/off service commands are supported. |

## Direct PageFire alerts

Omit the `eventm1` instance and its `eventm.event` relay in the Go migration. Configure the shared PageFire connection in **Settings → PageFire notifications**. The Go producers submit alerts using the [notification SDK](sdk-api-reference.md#9-notifications).

| Producer | Start an incident | Resolve the same incident |
|---|---|---|
| `AlarmNotificationHigh` | Submit a high-severity `start` when a smoke or leak sensor goes `on`. Use its entity ID as the incident key and its friendly name in the message. | Submit `stop` when that sensor is confirmed `off`. An unavailable reading does not confirm clearance. |
| `CWaterMonitor` | Submit high-severity `start` at the existing alert thresholds. Use separate keys for `water` (burst) and `water-total` (long-running flow). | Submit `stop` for each reported condition at the existing flow timeout, using the key from its start. |

Use `NotifyPageFire` for these incidents. PageFire can repeat a high-severity incident every five minutes and lets the recipient acknowledge it to silence reminders. A matching `stop` closes the incident. This replaces EventManager's shared repeat counter and cutoff. Use `NotifyHigh` for standalone urgent messages that do not have a resolve event.

Reconcile incident state after a restart or disconnect using trustworthy sensor or flow observations. PageFire can keep an incident open across an AppDGo restart. Check both SDK admission errors and PageFire ingestion results in the producer so a missed start or stop is visible.

At cutover, use PageFire to acknowledge alerts and view active incidents and history. Review the legacy `eventm_*` HA controls and dashboard, and verify whichever SMS, TTS or Xiaomi ringtone behavior is still required separately.

## Support implemented after the review

| API family | Apps previously blocked by this family | Current support |
|---|---:|---|
| Weekly/dated scheduling and ada.schedule | 8 | Shared ada model, RegisterSchedule, RunDaily, RunAtTime, startup/rule/mode reconciliation and Hebcal templates. |
| HA event publication | 5 | FireHAEvent / FireEvent, copied payload and asynchronous result. |
| Sun/sunset queries and schedules | 4 | Explicit cached sun.sun dependency, SunDown/SunUp, Sunset/Sunrise and recurring offset timers. |
| HA representation-state writes | 3 | Asynchronous SetState REST worker; observations alone update GetState. |
| Domain-wide subscriptions | 1 | Excluded as requested. TrackerNotification's original broad watcher still needs redesign or an explicitly configured complete entity list. |

Counts overlap: OutdoorLampWithPir, CBoilerAutomation and CWaterMonitor needed more than one family. All requested support families except domains are now implemented. See [SDK contracts and examples](schedule-sdk.md). The remaining failure is **TrackerNotification as written**; a version using explicitly configured tracker IDs can use existing exact-entity listeners.

### Shabbat source of truth

The old `sabbath_day` event was emitted only by `SabbathEvent`; the only listener in the reviewed source is `SabbathEventTest`, which logs it. Replace the `sabbath_manager` instance with the registered `shabbat-notices` app. Shabbat-aware apps read `hebcal.hebcal` through `AppContext.IsSaturday()` instead of maintaining their own calendar flag or recalculating sunset boundaries. This covers the active Shabbat guards in `PIR timer off`, `OutdoorLampWithPir`, the Boiler automation, and [Humidity switch](humidity-switch.md). `shabbat-notices` preserves the old start/end notifications on usable on/off transitions and sends no startup notice.

Keep `hebcal.event` only for information the retained state does not provide: `pre` notifications/actions and dated schedule templates that need the event's start/end dates. Those events are produced by the Hebcal integration, not by `SabbathEvent`, and are separate from the retired `sabbath_day` event. `HumiditySwitchApp` has since been ported as [humidity-switch](humidity-switch.md); it reads the retained Hebcal flag instead of consuming transient `pre`/`off` events.

## Source issues to preserve or correct during an eventual port

- HassBase.call_alarm logs an undefined s in its exception handler (line 211).
- CTrackerNeta.do_turn_off clears self.handle before do_button_change attempts cancellation; repeated on events can also replace a handle without cancelling the old timer.
- ShuttersApp checks self.enabled directly; if it is configured as an entity ID, it is always truthy.
- ada.schedule intentionally uses Sunday=1 through Saturday=7. The Go adapter preserves that format, wraps Sunday into 1, uses correct hour arithmetic and weekly comparisons, anchors Hebcal templates to supplied dates, and preserves timestamp offsets.
- ada.temp_sensor.HeaterSensor.sanity_check resets its mismatch count in the below-threshold branch for WAIT_FOR_COOL, preventing consecutive mismatch accumulation.
- HA command acknowledgement and observed state must remain distinct. Immediate GetState after a command still returns the latest processed cache; writes must not optimistically change it. Retry/verification code must use future state observations/timers.

The pass rows are feasibility findings, not completed ports or real-HA compatibility checks.

## API audit after the infrastructure work

| Legacy behavior used by these apps | Installed support / ordinary porting code |
|---|---|
| get_state, friendly_name, numeric reads | Immediate copied GetState, Usable checks, cached Attributes["friendly_name"], strconv parsing. No network reads in callbacks. |
| listen_state, cancel_listen_state | ListenState and CancelListener for exact IDs, with all potential read/listen dependencies declared before app registration. Dynamic listeners in HeaterSensor are supported. |
| run_in, cancel_timer, callback kwargs | RunIn/CancelTimer and typed closures or instance/per-tap fields. Existing kwargs/rule/tap payloads do not require another SDK facility. |
| run_daily with constrain_days | RunDaily with time.Weekday values; ada.DayOfWeek maps Sunday=1 through Saturday=7. |
| ada.schedule weekly modes and Hebcal dated windows | Shared RegisterSchedule, ScheduleEvent.Mode/Rule, RunAtTime, current-phase reconciliation and transient Hebcal event subscription. |
| get_now/get_now_ts, datetime and arithmetic | Now plus Go time, Unix time, time.Since and ordinary numeric/string/map code. CPolicer and heat-index arithmetic are helper code. |
| sunset, sun_down, run_at_sunset | Cached Sunset/SunDown and recurring signed-offset RunAtSunset with exact sun.sun dependency. |
| turn_on/off, toggle, call_service | TurnOn/TurnOff for tracked entities; generic CallService also supports untracked write-only targets, homeassistant.toggle, media_player, Xiaomi, variable, notify and wb_irrigation payloads. There is no dedicated Toggle wrapper; none is required to port the behavior. |
| notify, SMS and TTS | `Notify` for routine PageFire messages, `NotifyHigh` for one-shot urgent messages, and `NotifyPageFire` for incident lifecycle events. Use `CallService` when an app still needs a specific HA notification provider. |
| fire_event, listen_event | FireHAEvent/FireEvent and ListenEvent on HA's event bus, copied data and asynchronous completions. |
| set_state | Ordered asynchronous REST SetState. Only HA subscription observations update GetState; accepted writes do not act as physical commands. |
| Per-app private fields, backend/API/UX and configuration | Separate constructor/object per instance, AppType metadata/fields, persisted JSON instance configuration, G1 app HTTP handler and embedded UX assets. Each new type still needs its Go implementation/schema and optional dedicated screen. |
| set_production_mode | AppDaemon process-management behavior is not implemented. It is not needed for CTrackerNeta's device automation in a statically compiled Go host; preserve deployment controls in the host instead. |

No other unimplemented SDK family is required for normal operation of the 27 supported app classes under the current runtime contract. This statement excludes exact legacy startup/failure parity and does not provide the external integrations or event producers.

## Deployment and behavior findings

| Finding | Evidence / implication | Action for a port |
|---|---|---|
| Runtime capacity | The reviewed apps.yaml has 38 uncommented heat_app blocks. Omitting `eventm1` and replacing `sabbath_manager` with `shabbat-notices` leaves 37 blocks (36 unique names after resolving the duplicate), within the current 256-instance limit. | Check the combined watched entities and read dependencies against the 512-entity limit before migration. |
| Duplicate app name | apps.yaml:172 and :398 both use track_alarm, for AlarmNotification and AlarmNotificationHigh. A strict YAML loader may reject it; other loaders can replace an earlier entry. | Give both instances unique IDs if both behaviors are wanted. |
| Strict readiness differs from legacy fallback reads | sdk.go appReady requires every declared read dependency to have a usable cached state before Initialize. CalcHeatIndexApp, HeatApp, CBoilerAutomation and LightApp contain default/invalid-input paths in Python. | Accept the current readiness policy, or add an explicit optional-dependency/startup facility if those fallbacks must run while a declared input is unavailable. There is currently no optional-read-dependency flag. |
| Write-only targets need deliberate API choice | TurnOn/TurnOff convenience calls currently require a tracked entity. CallService does not require its target to be tracked. | Declare entities that are read/listened to; use generic service commands for outputs that should not block startup or consume cache entries. |
| Hebcal event payloads are transient | ListenEvent has no history replay; dated schedule templates and `pre` actions use event payloads that are not replayed. The retained `hebcal.hebcal` state supplies current Shabbat/holiday status after startup or reconnect. | Use `IsSaturday()` for current Shabbat decisions. Keep the Hebcal integration's `hebcal.event` producer for `pre` actions and dated schedule templates; do not depend on or emit `sabbath_day`. |
| Water sensor output is a pulse | CWaterMonitor.set_sensor at heat_app.py:1058 writes the measurement and immediately writes zero. Ordered writes are supported, but downstream cache consumers may see only a final/coalesced state. | Decide whether to retain an observable pulse, retain the reading, or publish a measurement event. Use completion/state observations and a defined hold interval when a pulse is required. |
| Cache-based read/modify/write is not atomic remotely | HassBase.var_inc/var_dec read cached values then submit a service. Another update before observation can reuse the same old value, even though callbacks are serialized in G1. | Use a single app-owned accumulator/serialized update flow, or an HA-side atomic increment service if concurrent writers exist. Do not optimistically mutate the runtime cache. |
| Existing HA integrations are external prerequisites | Calls reference variable/set_variable, wb_irrigation/set_value, xiaomi_aqara/play_ringtone, media_player and notify providers. Incoming events include Xiaomi, Tasmota, Rhasspy and Hebcal. | Keep or replace those HA integrations/producers and validate real payloads/services when porting. SDK transport support does not install them. |
| Go app availability | The deployment catalogue is in [apps/register.go](../apps/register.go). The feasibility table covers app classes beyond the ports listed above. | Register and verify each new port before adding its instances to the deployment manifest. Private state persists for the object/process lifetime. |

Additional source findings confirmed on re-review:

- AlarmNotificationHighPriorty.initialize returns at heat_app.py:688 before any listener or policer is installed. It is configured in apps.yaml but currently does no alarm work.
- ShuttersApp's enabled value is an entity ID in apps.yaml:7; checking its truthiness always enables the schedule handler. Read its state if that is the intended switch.
- CTrackerNeta's timer is cleared before cancellation, and repeated on transitions can replace an uncancelled handle. Fix the handle order in the Go app.
- HassBase.call_alarm's exception path logs undefined s. Go service failures must use admission errors/completion outcomes rather than the Python exception pattern.
- HeaterSensor's WAIT_FOR_COOL sanity branch resets its mismatch counter before it can accumulate; preserve intended hysteresis and correct this in the helper port.
- CPolicer uses datetime.timedelta.seconds, losing subsecond resolution and wrapping whole days. Ordinary Go elapsed-time arithmetic can implement the intended token refill without that source behavior.

## Verification performed

AST inventory found exactly 32 class definitions; the table has one row per class at the current source line. Every direct self API call and ad helper call was mapped to the SDK or identified as helper/host logic. The configuration counts above are a textual inventory of uncommented entry blocks, not a live AppDaemon configuration load.

Existing race-enabled checks were rerun for weekly/DST/legacy JSON scheduling, calendar/schedule lifecycle and reconnect, sun queries/prediction updates, event publication/non-replay, state-write ordering/cache isolation/cancellation/redirects, multi-app private state/listeners/completions, configured instance persistence, app HTTP/UX ownership, the existing SimpleTimerOff port and PageFire worker behavior. They passed against local fake services. No new app ports were executed, and no live HA service availability or device behavior was verified.
