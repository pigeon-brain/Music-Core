"""Actual core.prepared golden contracts and live Go-token verification.

Synthetic secrets only. No database, server, media, or network access.
"""
from copy import deepcopy
import base64
import hashlib
import hmac
import json
from pathlib import Path
import sys
from types import SimpleNamespace

from fastapi import HTTPException
from core import prepared

SECRET = "synthetic-prepared-secret-한글"
if "--verify-go" in sys.argv:
    results = []
    for request in json.load(sys.stdin):
        try:
            results.append({"claims": prepared.verify(request["secret"], request["token"])})
        except HTTPException as error:
            results.append({"error_status": error.status_code, "error_detail": error.detail})
    json.dump(results, sys.stdout, ensure_ascii=True, separators=(",", ":"))
    sys.exit(0)

queue = [{"id": "entry-a", "asset_id": "same", "origin": {"kind": "selection"}, "unknown": 18446744073709551615},
         {"id": "entry-b", "asset_id": "other", "origin": {"kind": "smart"}},
         {"id": "entry-c", "asset_id": "same", "origin": {"kind": "selection"}}]
base = {"id": "session", "output_generation": 2, "version": 7, "transport_revision": 3,
        "playback_id": "playback", "desired_state": "playing", "lease_digest": "synthetic-digest", "lease_until": 1015.0,
        "queue": queue, "current_entry_id": "entry-a", "repeat_mode": "off", "shuffled": False}
plans = []


def plan_case(name, changes):
    row = deepcopy(base)
    row.update(deepcopy(changes))
    before = deepcopy(row)
    expected = prepared.plan(SimpleNamespace(**row), SECRET)
    assert row == before
    assert expected == prepared.plan(SimpleNamespace(**row), SECRET)
    plans.append({"name": name, "row": row, "secret": SECRET, "fence": prepared.fence(SimpleNamespace(**row)), "expected": expected})


for mode in ("off", "one", "all"):
    for shuffled in (False, True):
        for current in ("entry-a", "entry-b", "entry-c", "missing", None):
            plan_case(f"{mode}/{shuffled}/{current}", {"repeat_mode": mode, "shuffled": shuffled, "current_entry_id": current})
for state in ("paused", "stopped"):
    plan_case(state, {"desired_state": state})
plan_case("empty", {"queue": [], "current_entry_id": None})
plan_case("single wrap", {"queue": [queue[0]], "repeat_mode": "all", "shuffled": True})
plan_case("Unicode seed and label", {"id": "세션 🎵", "playback_id": "재생", "queue": [*queue, {"id": "항목🎵", "asset_id": "same"}], "current_entry_id": "항목🎵", "repeat_mode": "all", "shuffled": True})
for key in ("version", "transport_revision", "output_generation"):
    plan_case(f"large seed {key}", {key: 9007199254740993, "repeat_mode": "all", "shuffled": True, "current_entry_id": "entry-c"})
    plan_case(f"float seed {key}", {key: 1.0})
# Exercise every current-first swap branch without depending on a random source.
for version in range(1, 6):
    plan_case(f"stable wrap seed {version}", {"version": version, "repeat_mode": "all", "shuffled": True, "current_entry_id": "entry-c"})

matches = []
claims = {**prepared.fence(SimpleNamespace(**base)), "exp": 1090.0}


def match_case(name, row_changes=None, claim_changes=None, now=1000.0, remove=None):
    row = deepcopy(base)
    row.update(row_changes or {})
    selected = deepcopy(claims)
    selected.update(claim_changes or {})
    if remove:
        selected.pop(remove, None)
    case = {"name": name, "row": row, "claims": selected, "now": now}
    try:
        case["expected"] = prepared.matches(SimpleNamespace(**row), selected, now)
    except (TypeError, ValueError) as error:
        case["python_error"] = type(error).__name__
    matches.append(case)


match_case("valid")
for key, value in (("desired_state", "paused"), ("lease_digest", None), ("lease_digest", ""), ("lease_until", None),
                   ("lease_until", 0), ("lease_until", 1000.0), ("lease_until", 999.999), ("lease_until", 1000.001)):
    match_case(f"row {key}/{value}", {key: value})
for value in (1000.0, 999.999, 1000.001, None, "1090", [], {}, False, True):
    match_case(f"expiry {value!r}", claim_changes={"exp": value})
for key in claims:
    match_case(f"missing {key}", remove=key)
for key in ("session", "generation", "v", "t", "from"):
    match_case(f"wrong fence {key}", claim_changes={key: "wrong"})
for value in (9007199254740993, 9007199254740992, float(9007199254740993), "9007199254740993"):
    match_case(f"large version {value!r}", {"version": 9007199254740993}, {"v": value})
match_case("bool numeric equality", {"version": 1}, {"v": True})
match_case("float numeric equality", {"version": 1}, {"v": 1.0})
match_case("expired claim live lease", {"lease_until": 1200.0}, now=1090.0)

tokens = []


def token_case(name, token, expected_issue_claims=None):
    case = {"name": name, "secret": SECRET, "token": token}
    if expected_issue_claims is not None:
        case["issue_claims"] = expected_issue_claims
    try:
        case["claims"] = prepared.verify(SECRET, token)
    except HTTPException as error:
        case["error_status"], case["error_detail"] = error.status_code, error.detail
    tokens.append(case)


for name, value in (("normal", {**claims, "entry": "entry-b", "auth": "synthetic-auth", "revision": "a"*64}),
                    ("Unicode", {**claims, "entry": "곡 🎵", "details": {"integer": 18446744073709551615}}),
                    ("empty dict", {}), ("bad expiry type still verifies", {**claims, "exp": "later"})):
    token_case(name, prepared.issue(SECRET, value), value)
valid = tokens[0]["token"]
for name, token in (("empty", ""), ("no dot", "broken"), ("extra dot", valid + ".x"),
                    ("signature case", valid[:-64] + valid[-64:].upper()), ("bad signature", valid[:-1] + ("0" if valid[-1] != "0" else "1")),
                    ("wrong domain", valid.split(".")[0] + "." + hmac.new(SECRET.encode(), valid.split(".")[0].encode(), hashlib.sha256).hexdigest()),
                    ("overlong", "a"*2049)):
    token_case(name, token)


def sign_payload(payload):
    signature = hmac.new(SECRET.encode(), ("music-transition/v1:" + payload).encode(), hashlib.sha256).hexdigest()
    return payload + "." + signature


for name, raw in (("signed array", b"[]"), ("signed scalar", b"1"), ("signed null", b"null"),
                  ("signed bad JSON", b"{bad"), ("signed invalid UTF8", b"\xff"), ("signed duplicate keys", b'{"v":1,"v":2}')):
    token_case(name, sign_payload(base64.urlsafe_b64encode(raw).decode().rstrip("=")))
payload = base64.urlsafe_b64encode(b'{"v":1}').decode().rstrip("=")
token_case("signed ignored ASCII character", sign_payload(payload[:2] + "!" + payload[2:]))
token_case("signed ignored ASCII block", sign_payload(payload[:2] + "!!!!" + payload[2:]))
token_case("signed padding", sign_payload(payload + "=" * (-len(payload) % 4)))
for index in (0, 1, 2, 3, 4, 8):
    token_case(f"signed internal padding {index}", sign_payload(payload[:index] + "=" + payload[index:]))
token_case("signed malformed base64", sign_payload("a"))
token_case("signed non-ASCII payload", sign_payload(payload[:2] + "곡" + payload[2:]))

target = Path(__file__).resolve().parents[1] / "playback_prepared_fixture.json"
target.write_text(json.dumps({"plans": plans, "matches": matches, "tokens": tokens}, ensure_ascii=True, separators=(",", ":")) + "\n", encoding="utf-8")
print(f"Python prepared fixture: {len(plans)} stable plans, {len(matches)} matches ({sum('python_error' in case for case in matches)} type errors), {len(tokens)} signed-token cases")
