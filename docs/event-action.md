# Event action

`event-action` replaces small AppDaemon event handlers that filter an event and call one or more fixed Home Assistant services. The event type, entity ID, match field, rules, and actions are instance configuration with `apply: restart`; none are tunables.

The app filters `event_type` subscriptions again by `data.entity_id`. A rule can match an exact string in a configured event-data field, or `*` as a fallback; exact values take priority. If `match_field` is empty, configure one `*` rule. Actions run in order. Each action can provide a service domain/name, optional target entity and service data, and optional delay/repeat timing. If another matching event arrives during a sequence, the app cancels the old sequence and starts the new one.

Service requests are asynchronous. The repeat interval controls spacing between requests; it does not wait for a service acknowledgement or observed device state. Admission failures and unsuccessful HA results are logged and counted.

## Converted Xiaomi button handlers

The examples preserve the active `apps.yaml` event/entity IDs and behavior:

- [Doorbell button](examples/doorbell-button-instance.json): notify, play Xiaomi ringtone 10, toggle the gateway light eleven times one second apart, then turn it off.
- [Room 0 button](examples/room0-button-instance.json): single toggles shutters, double toggles lamps, and long press turns both groups off.

Use the examples as two instances of the same generic app type. Changing their configuration takes an app restart.
