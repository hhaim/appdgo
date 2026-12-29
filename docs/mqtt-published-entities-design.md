# AppDGo-owned Home Assistant entities

Apps declare and own native Home Assistant entities in AppDGo. MQTT discovery creates the entity in Home Assistant automatically, replacing the need to add a `variable.<key>` helper there. Home Assistant records the published state through Recorder and delivers the normal entity update to other AppDGo apps. [Home Assistant MQTT discovery](https://www.home-assistant.io/integrations/mqtt/#mqtt-discovery) · [Recorder](https://www.home-assistant.io/integrations/recorder/)

## Notification path

```mermaid
flowchart LR
    A[AppDGo app 1] -->|Set state or attribute| W[AppDGo MQTT worker]
    W -->|Discovery and batched updates| M[MQTT broker]
    M --> H[Home Assistant entity]
    H --> R[Recorder]
    H -->|WebSocket state update| C[AppDGo state cache]
    C -->|Existing ListenState callback| B[AppDGo app 2]
```

App 2 declares the entity's HA ID as a read dependency, reads its initial state with `GetState` and registers `ListenState` for changes. Use `Attribute: "all"` to receive attribute-only changes. The path is the same whether both apps share a process or run in separate AppDGo deployments. [AppDGo SDK](sdk-api-reference.md)

## Defining and updating an entity

Add `PublishedEntities` to `AppSpec`. Each declaration has an app-local key, an HA MQTT component and a display name. A `Discovery` map carries component-specific fields, such as `device_class` for a binary sensor or `source_type` for a tracker. AppDGo generates the stable discovery identity and manages MQTT topics. Each entity has one state value and an initially empty JSON attributes map. `SetPublishedState` changes the state, `SetPublishedAttribute` sets one key, and `DeletePublishedAttribute` removes one key.

### Entity names

The default requested HA ID is `<domain>.appd_<app_instance>_<key>`. Use the stable AppDGo instance ID, converting hyphens to underscores for the HA name, and a lowercase app-local key with underscores. `EntityID` can explicitly request a different ID in the same domain. AppDGo checks for duplicate requested IDs within a deployment. Consumers use the actual registered HA ID because Home Assistant may add a suffix for a collision or keep a renamed ID. [Home Assistant entity naming](https://www.home-assistant.io/integrations/mqtt/#naming-of-mqtt-entities)

| Component | App instance | Key | Default HA entity ID |
| --- | --- | --- | --- |
| `sensor` | `heat` | `index_neta` | `sensor.appd_heat_index_neta` |
| `binary_sensor` | `alarm` | `home_state` | `binary_sensor.appd_alarm_home_state` |
| `switch` | `alarm` | `xxx` | `switch.appd_alarm_xxx` |
| `device_tracker` | `appy` | `xxx` | `device_tracker.appd_appy_xxx` |

### Supported components

| Component | Native behavior |
| --- | --- |
| `binary_sensor` | The app publishes `on` or `off`, plus attributes when needed. [MQTT binary sensor](https://www.home-assistant.io/integrations/binary_sensor.mqtt/) |
| `device_tracker` | The app publishes `home`, `not_home` or a named zone. [MQTT device tracker](https://www.home-assistant.io/integrations/device_tracker.mqtt/) |
| `switch` | The app publishes `on` or `off`. HA commands arrive on the switch's MQTT command topic and are dispatched to the owning app. HA reflects the state the app publishes back. [MQTT switch](https://www.home-assistant.io/integrations/switch.mqtt/) |
| `sensor` | The app publishes a text or numeric value, with optional unit and device class in discovery. [MQTT sensor](https://www.home-assistant.io/integrations/sensor.mqtt/) |

Use the same declaration for other HA components supported by MQTT discovery. Supply their discovery fields and use `Topics` to map additional fields to app-local topic names, such as `"brightness_state_topic": "brightness"` for a light. Call `SetPublishedTopic` with the local topic name and its encoded payload. `OnCommand` receives the topic name and payload for incoming commands. AppDGo assigns the broker topic paths. [Supported MQTT integrations](https://www.home-assistant.io/integrations/mqtt/#mqtt-discovery)

## Example · Heat Index Neta

The test publisher `heat` declares a native sensor that can take the place of `variable.heat_index_neta`. The default name derives from instance `heat` and key `index_neta`. `Name` supplies the friendly name, and discovery defines the Celsius unit. [Home Assistant MQTT sensor](https://www.home-assistant.io/integrations/sensor.mqtt/) · [Temperature discovery example](https://www.home-assistant.io/integrations/mqtt/#sensors)

```go
// In the heat app's factory, include this declaration in its AppSpec.
heatSpec := appdgo.AppSpec{
    ID: "heat",
    PublishedEntities: []appdgo.PublishedEntitySpec{{
        Key:       "index_neta",
        Component: "sensor",
        Name:      "Heat Index Neta",
        Discovery: map[string]any{
            "device_class":        "temperature",
            "unit_of_measurement": "°C",
        },
    }},
}
```

The app publishes the measurement and its timestamp from the same sample callback. For a state-only change, use `SetPublishedState` by itself.

```go
c.SetPublishedState("index_neta", "26.5")
c.SetPublishedAttribute("index_neta", "sampled_at", "2026-12-29T05:43:40.629866067Z")
```

App 2 uses the HA entity ID as a read dependency. `AllowUnavailableReadDependencies` lets it start before discovery or while the publisher is offline. The listener receives state changes and updates to `sampled_at`, including a new timestamp when the temperature stays the same. [AppDGo listener API](sdk-api-reference.md#3-entity-change-callbacks)

```go
const heatIndexNeta = "sensor.appd_heat_index_neta"

consumerSpec := appdgo.AppSpec{
    ID:                               "app2",
    ReadDependencies:                 []string{heatIndexNeta},
    AllowUnavailableReadDependencies: []string{heatIndexNeta},
    Initialize: func(c *appdgo.AppContext) error {
        if state, err := c.GetState(heatIndexNeta); err == nil && state.Usable {
            c.Log("Initial Heat Index Neta=%s", state.Value)
        }
        _, err := c.ListenState(appdgo.StateSpec{
            Entity:    heatIndexNeta,
            Attribute: "all",
        }, func(c *appdgo.AppContext, change appdgo.StateChange) {
            if change.New.Usable {
                c.Log("Heat Index Neta=%s sampled_at=%v",
                    change.New.Value, change.New.Attributes["sampled_at"])
            }
        })
        return err
    },
}
```

## MQTT settings

Add **Settings → MQTT** with broker host and port, TLS, username, a write-only password and the HA discovery prefix. Save the profile to SQLite and show connection status. Use the same broker as the HA MQTT integration. `dns_monitor` already uses this settings and publisher pattern for its trackers. [dns_monitor settings](../../dns_monitor/docs/ha-presence-setup.md) · [dns_monitor publisher](../../dns_monitor/internal/presence/publisher.go)

## Async worker and batching

1. **Accept locally.** Each SDK call updates the desired state or attributes in the AppDGo main loop and returns without waiting for MQTT.
2. **Open a two-second window.** The first pending change arms one timer on the main loop's existing supervisor timer wheel. Further writes merge into the desired state and leave that deadline in place.
3. **Flush in the background.** When the timer fires, the main loop sends an immutable snapshot to the MQTT worker. A newer batch replaces an unread one if the worker is busy. The worker publishes the changed state and attributes. Recorder and app listeners see the values HA receives from the flush.
4. **Recover with current state.** If the broker is offline, keep the latest desired snapshot per entity. On reconnect, resend retained discovery and the current snapshot. Publish availability so HA can mark an output unavailable when its publisher goes offline. [Home Assistant MQTT availability](https://www.home-assistant.io/integrations/mqtt/#discovery-messages-and-availability)

For example, if the `heat` app sets `26.1` and then supplies a `26.5` sample and its `sampled_at` timestamp within the same window, the worker sends `26.5` and its timestamp at the flush.

## End-to-end test

Use a disposable Home Assistant instance with MQTT and Recorder enabled and a broker reachable by both HA and the test. Put a valid HA token in a private file. The test uses two test-only apps. It publishes all four example component types, checks the Heat Index batch through App 2's `ListenState` and Recorder, and sends a switch command through HA.

```sh
APPDGO_TEST_MQTT_HASS_URL=http://127.0.0.1:8123 \
APPDGO_TEST_MQTT_HASS_TOKEN_FILE=/path/to/private-test-token \
APPDGO_TEST_MQTT_BROKER=127.0.0.1:1883 \
go test -v . -run '^TestMQTTHeatIndexThroughHomeAssistant$' -count=1
```
