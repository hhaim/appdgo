# Shutter auto off

The `shutter-auto-off` app converts the legacy `shutter_auto_off` instance. The example controls `group.example_room_shutters` through Home Assistant's `homeassistant.turn_on/off` services and reads `input_boolean.example_shutter_schedule_enabled` as its schedule-boundary gate.

The legacy schedule uses day `0`, which means a Hebcal event template rather than an every-day weekly schedule. The example opens from 00:00 to 07:00 during the configured Shabbat/Hebcal event window. The Go schedule listens for `hebcal.event` and expands those windows. As with the legacy app, event history is not replayed after startup. Schedule rules are restricted to day `0` so a weekly/daily interpretation cannot be saved accidentally.

## State transitions

| Event | Decision | Result |
| --- | --- | --- |
| App initialization or HA reconnect | Do not reconcile the current window or command the group. | `waiting` |
| Schedule starts; enable helper is off | Skip opening. | `active_unowned` |
| Schedule starts; enable helper is on and group is on | Treat the already-open group as a presence signal; leave it open at schedule end. | `active_unowned` |
| Schedule starts; enable helper is on and group is off | Request ON and remember app ownership. | `active_owned` |
| Schedule starts; either input is unusable | Skip the action. | No command |
| Schedule ends; phase is `active_owned` and group is on | Request OFF. | `waiting` |
| Schedule ends; enable helper is off or unusable | Do not request OFF. | `waiting` |
| Schedule ends; no app-owned opening or group already off | Do not request OFF. | `waiting` |
| Schedule ends; group is unusable | Do not command it. Ownership is cleared with the ended window. | `waiting` |

The enable helper is sampled at both schedule boundaries. Changing it mid-window does not immediately control the shutters. Group service completion is logged separately from observed group state; the app does not treat an accepted command as proof that the shutters moved. The configured day `0` rule is event-based, so it does not run every day; it is expanded from the configured Hebcal event period for Shabbat.

The schedule editor is the app's meaningful tunable. Entity connections and schedule changes require restart because they change read dependencies or schedule registrations. No timing or threshold knob was added because the legacy behavior has none.

Three per-instance counters track ON requests, OFF requests, and actions skipped because the helper or group state was unusable or the app was disabled.
