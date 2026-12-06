#!/usr/bin/env python3
"""Build and publish the single AppDGo Instances dashboard."""

import argparse
import json
import os
import re
import shlex
import sys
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
    "GRAFANA_DATASOURCE_UID", "GRAFANA_NAMESPACE", "GRAFANA_FOLDER_UID",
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
            if spec["version"] != 1 or not IDENTIFIER.fullmatch(app_type):
                raise ValueError("Expected format version 1 and a valid app type")
            if f"id: {app_type}" not in metadata.splitlines() or app_type in seen:
                raise ValueError("App type must match config.meta.yaml and be unique")
            counters = {entry["metric"] for entry in spec["counters"]}
            if not spec["title"].strip() or not counters or not spec["panels"]:
                raise ValueError("A tab needs a title, counters, and panels")
            if len(counters) != len(spec["counters"]) or not all(METRIC.fullmatch(name) for name in counters):
                raise ValueError("Counter metric names must be distinct exported app totals")

            ids = set()
            queried = set()
            for panel in spec["panels"]:
                panel_id = panel["id"]
                if not IDENTIFIER.fullmatch(panel_id) or panel_id in ids or not panel["title"].strip():
                    raise ValueError("Each panel needs a unique ID and a title")
                if (panel["type"], panel["query_mode"]) not in {("stat", "instant"), ("timeseries", "range")}:
                    raise ValueError("Use instant stat panels or range time series panels")
                query = panel["query"]
                selectors = re.findall(r"(appdgo_app_[a-z0-9_]+_total)\s*\{([^}]*)\}", query)
                names = {name for name, _ in selectors}
                if not names or not names <= counters or any(f'app_type="{app_type}"' not in labels for _, labels in selectors):
                    raise ValueError(f"{panel_id} must select declared counters for {app_type}")
                queried.update(names)
                ids.add(panel_id)
            if queried != counters:
                raise ValueError(f"Counters missing from the panels: {', '.join(sorted(counters - queried))}")
        except (AttributeError, KeyError, TypeError, ValueError) as err:
            raise ValueError(f"{path}: {err}") from err
        seen.add(app_type)
        yield spec


def build_panel(panel, panel_id, datasource):
    instant = panel["query_mode"] == "instant"
    options = {"reduceOptions": {"calcs": ["lastNotNull"], "fields": "", "values": False},
               "graphMode": "none", "textMode": "value_and_name"} if instant else {}
    fields = {"unit": panel["unit"]} if panel.get("unit") else {}
    query = {"kind": "DataQuery", "group": "prometheus", "version": "v0",
             "datasource": {"name": datasource}, "spec": {
                 "expr": panel["query"], "legendFormat": "{{app}}", "instant": instant, "range": not instant,
             }}
    return {"kind": "Panel", "spec": {
        "id": panel_id, "title": panel["title"],
        "data": {"kind": "QueryGroup", "spec": {
            "queries": [{"kind": "PanelQuery", "spec": {"refId": "A", "hidden": False, "query": query}}],
            "transformations": [], "queryOptions": {},
        }},
        "vizConfig": {"kind": "VizConfig", "group": panel["type"], "version": "12.0.0", "spec": {
            "options": options, "fieldConfig": {"defaults": fields, "overrides": []},
        }},
    }}


def build_dashboard(specs, datasource, folder):
    elements, tabs, ids = {}, [], set()
    for app in sorted(specs, key=lambda spec: spec["app_type"]):
        items = []
        x = y = 0
        for panel in app["panels"]:
            key = f'{app["app_type"]}--{panel["id"]}'
            panel_id = zlib.crc32(key.encode()) & 0x7fffffff
            if panel_id == 0 or panel_id in ids:
                raise ValueError(f"Panel ID collision for {key}")
            ids.add(panel_id)
            elements[key] = build_panel(panel, panel_id, datasource)
            width, height = (8, 6) if panel["type"] == "stat" else (24, 9)
            if x + width > 24:
                x, y = 0, y + 6
            items.append({"kind": "GridLayoutItem", "spec": {
                "x": x, "y": y, "width": width, "height": height,
                "element": {"kind": "ElementReference", "name": key},
            }})
            x += width
            if x == 24:
                x, y = 0, y + height
        tabs.append({"kind": "TabsLayoutTab", "spec": {
            "title": app["title"], "layout": {"kind": "GridLayout", "spec": {"items": items}},
        }})
    metadata = {"name": UID}
    if folder:
        metadata["annotations"] = {"grafana.app/folder": folder}
    return {"apiVersion": f"{GROUP}/v2", "kind": "Dashboard", "metadata": metadata, "spec": {
        "title": "AppDGo Instances", "tags": ["appdgo"], "elements": elements,
        "layout": {"kind": "TabsLayout", "spec": {"tabs": tabs}},
        "annotations": [], "links": [], "variables": [],
        "timeSettings": {"from": "now-7d", "to": "now", "timezone": "browser"},
    }}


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
        raise ValueError("Grafana did not advertise a dashboard schema v2 API with tab support")
    dashboard["apiVersion"] = f"{GROUP}/{version}"
    namespace = quote(settings["GRAFANA_NAMESPACE"] or "default", safe="")
    collection = f"/apis/{GROUP}/{version}/namespaces/{namespace}/dashboards"
    target = f"{collection}/{UID}"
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
    print(f"{url}/d/{UID}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    actions = parser.add_subparsers(dest="action", required=True)
    build = actions.add_parser("build", help="Write the dashboard JSON without contacting Grafana")
    build.add_argument("--output", type=Path, help="Write JSON to this file (default: stdout)")
    build.add_argument("--datasource-uid", help="Override GRAFANA_DATASOURCE_UID for a local build")
    actions.add_parser("publish", help="Build and create or update the dashboard in Grafana")
    args = parser.parse_args()
    try:
        settings = load_settings(ROOT / ".env")
        datasource = getattr(args, "datasource_uid", None) or settings["GRAFANA_DATASOURCE_UID"]
        if not datasource:
            raise ValueError("Set GRAFANA_DATASOURCE_UID in .env")
        dashboard = build_dashboard(definitions(ROOT), datasource, settings["GRAFANA_FOLDER_UID"])
        if args.action == "publish":
            publish(dashboard, settings)
        elif args.output:
            args.output.write_text(json.dumps(dashboard, indent=2) + "\n")
        else:
            print(json.dumps(dashboard, indent=2))
    except (OSError, KeyError, ValueError, URLError) as err:
        parser.exit(1, f"{err}\n")


if __name__ == "__main__":
    main()
