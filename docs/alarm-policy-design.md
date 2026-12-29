# Home alarm policy design

The alarm uses presence, PIR activity, and the night window to arm. Each armed mode has disarm rule trees and zone paths that select alert levels. The AppDGo JSON configuration has four sections, `zones`, `timers`, `levels`, and `policy`.

## Dashboard example

This example uses simulated data. The alarm is armed in Day mode and shows an L3 countdown, the trigger path, and recent activity by zone.

![Alarm dashboard showing an L3 countdown, the trigger path, and zone activity](screenshots/alarm-dashboard.png)

## Home Assistant inputs

| Zone | Area | PIR count |
| --- | --- | --- |
| `z1` | Exterior zone 1 | 3 |
| `z2` | Exterior zone 2 | 1 |
| `z3` | Exterior zone 3 | 1 |
| `z4` | Interior zone 4 | 2 |
| `z5` | Interior zone 5 | 3 |

- **Household presence** comes from a configured aggregate tracker and drives the Day presence rules.
- **Individual presence** comes from configured resident trackers and provides attribution for departures and arrivals.
- **Shabbat** uses `hebcal.hebcal`. With `Sabath_aware` enabled, pause automatic arming, disarming, and new alarms during Shabbat.
- **Manual masks** use configured Home Assistant buttons or binary controls. The example uses 1-hour and 7-hour masks. AppDGo treats a configured `input_boolean` as a momentary control and turns it off after three seconds if it is still on. An already-on helper at startup or after recovery also clears after three seconds. Only a fresh off-to-on edge applies the mask. Clearing the helper leaves the mask expiry in SQLite intact.
- **Checkpoint** stores the manual mask expiry and open PageFire incident ID in AppDGo SQLite, keyed by instance ID.
- **Test outputs** can use `input_boolean` helpers. The alarm requests and verifies OFF during startup for those helpers as it does for the bell and siren.

Each zone can set `sensor_names` as a map from its PIR entity IDs to short display names. The dashboard uses these names in zone tooltips and issue history, with the Home Assistant friendly name or entity ID as a fallback.

The dashboard shares one time range for the zone tracks and the alarm-state track. The alarm-state track shows Day and Night arming, disarmed intervals, manual masks in amber, and gaps in observations. **Recent alarm events** shows the latest 20 arm, disarm, mask and L1–L3 events, newest first. Three rows fit in the scrollable table at a time. History captures policy decisions even when notification switches are off. Alarm events, PIR zone transitions and presence changes request a SQLite history checkpoint as they occur. The snapshot includes up to six hours of household and individual tracker states and up to 24 hours of PIR zone history, subject to the history storage limits. A restart restores the latest committed history.

## Alarm state machine

This diagram covers the single-mode configuration. The `policy.overnight_entry` setting enables the parallel overnight policy described below.

```mermaid
stateDiagram-v2
    state Startup <<choice>>
    state "Disarmed (masked)" as Masked
    [*] --> Startup
    Startup --> Disarmed: Begin fresh qualification
    Startup --> Masked: Restore unexpired mask
    Disarmed --> Armed_day: Outside night window, away and clear for 30 min
    Disarmed --> Armed_night: Inside night window, clear for 30 min
    Armed_day --> Disarmed: Automatic disarm tree matches (default is household arrival)
    Armed_night --> Disarmed: Automatic disarm tree matches (default is night window close)
    Disarmed --> Masked: Mask applied
    Armed_day --> Masked: Mask applied
    Armed_night --> Masked: Mask applied
    Masked --> Disarmed: Mask expires, begin fresh qualification
```

- **Day.** The household must be confirmed `not_home` and all ten PIRs must be clear for 30 continuous minutes. The two periods can run in parallel. An armed Day alarm can carry across midnight until a Day disarm rule matches.
- **Night.** All ten PIRs must be clear for 30 continuous minutes, and the daily night window must be open. The default window is **00:00–06:00 Israel time**. Night arming does not require a presence change.
- **Qualification.** Start fresh after a disarm, on unmasked startup, and at mask expiry. An unavailable PIR breaks the all-clear period. When `Sabath_aware` pauses automation, the automatic arrows in the chart are disabled.

### Disarm rule trees

Configure an ordered list of `disarm_trees` under each armed mode. Each tree has a `reason` for the audit log and PageFire message and a `when` expression. An `event` leaf matches a confirmed event, such as `household_arrived` for `not_home → home` or `night_window_closed` at the end of the window. A `state` leaf checks a current condition such as `night_window_open`. An `all` group requires every child to match and an `any` group requires at least one child to match. Every branch that can match must include an event leaf. The first matching tree for the active mode disarms once and supplies the reason, even when multiple trees match.

The defaults are household arrival in Day and window close in Night. Applying either manual mask takes priority over the automatic trees and keeps the alarm disarmed until the mask expires. The usual exit actions apply to either route, including cancelling a pending escalation and clearing an open incident.

For example, a second Night tree could allow a confirmed arrival to disarm during the night window. Add this tree after the default window-close tree to enable that behavior.

```json
{
  "reason": "Household arrived during the night window",
  "when": {
    "all": [
      { "event": "household_arrived" },
      { "state": "night_window_open" }
    ]
  }
}
```

### Notification controls

The dashboard offers five live switches. **L1**, **L2**, and **L3** control alert notifications. **Telegram** and **PageFire** are shared destinations for enabled levels and for Day and Night arming and disarming. A mask applied while armed counts as a disarm. The alarm includes the transition time, armed mode, and reason in each mode message.

**Test Telegram** and **Test PageFire** each send one labeled test message while the alarm is disarmed, including while masked. These actions work independently of the switches. Telegram uses the Home Assistant `notify.send_message` action with `policy.telegram_notify_entity`. The alarm renders format-sensitive punctuation as literal text for the notifier's configured Markdown mode. The Telegram test includes a sample arm message. PageFire uses the AppDGo PageFire settings. The dashboard reports Home Assistant acknowledgement or PageFire ingestion acceptance.

**Test Image** sends one PageFire test alert with the newest saved Frigate `person` snapshot from the last 24 hours across all cameras. Use it while the alarm is disarmed to check that Frigate lookup and JPEG delivery work. If the worker cannot find or retrieve a snapshot, the dashboard shows the error.

Save `config.notifications` to set the initial switches for an instance. A notification test can start with all five off.

```yaml
notifications:
  l1: false
  l2: false
  l3: false
  telegram: false
  pagefire: false
```

Older configurations without `notifications` retain their existing defaults, including `policy.pagefire_on_state_change`. The first dashboard save takes over routing and applies both destinations to mode changes. Notification controls govern delivery. L3 still runs its configured bell and siren sequence, and PageFire incidents already opened still close using their original incident ID.

**L2 motion alerts and confirmed L3 incidents** share the SDK's Frigate snapshot worker. Set the Frigate base URL under **Settings → Frigate** and enable the desired alarm notification destinations. The worker sends each saved `person` snapshot from all Frigate cameras in the preceding ten minutes. Each alert runs its own lookup, so a photo can accompany both L2 and L3. Enable the Pushover plugin in PageFire for iPhone delivery and configure a bot token and chat ID in Frigate settings for direct Telegram photos. PageFire sends one JPEG per notification. L3 opens one emergency incident, and any additional photographs are ordinary info notifications. Alarm decisions and output changes proceed while the worker looks up and delivers photos.

| Transition | Default reason | Resident to report |
| --- | --- | --- |
| `Disarmed → Armed_day` | Household away and PIRs clear | Last resident to leave, if confirmed for the current away period |
| `Disarmed → Armed_night` | Night window open and PIRs clear | Last resident to leave, if the household is currently away and the departure is confirmed |
| `Armed_day → Disarmed` | Confirmed household arrival | First resident to return, if confirmed for that arrival |
| `Armed_night → Disarmed` | Night window closed | None for scheduled disarming |
| Either armed mode → masked | Manual mask applied | None for a mask |

For either arming mode, correlate the individual `home → not_home` edge with the household departure that began the current away period. Retain that attribution through the arming delay and clear it when the household returns or its presence becomes unusable. For any disarm triggered by `household_arrived`, use the individual `not_home → home` edge associated with that household arrival. Use the resident's Home Assistant display name in the event. The household and resident edges must be observed within five seconds of each other. If the household reports arrival first and all resident trackers still report away, the alarm disarms immediately and allows up to five seconds for the matching resident edge before sending PageFire. If the trackers are unavailable, recover without a confirmed edge, or leave the order ambiguous, send the event without a resident. Notification admission or delivery does not affect the alarm transition.

### MQTT armed states

With **Settings → MQTT** enabled, the `home-alarm` instance publishes `binary_sensor.appd_alarm_day_armed` and `binary_sensor.appd_alarm_night_armed`. Each is `on` when its own policy is armed and `off` when disarmed. The two states can be `on` simultaneously. Other instance IDs use the standard `binary_sensor.appd_<instance>_day_armed` and `binary_sensor.appd_<instance>_night_armed` names.

## Day and night paths

```text
Armed_day
  z1:L1 -> (z2 | z3):L2
  default L3

Armed_night
  z5:L0 -> (z4 | z6):L0
  z_n:L0 -> z5:L0 -> (z4 | z6):L0
  z_p:L0 -> z5:L0 -> (z4 | z6):L0
  default L3
```

### Parallel path evaluation and zone masks

- Start with an empty set of active paths and masks. Evaluate each confirmed PIR rising edge against every configured starting step and every next step that an active path is waiting for. A match starts or advances that path. Other active paths keep waiting. A completed path leaves the active list, and its zone masks stay in place.
- Each matched step masks all its zones, including the alternatives in that step. If the zone was already masked when the event arrived, apply L0 to that event and still start or advance any matching paths. Otherwise apply the highest matched level once. A zone outside the mask with no matching start or next step takes the mode's configured default.
- The quiet timer starts when every configured PIR is confirmed off. Activity or unavailability on any PIR interrupts it, including a PIR in a masked zone. At expiry, clear all active paths and masks while the alarm stays armed. An open incident retains its trigger details for PageFire.
- A fresh armed session starts with empty path state. Disarming clears the current paths and masks, and startup or reconnect uses the existing fresh qualification and incident reconciliation.

### Quiet timer configuration

Set `policy.Armed_day.path_quiet_seconds` and `policy.Armed_night.path_quiet_seconds` independently. Each defaults to 1,800 seconds when omitted. The arming timers remain under `timers.away_seconds` and `timers.all_clear_seconds`. The offline replay uses `path_quiet_seconds.day` and `path_quiet_seconds.night`.

Set `timers.away_seconds` to `0` when the household tracker already delays its `not_home` report. During the day, a confirmed `not_home` qualifies immediately for the presence condition. The alarm still waits for the full `all_clear_seconds` PIR interval. Existing positive away durations keep their separate delay. The YAML replay runs the app policy directly. The legacy JSON replay uses `away_seconds` when provided and otherwise uses its existing `qualification_seconds` for both intervals.

```yaml
policy:
  Armed_day:
    path_quiet_seconds: 1800
  Armed_night:
    path_quiet_seconds: 1800
```

### Night example with two active paths

| Event | Level | Active paths and masks |
| --- | --- | --- |
| `z5` fires | L0 | The route from `z5` waits for `z4` or `z6`. Mask `z5`. |
| `z_n` fires | L0 | The route from `z5` keeps waiting. The route from `z_n` starts and waits for `z5`. Mask `z_n`. |
| `z5` fires again | L0 | The two routes are now both waiting for `z4` or `z6`. |
| `z4` fires | L0 | Both routes finish. Mask `z4` and `z6`. |
| `z6` fires | L0 | The completed step already masked `z6`. The all-clear timer waits for all PIRs to turn off. |
| All PIRs stay off for 30 minutes | — | Clear every path position and mask. The next motion is evaluated against the configured starts. |

During armed monitoring, a monitored `z8` outside all starts, next steps, and masks takes the default L3.

### Day example with masked returns

For `z1 → z2 → z1 → z3`, the levels are **L1 → L2 → L0 → L0**. The first `z1` and `z2` each send their configured PageFire info event. Matching `z2` also masks `z3`. A subsequent `z4` takes L3, and a confirmed household arrival can cancel escalation under the Day disarm rule.

## Alert levels

`unexpected_motion_min_sensors` sets how many distinct PIR entities must report a fresh `off → on` edge before an unexpected path applies its default alert level. It defaults to `1`, which applies the fallback immediately. At a higher threshold the first unexpected PIR starts a fixed `timers.unexpected_motion_window_seconds` window, which defaults to 30 seconds. Distinct PIRs in the same armed policy count even when they share a zone. Repeats from the same entity count once, and expiry clears the pending count. A configured path keeps its assigned level. For a confirmed L3 fallback, the silent delay starts when the threshold is met.

| Level | Behavior |
| --- | --- |
| **L0** | Quiet monitoring. |
| **L1** | Standalone PageFire info notification at low severity. |
| **L2** | Standalone PageFire notification at mid severity. |
| **L3** | Wait silently for the configured delay, then ring the bell for the configured duration. If still armed, open one high-severity PageFire incident and run the siren for at most 60 seconds. |

Define L1–L3 in JSON. L3 uses two independent durations in seconds, `delay_seconds` and `bell_seconds`. Disarming or pressing a mask during the delay or bell cancels escalation. After escalation, clearing the alarm stops the siren and sends PageFire `stop` under the same incident key once the siren is confirmed OFF. The siren timeout leaves the incident open for clearing. PageFire messages include the timestamped zone path and the reason for the alert or clear.

## Startup and debugging

On startup or Home Assistant reconnect, the app loads its SQLite checkpoint, restores any unexpired mask, requests OFF for a bell or siren that needs it, and starts a fresh qualification. The app holds arming until it has a usable checkpoint and both outputs are confirmed OFF. A recovered incident is cleared through PageFire after the siren is confirmed OFF. A failed clear keeps the checkpoint and is retried with the same event ID. The app requests siren OFF at the configured cutoff, with verification and bounded retries. If Home Assistant is disconnected, output control resumes when it reconnects.

When a legacy `policy.state_entity` is configured, first startup waits for that helper to be readable before migrating its value. Omit the field for a new instance. SQLite takes precedence once the record exists. The app commits a new PageFire incident ID before sending the opening event and clears it after PageFire acknowledges closure. The live dashboard shows each active path and its next zones, the latest decision, the current timer, and recent zone changes. App logs record transitions, masks, path decisions, output requests and confirmations, and notification acknowledgements. Per-instance counters are available in AppDGo and through `/metrics`.

## JSON import

Import the [disabled example instance](examples/alarm-instance.json) through **Apps → Import instance**. Replace its synthetic entity IDs with your PIRs, trackers, mask controls, and outputs. Enable the instance when those entities are ready. Structural edits apply on restart and the five notification switches apply live. The night window follows AppDGo's configured timezone (`Asia/Jerusalem` here). The `config` body is shown below.

```json
{
  "zones": {
    "z1": {
      "name": "Exterior zone 1",
      "location": "out",
      "pirs": [
        "binary_sensor.alarm_example_z1_1",
        "binary_sensor.alarm_example_z1_2",
        "binary_sensor.alarm_example_z1_3"
      ]
    },
    "z2": {
      "name": "Exterior zone 2",
      "location": "out",
      "pirs": ["binary_sensor.alarm_example_z2_1"]
    },
    "z3": {
      "name": "Exterior zone 3",
      "location": "out",
      "pirs": ["binary_sensor.alarm_example_z3_1"]
    },
    "z4": {
      "name": "Interior zone 4",
      "location": "in",
      "pirs": [
        "binary_sensor.alarm_example_z4_1",
        "binary_sensor.alarm_example_z4_2"
      ]
    },
    "z5": {
      "name": "Interior zone 5",
      "location": "in",
      "pirs": [
        "binary_sensor.alarm_example_z5_1",
        "binary_sensor.alarm_example_z5_2",
        "binary_sensor.alarm_example_z5_3"
      ]
    }
  },
  "timers": {
    "away_seconds": 1800,
    "all_clear_seconds": 1800,
    "delay_seconds": 30,
    "bell_seconds": 60,
    "siren_limit_seconds": 60,
    "mask_1h_seconds": 3600,
    "mask_7h_seconds": 25200
  },
  "levels": {
    "L0": {},
    "L1": { "pagefire": { "kind": "info", "severity": "low" } },
    "L2": { "pagefire": { "kind": "info", "severity": "mid" } },
    "L3": {
      "delay_timer": "delay_seconds",
      "bell_timer": "bell_seconds",
      "on_bell_expiry": {
        "pagefire": { "kind": "incident", "severity": "high" },
        "siren_timer": "siren_limit_seconds"
      }
    }
  },
  "policy": {
    "Sabath_aware": true,
    "pagefire_on_state_change": true,
    "household": "device_tracker.alarm_example_household",
    "people": [
      "device_tracker.alarm_example_resident_1",
      "device_tracker.alarm_example_resident_2"
    ],
    "shabbat": "hebcal.hebcal",
    "masks": [
      { "entity": "input_button.alarm_example_mask_1h", "duration_timer": "mask_1h_seconds" },
      { "entity": "input_button.alarm_example_mask_7h", "duration_timer": "mask_7h_seconds" }
    ],
    "outputs": { "bell": "switch.alarm_example_bell", "siren": "switch.alarm_example_siren" },
    "Armed_day": {
      "disarm_trees": [
        { "reason": "Household arrived", "when": { "event": "household_arrived" } }
      ],
      "paths": [
        [
          { "zones": ["z1"], "level": "L1" },
          { "zones": ["z2", "z3"], "level": "L2" }
        ]
      ],
      "default_level": "L3"
    },
    "Armed_night": {
      "start_time": "00:00",
      "stop_time": "06:00",
      "disarm_trees": [
        { "reason": "Night window closed", "when": { "event": "night_window_closed" } }
      ],
      "paths": [
        [
          { "zones": ["z5"], "level": "L0" },
          { "zones": ["z4"], "level": "L0" },
          { "zones": ["z5"], "level": "L0" }
        ]
      ],
      "default_level": "L3"
    }
  }
}
```

## Parallel overnight arrival policy

Set `policy.overnight_entry.path` to the two exterior zones and `policy.overnight_entry.window_seconds` to the confirmation window to enable the parallel policy. The home alarm uses `[z1, z2]` and 300 seconds. During the night window, Day and Night qualify and arm independently after 30 continuous minutes of quiet, including when residents are already home. Day evaluates exterior motion and Night evaluates interior motion with its existing path rules. At the end of the Night window, Night follows its disarm rules and a confirmed home household clears the overnight Day protection.

A completed `z1 → z2` path starts a five-minute arrival window. A confirmed `not_home → home` transition from an individual resident tracker in that window disarms both policies and clears the entry match. The household tracker may stay `home` throughout. An arrival without a matching path or after the window expires leaves the current alarm state in effect.

Unexpected Night motion starts L3 with the configured silent delay. A confirmed entry cancels the delay or stops an escalation whose outputs have already started. With no confirmed entry, Night continues through the normal L3 deadlines. Both policies start a fresh quiet qualification after disarming and may rearm after 30 continuous minutes with all PIRs clear while the night window is open.

The dashboard shows both armed states and their histories on the same axis as household presence and the PIR tracks. Top-of-dashboard resident initials use `policy.person_names` where configured, with the Home Assistant friendly name as fallback. Each presence interval shows the observed full roster in its tooltip.

| Time | Daniel replay event | Day | Night |
| --- | --- | --- | --- |
| 00:04:20 | `z1 → z2` completes | Armed | Armed |
| 00:04:40 | Unexpected `z6` starts the 30-second silent delay | Armed | Armed, L3 pending |
| 00:05:00 | Daniel joins Wi-Fi. Both policies disarm and cancel L3 | Disarmed | Disarmed |
| 00:05:20 | All PIRs clear | Disarmed | Disarmed |
| 00:35:20 | The fresh 30-minute quiet period completes | Armed | Armed |

This example uses a one-PIR threshold. With the home's two-PIR threshold, the unexpected `z6` edge starts the confirmation window. A second distinct Night PIR must confirm it before L3 starts.

## Replay

Replay timestamped PIR, Hebcal, household, and resident samples from VictoriaMetrics in ascending order. The offline replay reports each arm or disarm with the household tracker edge, resident tracker coverage, and the last observed departure or first observed return when available. [The Go replay report tool](../work/alarm-replay/mode_transitions.py) adds the same evidence alongside the name PageFire reported. It labels incomplete matches as observed candidates. Tracker states describe the devices' reports. Someone whose phone is disconnected or powered down may still be home, and PIR motion gives no resident identity.

Pass the AppDGo instance manifest to run this checkout’s alarm policy against a local simulated Home Assistant. The replay writes Day and Night states, presence, zones, alert decisions, simulated outputs, and the per-policy PIR confirmation counts. The HTML report shows pending counts and the number of PIRs that confirmed a fallback. Include earlier samples to establish the input state and qualify the alarm before the requested window.

```sh
python3 work/alarm-replay/replay.py \
  --instance-yaml examples/apps/appdgo-instances.yaml --instance-id home-alarm-review \
  --csv input.csv --start 2026-12-09T00:00:00+02:00 --end 2026-12-09T00:36:00+02:00 \
  --events replay.jsonl --html replay.html
```
