#!/usr/bin/env python3
"""Build and publish the single AppDGo Instances dashboard."""

import argparse
import json
import os
import re
import shlex
import zlib
from pathlib import Path
from urllib.error import HTTPError, URLError
from urllib.parse import quote, urlsplit
from urllib.request import HTTPRedirectHandler, Request, build_opener


ROOT = Path(__file__).resolve().parents[4]
UID = "appdgo-instances"
GROUP = "dashboard.grafana.app"
CONFIG_KEYS = {
    "GRAFANA_URL", "GRAFANA_SERVICE_ACCOUNT_TOKEN", "GRAFANA_API_KEY",
    "GRAFANA_DATASOURCE_UID", "GRAFANA_NAMESPACE", "GRAFANA_FOLDER_UID", "GRAFANA_DASHBOARD_UID",
}
IDENTIFIER = re.compile(r"[a-z][a-z0-9]*(?:-[a-z0-9]+)*")
METRIC = re.compile(r"appdgo_app_[a-z0-9_]+_total")


def load_settings(path):
    settings = {key: os.environ.get(key, "") for key in CONFIG_KEYS}
    if path.exists():
        for line in path.read_text().splitlines():
            key, _, value = line.strip().removeprefix("export ").partition("=")
            key = key.strip()
            if key not in CONFIG_KEYS:
                continue
            words = shlex.split(value, comments=True)
            if len(words) > 1:
                raise ValueError(f"Quote the value of {key} in .env")
            if words and words[0]:
                settings[key] = words[0]
    return settings


def definitions(root):
    files = sorted(root.glob("apps/*/grafana.json"))
    if not files:
        raise ValueError("No apps/*/grafana.json definitions found")

    seen = set()
    for path in files:
        spec = json.loads(path.read_text())
        try:
            app_type = spec["app_type"]
            metadata = (path.parent / "config.meta.yaml").read_text()
            if spec["version"] not in (1, 2) or not IDENTIFIER.fullmatch(app_type):
                raise ValueError("Expected format version 1 or 2 and a valid app type")
            if f"id: {app_type}" not in metadata.splitlines() or app_type in seen:
                raise ValueError("App type must match config.meta.yaml and be unique")
            counters = {entry["metric"] for entry in spec["counters"]}
            if not spec["title"].strip() or not counters or not spec["panels"]:
                raise ValueError("An app section needs a title, counters, and panels")
            if len(counters) != len(spec["counters"]) or not all(METRIC.fullmatch(name) for name in counters):
                raise ValueError("Counter metric names must be distinct exported app totals")

            ids = set()
            queried = set()
            for panel in spec["panels"]:
                panel_id = panel["id"]
                if not IDENTIFIER.fullmatch(panel_id) or panel_id in ids or not panel["title"].strip():
                    raise ValueError("Each panel needs a unique ID and a title")
                names = panel_metrics(panel, spec["version"], app_type)
                if not names or not names <= counters:
                    raise ValueError(f"{panel_id} must select declared counters")
                queried.update(names)
                ids.add(panel_id)
            if queried != counters:
                raise ValueError(f"Counters missing from the panels: {', '.join(sorted(counters - queried))}")
        except (AttributeError, KeyError, TypeError, ValueError) as err:
            raise ValueError(f"{path}: {err}") from err
        seen.add(app_type)
        yield spec


def panel_metrics(panel, version, app_type):
    if version == 1:
        if (panel["type"], panel["query_mode"]) not in {("stat", "instant"), ("timeseries", "range")}:
            raise ValueError("Use instant stat panels or range time series panels")
        selectors = re.findall(r"(appdgo_app_[a-z0-9_]+_total)\s*\{([^}]*)\}", panel["query"])
        if any(f'app_type="{app_type}"' not in labels for _, labels in selectors):
            raise ValueError(f'{panel["id"]} must select counters for {app_type}')
        return {name for name, _ in selectors}

    if panel.get("width", 12) not in (12, 24):
        raise ValueError("Chart width must be 12 or 24")
    view = panel.get("view", "events")
    if view not in ("events", "event-markers", "per-hour", "per-minute"):
        raise ValueError("Chart view must be events, event-markers, per-hour, or per-minute")
    if not panel["description"].strip():
        raise ValueError("Give each chart a description")
    labels = [series["label"] for series in panel["series"]]
    if not all(label.strip() for label in labels) or len(labels) != len(set(labels)):
        raise ValueError("Each chart series needs a unique label")
    if view == "event-markers" and not 1 <= len(labels) <= 3:
        raise ValueError("An event lane supports one to three event labels")
    return {series["metric"] for series in panel["series"]}


def chart_queries(app_type, panel):
    view = panel.get("view", "events")
    app_labels = f'app_type="{app_type}",job="appdgo"'
    if view == "event-markers":
        idle = f"0 * count by (app) (appdgo_app_runtime_state_callbacks_total{{{app_labels}}})"
        # A bit per event category preserves simultaneous events in one lane.
        markers = []
        for index, series in enumerate(panel["series"]):
            metric = f'{series["metric"]}{{{app_labels}}}'
            hits = f"max by (app) (increase_prometheus({metric}[$__interval])) > bool 0"
            markers.append(f"(({hits}) or on (app) ({idle})) * {1 << index}")
        yield " + ".join(markers), "{{app}}"
        return
    for series in panel["series"]:
        selector = f'{series["metric"]}{{{app_labels}}}'
        if view == "events":
            expression = f"increase({selector}[$__interval])"
        elif view == "per-hour":
            expression = f"3600 * rate({selector}[1h])"
        else:
            expression = f"60 * rate({selector}[$__rate_interval])"
        legend = "{{app}}" if len(panel["series"]) == 1 else "{{app}} · " + series["label"]
        yield expression, legend


def build_panel(panel, panel_id, datasource, queries, instant=False):
    marker = panel.get("view") == "event-markers"
    kind = "status-history" if marker else panel.get("type", "timeseries")
    query_options = {"interval": "1m"}
    options = {
        "tooltip": {"mode": "multi", "sort": "desc"},
        "legend": {"showLegend": True, "displayMode": "list", "placement": "bottom", "calcs": []},
    }
    fields = {"color": {"mode": "palette-classic-by-name"}, "min": 0}
    if marker:
        # Grafana's status-history panel needs at least two pixels per sample.
        query_options["maxDataPoints"] = 100
        options = {
            "showValue": "never", "rowHeight": 0.62, "colWidth": 0.45,
            "tooltip": {"mode": "single"}, "legend": {"showLegend": False},
        }
        colors = ("green", "blue", "red")
        labels = [series["label"] for series in panel["series"]]
        mapping = {"0": {"index": 0, "text": "No event", "color": "transparent"}}
        for mask in range(1, 1 << len(labels)):
            active = [index for index in range(len(labels)) if mask & (1 << index)]
            mapping[str(mask)] = {
                "index": mask,
                "text": " + ".join(labels[index] for index in active),
                "color": colors[active[0]] if len(active) == 1 else "purple",
            }
        fields["mappings"] = [{"type": "value", "options": mapping}]
        fields["custom"] = {"fillOpacity": 95, "lineWidth": 0}
    elif kind == "stat":
        options = {
            "reduceOptions": {"calcs": ["lastNotNull"], "fields": "", "values": False},
            "graphMode": "none", "textMode": "value_and_name",
        }
    else:
        fields["custom"] = {
            "drawStyle": "line", "lineWidth": 2, "fillOpacity": 14,
            "showPoints": "auto", "spanNulls": False,
        }
    if panel.get("unit"):
        fields["unit"] = panel["unit"]
    targets = []
    for index, (expression, legend) in enumerate(queries):
        query = {
            "kind": "DataQuery", "group": "prometheus", "version": "v0",
            "datasource": {"name": datasource}, "spec": {
                "expr": expression, "legendFormat": legend, "instant": instant, "range": not instant,
                "interval": "1m",
            },
        }
        targets.append({"kind": "PanelQuery", "spec": {"refId": chr(ord("A") + index), "hidden": False, "query": query}})
    return {"kind": "Panel", "spec": {
        "id": panel_id, "title": panel["title"], "description": panel.get("description", ""),
        "data": {"kind": "QueryGroup", "spec": {
            "queries": targets, "transformations": [], "queryOptions": query_options,
        }},
        "vizConfig": {"kind": "VizConfig", "group": kind, "version": "12.0.0", "spec": {
            "options": options, "fieldConfig": {"defaults": fields, "overrides": []},
        }},
    }}


OVERVIEW = (
    ({"id": "coverage", "title": "App instances reporting",
      "description": "Instances whose runtime counters are reaching VictoriaMetrics."}, [
         ('count(count by (app_type, app) (appdgo_app_runtime_state_callbacks_total{job="appdgo",app_type!="compiled"}))', "Instances"),
     ]),
    ({"id": "automation-requests", "title": "Home Assistant requests over time",
      "description": "Commands and state writes accepted by AppDGo, counted per chart interval."}, [
         ('sum(increase(appdgo_app_runtime_service_calls_total{job="appdgo"}[$__interval]))', "Service commands"),
         ('sum(increase(appdgo_app_runtime_state_writes_total{job="appdgo"}[$__interval]))', "State writes"),
     ]),
)


def build_dashboard(specs, datasource, folder, uid=UID):
    elements, rows, ids = {}, [], set()

    def add_row(app_type, title, panels, collapsed):
        items = []
        x = y = 0
        for panel, queries, instant in panels:
            key = f'{app_type}--{panel["id"]}'
            panel_id = zlib.crc32(key.encode()) & 0x7fffffff
            if panel_id == 0 or panel_id in ids:
                raise ValueError(f"Panel ID collision for {key}")
            ids.add(panel_id)
            elements[key] = build_panel(panel, panel_id, datasource, queries, instant)
            width, height = panel.get("width", 12), 9
            if x + width > 24:
                x, y = 0, y + height
            items.append({"kind": "GridLayoutItem", "spec": {
                "x": x, "y": y, "width": width, "height": height,
                "element": {"kind": "ElementReference", "name": key},
            }})
            x += width
            if x == 24:
                x, y = 0, y + height
        rows.append({"kind": "RowsLayoutRow", "spec": {
            "title": title, "collapse": collapsed, "layout": {"kind": "GridLayout", "spec": {"items": items}},
        }})

    add_row("overview", "Overview", ((panel, queries, False) for panel, queries in OVERVIEW), False)
    for app in sorted(specs, key=lambda spec: (spec["app_type"] != "pir-timer-off", spec["app_type"])):
        app_type = app["app_type"]
        if app["version"] == 2:
            panels = ((panel, chart_queries(app_type, panel), False) for panel in app["panels"])
        else:
            panels = ((panel, [(panel["query"], "{{app}}")], panel["query_mode"] == "instant") for panel in app["panels"])
        add_row(app_type, app["title"], panels, app_type != "pir-timer-off")
    metadata = {"name": uid}
    if folder:
        metadata["annotations"] = {"grafana.app/folder": folder}
    return {"apiVersion": f"{GROUP}/v2", "kind": "Dashboard", "metadata": metadata, "spec": {
        "title": "AppDGo Instances", "tags": ["appdgo"], "cursorSync": "Off", "editable": True,
        "elements": elements, "layout": {"kind": "RowsLayout", "spec": {"rows": rows}},
        "annotations": [], "links": [], "variables": [],
        "timeSettings": {"from": "now-24h", "to": "now", "timezone": "browser"},
    }}


def classic_dashboard(resource):
    """Convert the generated rows to the JSON accepted by Grafana's importer."""
    spec = resource["spec"]
    panels = []
    row_y = 0
    for row_id, row in enumerate(spec["layout"]["spec"]["rows"], start=1):
        group = row["spec"]
        children = []
        for item in group["layout"]["spec"]["items"]:
            position = item["spec"]
            panel = spec["elements"][position["element"]["name"]]["spec"]
            viz = panel["vizConfig"]
            targets = []
            for entry in panel["data"]["spec"]["queries"]:
                target = entry["spec"]
                query = target["query"]
                datasource = {"type": "prometheus", "uid": query["datasource"]["name"]}
                targets.append({
                    **query["spec"], "refId": target["refId"], "hide": target["hidden"],
                    "datasource": datasource,
                })
            children.append({
                "id": panel["id"], "title": panel["title"], "description": panel["description"],
                "type": viz["group"], "pluginVersion": viz["version"],
                "datasource": targets[0]["datasource"], "interval": "1m",
                "options": viz["spec"]["options"], "fieldConfig": viz["spec"]["fieldConfig"],
                "targets": targets,
                "gridPos": {"x": position["x"], "y": row_y + 1 + position["y"],
                            "w": position["width"], "h": position["height"]},
            })
            if "maxDataPoints" in panel["data"]["spec"]["queryOptions"]:
                children[-1]["maxDataPoints"] = panel["data"]["spec"]["queryOptions"]["maxDataPoints"]
        collapsed = group["collapse"]
        panels.append({
            "id": row_id, "title": group["title"], "type": "row", "collapsed": collapsed,
            "gridPos": {"x": 0, "y": row_y, "w": 24, "h": 1},
            "panels": children if collapsed else [],
        })
        row_y += 1
        if not collapsed:
            panels.extend(children)
            row_y = max(panel["gridPos"]["y"] + panel["gridPos"]["h"] for panel in children)

    return {
        "uid": resource["metadata"]["name"], "title": spec["title"], "tags": spec["tags"],
        "editable": spec["editable"], "schemaVersion": 41,
        "time": {key: spec["timeSettings"][key] for key in ("from", "to")},
        "timezone": spec["timeSettings"]["timezone"], "panels": panels,
    }


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def publish(dashboard, settings):
    url = settings["GRAFANA_URL"].rstrip("/")
    token = settings["GRAFANA_SERVICE_ACCOUNT_TOKEN"] or settings["GRAFANA_API_KEY"]
    parsed = urlsplit(url)
    if not token or parsed.scheme not in {"http", "https"} or not parsed.hostname:
        raise ValueError("Set GRAFANA_URL and GRAFANA_SERVICE_ACCOUNT_TOKEN in .env")
    if parsed.username or parsed.password or parsed.query or parsed.fragment:
        raise ValueError("Use a Grafana base URL without credentials, query, or fragment")
    opener = build_opener(NoRedirect)

    def request(method, path, body=None, allow_missing=False):
        data = json.dumps(body).encode() if body is not None else None
        headers = {"Authorization": f"Bearer {token}", "Accept": "application/json"}
        if data is not None:
            headers["Content-Type"] = "application/json"
        try:
            with opener.open(Request(url + path, data=data, headers=headers, method=method), timeout=20) as response:
                return json.load(response)
        except HTTPError as err:
            if err.code == 404 and allow_missing:
                return None
            message = " (dashboard changed concurrently)" if err.code == 409 else ""
            raise ValueError(f"Grafana {method} {path}: HTTP {err.code}{message}") from err

    discovery = request("GET", f"/apis/{GROUP}", allow_missing=True)
    available = {item["version"] for item in (discovery or {}).get("versions", [])}
    version = next((entry for entry in ("v2", "v2beta1") if entry in available), None)
    if version is None:
        raise ValueError("Grafana did not advertise a dashboard schema v2 API")
    dashboard["apiVersion"] = f"{GROUP}/{version}"
    namespace = quote(settings["GRAFANA_NAMESPACE"] or "default", safe="")
    collection = f"/apis/{GROUP}/{version}/namespaces/{namespace}/dashboards"
    uid = quote(dashboard["metadata"]["name"], safe="")
    target = f"{collection}/{uid}"
    current = request("GET", target, allow_missing=True)
    if current is None:
        request("POST", collection, dashboard)
    else:
        metadata = dashboard["metadata"]
        metadata["resourceVersion"] = current["metadata"]["resourceVersion"]
        annotations = current["metadata"].get("annotations", {})
        folder = annotations.get("grafana.app/folder")
        if folder:
            metadata.setdefault("annotations", {}).setdefault("grafana.app/folder", folder)
        request("PUT", target, dashboard)
    print(f"{url}/d/{uid}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    actions = parser.add_subparsers(dest="action", required=True)
    build = actions.add_parser("build", help="Write the dashboard JSON without contacting Grafana")
    build.add_argument("--output", type=Path, help="Write JSON to this file (default: stdout)")
    build.add_argument("--datasource-uid", help="Override GRAFANA_DATASOURCE_UID for a local build")
    build.add_argument("--classic", action="store_true", help="Write import JSON that preserves the configured dashboard UID")
    actions.add_parser("publish", help="Build and create or update the dashboard in Grafana")
    args = parser.parse_args()
    try:
        settings = load_settings(ROOT / ".env")
        datasource = getattr(args, "datasource_uid", None) or settings["GRAFANA_DATASOURCE_UID"]
        if not datasource:
            raise ValueError("Set GRAFANA_DATASOURCE_UID in .env")
        uid = settings["GRAFANA_DASHBOARD_UID"] or UID
        dashboard = build_dashboard(definitions(ROOT), datasource, settings["GRAFANA_FOLDER_UID"], uid)
        if args.action == "publish":
            publish(dashboard, settings)
        else:
            output = json.dumps(classic_dashboard(dashboard) if args.classic else dashboard, indent=2) + "\n"
            if args.output:
                args.output.write_text(output)
            else:
                print(output, end="")
    except (OSError, KeyError, ValueError, URLError) as err:
        parser.exit(1, f"{err}\n")


if __name__ == "__main__":
    main()
