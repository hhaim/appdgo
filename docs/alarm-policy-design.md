# Home alarm policy design

The alarm uses fixed rules to arm and disarm, and a zone path for each armed mode to select the alert level. The readable path policy converts to JSON for AppDGo import. The four instance configuration sections are `zones`, `timers`, `levels`, and `policy`.

## Home Assistant inputs

| Zone | Location | Entities |
| --- | --- | --- |
| `z1` | Outside, driveway, front door, and garage | `binary_sensor.driveway_person_occupancy`, `binary_sensor.front_door_person_occupancy`, `binary_sensor.garage_person_occupancy` |
| `z2` | Outside, backyard | `binary_sensor.backyard_person_occupancy` |
| `z3` | Outside, solar area | `binary_sensor.solar_person_occupancy` |
| `z4` | Inside, downstairs door and base | `binary_sensor.motion_sensor_158d000ab710b1`, `binary_sensor.motion_sensor_158d000ab71195` |
| `z5` | Inside, upstairs | `binary_sensor.motion_sensor_158d0002b7d400`, `binary_sensor.motion_sensor_158d0002b75423`, `binary_sensor.motion_sensor_158d0002c7165a` |

- **Household presence** comes from `device_tracker.person_household`.
- **Presence for diagnostics** comes from `device_tracker.person_hhaim`, `device_tracker.person_rivi`, `device_tracker.person_neta`, `device_tracker.person_daniel`, and `device_tracker.person_nitay`.
- **Shabbat** uses `hebcal.hebcal`. With `Sabath_aware` enabled, pause automatic arming, disarming, and new alarms during Shabbat.
- **Manual masks** are planned for 1 hour and 7 hours. The bell, siren, and mask entity IDs are still to be assigned.

## Arming and disarming

- **Day.** Arm when the household has been confirmed `not_home` for 30 continuous minutes and all ten PIRs have been clear for 30 continuous minutes. The two periods can run in parallel. A confirmed `not_home → home` transition disarms. An armed Day alarm can carry across midnight.
- **Night.** Arm after all ten PIRs have been clear for 30 continuous minutes and the daily night window is open. The default window is **00:00–06:00 Israel time**. The Night mode disarms at the end of its window.
- **Startup and masks.** Either mask temporarily disarms. Restore any unexpired mask on restart. When the app starts unmasked or a mask expires, begin a fresh qualification using confirmed inputs and the current time window. An unavailable PIR breaks the all-clear period.

## Day and night paths

```text
Armed_day
  z1:L1 -> (z2 | z3):L2
  default L3

Armed_night
  z5:L0 -> z4:L0 -> z5:L0
  default L3
```

A repeat in the current zone holds the current path step. Thirty minutes with all PIRs clear resets the path. A valid night trip stays armed at L0. During Day, `z1 → z4` takes the L3 default, and a confirmed arrival can cancel it before escalation.

## Alert levels

| Level | Behavior |
| --- | --- |
| **L0** | Quiet monitoring. |
| **L1** | Standalone PageFire info notification at low severity. |
| **L2** | Standalone PageFire notification at mid severity. |
| **L3** | Wait silently for the configured delay, then ring the bell for the configured duration. If still armed, open one high-severity PageFire incident and run the siren for at most 60 seconds. |

Define L1–L3 in JSON. L3 has two independent tunables in seconds, `delay_seconds` and `bell_seconds`. Disarming or pressing a mask during the delay or bell cancels escalation. After escalation, clearing the alarm stops the siren and sends PageFire `stop` under the same incident key once the siren is confirmed OFF. The siren timeout leaves the incident open for clearing. PageFire messages include the timestamped zone path and the reason for the alert or clear.

## Example input JSON

This is the proposed `config` body for an AppDGo alarm instance. The 30-second delay and 60-second bell are example settings. Replace `null` with the assigned Home Assistant entity IDs before enabling the alarm. The night window uses AppDGo's `Asia/Jerusalem` timezone.

```json
{
  "zones": {
    "z1": {
      "name": "Driveway, front door, and garage",
      "location": "out",
      "pirs": [
        "binary_sensor.driveway_person_occupancy",
        "binary_sensor.front_door_person_occupancy",
        "binary_sensor.garage_person_occupancy"
      ]
    },
    "z2": {
      "name": "Backyard",
      "location": "out",
      "pirs": ["binary_sensor.backyard_person_occupancy"]
    },
    "z3": {
      "name": "Solar area",
      "location": "out",
      "pirs": ["binary_sensor.solar_person_occupancy"]
    },
    "z4": {
      "name": "Downstairs door and base",
      "location": "in",
      "pirs": [
        "binary_sensor.motion_sensor_158d000ab710b1",
        "binary_sensor.motion_sensor_158d000ab71195"
      ]
    },
    "z5": {
      "name": "Upstairs",
      "location": "in",
      "pirs": [
        "binary_sensor.motion_sensor_158d0002b7d400",
        "binary_sensor.motion_sensor_158d0002b75423",
        "binary_sensor.motion_sensor_158d0002c7165a"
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
    "household": "device_tracker.person_household",
    "people": [
      "device_tracker.person_hhaim",
      "device_tracker.person_rivi",
      "device_tracker.person_neta",
      "device_tracker.person_daniel",
      "device_tracker.person_nitay"
    ],
    "shabbat": "hebcal.hebcal",
    "masks": [
      { "entity": null, "duration_timer": "mask_1h_seconds" },
      { "entity": null, "duration_timer": "mask_7h_seconds" }
    ],
    "outputs": { "bell": null, "siren": null },
    "Armed_day": {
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

## Replay

Rerun the offline Python replay once Home Assistant Recorder has accumulated household and person history. Merge it with VictoriaMetrics PIR and Hebcal samples in ascending timestamp order. Count L1, L2, L3, and PageFire starts by armed mode, using the separate delay and bell durations.
