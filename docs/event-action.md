# Event action

`event-action` runs fixed Home Assistant service actions from a named event or an entity state change. Changes to the trigger, rules, or actions require an app restart.

- With `trigger: event` (the default), the app filters `event_type` by `data.entity_id` and matches the configured `match_field`. With no match field, configure a single `*` rule.
- With `trigger: state`, the app watches `entity_id` and matches its new usable, nonempty state. Omit `event_type` and `match_field`. Initial state and attribute-only changes do not trigger actions.

Exact values take priority over a `*` fallback. Actions run in order and can include a target entity, service data, or delay/repeat timing. Another matching trigger cancels the current sequence and starts its own.

Service requests are asynchronous. The repeat interval controls spacing between requests; it does not wait for a service acknowledgement or observed device state. Admission failures and unsuccessful HA results are logged and counted.

## Converted Xiaomi button handlers

The examples use sample Home Assistant entity IDs and a sample gateway MAC address. Replace those values with your own before enabling either instance.

- [Doorbell button](examples/doorbell-button-instance.json): notify, play Xiaomi ringtone 10, toggle the gateway light eleven times one second apart, then turn it off.
- [Room 0 button](examples/room0-button-instance.json): single toggles shutters, double toggles lamps, and long press turns both groups off.

Use the examples as two instances of the same generic app type. Changing their configuration takes an app restart.

## Converted state button handlers

You can use a state trigger with button sensors that publish click types as states. For example, map single and double clicks to a room light and an AC helper.
