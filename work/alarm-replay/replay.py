"""Replay timestamped alarm inputs without sending device or PageFire commands."""

import argparse
from bisect import bisect_right
from collections import Counter
import csv
from datetime import datetime, time, timedelta, timezone
from html import escape
from itertools import groupby
import json
import os
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory
from zoneinfo import ZoneInfo

from mode_transitions import PresenceHistory


OFF = {"off", "0", "0.0", "false"}
ON = {"on", "1", "1.0", "true"}


def parse_timestamp(value):
    try:
        return float(value)
    except ValueError:
        parsed = datetime.fromisoformat(value.replace("Z", "+00:00"))
        if parsed.tzinfo is None:
            raise ValueError(f"timestamp needs a UTC offset: {value}")
        return parsed.timestamp()


class Replay:
    def __init__(self, cfg, start, end, night_only=False):
        self.cfg = cfg
        self.start, self.end = start, end
        self.night_only = night_only
        self.zoneinfo = ZoneInfo(cfg["timezone"])
        self.night_start = time.fromisoformat(cfg["night_start"])
        self.night_end = time.fromisoformat(cfg["night_end"])
        self.clear_seconds = cfg["qualification_seconds"]
        self.away_seconds = cfg.get("away_seconds", self.clear_seconds)
        if type(self.away_seconds) is not int or not 0 <= self.away_seconds <= 7 * 24 * 60 * 60:
            raise ValueError("away_seconds must be an integer from zero through seven days")
        quiet_config = cfg.get("path_quiet_seconds", {})
        if not isinstance(quiet_config, dict):
            raise ValueError("path_quiet_seconds must be an object with day and night durations")
        self.path_quiet_seconds = {mode: quiet_config.get(mode, 1800) for mode in ("day", "night")}
        for mode, seconds in self.path_quiet_seconds.items():
            if type(seconds) is not int or seconds <= 0:
                raise ValueError(f"path_quiet_seconds.{mode} must be a positive integer")
        self.paths = {mode: [paths] if paths and isinstance(paths[0], dict) else paths
                      for mode, paths in cfg["paths"].items()}
        self.zone_for = {
            entity: zone for zone, members in cfg["zones"].items() for entity in members
        }
        self.states = {}
        self.mode = None
        self.quiet_since = self.away_since = None
        self.warning_at = self.siren_off_at = None
        self.incident = False
        self.path = []
        self.path_positions = set()
        self.masked_zones = set()
        self.alert_path = None
        self.last_reason = None
        self.events = []
        self.armed_seconds = Counter()
        self.now = None

    def local(self, ts):
        return datetime.fromtimestamp(ts, self.zoneinfo)

    def night(self):
        clock = self.local(self.now).time()
        if self.night_start < self.night_end:
            return self.night_start <= clock < self.night_end
        return clock >= self.night_start or clock < self.night_end

    def next_schedule_edge(self):
        day = self.local(self.now).date()
        return min(
            ts
            for offset in (0, 1)
            for clock in (self.night_start, self.night_end)
            if (ts := datetime.combine(day + timedelta(days=offset), clock, self.zoneinfo).timestamp()) > self.now
        )

    def allowed(self):
        shabbat = self.cfg.get("shabbat")
        return not shabbat or self.states.get(shabbat) in OFF

    def record(self, event, reason, path=None, **extra):
        if self.start <= self.now < self.end:
            self.events.append({
                "time": self.local(self.now).isoformat(timespec="milliseconds"),
                "mode": self.mode, "event": event, "reason": reason,
                "day_armed": self.mode == "day", "night_armed": self.mode == "night",
                "path": [
                    {"zone": zone, "time": self.local(ts).isoformat(timespec="milliseconds")}
                    for zone, ts in (self.path if path is None else path)
                ],
                "active_paths": [
                    {"steps": [step["zones"] for step in self.paths[self.mode][route]], "matched_steps": position}
                    for route, position in sorted(self.path_positions)
                ],
                "people": {
                    entity: self.states[entity]
                    for entity in self.cfg.get("people", ()) if entity in self.states
                },
                **extra,
            })

    def move_clock(self, ts):
        if self.mode and self.now is not None:
            self.armed_seconds[self.mode] += max(0, min(ts, self.end) - max(self.now, self.start))
        self.now = ts

    def qualification_at(self):
        if not self.allowed() or self.quiet_since is None:
            return None
        clear_at = self.quiet_since + self.clear_seconds
        if self.night():
            return clear_at
        if self.night_only or self.away_since is None:
            return None
        return max(clear_at, self.away_since + self.away_seconds)

    def refresh_qualification(self):
        clear = self.allowed() and all(self.states.get(entity) in OFF for entity in self.zone_for)
        away = self.allowed() and self.states.get(self.cfg["household"]) == "not_home"
        self.quiet_since = (self.now if self.quiet_since is None else self.quiet_since) if clear else None
        self.away_since = (self.now if self.away_since is None else self.away_since) if away else None

    def path_reset_at(self):
        if self.path and self.quiet_since is not None:
            return self.quiet_since + self.path_quiet_seconds[self.mode]
        return None

    def clear_path(self):
        self.path.clear()
        self.path_positions.clear()
        self.masked_zones.clear()

    def reset_path_if_quiet(self):
        due = self.path_reset_at()
        if due is not None and due <= self.now:
            self.clear_path()
            self.record("path_reset", "all PIRs clear", quiet_seconds=self.path_quiet_seconds[self.mode])

    def disarm(self, reason):
        if self.warning_at is not None:
            self.record("warning_cancelled", reason, self.alert_path)
        if self.siren_off_at is not None:
            self.record("siren_off", reason, self.alert_path)
        if self.incident:
            self.record("pagefire_stop", reason, self.alert_path)
        self.record("disarm", reason, self.alert_path)
        self.mode = self.warning_at = self.siren_off_at = None
        self.incident = False
        self.clear_path()
        self.alert_path = None
        self.quiet_since = self.away_since = None

    def settle(self):
        self.refresh_qualification()
        if self.siren_off_at is not None and self.siren_off_at <= self.now:
            self.record("siren_off", "60-second siren limit", self.alert_path)
            self.siren_off_at = None
        if not self.allowed():
            if self.warning_at is not None:
                self.record("warning_cancelled", "Shabbat or missing Hebcal state", self.alert_path)
                self.warning_at = None
            if not self.incident:
                self.clear_path()
                self.alert_path = None
            return
        if self.mode == "night" and not self.night():
            self.disarm("night window closed")
            self.refresh_qualification()
        if self.warning_at is not None and self.warning_at <= self.now:
            self.record("pagefire_start", self.last_reason, self.alert_path)
            self.incident = True
            self.siren_off_at = self.now + self.cfg["siren_seconds"]
            self.warning_at = None
        if self.mode is None:
            due = self.qualification_at()
            if due is not None and due <= self.now:
                self.mode = "night" if self.night() else "day"
                self.record("arm", "arming conditions qualified")
        self.reset_path_if_quiet()

    def advance(self, until):
        if self.now is None:
            self.now = until
            return
        while self.now < until:
            next_times = [self.next_schedule_edge(), self.warning_at, self.siren_off_at]
            if self.mode is None:
                next_times.append(self.qualification_at())
            else:
                next_times.append(self.path_reset_at())
            upcoming = [ts for ts in next_times if ts is not None and self.now < ts < until]
            if not upcoming:
                self.move_clock(until)
                return
            self.move_clock(min(upcoming))
            self.settle()

    def motion(self, zone):
        if self.mode is None or not self.allowed() or self.warning_at is not None or self.incident:
            return
        was_masked = zone in self.masked_zones
        routes = self.paths[self.mode]
        starts = {(index, 0) for index, route in enumerate(routes) if route}
        advanced, levels, expected_zones = set(), [], []
        for index, position in sorted(self.path_positions | starts):
            step = routes[index][position]
            if zone not in step["zones"]:
                expected_zones.extend(step["zones"])
                continue
            self.path_positions.discard((index, position))
            if position + 1 < len(routes[index]):
                advanced.add((index, position + 1))
            self.masked_zones.update(step["zones"])
            levels.append(step["level"])
        self.path_positions.update(advanced)

        if was_masked:
            self.record("masked_zone", f"zone {zone} is masked by a matched step", zone=zone, level="L0")
            return
        if levels:
            self.path.append((zone, self.now))
            self.record(max(levels), f"expected zone {zone}")
            return
        self.alert_path = [*self.path, (zone, self.now)]
        expected = " or ".join(dict.fromkeys(expected_zones)) or "a configured path"
        self.last_reason = f"expected {expected}, observed {zone}"
        self.record("L3", self.last_reason, self.alert_path, expected=expected, actual=zone)
        self.warning_at = self.now + self.cfg["warning_seconds"]

    def observe(self, at, samples):
        self.advance(at)
        self.reset_path_if_quiet()
        prior_household = self.states.get(self.cfg["household"])
        motions = []
        for _, entity, value in samples:
            old = self.states.get(entity)
            self.states[entity] = value
            if entity in self.zone_for and old in OFF and value in ON:
                motions.append(self.zone_for[entity])
        if (
            self.allowed() and self.mode == "day" and prior_household == "not_home"
            and self.states.get(self.cfg["household"]) == "home"
        ):
            self.disarm("confirmed household arrival")
        self.settle()
        for zone in motions:
            self.motion(zone)


def render_html(path, rows, coverage=None):
    def label(row, policy):
        return "Masked" if row.get("mode") == "Masked" else "Armed" if row[policy + "_armed"] else "Disarmed"

    def confirmation_label(row):
        confirmation = row.get("motion_confirmation") or {}
        required = confirmation.get("required")
        if required is None:
            return ""
        counts = []
        for policy in ("day", "night"):
            values = confirmation.get(policy, {})
            text = f"{policy.title()} {values.get('pending', 0)}/{required} pending"
            if confirmed := values.get("last_confirmed"):
                text += f" ({confirmed} confirmed)"
            counts.append(text)
        return " · ".join(counts)

    def latest_observation(tracker, instant):
        _, times, samples = tracker
        index = bisect_right(times, instant) - 1
        return samples[index] if index >= 0 else None

    def observation_label(observation, text):
        detail = f"Last VM sample {observation['observed_at']}" if observation else "No VM sample"
        return f'<span title="{escape(detail)}">{escape(text)}</span>'

    def cell(value):
        css_class = ' class="missing"' if value == "History missing" else ""
        return f"<td{css_class}>{escape(value)}</td>"

    coverage = coverage or {}
    gaps = coverage.get("coverage", {})
    presence_gaps = [
        entity for entity, item in gaps.items()
        if item["input_type"] == "presence" and not item.get("included_in_replay_csv", False)
    ]
    missing_mask = any(item["input_type"] == "mask" and not item.get("included_in_replay_csv", False) for item in gaps.values())
    household = (coverage.get("inputs", {}).get("presence") or [None])[0]
    observations = {
        entity: ("" if entity == household else entry["initial"],
                 [datetime.fromisoformat(sample["at"]) for sample in entry["samples"]], entry["samples"])
        for entity, entry in coverage.get("presence_observations", {}).items()
    }
    household_observations = observations.get(household, ("", (), ()))
    resident_observations = [tracker for entity, tracker in observations.items() if entity != household]
    headers = ("Local time", "Duration", "Day armed", "Night armed", "Household", "At home", "Manual mask", "Zones on", "PIR confirmation", "Alarm phase", "Policy decisions", "Outputs")
    body = []
    exceptions = []
    previous_l3 = {}
    for i, row in enumerate(rows):
        instant = datetime.fromisoformat(row["at"])
        minutes = ""
        if i + 1 < len(rows):
            duration = datetime.fromisoformat(rows[i + 1]["at"]) - instant
            minutes = str(duration)
        presence = row.get("presence") or {}
        people = ", ".join(
            person.get("initial") or person["name"][:1].upper()
            for person in presence.get("people", [])
        )
        decisions = []
        current_l3 = {}
        start_l3 = False
        policies = row.get("policies") or {
            "night" if row["night_armed"] else "day": {"decision": row.get("decision")}
        }
        for policy, view in policies.items():
            if decision := view.get("decision"):
                matched = " → ".join(step["zone"] for step in view.get("trigger", []))
                trail = f" · {matched}" if matched else ""
                decisions.append(f"{policy.title()} L{decision['level']} · {decision['reason']}{trail}")
                if decision["level"] == 3:
                    current_l3[policy] = decision
                    if decision != previous_l3.get(policy):
                        start_l3 = True
                        summary = f"{instant:%b %d} {instant.time().isoformat(timespec='milliseconds')} · {policy.title()} L3 · {decision['reason']}{trail}"
                        exceptions.append(f'<li><a href="#row-{i}">{escape(summary)}</a></li>')
        previous_l3 = current_l3
        outputs = ", ".join(device.title() for device in ("bell", "siren") if row[device])
        household_label = "History missing" if household in presence_gaps else presence.get("state", "no data").title()
        if presence_gaps:
            people = f"{people} · partial history" if people else "History missing"
        manual_mask = "-" if missing_mask else "Active" if row.get("mode") == "Masked" else "Inactive"
        if observations:
            sample = latest_observation(household_observations, instant)
            household_unknown = sample is None or sample["state"] == "unknown"
            household_state = "Not home" if household_unknown else sample["state"].replace("_", " ").capitalize()
            household_class = ' class="missing"' if household_unknown else ""
            household_cell = f"<td{household_class}>{observation_label(sample, household_state)}</td>"
            at_home = []
            for tracker in resident_observations:
                sample = latest_observation(tracker, instant)
                if sample and sample["state"] == "home":
                    at_home.append(observation_label(sample, tracker[0]))
            initials = ", ".join(at_home) or "—"
            people_cell = f"<td>{initials}</td>"
        else:
            household_cell, people_cell = cell(household_label), cell(people)
        leading = (instant.isoformat(sep=" ", timespec="milliseconds"), minutes, label(row, "day"), label(row, "night"))
        trailing = (manual_mask, ", ".join(row["zones_on"]), confirmation_label(row), row["phase"], " / ".join(decisions), outputs)
        row_class = ' class="l3"' if start_l3 else ""
        body.append(f'<tr id="row-{i}"{row_class}>' + "".join(map(cell, leading)) + household_cell + people_cell + "".join(map(cell, trailing)) + "</tr>")
    notes = ["PIR counts show distinct sensors pending against the configured threshold. A confirmed count stays visible while that decision is current."]
    if "replay_away_seconds" in coverage:
        notes.append(f"Day household away delay was set to {coverage['replay_away_seconds']} seconds.")
    if observations:
        if coverage.get("replay_household_unknown_is_away"):
            notes.append("The replay treats ambiguous or missing household readings as Not home. Highlighted Household cells show this assumption.")
        else:
            notes.append("The Household column displays ambiguous or missing readings as Not home and highlights them. The replay treated those readings as unknown.")
        notes.append("At home lists initials whose last VM sample was 1, in configured order. Hover over an initial for its last sample time.")
    elif presence_gaps:
        notes.append(f"Presence history is missing or ambiguous for {len(presence_gaps)} configured trackers. The replay starts these trackers as unknown. Day arming based on everyone being away and arrival-based disarming cannot be verified where presence is missing.")
    if missing_mask:
        notes.append("A dash in Manual mask means no mask was recorded. The replay treats those rows as unmasked.")
    if coverage:
        notes.append("The replay starts with a fresh AppDGo checkpoint and uses the recorded PIR warm-up. Bell and siren activity below is simulated.")
    notes_html = "".join(f"<p>{escape(note)}</p>" for note in notes)
    if exceptions:
        review = ("<p>Red rows mark the start of an L3 decision. For this normal-operation review, treat every simulated L3 as a false-positive candidate.</p>"
                  + "<ul>" + "".join(exceptions) + "</ul>")
    else:
        review = "<p>No L3 decisions in this replay.</p>"
    l3_label = "decision" if len(exceptions) == 1 else "decisions"
    window = ""
    if "start" in coverage and "end" in coverage:
        start = datetime.fromisoformat(coverage["start"]).strftime("%b %d %H:%M:%S")
        end = datetime.fromisoformat(coverage["end"]).strftime("%b %d %H:%M:%S %Y")
        window = f"<p>{escape(start)} to {escape(end)} · {escape(coverage.get('timezone', 'Local time'))}</p>"
    path.write_text("""<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
<title>Private alarm replay</title><style>
body{font:14px/1.45 system-ui,sans-serif;margin:1.75rem;color:#17233a;background:#faf9f6}
a{color:#204f81}p{max-width:85ch}.private{color:#553b17;font-weight:700}
.table{overflow-x:auto}table{border-collapse:collapse;width:100%;background:#fff;text-align:left}
th,td{padding:.55rem .7rem;border-bottom:1px solid #dfe4eb;vertical-align:top}th{background:#edf1f8}
td:first-child,td:nth-child(2){white-space:nowrap;font-variant-numeric:tabular-nums}tr:nth-child(even){background:#f8fafd}
.missing{color:#6b490a;background:#fff2ce}.l3,.l3:nth-child(even){background:#fde7e5}.l3 td:first-child{box-shadow:inset 4px 0 #ad2927;font-weight:700}
</style><p class="private">Private household data · Keep out of Git</p><h1>Alarm replay</h1>""" +
                    window + notes_html + f"<h2>L3 review · {len(exceptions)} {l3_label}</h2>" + review +
                    '<h2>Timeline</h2><div class="table"><table>' +
                    "<thead><tr>" + "".join(f'<th scope="col">{escape(header)}</th>' for header in headers) +
                    "</tr></thead><tbody>" + "".join(body) + "</tbody></table></div></html>", encoding="utf-8")


def run_app_replay(args, rows, start, end):
    def iso(seconds):
        return datetime.fromtimestamp(seconds, timezone.utc).isoformat()

    def state(entity, value):
        if entity.startswith(("binary_sensor.", "input_boolean.", "hebcal.")):
            return "off" if value in OFF else "on" if value in ON else value
        return value

    root = Path(__file__).resolve().parents[2]
    with TemporaryDirectory(prefix="appdgo-alarm-replay-") as temporary:
        request = Path(temporary) / "request.json"
        output = Path(temporary) / "rows.json"
        request.write_text(json.dumps({
            "instanceYAML": str(args.instance_yaml.resolve()), "instanceID": args.instance_id, "timezone": args.timezone,
            "start": iso(start), "end": iso(end), "output": str(output),
            "samples": [{"at": iso(at), "entity": entity, "value": state(entity, value)} for at, entity, value in rows if at <= end],
        }), encoding="utf-8")
        result = subprocess.run(
            [os.environ.get("APPDGO_REPLAY_GO", "go"), "test", "-count=1", "-run", "^TestRecordedAlarmReplay$", "./apps/alarm/tests"],
            cwd=root, env={**os.environ, "APPDGO_ALARM_REPLAY_REQUEST": str(request)}, check=False, capture_output=True, text=True,
        )
        if result.returncode:
            raise RuntimeError(result.stdout + result.stderr)
        data = json.loads(output.read_text(encoding="utf-8"))
    args.events.write_text("".join(json.dumps(row, ensure_ascii=False) + "\n" for row in data), encoding="utf-8")
    if args.html:
        coverage = json.loads(args.coverage.read_text(encoding="utf-8")) if args.coverage else None
        render_html(args.html, data, coverage)
    armed_seconds = {policy: 0.0 for policy in ("day", "night")}
    for previous, current in zip(data, data[1:]):
        duration = (datetime.fromisoformat(current["at"]) - datetime.fromisoformat(previous["at"])).total_seconds()
        for policy in armed_seconds:
            if previous[policy + "_armed"]:
                armed_seconds[policy] += duration
    print(json.dumps({"instance": args.instance_id, "rows": len(data), "armed_seconds": armed_seconds}, indent=2))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    source = parser.add_mutually_exclusive_group(required=True)
    source.add_argument("--config", type=Path, help="Legacy single-mode replay JSON")
    source.add_argument("--instance-yaml", type=Path, help="Replay the real alarm policy from an AppDGo instance manifest")
    parser.add_argument("--instance-id", default="home-alarm-review")
    parser.add_argument("--timezone", default="Asia/Jerusalem", help="Timezone for replaying an instance YAML")
    parser.add_argument("--csv", type=Path, required=True, help="Columns: ts,entity,state")
    parser.add_argument("--start", required=True)
    parser.add_argument("--end", required=True)
    parser.add_argument("--events", type=Path, required=True)
    parser.add_argument("--html", type=Path, help="Write an HTML interval report when replaying an instance YAML")
    parser.add_argument("--coverage", type=Path, help="Include VM coverage and missing input warnings in the HTML report")
    parser.add_argument("--night-only", action="store_true", help="Run independently without simulated Away carryover")
    args = parser.parse_args()
    start, end = parse_timestamp(args.start), parse_timestamp(args.end)
    with args.csv.open(newline="") as stream:
        rows = [
            (parse_timestamp(row["ts"]), row["entity"], row["state"].strip().lower())
            for row in csv.DictReader(stream)
        ]
    if start >= end:
        parser.error("start must be before end")
    if args.coverage and not args.html:
        parser.error("--coverage requires --html")
    if any(left[0] > right[0] for left, right in zip(rows, rows[1:])):
        parser.error("CSV timestamps must be in ascending order")
    if args.instance_yaml:
        if args.night_only:
            parser.error("--night-only is available for the legacy config replay")
        try:
            run_app_replay(args, rows, start, end)
        except (OSError, RuntimeError) as exc:
            parser.exit(1, f"Alarm replay failed: {exc}\n")
        return
    if args.html:
        parser.error("--html requires an instance YAML")
    cfg = json.loads(args.config.read_text())
    try:
        replay = Replay(cfg, start, end, args.night_only)
    except ValueError as exc:
        parser.error(str(exc))
    available = {entity for ts, entity, _ in rows if ts < end}
    required = set(replay.zone_for)
    if cfg.get("shabbat"):
        required.add(cfg["shabbat"])
    if not args.night_only:
        required.add(cfg["household"])
    if missing := sorted(required - available):
        parser.error("missing input history: " + ", ".join(missing))
    for at, batch in groupby(rows, key=lambda row: row[0]):
        if at >= end:
            break
        replay.observe(at, batch)
    replay.advance(end)
    counts = {mode: dict(Counter(event["event"] for event in replay.events if event["mode"] == mode))
              for mode in (("night",) if args.night_only else ("day", "night"))}
    presence = PresenceHistory(cfg, (row for row in rows if row[0] < end))
    transitions = []
    for event in replay.events:
        if event["event"] not in {"arm", "disarm"}:
            continue
        mode = "Armed_" + event["mode"]
        arming = event["event"] == "arm"
        event["transition"] = presence.transition(
            parse_timestamp(event["time"]),
            "Disarmed" if arming else mode,
            mode if arming else "Disarmed",
            event["reason"],
            arrival=event["reason"] == "confirmed household arrival",
            precision=0.001,
        )
        transitions.append(event["transition"])
    args.events.write_text("".join(json.dumps(event, ensure_ascii=False) + "\n" for event in replay.events))
    print(json.dumps({
        "start": replay.local(start).isoformat(), "end": replay.local(end).isoformat(),
        "night_only": args.night_only, "counts": counts,
        "path_quiet_seconds": replay.path_quiet_seconds,
        "transitions": transitions,
        "armed_seconds": {mode: round(seconds, 3) for mode, seconds in replay.armed_seconds.items()},
        "unavailable_debug_inputs": sorted(set(cfg.get("people", ())) - available),
    }, indent=2))


if __name__ == "__main__":
    main()
