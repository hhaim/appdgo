# Grafana dashboard for AppDGo counters

**AppDGo Instances** is one Grafana dashboard with a fleet overview and a collapsible row for each registered app type. Every instance of a type uses the same charts. Instance IDs appear in legends and come from the `app` label on exported counters.

```text
apps/*/grafana.json ──→ publisher skill ──→ Grafana dashboard definition
                                                 │ queries
                                                 ▼
AppDGo /metrics ── scraped every 30s ──→ VictoriaMetrics
```

## Dashboard definitions

Each package owns its [versioned `grafana.json` definition](app-dashboards.md#grafana-dashboard-definition-format). The overview charts show instances reporting and accepted Home Assistant requests over time. App rows group related measurements so operators can compare demand, outcomes, and failures. Discrete milestones use short markers on one lane per instance. The [PIR Timer Off row](../apps/pirtimeroff/grafana.json) opens by default and shows OFF transitions attributed to the app's command. Other app rows start collapsed. New instances appear after VictoriaMetrics observes their series.

The app review added these counters where the existing metrics left gaps.

| App | New measurements |
| --- | --- |
| Basement button | Room ON and OFF requests and failed service calls |
| Event service | Service invocation failures |
| Xiaomi gateway ringtone | Home Assistant acknowledgements, request failures, and invalid selections |
| HeatApp | Observed output starts and stops and exhausted verification attempts |
| PIR Timer Off | Confirmed timer shutoffs and verification errors |
| Tunable playground | Changed configurations applied live |

## Grafana publishing

Use the [publisher skill](../.agent/skills/grafana-app-dashboards/SKILL.md) with a Grafana installation that advertises schema v2 or v2beta1. Set the following in the checkout's ignored `.env`. [Grafana Dashboard API](https://grafana.com/docs/grafana/latest/developer-resources/api-reference/http-api/dashboard/)

| Setting | Value |
| --- | --- |
| `GRAFANA_URL` | Grafana base URL, including any deployment subpath. |
| `GRAFANA_SERVICE_ACCOUNT_TOKEN` | Token with permission to read and create or update dashboards in the destination folder. |
| `GRAFANA_DATASOURCE_UID` | UID of the Grafana **Prometheus** data source that queries VictoriaMetrics. |
| `GRAFANA_DASHBOARD_UID` | Optional UID of the existing dashboard. Defaults to `appdgo-instances`. |
| `GRAFANA_NAMESPACE` | Grafana API namespace. Defaults to `default`. |
| `GRAFANA_FOLDER_UID` | Optional destination folder UID. |

```bash
python3 .agent/skills/grafana-app-dashboards/scripts/dashboard.py build --output /tmp/appdgo-instances.json
python3 .agent/skills/grafana-app-dashboards/scripts/dashboard.py publish
```

`build` writes the merged JSON locally. Use `build --classic` for the Grafana Import dashboard screen, which preserves the configured UID and offers **Import (Overwrite)** for an existing dashboard. `publish` creates or updates the configured dashboard UID, using its current Grafana resource version to detect concurrent edits. Grafana MCP is an optional publishing route when its `update_dashboard` tool supports writing schema v2 to the configured Grafana. [Grafana MCP authentication](https://grafana.com/docs/grafana/latest/ai-tools/mcp/configure/authentication/)

## VictoriaMetrics scrape setup

1. Copy the [AppDGo scrape job](../examples/monitoring/appdgo-scrape.yml) into the scraper's Prometheus-compatible configuration. Replace the example target with the AppDGo host and port reachable from the scraper. On the same trusted host an HTTP target may use `scheme: http` and the local AppDGo listen port. For a remote scraper, use the HTTPS address that routes `/metrics` to AppDGo.
2. Mount a secret file containing the AppDGo admin password at the configured `basic_auth.password_file` path. AppDGo currently uses the `admin` Basic Auth user for `/metrics`. Keep this secret on the scrape side. The Grafana service account token is used only for dashboard publication.
3. If single-node VictoriaMetrics scrapes directly, include the job in its `-promscrape.config` file. If `vmagent` scrapes, add the job to its `-promscrape.config` and ensure its `-remoteWrite.url` points to VictoriaMetrics. Use one scrape path for each AppDGo target. Start with 30-second scrapes and retention of 12 months. Single-node retention is configured with `-retentionPeriod=12` and applies to the whole store. [Single-node VictoriaMetrics](https://docs.victoriametrics.com/single-server-victoriametrics/) · [vmagent](https://docs.victoriametrics.com/victoriametrics/vmagent/)
4. In Grafana, configure a Prometheus data source for the VictoriaMetrics read endpoint and use its UID in `.env`. Confirm `up{job="appdgo"} == 1` in Explore. Then check that `appdgo_app_dynamic_timer_off_attributed_total{app_type="pir-timer-off"}` returns a series with `app` for each running PIR Timer Off instance. Open the dashboard and check the instance lanes and markers after the first attributed OFF. [Grafana data source setup](https://docs.victoriametrics.com/victoriametrics/integrations/grafana/)

Counter values reset when AppDGo replaces app instances. VictoriaMetrics retains samples it already collected, and `increase()` and `rate()` account for observed resets. Collection begins with the first scrape. A reset between scrapes can lose increments made after the last sample.
