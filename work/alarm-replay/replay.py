"""Replay timestamped alarm inputs without sending device or PageFire commands."""

import argparse
from collections import Counter
import csv
from datetime import datetime, time, timedelta
from itertools import groupby
import json
from pathlib import Path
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
        if self.night():
            since = self.quiet_since
        elif self.night_only or self.away_since is None:
            return None
        else:
            since = max(self.quiet_since, self.away_since)
        return since + self.cfg["qualification_seconds"]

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


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--config", type=Path, required=True)
    parser.add_argument("--csv", type=Path, required=True, help="Columns: ts,entity,state")
    parser.add_argument("--start", required=True)
    parser.add_argument("--end", required=True)
    parser.add_argument("--events", type=Path, required=True)
    parser.add_argument("--night-only", action="store_true", help="Run independently without simulated Away carryover")
    args = parser.parse_args()
    cfg = json.loads(args.config.read_text())
    start, end = parse_timestamp(args.start), parse_timestamp(args.end)
    try:
        replay = Replay(cfg, start, end, args.night_only)
    except ValueError as exc:
        parser.error(str(exc))
    with args.csv.open(newline="") as stream:
        rows = [
            (parse_timestamp(row["ts"]), row["entity"], row["state"].strip().lower())
            for row in csv.DictReader(stream)
        ]
    if start >= end:
        parser.error("start must be before end")
    if any(left[0] > right[0] for left, right in zip(rows, rows[1:])):
        parser.error("CSV timestamps must be in ascending order")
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
