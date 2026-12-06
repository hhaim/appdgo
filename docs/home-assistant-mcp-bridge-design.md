# Home Assistant MCP bridge design

First slice implemented · December 6, 2026

## Recommendation

Extend the existing `appdgo-mcp` command with read-only Home Assistant tools. Codex launches the MCP command locally over stdio. The command calls typed AppDGo HTTP endpoints, and AppDGo makes the upstream Home Assistant WebSocket and REST calls with its existing connection settings. AppDGo is the source of the HA address and token. [Existing AppDGo MCP command](../cmd/appdgo-mcp/main.go) · [AppDGo runtime settings](running-appdgo.md) · [Home Assistant WebSocket API](https://contributors.home-assistant.io/core/internals/websocket-api/) · [Home Assistant REST API](https://contributors.home-assistant.io/core/internals/rest-api/)

**First useful result.** Ask Codex to inspect `solaredge_modbus_multi`. A single call finds the configured integration, joins its devices and registered sensors, and reports which sensors are enabled, disabled, unavailable, or returning a live value. A second call retrieves the inverter’s recorded state changes over a time window. Assist exposure is irrelevant to both reads.

## Comparison

Baseline is Home Assistant Core **2025.12.1**, the installed version reported by the operator. The latest stable Core release checked on December 6, 2026 was **2026.12.0**. Home Assistant added the built-in MCP read-only option in 2026.11. The latest MCP main endpoint can expose the broader **Home Assistant** tool set, which requires an admin account. The separate Device control tool set uses Assist exposure. [2025.12.1 release](https://github.com/home-assistant/core/releases/tag/2025.12.1) · [2026.11 release notes](https://www.home-assistant.io/blog/2026/11/04/release-202611/#other-noteworthy-changes) · [2026.12.0 release](https://github.com/home-assistant/core/releases/tag/2026.12.0) · [MCP configuration](https://www.home-assistant.io/integrations/mcp_server/#configuration-options)

| Need | Current 2025.12.1 Assist MCP setup | Built-in MCP in 2026.12.0 | Proposed API bridge |
| --- | --- | --- | --- |
| Search entities and devices | Live context for entities exposed to Assist | Name search includes disabled entities and devices. Entity and device settings are readable. | Exact integration, config entry, device and domain filters, with names and entity IDs. Includes disabled registry entries. |
| List integrations and their sensors | Live context has no integration inventory tool | Config-entry list includes integration status. Search and templates can be composed to find related entities. | One structured call joins config entries, device registry, entity registry and current states. |
| Read current values | `GetLiveContext` returns an Assist snapshot | Admin tools can read all entity states and attributes using templates. | Bulk lookup by exact entity IDs with selected attributes, units and timestamps. |
| Read recorded changes | Live context has no history tool. | `history__get_history` returns statistics for supported series. | Recorder-backed state rows with entity and time filters, including binary sensor transitions if recorded. |
| Read statistics | Live context has no statistics tool. | Searches statistic IDs and reads time-bucketed statistics. | Optional API-backed statistics using the same stable tool contract on hosts that support it. |
| Diagnose an integration | Inspect the live states of exposed entities. | MCP can read setup status and logs. Core 2026.12 also adds an integration Health view and Recorder storage breakdown to its UI. | V1 summarizes setup status, entity availability and state timestamps. Logs and storage breakdown are follow-on capabilities. |
| Change settings or devices | Assist actions for supported exposed entities. | Broader tool set supports configuration and service calls. Main endpoint can be configured read-only. | Fixed read operations for inventory, states and history. |

The 2026.12 built-in catalog already meets many inventory and live-read needs. The reasons to build are compatibility with existing installs, a typed integration-to-sensor lookup, and access to individual state changes. The community **HA-MCP** project is the quickest external candidate for broad API tooling. It offers standalone `uvx` and Docker setup, integration queries, and both recorded changes and statistics. Its in-process Marketplace install requires 2026.11 or later. Treat standalone support for the required reads on 2025.12.1 as a test result to establish. [Built-in tools](https://www.home-assistant.io/integrations/llm/#list-of-home-assistant-ai-tools) · [2026.12 diagnostics](https://www.home-assistant.io/blog/2026/12/02/release-202612/) · [HA-MCP standalone setup](https://homeassistant-ai.github.io/ha-mcp/setup/) · [HA-MCP history implementation](https://github.com/homeassistant-ai/ha-mcp/blob/master/src/ha_mcp/tools/tools_history.py) · [HA-MCP in-process compatibility](https://github.com/homeassistant-ai/ha-mcp/blob/master/docs/in-process-server.md)

## Tool contract

| Tool | Inputs | Result |
| --- | --- | --- |
| `list_integrations` | Optional name or integration domain, cursor and limit | Configured entries with domain, title, entry ID, load status and sanitized failure information when supplied by HA. |
| `search_entities` | Optional name or ID, entity domains, integration domain, config-entry ID, device ID, enabled/hidden filters, cursor and limit | Registry entries with stable IDs, name, integration, device, and enabled and hidden status. Can include live-only entities with an explicit absent registry record. |
| `inspect_integration` | An integration domain or config-entry ID, optional entity-domain filter, cursor and limit | Matching entries and devices, counts for enabled, disabled and available entities, and matching sensor rows with live value, unit, `last_changed` and `last_updated` when present. |
| `get_states` | A bounded list of exact entity IDs | Per-entity value, selected attributes and timestamps. An ID that has no live state gets an explicit outcome. |
| `get_history` | Exact entity IDs, timestamp range, limit and optional cursor | Recorder state rows per entity with timestamps, retention/coverage information when known, and an explicit truncation indicator. |
| `get_statistics` | Statistic IDs, timestamp range, period and supported statistic types | Time buckets from HA Recorder with units and selected aggregates. Optional after the first slice. |

Use the authoritative `config_entry_id` to associate an entity with a configured integration. Use the registry’s `platform` to identify integration ownership where appropriate, and use `device_id` to link a device. Entity name and ID prefix are text search inputs. Preserve unknown ownership when the registry lacks a reliable join. Multiple integration entries can share a domain, so retain entry IDs in results. [Entity registry implementation](https://github.com/home-assistant/core/blob/dev/homeassistant/components/config/entity_registry.py) · [Device registry implementation](https://github.com/home-assistant/core/blob/dev/homeassistant/components/config/device_registry.py)

An entity can be registered and disabled, enabled with no live state, reporting `unknown` or `unavailable`, or returning a value. `0 W` is a valid observation. An old `last_changed` can reflect a stable reading. Report the timestamp fields as received and treat provider-specific freshness as separate evidence. Report an empty history result with its query window and available coverage.

## API and compatibility

```text
Codex → appdgo-mcp → AppDGo HTTP API → Home Assistant REST / WebSocket
                           │
                           └─ Sends the HA token already saved in AppDGo
```

| Read | Proposed AppDGo route | Home Assistant interface |
| --- | --- | --- |
| Configured integrations | `GET /api/hass/integrations` | WebSocket `config_entries/get`, with REST `/api/config/config_entries/entry` as a fallback when the command is unsupported. |
| Entity and device inventory | `GET /api/hass/entities` and `GET /api/hass/integration` | WebSocket `config/entity_registry/list` and `config/device_registry/list`. The full entity list includes disabled entries. |
| Current state | `GET /api/hass/states` | WebSocket `get_states` when an inventory join needs a snapshot. REST `GET /api/states/{entity_id}` for bounded exact-ID reads. |
| Recorded history | `GET /api/hass/history` | REST `GET /api/history/period/<timestamp>` with `filter_entity_id` and `end_time`. Request compact rows and select all recorded changes where supported. |
| Statistics | `GET /api/hass/statistics` | WebSocket `recorder/statistics_during_period` after verifying availability and request shape. |

[Config entry implementation](https://github.com/home-assistant/core/blob/dev/homeassistant/components/config/config_entries.py) · [REST history](https://contributors.home-assistant.io/core/internals/rest-api/#get-apihistoryperiodtimestamp) · [Recorder WebSocket implementation](https://github.com/home-assistant/core/blob/dev/homeassistant/components/recorder/websocket_api.py)

- Use 2025.12.1 and 2026.12.0 as verification targets. Record the version from the handshake for diagnostics. Decide whether an optional feature is available based on the command response. Report a permission failure, missing capability, unavailable HA connection or genuinely empty result distinctly. A supported historical query retains its meaning across versions.
- Begin with on-demand reads. Take one bounded registry and state snapshot per inspection and join locally. Return stable ordering and page at the tool boundary. Bound time windows, entity counts, response bytes and request time before fetching history. A tool-local cache can be added if measured latency warrants it.
- Read Home Assistant’s history and statistics APIs regardless of the Recorder database engine. History follows HA’s filters and retention. The newer UI’s database-size breakdown is a separate diagnostic and requires a suitable API on the target. Direct database inspection would require a separately scoped read-only connection or snapshot. [Recorder configuration](https://www.home-assistant.io/integrations/recorder/) · [2026.12 storage view](https://www.home-assistant.io/blog/2026/12/02/release-202612/)
- Route HA reads to a bounded worker in AppDGo. Capture the applied connection settings through the runtime owner and pass them only inside the service. Run queries with deadlines and cancellation outside the automation loop. The worker can use a separate short-lived HA connection for registry queries, independent of the automation subscriptions. [Existing HA transport](../internal/hass/worker.go) · [Runtime settings design](runtime-settings-design.md)

## How to use it

Run AppDGo with the Home Assistant URL and token already saved in its runtime settings. The MCP command uses AppDGo’s existing loopback address and app authentication if enabled. AppDGo uses the saved token to authenticate to HA and returns only the query result. HA applies the account’s permissions to each upstream API call. [AppDGo setup and credential storage](running-appdgo.md) · [AppDGo MCP HTTP client](../cmd/appdgo-mcp/tune.go) · [Home Assistant WebSocket authentication](https://contributors.home-assistant.io/core/internals/websocket-api/#authentication-phase)

Run an AppDGo build that includes the HA read routes. Rebuild `appdgo-mcp` and reconnect Codex to pick up the new tools. If setting up the MCP connector for the first time, register the updated binary against AppDGo’s loopback origin. Substitute your own binary path and the port AppDGo uses.

```sh
go build -o /absolute/path/to/bin/appdgo-mcp ./cmd/appdgo-mcp
codex mcp add appdgo -- /absolute/path/to/bin/appdgo-mcp \
  -url http://127.0.0.1:8080
codex mcp get appdgo
```

### Example requests in Codex

- “List every SolarEdge Modbus Multi sensor and binary sensor, including disabled ones. Show its entity ID, current value and availability.” Calls `inspect_integration` with `integration=solaredge_modbus_multi` and `domains=[sensor,binary_sensor]`.
- “Find all automations with ‘boiler’ in their name.” Calls `search_entities` with the query and `domains=[automation]`.
- “Show the SolarEdge Problem and inverter Status transitions over the last six hours.” Calls `get_history` using exact IDs resolved from inventory and explicit timestamps.
- “Show hourly SolarEdge power and energy statistics for yesterday.” Calls `get_statistics` after confirming the statistic IDs and supported period. Statistics support is part of the second slice.

AppDGo owns the upstream origin and permits fixed read routes. The MCP tool arguments contain query parameters such as an integration ID, entity IDs and dates. Model-facing output contains selected fields and bounded results. Integration reads return metadata such as domain, title, status and IDs.

## Delivery and verification

1. **First slice.** Add five read tools to `appdgo-mcp` and their AppDGo API routes. Exercise the full MCP → AppDGo → HA path against a fixture that models multiple config entries, disabled entities, unavailable states and a binary sensor with recorded changes. Verify that the queries use the applied HA settings and keep the token out of API responses. Cover missing settings, authentication, deadlines, permissions and result limits.
2. **Live acceptance.** Against 2025.12.1, compare the SolarEdge device’s registry membership with the known snapshot from December 5. The snapshot had 29 sensors and binary sensors, of which 24 were enabled and five disabled. Treat the count as a comparison point for that installation and flag changes. Verify a known history interval and record what the Recorder returns. Repeat the same MCP calls against 2026.12.0 to check response compatibility.
3. **Second slice.** Add statistics and targeted diagnostics when they answer a concrete question. The first useful diagnostic is an integration report that identifies unavailable inputs alongside the relevant recorded transitions and reports missing data explicitly. Use it to commission the SolarEdge monitor’s inputs.

Codex app-server verified the first slice against a SolarEdge fixture using only AppDGo’s saved HA connection. The fixture returned 25 rows across 24 enabled sensors and empty history for five disabled sensors. On December 6, 2026, Codex queried the deployed AppDGo server and confirmed 29 Modbus Multi sensors and 21 disabled SolarEdge cloud sensors. Individual history queries covered all 50 IDs over a 24-hour window. AppDGo reported 78,514 Recorder rows across 18 sensors. A grouped 24-hour history query hit the AppDGo deadline during the isolated test. The 2026.12.0 compatibility check remains pending.
