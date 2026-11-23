# HeatApp

Import the [disabled `heater_ac1` instance](examples/heater-ac1-instance.json) in App instances. Stop the legacy `heater_ac1` automation before enabling the Go instance. Replace the sample entities and schedule before enabling the instance. The example uses `switch.example_room_ac`, `input_boolean.example_room_ac_request`, `input_boolean.heat_app_enable`, and `variable.example_room_heat_index`. The indoor heat-index producer still needs to run in Home Assistant or AppDaemon.

## Tunables

The operating mode dropdown chooses the heating or cooling control logic. Set the AC itself to the same mode because HeatApp commands a power switch. Each profile has a separate cooling and heating setpoint in °C. One shared slider sets the distance from the setpoint to either threshold.

| Profile | Cool setpoint | Cool thresholds | Heat setpoint | Heat thresholds |
| --- | ---: | ---: | ---: | ---: |
| A | 27.0 | 26.5–27.5 | 23.0 | 22.5–23.5 |
| B | 25.0 | 24.5–25.5 | 23.0 | 22.5–23.5 |
| C | 25.1 | 24.6–25.6 | 23.0 | 22.5–23.5 |

These thresholds use the default ±0.5 °C. Cooling starts above the upper threshold and stops below the lower threshold. Heating starts below the lower threshold and stops above the upper threshold. At a threshold or inside the band, the current demand holds. Changing the operating mode evaluates a new start condition. Saving tunables applies them on the next state or schedule event or within the five-second check interval during an active request.

## Control

- At startup or reconnect, an already-ON switch is preserved when there is no eligible request. HeatApp evaluates a restored manual ON or a known active schedule with the current inputs and adopts existing ON demand inside the band. Initialization waits for usable HA dependencies.
- A schedule window selects its configured profile. The manual helper selects the default profile outside a window. A live enable OFF requests an immediate shutdown. A live enable ON reevaluates any current request.
- Manual OFF or a direct switch OFF while HeatApp is demanding ON pauses the current run. A fresh manual ON, a new schedule window, or cycling enable to ON can start it again. A schedule end requests OFF and clears the manual helper.
- An unusable indoor reading, or a reading that is nonnumeric, nonfinite or nonpositive, suppresses ON and requests OFF for an active run. The legacy heat-index variable can initially contain zero. A usable switch observation is required for a command. Requests are checked against the observed state and retried after five seconds, up to three attempts in total.

The example keeps all three `d: 0` Hebcal templates, including the one-second gap from A to C. A fresh `hebcal.event` `pre` is required to reconstruct dated windows after a restart or reconnect. Edit calendar templates in the Profile schedule controls. [Shared schedule behavior](schedule-sdk.md#hebcal-event-templates)
