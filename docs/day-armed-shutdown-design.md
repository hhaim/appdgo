# Day Armed Shutdown

## Existing coverage

The deployed `home-alarm-review` instance publishes `binary_sensor.appd_home_alarm_review_day_armed`. None of the 39 deployed AppDGo instances reference that sensor as an input. The existing Shutter Auto Off instance closes shutters at the end of a schedule window it opened. Event Action can match a new state of `on` and run fixed actions. This rule also needs to check the previous alarm state and the shutter state before deciding whether to notify.

## Reusable app type

`binary-state-actions` watches one configured on/off entity. The instance selects the trigger with `transition`.

| `transition` | Matching input change |
| --- | --- |
| `off_to_on` | `off` → `on` |
| `on_to_off` | `on` → `off` |
| `any` | Either direction |

On each matching transition, the app snapshots the state of the optional `notify_if` entity, submits the OFF and ON commands, and sends one notification if the snapshot matches. Both lists run for every matching transition, including both directions in `any` mode. Each list may be empty. An entity can appear in only one list.

Commands are submitted in list order, OFF first and then ON. A failure on one target does not prevent other requests. If the notification entity is unavailable, log the missing observation and continue with the commands. At startup or after reconnect, wait for a live transition between two usable `on` and `off` states.

Choose **Binary state actions** in AppDGo's **App instances → New instance**. The app dispatches groups through `homeassistant.turn_on` or `homeassistant.turn_off` and individual entities through their domain's corresponding service. It logs the target ID for unsuccessful requests. Notifications use AppDGo's Home Assistant notification service.

### Hebcal pause

`pause_for_hebcal` defaults to `true`. The automation pauses from the start of the Hebcal Shabbat or holiday period until its end. Set the option to `false` in an instance to run actions independently of Hebcal.

| Hebcal state at a matching input transition | Action |
| --- | --- |
| Active | Skip the device commands and notification |
| Inactive | Run the instance's configured actions |
| Unavailable | Skip the actions and log the missing calendar state |

When the option is enabled, declare `appdgo.HebcalEntity` as a read dependency and check `IsSaturday()` in the trigger callback. The SDK's retained calendar state supplies the active period, including after a crash or reconnect. Hebcal's start and end change whether the next input transition is eligible. Startup and calendar boundaries issue zero commands and notifications. A transition skipped during the pause is discarded.

## Day Armed Shutdown instance

The instance selects `off_to_on` for the alarm input. On arming, it requests ON for `group.shutter_r0` and OFF for the AC and light targets. It sends the notification if the shutter group was `off` (open) before the ON command.

```json
{
  "id": "day-armed-shutdown",
  "type": "binary-state-actions",
  "name": "Day Armed Shutdown",
  "config": {
    "trigger_entity": "binary_sensor.appd_home_alarm_review_day_armed",
    "transition": "off_to_on",
    "pause_for_hebcal": true,
    "turn_off_entities": [
      "input_boolean.ac1_input",
      "input_boolean.ac2_input",
      "input_boolean.base_ac_input",
      "switch.ac1",
      "climate.150633095197966_climate",
      "climate.150633095226767_climate",
      "climate.150633095740830_climate",
      "climate.151732606823085_climate",
      "group.lamps_r0",
      "group.base_light",
      "switch.neta_light"
    ],
    "turn_on_entities": ["group.shutter_r0"],
    "notify_if": {
      "entity_id": "group.shutter_r0",
      "state": "off",
      "message": "House was left with the shutters open."
    }
  }
}
```

The AC request helpers precede the AC outputs so their OFF requests are submitted first. The four `climate` targets cover the current HVAC inventory.

## Tests

The simulated Home Assistant scenarios cover all three transition modes, command order, the shutter state before commands, rejected requests, and the Hebcal pause across a runtime restart.

```sh
go test -v ./apps/binarystateactions/tests
```
