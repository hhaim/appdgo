# General Monitor Notification

Create **General Monitor Notification** (`general-monitor-notification`) in App Instances to watch Home Assistant water, fire, and air-quality sensors. Configure rules with a sensor list, comparison, duration, priority, notification routes, and alert text. Each rule and sensor pair has its own qualification deadline and episode. One sensor alert can go to several destinations.

[SolarEdge Monitor reference](solaredge-monitor-plan.md#dashboard)

## Rule configuration

| Field | Behavior |
| --- | --- |
| `id`, `label`, `category` | Stable rule ID, display label, and category (`water`, `fire`, `air_quality`). Category groups the dashboard. |
| `sensors` | One or more HA `binary_sensor.*` or `sensor.*` entity IDs. Each entity gets its own evaluation state, qualification deadline, and episode identity. |
| `operator`, `threshold`, `unit` | `eq`, `gt`, or `lt`. Equality accepts an exact state string or a finite number. Ordering accepts finite numbers. An optional unit must match the HA unit exactly. Put different unit conventions in different rules. |
| `for_seconds` | Minimum elapsed time the comparison must hold. `0` qualifies immediately. `10` qualifies at the first observation at or after ten elapsed seconds. |
| `sample_every_seconds` | Omit for event-driven evaluation. Set `60` to evaluate from the HA cache once per minute. Use event-driven mode for sub-minute holds. |
| `priority` | `high` by default. PageFire sends a native incident for `high` and `info` events for `mid` or `low`. |
| `routes` | List of IDs from the instance's `notification_routes`. Each selected route receives the alert. `[]` records issues without sending. |
| `notify_recovery` | Defaults to `false`. Enable for direct Telegram recovery messages and for paired `START` and `STOP` notices at `mid` or `low` on PageFire. High PageFire incidents always close on recovery. |
| `message`, `recovery_message` | One sentence each using `{sensor}`, `{entity}`, `{value}`, `{threshold}`, `{unit}`, `{duration}`, or `{rule}`. The optional recovery template defaults to `{sensor} returned within the limit.` |

Compare numeric strings as numbers when the threshold is numeric, so `1` and `1.0` match `eq: 1`. HA binary states use `threshold: "on"` or `"off"`. `gt` and `lt` are strict. Equality at either boundary therefore clears a threshold alert. Reject missing or duplicate IDs, duplicate entities within a rule, invalid comparators or thresholds, unknown template tokens, sampled holds shorter than one interval unless the hold is zero, and empty or oversized messages. Render the known placeholders as plain text and validate the result before sending. `{duration}` is the configured hold. Show measured elapsed time and any observation gap with the incident evidence.

The existing metadata form can render `rules` and `notification_routes` as arrays of objects, `sensors` as an entity list, `routes` as an array of strings, and `threshold` as a JSON scalar. Validate that every route reference exists and appears only once in a rule. Reject aliases pointing to the same destination within one rule. Apply rulebook changes on instance restart. Keep instance, rule, and route IDs stable for existing bindings. Review open incidents before changing a predicate, removing an entity, or retiring a PageFire route. Resolve retired incident keys in PageFire. [Configuration metadata](configuration-metadata.md#supported-schemas-and-generated-forms)

An instance supports up to 32 rule and sensor pairs, eight named routes, and four routes per rule. Hold and sampling intervals are limited to one day. The live dashboard returns one evaluation per pair.

Each `telegram` route names a Home Assistant `notify.*` service. Multiple Telegram routes can use different services. A `pagefire` route points at a named PageFire connection. AppDGo currently exposes one connection, `default`, through `NotifyPageFire`, and PageFire sends to its enabled plugins. Independent PageFire connections would require named, credential-backed connection settings and an SDK selector. Keep the rule shape for those connections, with the current implementation using one PageFire route alongside any direct Telegram routes. If a PageFire plugin and a direct route reach the same recipient, that recipient can receive both copies. [PageFire delivery](app-platform.md#pagefire-delivery)

For a Telegram Bot notify entity, set `service: notify.send_message` and `target` to the chat's `notify.*` entity ID. Routes can share this service and use different targets. Legacy named notify services use the `service` field alone. [Home Assistant Telegram notifiers](https://www.home-assistant.io/integrations/telegram_bot/#notifiers)

### Example rulebook

Entity IDs, routes, and thresholds below are examples. Confirm the actual HA entities, states, units, and reporting cadence during commissioning. The example includes a low-priority CO₂ rule that opts into paired notices.

```yaml
instances:
  - id: home-safety-monitor
    name: General Monitor Notification
    type: general-monitor-notification
    enabled: false
    schema_version: 1
    config:
      notification_routes:
        - id: pagefire-home
          type: pagefire
          connection: default
        - id: telegram-house
          type: telegram
          service: notify.telegram_home
        - id: telegram-oncall
          type: telegram
          service: notify.telegram_oncall
      rules:
        - id: smoke
          label: Smoke detected
          category: fire
          sensors: [binary_sensor.kitchen_smoke, binary_sensor.hallway_smoke]
          operator: eq
          threshold: "on"
          for_seconds: 10
          priority: high
          routes: [pagefire-home, telegram-house, telegram-oncall]
          notify_recovery: true
          message: "{sensor} detected smoke."
          recovery_message: "{sensor} reports that its smoke alarm cleared."
        - id: leak-contact
          label: Water detected
          category: water
          sensors: [sensor.utility_leak_flag, sensor.boiler_leak_flag]
          operator: eq
          threshold: 1
          for_seconds: 10
          priority: high
          routes: [pagefire-home]
          message: "{sensor} detected water for at least {duration}."
        - id: water-pressure
          label: Water pressure low
          category: water
          sensors: [sensor.house_water_pressure]
          operator: lt
          threshold: 1.5
          unit: bar
          for_seconds: 300
          sample_every_seconds: 60
          priority: high
          routes: [telegram-house]
          notify_recovery: true
          message: "{sensor} is at {value} {unit}, below {threshold} {unit} for at least {duration}."
          recovery_message: "STOP · {sensor} recovered to {value} {unit}."
        - id: co2
          label: CO₂ high
          category: air_quality
          sensors: [sensor.office_co2, sensor.bedroom_co2]
          operator: gt
          threshold: 1500
          unit: ppm
          for_seconds: 600
          sample_every_seconds: 60
          priority: low
          routes: [pagefire-home]
          notify_recovery: true
          message: "{sensor} is at {value} {unit}, above {threshold} {unit} for at least {duration}."
          recovery_message: "{sensor} is back within the CO₂ limit at {value} {unit}."
```

## Evaluation and recovery

Key evaluation state by `(rule_id, entity_id)`. If the kitchen smoke sensor turns on at 15:41:00 and the hallway sensor at 15:41:04, the ten-second rule opens two episodes at 15:41:10 and 15:41:14. Each episode sends to all three routes in the example. When the hallway clears, only its episode recovers, even if the kitchen is still on.

| Observed state | Decision |
| --- | --- |
| Valid match in a clear rule | Open immediately when the hold is zero. Otherwise enter **Qualifying** and start the hold. |
| Valid match while qualifying | Keep the original start. Open once a qualifying observation reaches the deadline. In event mode, re-read the cache at timer expiry and match the owned timer handle. |
| Valid nonmatch while qualifying | Cancel the hold and return to **Clear**. |
| Valid match in an open rule | Keep one open issue. PageFire handles reminders and acknowledgements. |
| Valid nonmatch in an open rule | Record that sensor's recovery, close its native PageFire incident, and send any enabled recovery notices. |
| Missing, `unknown`, `unavailable`, or invalid value/unit | Show **Unavailable**. Reset any qualifying hold. Keep an open issue visible and label its current evidence unavailable until a valid observation returns. |

Event rules evaluate the hydrated snapshot and subsequent HA state or unit changes. A sampled rule uses its first scheduled read to start a hold and checks at each interval thereafter. A five-minute hold sampled once per minute requires matching readings from minute 0 through minute 5, six samples in total. A normal numeric excursion between polls may go unobserved. A reported availability gap between polls breaks the hold. A missed scheduled sample breaks the hold too. Keep the sampler on the scheduled cadence and skip missed ticks without fabricating samples. A fresh read of the HA cache does not establish when the device measured the value. Where freshness is critical, bind a verified HA availability or telemetry-health signal as its own rule.

### Startup and reconnect

After HA synchronization, initialize each tracked sensor independently. A valid active signal already present at startup opens a zero-hold rule immediately. A timed rule earns a fresh hold. A valid normal signal establishes clear state. Unknown or missing inputs show unavailable while the other rules run. No elapsed qualification time carries across a disconnected HA session or process restart.

When the dashboard checkpoint contains a compatible active episode, retain it and reconcile against the first usable observation. A true condition keeps the episode open. A false condition records recovery. If the checkpoint is missing or older than a native PageFire incident, use the stable key on each affected PageFire route. A qualified match submits a `start` and accepts `duplicate_active` as evidence that the incident is already open. A first confirmed nonmatch may send one reconciliation `stop` per high PageFire rule, sensor, and route in that execution. Treat `not_active` as a no-op and keep it out of the issue log and recovery totals. A normal live clear requires an open or possibly admitted incident before sending a `stop`. For paired `info` or direct Telegram, send recovery only if that route's opening notification was acknowledged or its outcome was unknown after handoff. A cold start with no record of that opening never generates a standalone recovery notice for those routes.

## Delivery and incident identity

| Route | On qualification | On confirmed recovery |
| --- | --- | --- |
| PageFire, high | Send `start / high` via `NotifyPageFire`. | Send `stop` on the same incident key. Use `recovery_message` or a short default. PageFire formats the all-clear. |
| PageFire, mid or low | Send `info` at the rule priority. With `notify_recovery: true`, prefix the summary with `START`. | With `notify_recovery: true`, send another `info` at the same priority prefixed with `STOP`. |
| Telegram direct | Call each selected HA `notify` service. Prefix the message with the rule priority. | With `notify_recovery: true`, send a recovery message on each route where the opening message may have been sent. |
| Empty route list | Log and count the issue. | Update the dashboard. |

For example, a paired low PageFire alert submits `event: info, severity: low` with **START · Office CO₂ exceeded 1,500 ppm**, then another `info / low` with **STOP · Office CO₂ returned to 980 ppm**. The two notices share an episode correlation key and have different event IDs. The app and dashboard track the open state for these notices. PageFire treats both as individual messages and sends native reminders only for high incidents.

The low water-pressure rule sends its opening alert to `telegram-house` after five minutes below 1.5 bar. The first valid sample at or above 1.5 bar sends a Telegram recovery message, for example **STOP · House water pressure recovered to 2.1 bar.** The notification keeps the rule's high priority.

Keep one episode identity per rule and sensor, and one delivery record per route within the episode. Use a deterministic PageFire key from the rule, sensor, and route for native incidents. Paired `info` notices use a shared key specific to that episode and route. The SDK adds the instance prefix. Generate distinct IDs for opening and recovery on each route and reuse the same ID on retry. Preserve IDs from a compatible checkpoint. Native active-key deduplication covers a cold start without a checkpoint. For native incidents, `applied`, `already_seen`, and `duplicate_active` settle starts, and `applied`, `already_seen`, and `not_active` settle stops. For `info` notices, `applied` and `already_seen` settle either message. A PageFire receipt confirms ingestion. A Telegram service acknowledgement confirms HA handled the request. [PageFire delivery](app-platform.md#pagefire-delivery)

Track fan-out independently per route. A failed Telegram call leaves the PageFire incident and other Telegram deliveries unaffected. Keep one request in flight per rule, sensor, and route. A recovery waits for its route's opening request to return or time out. If the opening may have been ingested, submit the matching recovery. If every submission was rejected before handoff, record the outcome without sending a standalone recovery. On that route, a later episode waits for the preceding recovery to settle. Keep the current episode and unsettled recovery per binding so a flapping sensor cannot build an unbounded queue. Record episodes that clear while waiting in the issue log. Retry transient PageFire failures with the same event ID on a capped backoff. For direct Telegram, retry safe pre-admission failures only. Show repeated failures and ambiguous outcomes per route on the dashboard.

The SDK's hourly history checkpoint can lose recent rows and event IDs in a crash. Native high incidents use stable-key reconciliation for bindings still configured. With paired `info` notices, a lost checkpoint can lead to a fresh `START` after requalification or leave an earlier `START` without a matching `STOP`. Durable notification history would require an SDK capability beyond the current checkpoint hook. Fire monitoring uses the detector's own alarm as the primary alert path. [Dashboard history recovery](app-dashboards.md#dashboard-history-recovery)

## Dashboard

Open the instance panel in **Dashboards** or visit `/dashboards/{id}/`. The panel polls `GET /api/apps/{id}/dashboard-status` every five seconds. It shows sensor status separately from notification status so an open condition remains visible if a notification fails.

The interactive example uses sample data. Switch scenarios to see active, qualifying, recovered, and unavailable inputs. [General Monitor dashboard preview](../work/general-monitor-dashboard.html)

- **Summary** shows **Open now**, **Issues · 7 days**, and **Unavailable rule inputs**. The weekly count includes today and the previous six local dates. Count every opened episode once, including observe-only episodes. Show **All clear** when every evaluation is clear, all inputs have resumed after any gap, and delivery is settled. Keep open issues visible when one or more inputs are unavailable.
- **Rule status** shows priority, category, HA entity, current value and unit, comparison, phase, qualifying deadline, and notification state. Show the next scheduled sample when applicable. A missing endpoint or disconnected runtime displays **Status unknown** with the last successful refresh time if available.
- **Issue log** shows the latest five episodes started in the seven-day window. Each sensor gets its own row even when it shares a rule. Expand a row to see the triggering reading, qualification and recovery timestamps, and the opening and recovery receipt for every route. Keep open and unresolved delivery state in the live view even when it falls outside the issue log. Bound history to seven daily buckets and five display records, excluding active or unresolved state from display pruning. [SolarEdge dashboard implementation](../apps/solaredgemonitor/dashboard.go) · [App dashboards](app-dashboards.md)

## Counters

Define per-instance counters with `AddCount` and increment them at the decision point. AppDGo attaches `app` and `app_type` labels on `/metrics`. Use the dashboard for current counts and the last seven local dates. Use VictoriaMetrics and Grafana for historical rates and totals across execution resets. [SDK counters](sdk-api-reference.md#10-counters-and-grafana)

| Counter | Increment when |
| --- | --- |
| `issues_detected_total` | A rule and sensor pair opens a new episode, including observe-only episodes. A restored episode stays one episode. |
| `issues_recovered_total` | An open episode has a valid nonmatching observation. An empty startup reconciliation adds nothing. |
| `rule_inputs_unavailable_total` | A rule and sensor pair first enters unavailable, including at initialization. Repeated bad samples add nothing. |
| `notifications_acknowledged_total` | An opening or recovery message settles on one route with an accepted PageFire receipt or an acknowledged HA call. Three accepted routes add three. An empty reconciliation `not_active` adds nothing. |
| `notification_attempt_failures_total` | A notification attempt returns a submission error, rejected completion, or unknown outcome. Each failed attempt counts once. |

```promql
sum(increase(appdgo_app_dynamic_issues_detected_total{app_type="general-monitor-notification"}[7d])) by (app)
```

## Verification

Run `go test ./apps/generalmonitornotification/tests`. The scenarios use the AppDGo runtime, controlled clock, and simulated HA and PageFire services. [App tests](../apps/generalmonitornotification/tests/) · [SDK reference](sdk-api-reference.md)

- Use the controlled clock to test `eq: 1` with a ten-second hold, clearing before expiry, boundary equality, strict thresholds, simultaneous sensors, and five-minute qualification on one-minute samples.
- Test active, normal, and unavailable startup, observation gaps, independent healthy rules, and restored episodes. Simulate a crash after PageFire ingests a start but before the checkpoint and verify the same key is reconciled.
- Capture both smoke sensors qualifying at different times, each sending to PageFire and two Telegram services. Clear one sensor while the other remains active. Check one issue per sensor and independent receipt tracking when one route fails.
- For low water pressure, verify the opening and `STOP` messages both go to `telegram-house`. Confirm that the first valid sample at 1.5 bar clears the episode and sends exactly one recovery message.
- Verify `start / high` and matching `stop`, stable retry IDs, and ordering when recovery arrives before a start receipt. For paired low notices, verify two `info / low` payloads with distinct IDs and the same correlation key. Verify a low rule with recovery disabled sends one `info / low` and an empty route list sends zero notifications.
- Verify two instances render their own status, issue windows remain bounded, and `/metrics` includes the expected labels and increments. Keep unit and runtime scenarios under `apps/generalmonitornotification/tests/`.
