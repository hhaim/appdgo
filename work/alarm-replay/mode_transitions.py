"""Annotate replay mode changes with the observed household and resident edges."""

import argparse
from bisect import bisect_left, bisect_right
from collections import Counter
import csv
from datetime import datetime
import json
from pathlib import Path
import re
from zoneinfo import ZoneInfo


CORRELATION_SECONDS = 5
PRESENCE_STATES = {"home", "not_home"}
MODE_NOTICE = re.compile(r"Alarm (armed|disarmed) \((Armed_day|Armed_night)\)")
RESIDENT_NOTICE = re.compile(r"(?:Last resident to leave|First resident to return): (.+)\.$")


class PresenceHistory:
    def __init__(self, config, rows):
        self.household = config["household"]
        self.people = tuple(config.get("people", ()))
        self.zone = ZoneInfo(config["timezone"])
        self.edges = {entity: [] for entity in (self.household, *self.people)}
        for at, entity, value in rows:
            if entity not in self.edges:
                continue
            entries = self.edges[entity]
            previous = entries[-1][2] if entries else None
            if value != previous:
                entries.append((at, previous, value))
        self.times = {entity: [edge[0] for edge in edges] for entity, edges in self.edges.items()}

    def at(self, entity, timestamp):
        index = bisect_right(self.times[entity], timestamp) - 1
        return self.edges[entity][index] if index >= 0 else (None, None, None)

    def transition(self, at, previous, next_mode, reason, arrival=False, precision=0):
        household = self.at(self.household, at + precision)
        counts = Counter(self.at(entity, at + precision)[2] for entity in self.people)
        result = {
            "time": self.format(at),
            "from": previous,
            "to": next_mode,
            "reason": reason,
            "household_tracker_state": household[2],
            "household_tracker_previous": household[1],
            "household_tracker_changed_at": self.format(household[0]) if household[0] is not None else None,
            "resident_trackers": {
                "home": counts["home"],
                "not_home": counts["not_home"],
                "unknown_or_missing": sum(n for state, n in counts.items() if state not in PRESENCE_STATES),
            },
            "person": None,
        }
        if previous == "Disarmed" and household[2] == "not_home":
            result["person"] = self.find_person(household, "home", "not_home", last=True, latest=at + precision)
        elif arrival and household[2] == "home" and at - household[0] <= CORRELATION_SECONDS:
            result["person"] = self.find_person(household, "not_home", "home", last=False,
                                                latest=household[0] + CORRELATION_SECONDS)
        return result

    def find_person(self, household, old, new, *, last, latest):
        at, previous, _ = household
        candidates = []
        end = min(latest, at + CORRELATION_SECONDS)
        for entity in self.people:
            times = self.times[entity]
            start = bisect_left(times, at - CORRELATION_SECONDS)
            stop = bisect_right(times, end)
            for changed_at, before, after in self.edges[entity][start:stop]:
                if (before, after) == (old, new):
                    candidates.append((changed_at, entity))
        if not candidates:
            return None
        changed_at, entity = (max if last else min)(candidates)
        if sum(candidate_at == changed_at for candidate_at, _ in candidates) > 1:
            return None
        peers_away = all(
            self.at(peer, changed_at)[2] == "not_home"
            for peer in self.people if peer != entity
        )
        if last and self.at(entity, latest)[2] != "not_home":
            return None
        return {
            "tracker": entity,
            "changed_at": self.format(changed_at),
            "from": old,
            "to": new,
            "attribution": "confirmed_tracker_edge" if previous == old and peers_away else "observed_candidate",
        }

    def format(self, ts):
        return datetime.fromtimestamp(ts, self.zone).isoformat(timespec="milliseconds")


def from_go_report(history, report):
    for notice in report.get("notices", ()):
        match = MODE_NOTICE.fullmatch(notice.get("summary", ""))
        if notice.get("event") != "info" or not match:
            continue
        action, mode = match.groups()
        stamp, reason = notice["details"].split(". ", 1)
        attributed = RESIDENT_NOTICE.search(reason)
        if attributed:
            reason = reason[:attributed.start()].strip()
        reason = reason.rstrip(".")
        previous, next_mode = ("Disarmed", mode) if action == "armed" else (mode, "Disarmed")
        arrival = action == "disarmed" and (attributed is not None or reason.lower().startswith("household arrived"))
        row = history.transition(datetime.fromisoformat(stamp).timestamp(), previous, next_mode,
                                 reason, arrival=arrival, precision=0.999)
        row["pagefire_person"] = attributed[1] if attributed else None
        yield row


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--config", required=True, type=Path)
    parser.add_argument("--csv", required=True, type=Path)
    parser.add_argument("--go-summary", required=True, type=Path)
    parser.add_argument("--output", required=True, type=Path)
    args = parser.parse_args()
    config = json.loads(args.config.read_text())
    with args.csv.open(newline="") as stream:
        rows = sorted(
            (datetime.fromisoformat(row["ts"]).timestamp(), row["entity"], row["state"].strip().lower())
            for row in csv.DictReader(stream)
        )
    report = json.loads(args.go_summary.read_text())
    output = {"start": report["start"], "end": report["end"],
              "transitions": list(from_go_report(PresenceHistory(config, rows), report))}
    args.output.write_text(json.dumps(output, ensure_ascii=False, indent=2) + "\n")


if __name__ == "__main__":
    main()
