# App lifecycle recipes

All repository paths refer to the active AppDGo checkout.

## Tunables

Set up the baseline in the app's typed config and matching embedded metadata. This field is a live change evaluated on the next check.

```yaml
fields:
  turn_on_below_lux:
    type: integer
    label: Turn on below
    help: Lower illuminance threshold evaluated on the next check.
    required: true
    default: 700
    minimum: 0
    maximum: 2000
    unit: lx
    apply: live
    ui: {section: tunable, widget: slider, step: 1, show_number_input: true}
```

1. Match the YAML key to the Go JSON tag. Embed the metadata and bind it with `appdgo.LoadAppType`. Decode with `appdgo.DecodeConfig` and validate domain rules such as threshold ordering in a shared decode/validate path.
2. Use `apply: live` for values callbacks can read from current config without rebuilding resources. Assign a named `prepareConfig` method to `AppSpec.PrepareConfig`. It decodes and validates a fresh candidate, then returns an installer that only assigns configuration after the runtime commits it. Read the current values in callbacks. An already armed timer keeps its deadline unless the app explicitly defines another policy.
3. Mark entity bindings and resource-shaping fields `apply: restart` when they change dependencies, listeners, or schedules. `ui.section` controls placement independently. A save containing any restart-required change stays pending as a whole until applied. Slider bounds describe the initial UI range; enforce actual invariants in app validation.

Read `apps/lightapp/config.meta.yaml` and `apps/lightapp/type.go` for a complete paired example. Use `docs/configuration-metadata.md` for lifecycle and field types.

## Counters

Define a few app-specific `*_total` counters with `c.AddCount(name, help)` in `Initialize` and return any definition error. Increment by a nonnegative value with `c.Inc(name, delta)` inside an active callback. Choose names that describe the actual event. For example, increment `off_requests_total` after successful SDK admission, and `off_confirmed_total` only on a relevant observed OFF. Use a separate failure counter only if it answers an operational question.

The runtime already counts API calls and callbacks. App-owned counters reset on app replacement, HA recovery, or process restart and survive live config edits. Use the **Counters** panel or `/api/apps/{id}/counters?meta=1&zero=1`. Prometheus scrapes `/metrics`; a matching Grafana query is `rate(appdgo_app_dynamic_off_requests_total{app="hallway"}[5m])`. The runtime supplies the instance label.

Read `apps/eventservice/main.go` for dynamic counters, `apps/simpletimeroff/main.go` when extending an existing static counter vector, and `docs/app-platform.md#dynamic-sdk-counters` for the API contract.

## Startup after a crash or reconnect

Choose the startup policy from the legacy behavior or the user's requirements. The PIR timer starts a fresh interval when its output is already active. The Boiler port explicitly requests OFF on startup. An edge-driven button can leave current outputs alone and wait for a new press. These policies serve different apps.

1. Treat HA reconnect and process restart as fresh initialization from synchronized HA state. An HA reconnect rebuilds the last applied configuration and keeps restart-required edits pending. A process restart loads the latest committed configuration for enabled saved instances. In-memory timers, counters, and private state are discarded. For a programmatic app use `RegisterAppFactory` or a fresh-object `AppSpec.Recreate` factory. A recreation closure may capture stable configuration and identity, never the old app instance.
2. Check readiness before acting. AppDGo waits for usable read dependencies by default. `ObserveUnavailable` lets an already initialized app handle later unavailable values. `AllowUnavailableInputs` also permits initialization after HA sync with missing or unusable inputs; use it only with explicit guards for every decision that depends on those inputs. Check `StateSnapshot.Usable` and distinguish unknown from confirmed OFF. Initial state hydration does not generate the live edge needed by a state listener.
3. Separate startup reconciliation from live edges. Read current HA state with `GetState` and establish an explicit action such as hold, start a fresh timer, or request and verify OFF. Preserve startup guards and external prerequisites. Old timers, missed transient events, and uncertain service outcomes cannot be reconstructed from memory. Check actual state before issuing a new corrective request. If exact deadline recovery is required, identify an authoritative durable deadline and its owner before claiming support.
4. A panicking callback stops that app and surfaces an error. Startup reconciliation runs when a fresh instance is started. An AppDGo process that exits has to be relaunched by its normal supervisor or operator.

Use `apps/pirtimeroff/main.go`, `apps/bolier/main.go`, and `docs/ha-recovery-and-command-capacity-design.md` as examples and contract. When testing recovery, start with a controlled output already active, include an unusable-input case, and check that an old timer or command completion cannot act on the new instance. If the app has a durable external incident, reconcile it from trustworthy current observations instead of assuming the incident reset with the app.
