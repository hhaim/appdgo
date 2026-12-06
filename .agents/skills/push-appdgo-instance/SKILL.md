---
name: push-appdgo-instance
description: Append and deploy a new instance of a registered AppDGo app, verify it in the API and web UI, or reconcile saved live tunables back into the canonical instance YAML after the user approves the diff.
---

Use the checkout's `examples/apps/appdgo-instances.yaml` as the source of truth for deployed instance definitions.

Read `APPDGO_API_URL` from the checkout's `.env` and use it as the base URL for both API and browser verification. If it is missing or invalid, report the configuration blocker. Use the configured AppDGo administrator credentials when required. Read `APPDGO_ADMIN_PASSWORD` from `.env` when configured and keep credentials out of output and artifacts. Use `X-AppdGo: 1` on POST requests.

## Deploy one new instance

1. Check the target's `GET /api/app-types` for the registered type and its configuration schema. Check the canonical YAML and `GET /api/app-instances` for the intended stable ID. If the ID already exists, determine whether it is a matching entry from a prior attempt or a conflict before proceeding.
2. Append one entry under the canonical file's `instances:` list. Put a YAML `#` comment directly above it that explains why this instance exists. Follow the surrounding style and preserve the rest of the file. Validate the YAML and inspect the diff. If resuming from a matching entry already in YAML, reuse it.
3. Extract just that entry from the canonical file into a temporary YAML document with an `instances:` list. Send it as `application/yaml` to `POST /api/app-instances/import-bulk/preview`. Require exactly one `create` for the intended ID, then send the same payload to `POST /api/app-instances/import-bulk`. This route preserves the explicit ID. A `skip` requires checking the existing saved instance against the intended definition before reporting the outcome.
4. Poll `GET /api/operations/{id}` using the returned `operation_id` until completion or timeout. Confirm the operation completed, the target ID appears in `result.created_ids`, and it is absent from `result.apply_failed_ids`. If the request outcome is uncertain, read back the operation and instance state before retrying. Report a saved instance with an apply error as a failed activation.
5. Verify the saved type, enabled state, and intended config with `GET /api/app-instances`, accounting for defaults from the type schema. Check `GET /api/apps` for this ID's readiness, errors, and applied revision if enabled. Report a disabled instance as saved and disabled. In the browser, confirm the instance row and status in **App instances**. For an enabled type with a dashboard, open its actual panel or standalone dashboard and verify that it shows live state for the intended ID. Report each check you could not verify.

See [App platform API](../../../docs/app-platform.md#bulk-instance-import) and [App dashboards](../../../docs/app-dashboards.md#app-opt-in-and-layout).

## Sync saved tunables to YAML

1. Match the saved instance and YAML entry by exact ID, type, and schema version. Read the saved config and revision from `GET /api/app-instances` and identify tunable paths using the live app type metadata from `GET /api/app-types` or the AppDGo MCP `list_tunables` tool. Use `GET /api/apps` to flag saved values pending restart.
2. Prepare the smallest YAML change for the differing tunable values in the selected entry. Preserve its comments and all unrelated content. Show the exact unified diff and wait for explicit approval of that diff before editing the checkout. If there are no tunable differences, report that the YAML is current.
3. Before applying the approved change, recheck the live saved revision and the affected YAML entry. If either changed, recompute the diff and ask for approval of the new diff. After applying, validate the YAML and verify that the resulting change matches the approved diff. Sync writes to the canonical YAML only.
