# App configuration metadata and lifecycle

Each app embeds a `config.meta.yaml` beside its typed Go `Config`. `LoadAppType` parses metadata and binds a compiled factory. The existing `GET /api/app-types` catalogue returns the complete normalized schema; the shared configuration screen generates controls from it. The YAML is an application asset, not a mutable instance settings file. Adding code, metadata or a new widget requires rebuilding the host; creating and tuning instances does not.

```yaml
id: water-monitor
schema_version: 1
label: Water monitor
description: Monitor water usage.
config_description: Tune limits and configure input sensors.
fields:
  max_day:
    type: integer
    label: Daily water limit
    help: Limit used by the next usage check.
    required: true
    default: 2000
    minimum: 100
    maximum: 3000
    unit: L
    apply: live
    ui: {widget: slider, step: 1, show_number_input: true, group: Limits}
```

The full nine-field CWaterMonitor configuration example and typed factory adapter are in `examples/configuration/watermonitor`. Bind its `Type(factory)` to an actual Go automation implementation before registering it in a host. This example supplies configuration, not a port of the legacy Python automation. The normal host continues to register its existing app implementations.

## Supported schemas and generated forms

Ordered field mappings support string, entity, entity_list, integer, number, boolean, time, select, json, object, array and named reusable types. Object fields use nested `fields`; arrays use `items`, `min_items`, and `max_items`. Optional objects and arrays have an explicit enable checkbox and remain absent until enabled. Required booleans require presence rather than a true value.

Fields have labels, help, defaults, numeric bounds, units, `apply`, and UI hints. Controls include number inputs, sliders with a precise number input, entity suggestions, editable entity lists with an add picker, time inputs, selects and nested forms. Suggestions use the runtime's known watched entities; manual entity IDs are supported. Entity domain restrictions are checked by the backend as well as used to filter suggestions. UI step is a presentation hint; integer/range constraints remain authoritative. Widget hints do not execute code.

Named types are carried in the app type's `types` mapping, so independent app definitions can attach the same shared schema without copying its fields. Schema registration rejects unresolved references, cycles, unknown YAML keys, duplicate fields, invalid bounds/defaults and oversized metadata. All app factories must decode into their typed config and perform any app-specific validation. Metadata field names must match the Go JSON tags. Apps registered with existing Go `ConfigField` declarations continue to work; their implicit schema version is 1 and fields default to requiring restart.

## Shared Schedule

`ada/schedule.meta.yaml` defines the `Schedule@1` block once. `LoadAppType` includes it with the shared Go validator; it is available to any app:

```yaml
  schedule:
    type: Schedule@1
    label: Operating schedule
    help: Weekly or calendar-event windows.
    apply: restart
```

The Schedule editor provides rule add/remove, weekday selectors, clock inputs, modes, startup reconciliation and calendar event settings. Days 1–7 mean Sunday–Saturday; zero means an event template and must be used for both endpoints. Rules preserve order; the first match wins. Existing ada array configuration, including global_cfg, is accepted and saved in the canonical object form. The backend rejects missing endpoints, invalid clocks, mismatched event-template days and zero-length windows using the shared validator. Timezone/DST behavior remains that of the runtime scheduler.

EventService demonstrates this block as an optional additional schedule: an on window calls the configured service. Existing event and daily-time behavior remains available. Schedule edits require app restart to rebuild its timers and registrations.

## Save and live apply

1. The form edits a draft. Slider movement does not write SQLite.
2. A create/update request includes `expected_revision` and the complete configuration. `schema_version` may be supplied; a mismatched version is rejected.
3. G1 normalizes and validates the candidate, constructs a side-effect-free factory result, and checks capacity. Default values are materialized in the saved JSON.
4. For an existing app, compare the candidate with its complete active config. A field defaults to `apply: restart`; every changed field must explicitly permit live application. Nested object leaves can opt in individually, or an object can explicitly opt in as a whole.
5. When all changes are live and the active spec implements `PrepareConfig`, prepare a fresh typed config without mutation or I/O. A preparation error rejects the save. Missing hooks require restart.
6. The SQLite worker compares the revision and commits the entire candidate in one transaction. No application mutation occurs before commit acknowledgement.
7. G1 invokes the prepared installer between callbacks, advances the applied revision and preserves the app object's private state and owned resources. If any changed field requires restart, the complete saved candidate remains pending and the old running config stays active.

A minimal app hook is:

```go
func (a *app) prepareConfig(raw json.RawMessage) (func(), error) {
    var next Config
    if err := appdgo.DecodeConfig(raw, &next); err != nil {
        return nil, err
    }
    return func() { a.config = next }, nil
}
```

Return this method in `AppSpec.PrepareConfig`. Decoding creates independent slices/maps. The installer only assigns configuration; it must not perform I/O, register resources, reset state, or fail. Automation callbacks must read tunable values through the current config instead of capturing obsolete field values. Existing timers retain their deadlines; tuning only affects subsequent checks unless the app explicitly implements another policy. New dependency IDs, subscriptions and schedules should require restart.

If a preparation hook panics, the save is rejected. An installer panic is a contract violation: the owner survives, that instance is stopped because its state is uncertain, and the saved config is retained for explicit restart.

## Restart and status

`POST /api/app-instances/{id}/restart` takes `{"expected_revision": N}` and returns an operation ID. It requires the same administrator and same-origin mutation protections as other instance writes. It prepares a fresh app before stopping the old one, cancels/fences only that instance's owned work, and installs the latest saved config without incrementing its revision. Already handed-off remote commands cannot be undone. If dependencies change, the shared HA observation session may resynchronize while other app objects keep their state.

An instance cannot save/delete/stop/restart while its SQLite save is outstanding. Restarting a disabled instance is rejected; enable it to start it from saved configuration. Restart initialization failures are shown in status. Successful local installation is distinct from input/event readiness, which can complete later.

`GET /api/apps` and the runtime snapshot expose `revision` (saved), `applied_revision`, `restart_required`, and `config_pending`. Save/restart operation results include saved/applied revisions and restart_required. A disabled app has applied revision zero. The UI offers Save and apply, Save configuration, Discard changes, and Restart this app and displays both revisions.

SQLite database version 3 adds `schema_version` to `app_instances`. Values stay as one validated `config_json` document per instance, with its existing ID/type/name/enabled/revision fields. Service startup loads the latest committed config, including pending restart edits. Configuration persistence does not persist private counters, water totals, timer handles or incidents.

Unsupported configuration schema versions are surfaced as instance errors and are not silently rewritten; an explicit application migration is required. This change adds version tracking and rejection, not an automatic migration language. YAML import/export of complete legacy app files remains separate; instances are currently created/edited through the existing JSON/form API.

## Verification

Lifecycle integration tests cover live state preservation, complete pending candidates, instance-isolated restart, stale revision rejection, lifecycle serialization while SQLite is blocked, write failure without runtime mutation, service restore, unknown schema versions, and old timer cancellation. Schema tests cover strict metadata, nested validation, defaults, canonical legacy Schedule inputs and shared Schedule invariants. Storage tests cover v1/v2 migration preservation and future-version rejection. Browser checks cover existing apps plus water metadata sliders and mobile layout, optional Schedule editing, saved/pending revision indicators and per-instance restart against fake HA/PageFire services.
