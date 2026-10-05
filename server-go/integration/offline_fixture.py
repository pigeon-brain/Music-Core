"""Actual Python offline row eligibility and bounded sink, synthetic only."""
import hashlib
import json
import math
import tempfile
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

from fastapi import HTTPException
from core.remote_offline import FRESH_SECONDS, RemoteOfflineCache, _Sink


NOW = 10_000_000.25
DIGEST = "0123456789abcdef" * 4
BASE = {"asset_id": "synthetic-asset", "source_revision": "synthetic-revision", "source_generation": 7,
        "sha256": DIGEST, "size": 4, "verified_at": NOW}
cache = RemoteOfflineCache.__new__(RemoteOfflineCache)
validations = []


def float_wire(value):
    if isinstance(value, float) and not math.isfinite(value):
        return {"special_float": "NaN" if math.isnan(value) else "Infinity" if value > 0 else "-Infinity"}
    return value


def collect(name, changes=None, *, fresh=True, revision="synthetic-revision", generation=7,
            now=NOW, missing=False, omitted=()):
    row = {**BASE, **(changes or {})}
    for key in omitted:
        row.pop(key, None)
    output_row = None if missing else {key: float_wire(value) for key, value in row.items()}
    case = {"name": name, "row": output_row, "revision": revision, "generation": generation,
            "now": float_wire(now), "fresh": fresh}
    try:
        with patch("core.remote_offline.time.time", return_value=now):
            result = cache.valid(None if missing else SimpleNamespace(**row),
                                 SimpleNamespace(revision=revision), SimpleNamespace(generation=generation), fresh=fresh)
        case["valid"] = result is not None
    except Exception as error:
        # Malformed snapshots cannot be represented by the typed native SQL
        # row. Record their actual Python exception rather than claim parity.
        case["python_error"] = type(error).__name__
    validations.append(case)


for fresh in (True, False):
    suffix = "fresh" if fresh else "historical"
    collect("missing_row_" + suffix, fresh=fresh, missing=True)
    for label, offset in (("just_expired", -0.000001), ("expired", -1), ("boundary", 0),
                          ("just_fresh", 0.000001), ("fresh", 1)):
        collect("30day_" + label + "_" + suffix, {"verified_at": NOW - FRESH_SECONDS + offset}, fresh=fresh)
    for label, verified in (("now", NOW), ("future", NOW + FRESH_SECONDS), ("zero", 0), ("negative", -1),
                            ("nan", float("nan")), ("positive_inf", float("inf")), ("negative_inf", -float("inf"))):
        collect("verified_" + label + "_" + suffix, {"verified_at": verified}, fresh=fresh)
    for size in (-9223372036854775808, -1, 0, 1, 9223372036854775807):
        collect("size_" + str(size) + "_" + suffix, {"size": size}, fresh=fresh)
    for label, digest in (("zero", "0" * 64), ("lower_f", "f" * 64), ("mixed", DIGEST),
                          ("empty", ""), ("short", DIGEST[:-1]), ("long", DIGEST + "0"),
                          ("upper", DIGEST.upper()), ("non_hex", "g" + DIGEST[1:]),
                          ("prefix_space", " " + DIGEST), ("suffix_space", DIGEST + " "),
                          ("suffix_newline", DIGEST + "\n"), ("prefix_newline", "\n" + DIGEST),
                          ("nul", "\0" + DIGEST[1:]), ("unicode_digits", "٤" * 64),
                          ("fullwidth", "ａ" * 64)):
        collect("digest_" + label + "_" + suffix, {"sha256": digest}, fresh=fresh)
    collect("changed_revision_" + suffix, fresh=fresh, revision="changed-revision")
    collect("changed_generation_" + suffix, fresh=fresh, generation=8)
    collect("asset_identity_not_checked_" + suffix, {"asset_id": "different-synthetic-asset"}, fresh=fresh)
for generation in (-9223372036854775808, -2147483648, -1, 0, 1, 2147483647, 9223372036854775807):
    collect("matching_generation_" + str(generation), {"source_generation": generation}, generation=generation)
for revision in ("", "합성 🎵", "r" * 65):
    collect("matching_revision_" + str(len(revision)), {"source_revision": revision}, revision=revision)
for now in (float("nan"), float("inf"), -float("inf")):
    collect("special_now_" + str(now), now=now)
collect("both_verified_and_now_positive_inf", {"verified_at": float("inf")}, now=float("inf"))
collect("missing_verified_historical", fresh=False, omitted=("verified_at",))
collect("missing_verified_fresh", omitted=("verified_at",))
collect("missing_revision", omitted=("source_revision",))
collect("missing_generation", omitted=("source_generation",))
collect("missing_size", omitted=("size",))
collect("missing_digest", omitted=("sha256",))
collect("null_digest", {"sha256": None})
collect("null_size", {"size": None})
collect("null_verified", {"verified_at": None})
collect("stale_revision_short_circuits_missing_fields", {"source_revision": "old"},
        omitted=("source_generation", "size", "sha256", "verified_at"))


def sink_case(name, chunks, limit, spaces):
    case = {"name": name, "chunks": chunks, "limit": limit, "spaces": spaces}
    checks = []

    def disk_usage(_):
        value = spaces[min(len(checks), len(spaces) - 1)]
        checks.append(value)
        return SimpleNamespace(free=value)

    with tempfile.TemporaryDirectory(prefix="musiccore-offline-contract-") as folder:
        path = Path(folder) / "synthetic.part"
        sink = _Sink(path, limit)
        try:
            with patch("core.remote_offline.shutil.disk_usage", side_effect=disk_usage):
                for length in chunks:
                    sink.write(b"x" * length)
        except HTTPException as error:
            case["error"] = {"status": error.status_code, "message": error.detail}
        finally:
            sink.close()
        written = path.read_bytes()
        case.update(size=sink.size, written=len(written), sha256=sink.digest.hexdigest(),
                    physical_sha256=hashlib.sha256(written).hexdigest(), space_checks=len(checks))
    return case


reserve = 128 * 1024 * 1024
interval = 4 * 1024 * 1024
sinks = [
    sink_case("exact_limit_and_reserve", [8], 8, [reserve]),
    sink_case("limit_before_space_and_hash", [9], 8, [reserve - 1]),
    sink_case("reserve_below_boundary", [1], 8, [reserve - 1]),
    sink_case("reserve_exact_boundary", [1], 8, [reserve]),
    sink_case("space_check_deferred_below_next_threshold", [1, interval - 1], interval + 1, [reserve, reserve - 1]),
    sink_case("space_check_at_next_threshold", [1, interval - 1, 1], interval + 1, [reserve, reserve - 1]),
    sink_case("empty_chunk_still_checks_reserve", [0], 8, [reserve - 1]),
    sink_case("zero_limit_empty_chunk", [0], 0, [reserve]),
    sink_case("zero_limit_nonempty_chunk", [1], 0, [reserve]),
]
path = Path(__file__).resolve().parents[1] / "offline_fixture.json"
path.write_text(json.dumps({"fresh_seconds": FRESH_SECONDS, "validations": validations, "sink_cases": sinks},
                           ensure_ascii=False, separators=(",", ":"), allow_nan=False) + "\n", encoding="utf-8")
print(json.dumps({"validity_cases": len(validations), "sink_cases": len(sinks),
                  "malformed_row_exceptions": sum("python_error" in case for case in validations)}))
