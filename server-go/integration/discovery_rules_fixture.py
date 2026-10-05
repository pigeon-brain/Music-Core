"""Actual core.rules.evaluate over synthetic raw metadata; no services or DB."""
from __future__ import annotations

import argparse
import json
import math
import random
import sys
from datetime import datetime, timedelta, timezone
from pathlib import Path

from core.rules import Rule, evaluate, validate_tree


NOW = datetime(2026, 2, 5, 12, 34, 56, 123456, tzinfo=timezone.utc)


def condition(field, op, value=None):
    return {"kind": "condition", "field": field, "op": op, "value": value}


def build():
    cases = []

    def add(name, rule, values, *, now=NOW, unsupported=False):
        parsed = Rule.model_validate(rule)
        validate_tree(parsed)
        case = {"name": name, "rule": parsed.model_dump(mode="json"), "values": values,
                "now": now.isoformat(), "unsupported": unsupported}
        try:
            case["expected"] = evaluate(parsed, values, now)
        except (TypeError, ValueError, OverflowError) as error:
            case["error"] = type(error).__name__
        fields = set()

        def collect(node):
            if node.kind == "condition":
                fields.add(node.field)
            for child in node.children:
                collect(child)

        collect(parsed)
        case["fields"] = sorted(fields)
        cases.append(case)
        return case

    text_raw = [None, "", [], "A", " Straße ", "ＳＴＲＡＳＳＥ", "Straße", "E\u0301", "É", "İΣςKﬁ",
                "한글🎵", True, False, 0, 1, -2, 1.0, -0.0, 1e-7, 1e-4, 1e15, 1e16, 1e308, 5e-324,
                10**100, [None], [False], [""], ["a", "b"], [1, 2, True, None],
                [["a", "b"]], [["don't", '"quoted"', "\n\x00\u00a0", None, False, [1, 2]]], {}]
    for raw_index, raw in enumerate(text_raw):
        expected_values = ["", "a", "strasse", str(raw), "None", "True", "1"]
        for op in ["eq", "ne", "contains", "not_contains", "exists", "missing"]:
            for expected_index, expected in enumerate(expected_values if op not in ["exists", "missing"] else [None]):
                add(f"text-{raw_index}-{op}-{expected_index}", condition("artist", op, expected), {"artist": raw})
    for field in ["title", "artist", "album", "album_artist", "genre", "composer", "label", "codec", "user.Mood", "user.기분"]:
        add(f"raw-custom-{field}", condition(field, "contains", "strasse"), {field: [1, "Straße"]})
    for op in ["eq", "ne", "contains", "not_contains"]:
        add(f"map-text-unsupported-{op}", condition("title", op, "a"), {"title": {"b": 2, "a": 1}}, unsupported=True)
        add(f"text-lazy-skips-map-{op}", condition("title", op, "a"), {"title": ["a", {"b": 1}]})
    add("nested-map-unsupported", condition("title", "contains", "a"), {"title": [[{"a": 1}]]}, unsupported=True)

    raw_numbers = [None, "", [], False, True, 0, 1, -1, 2, 0.0, -0.0, 0.1, 0.3, 0.1+0.2, 1.0,
                   2**53-1, 2**53, 2**53+1, float(2**53+1), 2**63, 10**100, float(10**100),
                   1e308, -1e308, 5e-324, "1", "0.1", {}, {"x": 1}, [None], [True, 2],
                   [[1]], [2, "bad"], [0, "bad", 2], ["bad", 2]]
    for raw_index, raw in enumerate(raw_numbers):
        for expected_index, expected in enumerate([0, 1, -1, 0.1, 0.3, 2**53+1, float(2**53), 10**100, 1e308, 5e-324]):
            for op in ["eq", "ne", "gt", "gte", "lt", "lte"]:
                add(f"number-{raw_index}-{op}-{expected_index}", condition("year", op, expected), {"year": raw})
    for raw_index, raw in enumerate(raw_numbers):
        for expected in [True, False]:
            for op in ["eq", "ne"]:
                add(f"bool-{raw_index}-{op}-{expected}", condition("favorite", op, expected), {"favorite": raw})
    maximum = sys.float_info.max
    for raw in [maximum, math.nextafter(maximum, 0), int(maximum), int(maximum)-1, -maximum, -int(maximum)]:
        for expected in [maximum, int(maximum), -maximum]:
            for op in ["eq", "ne", "gt", "gte", "lt", "lte"]:
                add(f"finite-limit-{len(cases)}", condition("duration", op, expected), {"duration": raw})
    for special_name, raw in [("nan", math.nan), ("inf", math.inf), ("-inf", -math.inf)]:
        for field, expected, ops in [("year", 1, ["eq", "ne", "gt", "gte", "lt", "lte"]),
                                     ("favorite", True, ["eq", "ne"]),
                                     ("title", special_name, ["eq", "contains"])]:
            for op in ops:
                case = add(f"special-{special_name}-{field}-{op}", condition(field, op, expected), {field: raw})
                case["values"] = {field: None}
                case["special"] = {"field": field, "value": special_name}

    for field in ["title", "year", "favorite", "added_at", "user.기분"]:
        for raw_index, values in enumerate([{}, {field: None}, {field: ""}, {field: []}, {field: False}, {field: 0}, {field: {}}, {field: [None]}]):
            for op in ["exists", "missing"]:
                add(f"presence-{field}-{raw_index}-{op}", condition(field, op), values)

    atoms = [condition("year", "eq", 1), condition("favorite", "eq", True), condition("title", "eq", "missing")]
    for first in [None, 0, 1]:
        for second in [None, False, True]:
            for third in [None, "", "missing", "other"]:
                values = {"year": first, "favorite": second, "title": third}
                for kind in ["all", "any"]:
                    group = {"kind": kind, "children": atoms}
                    add(f"group-{len(cases)}", group, values)
                    add(f"not-group-{len(cases)}", {"kind": "not", "children": [group]}, values)
    add("nested-groups", {"kind": "all", "children": [{"kind": "any", "children": atoms},
        {"kind": "not", "children": [condition("user.Mood", "contains", "sad")]}]}, {"year": 1, "user.Mood": "happy"})
    for kind, decisive in [("all", False), ("any", True)]:
        add(f"eager-{kind}-invalid-date", {"kind": kind, "children": [condition("favorite", "eq", decisive),
            condition("added_at", "older_than_days", 1)]}, {"favorite": True, "added_at": "invalid"})
        add(f"eager-{kind}-type-error", {"kind": kind, "children": [condition("favorite", "eq", decisive),
            condition("year", "gt", 1)]}, {"favorite": True, "year": "bad"})

    date_forms = [None, "", [], "2026-02-03", "20260203", 20260203, 20260203.0,
                  "2026-02-03T12", "2026-02-03T12:34", "20260203T123456", "2026-02-03 12:34:56Z",
                  "2026-02-03🎵12:34:56", "2026-02-03\x0012:34:56", "2026-02-03T12,123456789",
                  "2026-02-03T12:34.5", "2026-02-03T12:34:56.123456789Z", "2026-02-03Z",
                  "2026-02-03T12:34:56+09", "2026-02-03T12:34:56-0130", "2026-02-03T12:34:56+01:02:03.123456",
                  "2026-02-03T12:34:56+00:60", "2026-02-03T12:34:56+00:00:99",
                  "2026-02-03T12:34:56+00:00:00.5", "2026-02-03T12:34:56-00,9",
                  "2026-W06", "2026W06", "2026-W06-2T12:34:56", "2026W062T1234", "2026W0620015",
                  "2026W06-0015", "2026-W06-0015", "2026-W06-20015", "2026-W06-21234",
                  "0001-01-01", "9999-12-31T23:59:59.999999", "0001-01-01T00:00:00+23:59:59.9",
                  "9999-12-31T23:59:59.999999-23:59:59.9", "9999-W52-7", "0000-01-01", "10000-01-01",
                  "2026-02-30", "2025-W53", "2026-W00", "2026-W54", "2026-W06-8", "2026-001", "2026-02",
                  "2026-02-03T24:00", "2026-02-03T12:34:60", "2026-02-03T12:3456", "2026-02-03T1234:56",
                  "2026-02-03T12:34:56+24:00", "2026-02-03T12:34:56+23:99", "2026-02-03T12:34:56.",
                  "2026-02-03T12:34:56+", "2026-02-03T", " 2026-02-03", "2026-02-03 ", "２０２６-０２-０３",
                  True, False, 0, {}, ["2026-02-03"], "invalid"]
    generator = random.Random("discovery-rules-synthetic-v1")
    for _ in range(150):
        offset = timedelta(seconds=generator.randint(-85000, 85000), microseconds=generator.randrange(1000000))
        stamp = datetime(generator.randint(1, 9999), generator.randint(1, 12), generator.randint(1, 28),
                         generator.randrange(24), generator.randrange(60), generator.randrange(60), generator.randrange(1000000),
                         tzinfo=timezone(offset))
        date_forms.append(stamp.isoformat())
    for index, raw in enumerate(date_forms):
        thresholds = [0, 1, 2, 30, 1e308]
        try:
            stamp = datetime.fromisoformat(str(raw).replace("Z", "+00:00"))
            if stamp.tzinfo is None:
                stamp = stamp.replace(tzinfo=timezone.utc)
            age = (NOW-stamp).total_seconds()/86400
            if age > 0:
                thresholds.extend([age, math.nextafter(age, -math.inf), math.nextafter(age, math.inf)])
        except (TypeError, ValueError, OverflowError):
            pass
        for threshold_index, threshold in enumerate(thresholds):
            for op in ["older_than_days", "newer_than_days"]:
                add(f"date-{index}-{op}-{threshold_index}", condition("added_at", op, threshold), {"added_at": raw})
    for now in [datetime(1, 1, 1, tzinfo=timezone.utc), datetime(9999, 12, 31, 23, 59, 59, 999999, tzinfo=timezone.utc),
                datetime(2026, 2, 5, 21, 34, 56, 123456, tzinfo=timezone(timedelta(hours=9)))]:
        for raw in ["0001-01-01T00:00:00+23:59", "9999-12-31T23:59:59-23:59", "2026-02-05T12:34:56.123456Z"]:
            for op in ["older_than_days", "newer_than_days"]:
                add(f"date-now-{len(cases)}", condition("last_played", op, 0), {"last_played": raw}, now=now)

    return {"python": sys.version.split()[0], "cases": cases}


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--out", type=Path, default=Path(__file__).resolve().parents[1] / "discovery_rules_fixture.json")
    args = parser.parse_args()
    data = build()
    args.out.write_text(json.dumps(data, ensure_ascii=True, allow_nan=False, separators=(",", ":")) + "\n", encoding="utf-8")
    print(json.dumps({"cases": len(data["cases"]), "python_errors": sum("error" in case for case in data["cases"]),
                      "unsupported_representations": sum(case["unsupported"] for case in data["cases"])}))


if __name__ == "__main__":
    main()
