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

The host registers the compiled [Water monitor](water-monitor.md) app with its input definitions and live tunables. The separate `examples/configuration/watermonitor` package demonstrates binding metadata to a typed factory.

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

SQLite database version 3 adds `schema_version` to `app_instances`. Version 4 adds `room_name` and `tags_json`, with empty defaults for existing instances. Version 5 adds `slider_ranges_json`, defaulting to an empty object so existing instances retain app-defined slider ranges. Values stay as one validated `config_json` document per instance, with its existing ID/type/name/enabled/revision fields. Service startup loads the latest committed config, including pending restart edits. Configuration persistence does not persist private counters, water totals, timer handles or incidents.

Unsupported configuration schema versions require an explicit application migration. Instance YAML uses the target AppDGo type's configuration schema. See the [conversion workflow](heat-app-conversion-review.md#import-the-converted-instances) for mapping legacy AppDaemon settings.

## Verification

Lifecycle integration tests cover live state preservation, complete pending candidates, instance-isolated restart, stale revision rejection, lifecycle serialization while SQLite is blocked, write failure without runtime mutation, service restore, unknown schema versions, and old timer cancellation. Schema tests cover strict metadata, nested validation, defaults, canonical legacy Schedule inputs and shared Schedule invariants. Storage tests cover v1/v2 migration preservation and future-version rejection. Browser checks cover existing apps plus water metadata sliders and mobile layout, optional Schedule editing, saved/pending revision indicators and per-instance restart against fake HA/PageFire services.


## App type inventory and instance navigation

The **App types** page shows a searchable table of type name, short description and immutable type tags. Selecting a row opens a read-only definition underneath, split into tunable and fixed fields. It documents each field (including nested fields), its meaning, control/type, required/optional values, defaults, limits, options, units and live/restart behavior. No description, tag or schema editor is exposed; the catalogue API is GET-only.

![App types catalogue with a search field and example rows for button, boiler, and irrigation automations](screenshots/app-types.png)

The **App instances** page shows a searchable table of app name, type, room, tags, restart action and a green/red enabled switch. Selecting a row keeps the table visible and shows its tunables underneath. The settings gear reveals name/room/tags, fixed fields (including entities), and Configuration JSON. The detail pane offers Save, Remove instance, Counters and an app-specific Runtime controls link when available. New instance retains its type dropdown and expands setup fields. Status polling updates table/runtime status without rebuilding the selected form or replacing its draft. Scalar controls show help, units, limits and defaults, with Reset to default when a default is defined. Values are saved explicitly; control movement does not write to SQLite.

Top-level fields use an optional `ui.section: tunable` or `ui.section: fixed` hint to place their entire control subtree. Without a hint, entity/entity_list fields are fixed, other fields marked `apply: live` are tunable, and remaining fields are fixed. A named type's UI section can provide the default for a field using that type. Presentation does not change apply behavior: a fixed entity may apply live, and an explicitly tunable setting may require restart. Collapsing fixed settings only hides controls visually; the complete configuration remains in JSON and every field remains editable.

Instance manifests (`InstanceInput`, `AppConfig` and `/api/app-instances`) include `room_name` and `tags`, outside the app-specific `config`. Room names are optional and trimmed, with a maximum of 200 bytes. Tags are optional, trimmed, empty values removed, deduplicated case-insensitively, limited to 32 entries of at most 64 bytes each, and entered as comma-separated values in the form. Clearing either field removes the saved metadata. The instance ID and display name remain the app's identity.

Search is case-insensitive across display name, instance ID, app type, room and all general tags. Multiple space-separated terms may match different fields; all terms must match. Metadata is saved in the same revision-checked SQLite transaction as configuration and survives edits, enable/disable and service restarts.

The example query `hallway schedule` finds the Hallway lights instance using its room and `schedule` tag.

![Instance search for hallway schedule showing one matching automation out of three](screenshots/instance-search.png)

## Tunable control definitions

The Hallway lights instance has two sliders and numeric inputs. One sets the illuminance below which the lights can turn on. The other sets the illuminance above which they can turn off.

![Hallway lights tunables showing a turn-on threshold of 700 lux and a turn-off threshold of 950 lux](screenshots/tunables.png)

App metadata declares the value contract and its control; instance JSON contains values only. For sliders, numeric bounds define the initial range and each instance can replace them; they are not app-enforced value caps. Other numeric controls retain their declared bounds. Value types and enum choices are enforced by the backend, while `ui.step` is a presentation hint. Registration owns a deep copy of the complete definition, so modifying a caller's original slices/maps after registration cannot change the catalogue. Changing app metadata requires rebuilding the host.

| Value type | UI widget | Definition |
| --- | --- | --- |
| integer / number | slider | minimum, maximum, default, optional step and unit |
| boolean | toggle | true/false default; rendered as an on/off switch |
| string | text_input | default and descriptive help |
| integer / number | number_input | minimum, maximum, default, optional step and unit |
| select | dropdown | immutable options and default |
| time | time_picker | local clock input |
| Schedule@1 | weekly_schedule | per-day start, duration and string value builder |

The backend rejects incompatible widget/type combinations. Widget hints remain optional; existing boolean/string/select definitions automatically use the corresponding controls. `ui.section: tunable` controls visibility independently of `apply: live` or `apply: restart`.

```yaml
  brightness:
    type: integer
    label: Brightness
    help: Desired brightness percentage.
    required: true
    minimum: 0
    maximum: 100
    default: 60
    unit: '%'
    apply: live
    ui: {widget: slider, step: 1, section: tunable}
  weekly_schedule:
    type: Schedule@1
    label: Weekly schedule
    help: A string value for each active time window.
    apply: restart
    ui: {widget: weekly_schedule, section: tunable}
```

The weekly builder offers one or more windows per day (Sunday first), each with local start time, duration in minutes and a string **Value / mode**. It computes end day/time, including midnight and Saturday-to-Sunday wrapping, and writes the existing `rules[].start`, `rules[].end`, and `rules[].mode` JSON. A duration must be at least one second and less than one week. The builder preserves existing rule priority and calendar-template rules; calendar rules remain editable in full Configuration JSON. Schedule options include startup reconciliation and the calendar event name. Runtime timezone/DST behavior and first-matching-rule priority remain unchanged. EventService uses this tunable builder with restart-required semantics.

## Inert Tunable playground app

`apps/tunableplayground` registers an immutable type tagged testing/demo/controls. Create an instance from New instance or the type detail panel. It exercises three sliders, two toggles, two text fields, three numeric inputs, a dropdown, a time input, a nested number/toggle group, the weekly schedule builder and a fixed demo entity. All tunable values apply live. The fixed entity is a placeholder requiring restart when changed.

The app never subscribes to entities/events, starts timers, writes HA state, invokes services or sends notifications. Its GET-only `status` API returns the applied typed configuration for tests; schedule values are stored without registering scheduled work. The runtime's normal Home Assistant readiness and lifecycle still apply to enabled instances. No demonstration instance is automatically added to an existing user's database.


## Instance slider ranges and layout

Creation lays out every configuration field vertically, including slider range inputs and schedule windows. A saved instance opens with compact tunable groups; Settings expands identity, fixed configuration, JSON, and slider range editing. Switches use a sliding white thumb with green on / gray off, including the enabled switch in the instance table.

Each slider has editable **Slider min** and **Slider max** controls during creation and in Settings only. The normal tunables view shows its current slider/value with the saved bounds already applied. Preferences are saved on the instance as `slider_ranges`, outside app-specific `config` and the immutable app type. App slider bounds are defaults, not restrictions. Instance bounds may extend above or below those defaults and only need to be finite numbers with min < max. They do not need to contain the current value, and editing a range never changes that value. Integer slider values remain integers; range endpoints may be fractional. Resetting the value leaves the chosen range intact.

```json
{
  "slider_ranges": {
    "brightness": {"min": 20, "max": 80},
    "limits.threshold": {"min": 10, "max": 90},
    "zones[].level": {"min": 0, "max": 100}
  }
}
```

Nested object fields use dot-separated paths. An array field uses `[]`; every array item shares the range for its schema field. Unknown paths, non-slider fields, nonfinite bounds and inverted/equal endpoints are rejected before saving. App defaults and current values do not restrict the editable range. An empty/omitted map uses app defaults. A range-only change preserves the app's value and runtime state and needs no restart. Preferences persist through service restart and normal revision-checked instance edits.

## Common schedule windows

The weekly builder can add the same start time, duration and string value to **All days**, **All days except Shabbat (Sunday–Friday)**, **Sunday–Thursday**, or **Friday–Saturday**. Add to days appends ordinary weekly rules after existing rules, preserving their priority and calendar rules; identical weekly windows are skipped. Group addition is rejected as a whole if it would exceed the 64-window limit.

These are groups of start days. An overnight window can extend into the following day, including Shabbat. The builder displays the computed end day/time. Saturday remains day 7 in the underlying Sunday-first schema; day 0 remains reserved for calendar-event templates.


## Action icons and field-level validation

New instance and Create instance use an icon-only plus button. Per-instance Restart uses an icon-only circular arrow. Each retains a tooltip and accessible name, and clicking the icon itself invokes the same action. Save and Remove remain labeled.

Range editors accept any finite numeric endpoints with minimum below maximum, including brightness 0–200 or a timer interval range of 1–120 minutes. The metadata range only initializes a new instance. Feedback identifies missing/invalid numbers or unordered endpoints, and clears as inputs are corrected. The same policy applies to all slider controls, including nested sliders and their precise number inputs, in creation and Settings. Plain number-input controls keep their separately declared app limits.

## Automated DOM unit tests

Install the pinned development-only DOM test dependency and run:

```sh
npm ci --ignore-scripts
npm test
```

Use a Node version matching `package.json` engines. `npm run test:ui` runs the DOM tests. jsdom executes the actual embedded HTML/CSS and app scripts with a fake in-memory API, without launching or controlling a browser. The tests cover icon labels/clicks, ranges/values beyond app defaults in creation and Settings, vertical creation/settings visibility, draft preservation during polling, read-only type definitions/search, and schedule day-group addition/deduplication. Five additional pure validation/conversion tests run under `npm test`.

These checks validate DOM behavior and CSS mode selection; visual appearance and real browser rendering remain separate review activities. JavaScript dependencies are excluded from Git and Docker contexts and are not part of the Go runtime.


## Entity picker and tracked entities

Entity configuration fields select one entity from a dropdown containing the current tracked-entity list, or accept one ID in a manual text input. Choosing another entity replaces the previous selection and saves a single string; only `entity_list` fields collect multiple IDs. The dropdown is independent of the input's current text, so a prefilled placeholder such as `light.playground` cannot hide other choices. Domain restrictions still filter the dropdown; available display names are shown alongside IDs.

Use **Manage tracked entities** to open the Entities page and track an existing Home Assistant entity, then return to the instance form and choose it. This navigates without discarding the instance draft. Normal snapshot updates refresh choices without rebuilding fields, changing the configured entity, or overwriting unsaved values. The empty state explains the tracked-list prerequisite. Adding an ID to the tracked list does not create a Home Assistant device. The playground's `light.playground` default remains an inert placeholder; it is not automatically added to the inventory.

DOM regression tests cover the complete add-to-inventory → return-to-draft → select → save flow, manual IDs, friendly names, domain filtering, and single selection surviving input-before-change browser events and polling.


## Creation conflicts, feedback and instance import

New-instance forms suggest an unused ID for the selected type. Duplicate creation is rejected with an explicit ID-already-exists message and never updates the original instance. Stale updates retain revision checks and show a Reload saved instance action; reload discards a draft only after the existing discard confirmation. Save feedback/errors appear beside the form action, receive focus/scroll on error, and preserve the rejected draft.

Select a saved instance and click **Export YAML**. Change `name`, paste the YAML into **Import YAML**, review the draft and its enabled state, then click **Create**. Leave the instance ID blank to assign a new one from the display name. The export uses the saved settings, including any settings that still require a restart.

Use **Download all YAML** to export all saved instances with their stable IDs. **Bulk import YAML** accepts the same `instances` manifest, previews additions and skips, and appends new instances in one operation. [Bulk import format and API](app-platform.md#bulk-instance-import)

The import panel also accepts a complete JSON manifest with an explicit `id`. Accepted JSON fields are id, type, name, room_name, tags, enabled, schema_version, slider_ranges and config. Omit revision fields. The imported configuration is retained as the save source so unknown keys or incorrect types cannot be silently dropped by generated controls. Clear **Save this JSON** to switch to generated form values.

See `docs/examples/tunable-instance.json` for a working Tunable playground example. Missing app config fields are filled by the app's declared defaults when saved. The demo entity remains inert. Change the id before importing another copy.

All AppDGo action buttons use the shared `icons.js` SVG library, including entity actions, settings, instance create/save/remove/reload, schedule windows, reset/help, counters and the two app-specific UIs. Navigation and app/type names retain text. Every action icon keeps an accessible name and tooltip, including dynamically updated save labels.

Validation includes DOM regressions with duplicate-ID/stale-revision behavior in the fake API, plus backend conflict tests. A real-browser pass against a separate Go simulation created a playground through the form, reproduced and recovered from a duplicate create, imported/created a playground from JSON and rejected a duplicate import; both created instances reached Ready with saved/applied revision 1.
