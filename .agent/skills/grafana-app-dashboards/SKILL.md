---
name: grafana-app-dashboards
description: Build the AppDGo Instances Grafana dashboard from per-app grafana.json definitions, and publish it when requested.
---

# AppDGo Grafana dashboards

Run the bundled script from the AppDGo checkout. It combines `apps/*/grafana.json` into a Grafana schema v2 resource with an overview and one collapsible row per app type. Charts retain a series for each app instance. See the [app definition format](../../../docs/app-dashboards.md#grafana-dashboard-definition-format) and the [Grafana and scrape design](../../../docs/grafana-app-counters-design.md).

```bash
python3 .agent/skills/grafana-app-dashboards/scripts/dashboard.py build --output /tmp/appdgo-instances.json
python3 .agent/skills/grafana-app-dashboards/scripts/dashboard.py publish
```

Build for inspection and publish when the user requests publication. Use the Grafana URL, service account token, and Prometheus data source UID from the checkout's `.env`. Keep credentials out of the generated JSON and tool output. The publisher updates `GRAFANA_DASHBOARD_UID` when configured and defaults to `appdgo-instances`. If Grafana returns a version conflict, report it so the user can review the concurrent edit. For publication through the signed-in Grafana web UI, use `build --classic` and verify the configured UID in the Import dashboard preview before overwriting.

For a configured Grafana MCP connection, the generated schema v2 resource can also go to `update_dashboard` if that tool supports v2 writes to the configured Grafana. Use the same dashboard UID. VictoriaMetrics scraping runs independently of dashboard publication.
