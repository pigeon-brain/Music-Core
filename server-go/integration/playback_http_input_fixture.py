"""Collect validation responses from the actual production route installers."""
from copy import deepcopy
import json
from pathlib import Path
from types import SimpleNamespace
from fastapi import FastAPI
from fastapi.testclient import TestClient
from core.playback import (install_playback_routes, NewSession, Command, Claim, Report, PrepareNext, StreamTicket, Transition)
from core.autodj import Configure, install_autodj_route
from core.stream_quality import SavePreferences, install_routes

ID = "abcdef01-2345-4678-9abc-0123456789ab"
BASE = "/api/playback/sessions/" + ID
actor = SimpleNamespace(user_id="synthetic-owner", credential_digest="synthetic-digest")


class DB:
    def get(self, *args): return None
    def add(self, row): self.row = row
    def commit(self): pass
    def execute(self, *args): return SimpleNamespace(rowcount=1)


def echo(db, actor, session_id, body, *args):
    return {"body": body.model_dump(mode="json")}


service = SimpleNamespace(
    command=echo, claim=echo, report=lambda *args: {**echo(*args), "accepted": False},
    prepare_next=echo, transition=echo,
    owned=lambda *args, **kwargs: SimpleNamespace(queue=[], id="session"),
    view=lambda db, actor, row, known_version=None, known_queue_version=None:
        {"id": row.id, "name": getattr(row, "name", None), "known_version": known_version, "known_queue_version": known_queue_version},
    verify_lease=lambda *args: None)
app = FastAPI()
install_playback_routes(app, service, lambda: actor, DB, None, None, None)
install_autodj_route(app, SimpleNamespace(configure=echo), lambda: actor, DB)
install_routes(app, SimpleNamespace(preferences=lambda db, owner, profile: {"profile_id": str(profile)}), lambda: actor, DB)
client = TestClient(app)
routes = dict(new=("POST", "/api/playback/sessions", NewSession), command=("POST", BASE + "/commands", Command),
              claim=("POST", BASE + "/output/claim", Claim), report=("POST", BASE + "/output/report", Report),
              prepare=("POST", BASE + "/output/prepare-next", PrepareNext), ticket=("POST", BASE + "/output/ticket", StreamTicket),
              transition=("POST", BASE + "/output/transition", Transition), autodj=("PUT", BASE + "/autodj", Configure),
              preferences_save=("PUT", "/api/stream-settings/" + ID, SavePreferences))
bases = dict(new={"id": ID, "name": "세션 🎵"}, command={"command_id": ID, "expected_version": 1, "action": "pause"},
             claim={"command_id": ID, "expected_version": 1, "client_id": ID, "label": " 출력 "},
             report={"generation": 1, "lease_token": "synthetic-lease-token-32-characters", "sequence": 1, "transport_revision": 1, "state": "playing", "position": 0},
             prepare={"generation": 1, "lease_token": "synthetic-lease-token-32-characters", "expected_version": 1},
             ticket={"generation": 1, "lease_token": "synthetic-lease-token-32-characters"},
             transition={"generation": 1, "lease_token": "synthetic-lease-token-32-characters", "command_id": ID, "expected_version": 1,
                         "prepared_token": "synthetic-" + "x" * 64, "sequence": 1, "previous_position": 0, "position": 0},
             autodj={"command_id": ID, "expected_version": 1, "enabled": True},
             preferences_save={"expected_version": 0, "preferences": {}})
bodies, queries, profiles, compatibility = [], [], [], []


def body_case(kind, name, changes=None, remove=None, raw=None):
    value = deepcopy(bases[kind]); value.update(changes or {})
    if remove: del value[remove]
    if raw is None: raw = json.dumps(value, ensure_ascii=False, separators=(",", ":"))
    method, url, model = routes[kind]
    response = client.request(method, url, content=raw.encode(), headers={"Content-Type": "application/json"})
    case = dict(kind=kind, name=name, raw=raw, status=response.status_code, response=response.json())
    if response.status_code != 422:
        case["normalized"] = model.model_validate_json(raw).model_dump(mode="json")
    bodies.append(case)


for kind in bases:
    body_case(kind, "valid default")
    for raw in ("", "null", "[]", "123", '"text"', "{", '{"field":', "{}"):
        body_case(kind, "body " + raw, raw=raw)
    body_case(kind, "unknown", {"unknown": 3})
    for field in bases[kind]:
        body_case(kind, "missing " + field, remove=field)
        body_case(kind, "null " + field, {field: None})

for field, values in (("id", (123, "bad", "{" + ID + "}", ID.replace("-", ""), "urn:uuid:" + ID)),
                      ("name", (123, True, "", "x" * 201, " " * 2, "🎵" * 200))):
    for value in values: body_case("new", field + " " + str(value)[:30], {field: value})
for field, values in (("expected_version", (0, -1, 1.2, "bad", [], "9007199254740993", "18446744073709551615")),
                      ("enabled", (2, "bad", [], "yes")), ("target", (1, 101, "4", 2.5)), ("low_water", (-1, 31)),
                      ("sonic_seed_mode", ("bad", None)), ("recipe_id", (123, "bad"))):
    for value in values: body_case("autodj", field + " " + str(value), {field: value})
for kind, field, values in (("claim", "label", (123, "", "x" * 101, "  ")),
                           ("claim", "takeover", ("bad", 2)), ("report", "position", (-1, 86401, "bad", [], .5)),
                           ("transition", "position", (16, "bad")), ("ticket", "start", (-1, 86401)),
                           ("report", "state", ("bad", 123)), ("prepare", "lease_token", ("x", 123)),
                           ("transition", "prepared_token", ("x", 123))):
    for value in values: body_case(kind, field + " " + str(value)[:20], {field: value})
for context in ({}, {"profile_id": ID}, {"profile_id": "bad"}, {"profile_id": ID, "extra": True},
                {"profile_id": ID, "network": "bad", "max_sample_rate": 7999},
                {"profile_id": ID, "device_name": 123}, {"profile_id": ID, "route_verified": 2}, []):
    body_case("report", "context " + str(context)[:40], {"context": context})
for changes in ({"action": "bad"}, {"action": "seek"}, {"position": 0}, {"action": "seek", "position": -1},
                {"action": "replace", "source": {}}, {"action": "replace", "source": {"asset_ids": []}},
                {"action": "replace", "source": {"asset_ids": ["bad", 3]}},
                {"action": "replace", "source": {"asset_ids": [ID], "playlist_id": ID}},
                {"action": "replace", "source": {"catalog": {"kind": "artist"}}},
                {"action": "replace", "source": {"collection": {"kind": "album", "id": ID, "expected_revision": "bad"}}}):
    body_case("command", "command policy " + str(changes)[:60], changes)
body_case("autodj", "multiple errors", {"command_id": "bad", "expected_version": 0, "enabled": [], "target": 101, "extra": True})

for key in ("known_version", "known_queue_version"):
    for values in ([], ["1"], [""], ["0"], ["-1"], ["bad"], ["1.2"], ["1.0"], ["1_0"], [" +2 "],
                   ["2147483648"], ["9223372036854775808"], ["18446744073709551615"], ["0", "2"], ["2", "0"]):
        params = [(key, value) for value in values]
        response = client.get(BASE, params=params)
        queries.append(dict(key=key, values=values, status=response.status_code, response=response.json()))
for value in (ID, ID.upper(), ID.replace("-", ""), "{" + ID + "}", "urn:uuid:" + ID, "bad", "123", "urn:UUID:" + ID):
    response = client.get("/api/stream-settings/" + value)
    profiles.append(dict(value=value, status=response.status_code, response=response.json()))

# Large positive versions remain valid; native storage compares them exactly.
overflow_body = {**bases["command"], "expected_version": "9223372036854775808"}
raw = json.dumps(overflow_body, separators=(",", ":"))
response = client.post(BASE + "/commands", content=raw.encode(), headers={"Content-Type": "application/json"})
compatibility.append(dict(name="command version exceeds Go int64", kind="command", raw=raw,
                          status=response.status_code, response=response.json(), native_status=200))

result = dict(bodies=bodies, queries=queries, profiles=profiles, compatibility=compatibility)
Path(__file__).resolve().parents[1].joinpath("playback_http_input_fixture.json").write_text(json.dumps(result, ensure_ascii=False, indent=2), encoding="utf-8")
print(json.dumps({key: len(value) for key, value in result.items()}))
