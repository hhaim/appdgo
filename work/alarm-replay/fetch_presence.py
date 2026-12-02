"""Export the configured presence histories from Home Assistant Recorder."""

import argparse
import csv
from datetime import datetime
from getpass import getpass
import json
import os
from pathlib import Path
from urllib.error import HTTPError
from urllib.parse import quote, urlencode
from urllib.request import HTTPRedirectHandler, ProxyHandler, Request, build_opener


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base-url", required=True)
    parser.add_argument("--config", type=Path, required=True)
    parser.add_argument("--start", required=True)
    parser.add_argument("--end", required=True)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    config = json.loads(args.config.read_text())
    entities = [config["household"], *config["people"]]
    token = os.environ.get("ALARM_REPLAY_HASS_TOKEN") or getpass("Home Assistant token: ")
    if not token.strip():
        parser.error("a Home Assistant token is required")
    params = urlencode({
        "filter_entity_id": ",".join(entities),
        "end_time": args.end,
        "no_attributes": "",
        "significant_changes_only": "0",
    })
    url = f"{args.base_url.rstrip('/')}/api/history/period/{quote(args.start, safe='')}?{params}"
    request = Request(url, headers={"Authorization": f"Bearer {token.strip()}"})
    opener = build_opener(ProxyHandler({}), NoRedirect())
    try:
        with opener.open(request, timeout=30) as response:
            groups = json.load(response)
    except HTTPError as error:
        parser.exit(1, f"Recorder returned HTTP {error.code}\n")
    start = datetime.fromisoformat(args.start.replace("Z", "+00:00")).timestamp()
    rows = []
    for group in groups:
        for state in group:
            entity = state["entity_id"]
            if entity not in entities:
                continue
            at = datetime.fromisoformat(state["last_changed"].replace("Z", "+00:00")).timestamp()
            rows.append((max(at, start), entity, state["state"]))
    with args.output.open("w", newline="") as stream:
        writer = csv.writer(stream)
        writer.writerow(("ts", "entity", "state"))
        writer.writerows(sorted(rows))
    print(f"Exported {len(rows)} Recorder samples for {len({row[1] for row in rows})}/{len(entities)} entities")


if __name__ == "__main__":
    main()
