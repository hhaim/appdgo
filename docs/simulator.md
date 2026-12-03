# Simulated home

Run the standalone HASS simulator and AppDGo together:

```sh
./b run_sim
```

- AppDGo: [http://127.0.0.1:8081](http://127.0.0.1:8081)
- Simulator: [http://127.0.0.1:8124](http://127.0.0.1:8124)

The command builds both images, starts both services, and waits for process health. AppDGo displays **Simulation** in its header with an **Open simulator** link; its normal connection badge reports live HA readiness. The simulator has an **Open AppDGo** link.

`./b kill_sim` stops the simulation containers and preserves their volumes. `./b status_sim`, `./b logs_sim`, and `./b build_sim` inspect, follow logs, and build the simulation. The usual `./b run` / `./b kill` commands operate on the real profile independently.

## Try the UI

1. Open both UIs. The first simulation launch automatically configures the connection and watch list.
2. In the simulator, toggle **Hall motion** or **Front door**. AppDGo's Entities page receives the corresponding `on`/`off` state.
3. Edit **Living room temperature** and click **Apply state**. Change a light's brightness or open **Attributes** to edit its JSON attributes. Edits remain in the form while background updates arrive; **Discard** reloads the saved value.
4. In AppDGo, turn **Kitchen light** on/off or schedule a relative turn-off. The simulator displays the observed result.
5. Turn the kitchen light off. In the simulator's **Fire an event** form, send `appdgo_activate` with `{"source":"simulator-ui"}`. The seeded **Sim event → kitchen light** app receives it and calls `light.turn_on`. Both UIs show the light on. The event log shows the custom event, service call, and state change.
6. Use **Listen to events** with `*` for all events or an exact name such as `appdgo_activate`. **Stop listening** pauses collection; **Clear** empties the displayed history. Up to 100 recent received events are retained in the browser. Fire any custom event with a JSON object payload.
7. For the seeded **Sim boiler timer**, turn the boiler on, set **Timer duration** to a whole number of minutes, then toggle **Start boiler timer** off → on. The timer app turns the boiler off at expiry. App controls and status are available under AppDGo's Apps screen.
8. **Add an entity** creates another simulated entity or replaces an existing entity's state/attributes. Add a new entity ID to AppDGo's Entities watch list or an app's inputs to observe it there.

### Load the app UX examples

The simulator seeds the instances in [`internal/simprofile/instances.yaml`](../internal/simprofile/instances.yaml) on a fresh simulation database. It covers each current app UX: event service, Simple Timer Off, Tunable Playground, Alarm, irrigation, humidity control, inverter AC, and water monitoring. The simulator also seeds the matching `demo_*` Home Assistant entities. To add these examples to an existing simulation, open **Apps → Bulk import YAML**, select that file, review it, and append the instances. The event and timer examples already exist in a fresh simulation, so bulk import skips those IDs and keeps their saved settings. The Alarm example uses its built-in sample dashboard; the other dashboards start with fake sensor readings and build their histories as the simulation runs.

## Simulate Boiler automation

Open the **Boiler** tab. In the AppDGo simulation, create a **Boiler automation** instance with the [seeded entity IDs](boiler-automation.md#existing-instance-values). It starts by requesting OFF. The separate **Sim boiler timer** demo can control the same switch, so leave its start trigger off when exercising Boiler automation.

- With Shabbat off and automatic control enabled, set the boiler temperature below the minimum and simulated solar production below the app's threshold. Expect an ON request at a later check. Raise temperature above the maximum for an OFF request.
- With the simulated output on, set temperature above 100°C to exercise the safety OFF path. Inspect **Home → Listen to events** for service requests and notifications and the Boiler tab for observed switch state.
- **Pre** publishes a separate Hebcal event. **Shabbat ON** and **Shabbat OFF** change the retained Hebcal state. **Shabbat OFF** also publishes an explicit end event if the retained state is already off, so a pre period can be cleared.

## Simulate Shabbat

The **Hebcal** card (`hebcal.hebcal`) has **Shabbat ON** and **Shabbat OFF** buttons. It defaults to `off`. Changing to `on` publishes the retained entity state and `hebcal.event` with `state: "on"`, `entity_id` and the entity attributes. Changing to `off` publishes `hebcal.event` with `state: "off"` and `entity_id`. The SDK reads the entity state for `IsSaturday()`; there is no clock or real-calendar calculation in this mock.

Attribute-only edits, repeated writes of the same state, and simulator restarts do not replay Hebcal events. Existing saved homes gain the missing entity without replacing saved states or attributes. The state persists across restarts.

For calendar schedule templates, edit `start` and `end` ISO timestamps under **Attributes**, and use the existing **Fire an event** form to send `hebcal.event` with `{"state":"pre","start":"...","end":"..."}`. The real integration also sends `pre` separately from its `on` event; toggling Shabbat does not fabricate a `pre` event.

To test **PIR timer off**, configure output `switch.boiler` and interval 1 minute, leave Hebcal OFF, and change the boiler OFF → ON. It turns off after one interval without PIR activity. With Hebcal ON, expiry skips OFF and stops the timer cycle. After returning Hebcal to OFF, toggle the boiler OFF → ON to start a new interval.

## Profiles and persistence

| | Real | Simulation |
|---|---|---|
| Helper | `./b run` | `./b run_sim` |
| AppDGo startup | `-profile real` | `-profile sim` |
| Compose project | `appdgo` | `appdgo-sim` |
| AppDGo browser port | `APPDGO_PORT` (8080) | `APPDGO_SIM_PORT` (8081) |
| HASS browser port | Your real HA server | `HASS_SIM_PORT` (8124) |
| AppDGo volume | `appdgo_appdgo-data` | `appdgo-sim_appdgo-sim-data` |
| Simulated home volume | — | `appdgo-sim_hass-sim-data` |

Both local Compose stacks publish their ports on `127.0.0.1`. For example, `APPDGO_SIM_PORT=8085 HASS_SIM_PORT=8125 ./b run_sim` updates the ports and both browser links. `APPDGO_ADMIN_PASSWORD` enables AppDGo's existing Basic login; the simulator control UI is intended for this local deployment.

The simulator saves entity states and attributes atomically to `/data/home.json`. On first launch, it seeds the standard demo entities, the retained Hebcal state, the [Boiler simulation entities](boiler-automation.md#existing-instance-values), and fake inputs for the app dashboards, including `sun.sun`. Older homes gain missing demo entities without overwriting saved values. Runtime event history is not persisted. AppDGo saves its simulation connection, watch list, and configurable app instances in `/data/appdgo-sim.sqlite`.

AppDGo seeds a previously unconfigured sim database using its normal runtime APIs. Later launches preserve saved settings and app edits, including deleted or disabled demos. No real configuration or PageFire setup is copied into simulation. Simulated `notify.notify` calls appear as `call_service` events in the local simulator.

Set `HASS_SIM_TOKEN` in `.env` for both simulator services before running `./b run_sim`; there is no built-in token. On an existing sim database, update its saved token in AppDGo Settings after changing that environment variable. `APPDGO_SIM_TIMEZONE` defaults to `Asia/Jerusalem` and supplies the initial timezone; later timezone edits are saved through Settings.

These are startup profiles with separate saved configurations, not an in-process profile switch. Use different database paths when starting native instances with explicit `-db` arguments.

## Native run

Use Go 1.25 or newer, in separate terminals:

```sh
set -a; . ./.env; set +a
go run ./cmd/hasssim -listen 127.0.0.1:8123 -data data/sim-home.json

# In the second terminal:
set -a; . ./.env; set +a
APPDGO_SIM_UI_URL=http://127.0.0.1:8123 go run ./cmd/appdgo -profile sim -listen 127.0.0.1:8081
```

The native `sim` profile defaults to `data/appdgo-sim.sqlite` and HA URL `http://127.0.0.1:8123`. `APPDGO_SIM_HASS_URL` supplies a different initial simulator URL. The native `real` profile defaults to `data/appdgo.sqlite` and opens normal setup on a new database.

## Speed up app timers

Use the simulation-only startup flag to divide app-relative delays by a factor:

```sh
go run ./cmd/appdgo -profile sim -timer-factor 10 -listen 127.0.0.1:8081
```

With factor 10, a ten-minute app timer takes one minute and a five-second OFF verification takes half a second. The default factor is 1. All app `RunIn` and relative `ResetTimer` delays are affected; no app-specific code or saved-tunable edits are needed. The factor applies only when a timer is started/reset, so existing deadlines keep their timing. The runtime's 100ms tick still determines minimum dispatch precision.

Daily/weekly/absolute/sun schedules, wall time, entity-page timers and network/command timeouts retain normal time. The main host rejects a non-default factor with `-profile real`. The factor is a process-local simulation setting, not persisted configuration.

For Docker simulation:

```sh
APPDGO_SIM_TIMER_FACTOR=10 ./b run_sim
```

Custom hosts can call `runtime.SetSimulationTimerFactor(ctx, 10)` before registering their apps. Factors must be finite positive numbers; scaled delays remain subject to the timer engine's supported horizon.

## Supported HA API subset

The simulator implements the parts of the [HA WebSocket API](https://contributors.home-assistant.io/core/internals/websocket-api/) and [REST API](https://contributors.home-assistant.io/core/internals/rest-api/) exercised by AppDGo:

- Websocket authentication, increasing command IDs, ping/pong, and `get_states`.
- `subscribe_entities` initial snapshots, selected-entity state/attribute updates, and `unsubscribe_events`.
- `subscribe_events` and `fire_event`, plus REST `POST /api/events/{event_type}`. State edits also emit `state_changed`; accepted service calls emit `call_service`.
- `call_service` with on/off/toggle for lights, switches, input booleans, and fans; `set_value` for number/input-number entities. Light `turn_on` accepts integer brightness 0–255. String, array, and comma-separated entity targets are supported. Unsupported domains/actions/data fields or service response requests return errors rather than fake success.
- Authenticated REST `GET /api/states`, `GET /api/states/{entity_id}`, and `POST /api/states/{entity_id}`, including attribute replacement/removal. A state write publishes observations through the same subscription stream.

This is a small simulated home, not a complete HA server. It does not implement HA integrations, recorder/history, templates, device/area targets, or physical devices. All behavior stays behind the existing AppDGo transport; no simulator shortcuts modify the runtime cache.

The UI uses same-origin `/sim/*` controls and a server-sent event stream. Mutations require `X-Hass-Sim: 1`; cross-origin browser requests are rejected. HA REST requests use the configured bearer token and websocket sessions authenticate normally. Slow websocket clients disconnect and resynchronize rather than silently losing state observations.

## Verification

```sh
go test -race ./...
go vet ./...
./b run_sim
node internal/hasssim/testdata/browser-smoke.cjs
```

The browser check requires Playwright and Chrome (or `APPDGO_BROWSER_CHANNEL`). Set `NODE_PATH` if Playwright is installed outside the normal module path. Optional arguments are AppDGo URL, simulator URL, and screenshot output directory. It covers two-way entity changes, an event → app → service round trip, brightness, edit preservation, JSON validation, event filter/pause/resume, and desktop/mobile layout.

Go integration tests also exercise SDK REST state writes, SDK event publication, websocket reconnect/resubscribe, persistence, subscription removal, rejected commands, authentication and same-origin checks.
