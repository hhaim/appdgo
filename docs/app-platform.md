# App catalogue, instances, counters and PageFire

Date: 2026-11-05.

The executable registers compiled `AppType` definitions. Each definition supplies an ID, display name, app description, configuration description, typed fields with help/defaults/choices/ranges, and a factory. Generic forms are generated from that metadata. The same configuration can be edited as JSON. Validation is repeated in G1 and in each factory before saving. Unknown fields are rejected.

The catalogue currently registers SimpleTimerOff and EventService. Adding another compiled type requires an app folder, a metadata/factory definition and registration in `apps/register.go`. Creating another instance of a registered type requires no code changes. Startup restores enabled instances from SQLite after their type is registered; app callbacks initialize after their declared HA state is usable. Missing types or invalid restored configuration are shown as instance errors rather than silently discarded.

SQLite schema version 2 added `app_instances` and `pagefire_settings`, preserving the version-1 runtime settings and entity watch list. Instance IDs, names, enabled state, revision and validated JSON config are durable. Revision comparisons are enforced inside the write transaction. An app is replaced/disabled/deleted only after commit. Live config changes update the existing typed app configuration after commit; structural changes remain pending until the selected app is restarted. Explicit restart creates a fresh app object and fences/cancels its old owned callbacks/timers. Database schema version 3 adds per-instance configuration schema versions. Private object fields and counters remain in memory. A stopped app cannot undo HA commands or PageFire requests already handed to their workers.

## HTTP interface

| Route | Contract |
|---|---|
| `GET /api/app-types` | Names/descriptions, configuration field metadata and help |
| `GET /api/app-instances` | Saved instance JSON and revisions |
| `GET /api/app-instances/export-bulk` | Download all saved instances as YAML in bulk-import format |
| `GET /api/app-instances/{id}/export` | Download the saved instance as reusable YAML |
| `POST /api/app-instances/import-preview` | Parse an instance YAML document into a JSON draft without saving it |
| `POST /api/app-instances/import-bulk/preview` | Validate a YAML manifest and list proposed additions and skips |
| `POST /api/app-instances/import-bulk` | Append new IDs from a YAML manifest in one SQLite transaction |
| `POST /api/app-instances` | Create from JSON or from a YAML document sent with `Content-Type: application/yaml` |
| `PUT /api/app-instances/{id}` | Save a complete replacement with its current `expected_revision` |
| `DELETE /api/app-instances/{id}?expected_revision=N` | Delete after checking the saved revision |
| `GET /api/apps` | Runtime readiness, errors and links, including disabled saved instances |
| `GET /api/counters?meta=1&zero=1` | Copied per-app cdbv values and optional metadata |
| `GET /api/apps/{id}/counters?meta=1` | One running app's counters |
| `GET /metrics` | Prometheus text format with stable `app` and `app_type` labels |
| `GET /api/settings/pagefire` | Redacted URL/enabled/revision/key-present state |
| `PUT /api/settings/pagefire` | Save URL, enabled, expected revision and optional `ingestion_key` |
| `POST /api/settings/pagefire/test` | Send a test info event using saved configuration |

Mutations return an operation ID after admission; operation completion confirms the SQLite commit/apply outcome. HTTP errors distinguish conflict, capacity/readiness and validation errors. App APIs, configuration and metrics retain the shared authentication boundary and same-origin mutation protections. A remote Prometheus scraper should use the configured administrator's Basic authentication; scraping does not access app pointers from the HTTP goroutine.

The YAML export includes `name`, `type`, `enabled`, `schema_version`, `config`, and any room, tags or custom slider ranges. Change `name` and send the YAML as the create request body. AppDGo assigns a unique ID from the new name and returns it as `result.instance_id` on the completed operation. A JSON create can still specify its own `id` and use `expected_revision: 0`. Leaving the ID blank also requests an automatically assigned ID.

## Bulk instance import

Select **Download all YAML** on **App instances** or call `GET /api/app-instances/export-bulk` to save `appdgo-instances.yaml`. The download lists all saved instances by ID, preserves their enabled states and saved settings, and uses the `instances` format below. It includes saved changes pending restart.

Open **App instances → Bulk import YAML**, choose the manifest, select **Review file**, then **Append instances**. Use one YAML document of up to 1 MiB with an `instances` list of 1–256 entries. Each entry uses the single-instance YAML fields and adds a required, stable `id`. New entries require `name` and `type`. Omitting `enabled` stages the app disabled. Omit revision fields.

```yaml
instances:
  - id: example-timer
    name: Example timer
    type: simple-timer-off
    enabled: false
    schema_version: 1
    config:
      input_start: switch.example
      input_time: input_number.example_timer_minutes
      switchs: [switch.example]
```

Both POST routes take the raw file body with `Content-Type: application/yaml` and `X-AppdGo: 1`. Use the target's configured administrator credentials when Basic authentication is enabled. From the checkout, with `BASE_URL` set to the target, run the following commands. Omit `--user admin` for an unauthenticated loopback instance.

```sh
curl --fail-with-body --user admin \
  -H 'Content-Type: application/yaml' -H 'X-AppdGo: 1' \
  --data-binary @../appdgo-instances.yaml \
  "$BASE_URL/api/app-instances/import-bulk/preview"

curl --fail-with-body --user admin \
  -H 'Content-Type: application/yaml' -H 'X-AppdGo: 1' \
  --data-binary @../appdgo-instances.yaml \
  "$BASE_URL/api/app-instances/import-bulk"
```

Preview returns HTTP 200 and an `entries` array with each entry's `id`, `name`, `type`, `enabled`, and `action` (`create` or `skip`). Skipped entries report the saved instance. Import rechecks the file and returns HTTP 202 with `entries` and `operation_id`. Poll `GET /api/operations/{id}` until `finished_at` is present. A completed operation reports `result.created_ids` and `result.skipped_ids`. If a saved instance could not be installed into the runtime, the result also lists `apply_failed_ids`. Use `GET /api/apps` for readiness and initialization errors.

Duplicate IDs within the manifest and invalid new configurations reject the whole import before writing. Existing IDs are skipped, preserving their saved settings and revisions. New configurations commit together. Retrying the same file after a successful import skips the saved IDs. To change a saved instance, use the editor or the revision-checked update API. [Legacy conversion workflow](heat-app-conversion-review.md#import-the-converted-instances)

## CDB/CDBV ownership

`appdgo/counters` reuses the `dns_monitor/internal/counters` implementation (Cisco/TRex Apache-2.0 attribution retained, license included). The extension adds escaped Prometheus labels. Metadata HELP/TYPE lines are emitted once per metric family across instances; instance IDs stay in labels so `bedroom-a` and `bedroom_a` cannot collide through name sanitization.

An app owns numeric fields, registers their pointers in a `CounterDb`, groups databases in a `CounterDbVec`, and returns that vector through `AppSpec.Counters`. Mutate those fields only in G1 callbacks. The runtime adds its own per-instance `runtime` database for cache reads, state/event/timer callbacks, service submissions, state writes, event publications, notification submissions and completions. SimpleTimerOff additionally registers starts, cancellations and expirations. Counter inspection and Prometheus rendering run in G1 and return serialized copies; custom `PreUpdate` runs there too. Counters reset when the app object or process is replaced. `runtime` and `dynamic` are reserved database names.

## Dynamic SDK counters

Apps can define counters by name from `Initialize`, then increment them in any active app callback:

```go
func (a *app) initialize(ctx *appdgo.AppContext) error {
    return ctx.AddCount("cache_reads_total", "Cached state reads.")
}

// Inside a state, timer, event, completion or app HTTP callback:
if err := ctx.Inc("cache_reads_total", 1); err != nil {
    ctx.LogError("cannot increment counter", err)
}
```

`AddCount(name, help) error` creates a zero-valued `uint64` counter in the app's `dynamic` CDB. Names start with a lowercase letter, contain at most 64 lowercase letters/digits/single underscores, and end in `_total`. Consecutive underscores are rejected to prevent collisions in the existing Prometheus name normalizer. Descriptions must be nonblank and at most 512 bytes. Each app has a combined budget of 256 custom static and dynamic records; runtime records do not consume it. Exceeding capacity returns `ErrBusy`.

`Inc(name, delta int64) error` accepts nonnegative increments (including zero), returns `ErrNotFound` for an undefined counter and rejects overflow without modifying the value. Definitions and increments stay in G1 with the same callback lifetime and app-generation checks as the rest of the SDK; do not retain the context or call it from workers. One app cannot increment another app's counters. Runtime and static counters keep their existing interfaces.

Repeating `AddCount` with the same name and description succeeds without resetting or duplicating the record. A different description for an existing name is rejected. This makes initialization safe to repeat within one execution. Counters survive live configuration edits; HA recovery constructs fresh app objects and resets their counters. Replacing/restarting/disabling the app or restarting the process discards its in-memory counters; stopped apps no longer export series.

Open **Apps → Your apps → Counters** to see the selected application's runtime, static and dynamic counter values and descriptions, including zeros. The debug panel refreshes every two seconds. The same data is available through `/api/apps/{id}/counters?meta=1&zero=1` under `values.dynamic` and `meta.dynamic`.

The existing authenticated `/metrics` endpoint exports a dynamically registered counter as:

```text
# HELP appdgo_app_dynamic_cache_reads_total Cached state reads.
# TYPE appdgo_app_dynamic_cache_reads_total counter
appdgo_app_dynamic_cache_reads_total{app="my-app",app_type="compiled"} 1
```

Use the Prometheus datasource in Grafana with `appdgo_app_dynamic_cache_reads_total{app="my-app"}`, or `rate(appdgo_app_dynamic_cache_reads_total{app="my-app"}[5m])` for its per-second rate. App IDs and types use the existing labels. `EventService` demonstrates registering `invocations_total` during initialization and incrementing it for each attempted service invocation.

## PageFire delivery

Settings hold the PageFire base URL, ingestion key and enabled flag in SQLite. Key reads return only `key_configured`; omitted key on save preserves it, and an explicit empty replacement is rejected. Error messages and logs redact the current HA and PageFire credentials. The existing owner-only database file permissions also cover the new secret column; it is not encrypted by this change.

```go
_, err := c.Notify("Countdown finished", func(c *appdgo.AppContext, result appdgo.OperationResult) {
    c.Log("PageFire ingestion: %s", result.Status)
})

_, err = c.NotifyPageFire(appdgo.PageFireEvent{
    Event: "start", EventID: "leak-start-1", IncidentKey: "boiler-leak",
    Severity: "high", Summary: "Water detected",
}, done)
```

`Notify` creates a low-severity info event. `NotifyPageFire` supports start/stop/info and PageFire field/range rules. A matching stop uses the same incident key. The runtime namespaces IDs by app instance; omitted event IDs are generated. The HTTP worker uses Bearer authentication to POST `/api/v1/events`, bounded queues, a ten-second timeout and no redirect following. G1 receives the later typed ingestion receipt through the ordinary operation/completion path. An ingestion acknowledgement does not prove Telegram/Pushover delivery.

Requests are not automatically retried or durably queued. Transport interruptions may mean an unknown delivery outcome. A manually retried logical event can reuse its explicit event ID for PageFire idempotency. PageFire settings are copied into each admitted job; a later settings edit does not retarget an in-flight notification. Tests use fake receivers only.

The interface was checked against local `pagefire-home/docs/openapi.yaml` and `internal/homealerts/service.go`. The legacy app feasibility table is in [heat-app-conversion-review.md](heat-app-conversion-review.md).

### Settings screens

Use **Settings → Home Assistant** to enter the server URL, access token, and timezone, and to test the connection before saving.

![Home Assistant settings in the simulation profile showing the server URL, saved-token placeholder, and timezone](screenshots/settings.png)

Use **Settings → PageFire notifications** to enable delivery, set the PageFire base URL and ingestion key, and send a test notification using the saved settings.

![PageFire settings with notifications enabled, an example base URL, and a saved-key placeholder](screenshots/pagefire.png)

See [configuration metadata and live tuning](configuration-metadata.md) for embedded YAML, reusable Schedule blocks, save/apply semantics and the restart endpoint.

## Tuning apps through MCP

Build the local stdio bridge from the checkout.

```sh
go build -o /tmp/appdgo-mcp ./cmd/appdgo-mcp
```

Configure your MCP client to launch that executable. Pass `-url` with your running AppDGo loopback URL and `-allow-tune` with the comma-separated instance IDs you want the client to edit. Set `APPDGO_ADMIN_PASSWORD` in the bridge's environment if the AppDGo instance uses administrator authentication. Use your MCP client's credential configuration for the password.

```json
{
  "mcpServers": {
    "appdgo": {
      "command": "/tmp/appdgo-mcp",
      "args": ["-url", "http://127.0.0.1:8080", "-allow-tune", "hallway-lights,hall-ac"]
    }
  }
}
```

With no `-allow-tune` argument, MCP offers discovery and previews. To test against your simulator, use its loopback URL.

| Tool | Arguments and behavior |
|---|---|
| `list_apps` | Optional `query` across name, ID, room, type and tags. Optional `tag` filters by an exact case-insensitive instance or app-type tag. |
| `list_tunables` | `app` selects an instance by ID, name, room or tag. Optional `query` filters its tunables by path, label, help or unit. The result includes saved values, bounds, choices and apply policy from app metadata. |
| `preview_tunable` | `app`, `field`, and an exact JSON `value`. Use a field label or the path returned by `list_tunables`. The result shows the old and proposed values and the revision. |
| `apply_tunable` | `app_id`, `path`, `value`, and `expected_revision` from the preview. Saves through the normal AppDGo configuration API and reports whether the setting applied or needs a restart. |

Ask “Find the hallway app tagged lighting and set its turn-on threshold to 600 lux.” The assistant can search the catalogue, locate the threshold in the Tunables section, and preview the change. Ambiguous app and field matches return choices. Nested values use JSON Pointer paths such as `/profiles/0/cool/setpoint`. A direct slider edit uses the instance's configured range. AppDGo validates the complete configuration on save, and a concurrent edit requires a fresh preview. An open slider refreshes on the next Apps poll when the form has no unsaved changes.

The AC shortcuts `list_ac_apps`, `preview_tune`, and `apply_tune` also support “Make the Hall AC a bit hotter.” They resolve the applicable mode and profile and propose +1°C for warmer or −1°C for cooler. HeatApp uses its new threshold on its next evaluation for the selected mode and profile. Inverter AC sends its new setpoint when it next starts a cycle using that mode and profile.
