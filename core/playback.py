"""Core-owned queues; optimistic commands and expiring, generation-fenced outputs.

No decoder runs here. The browser adapter reports observations; requested playback
is never presented as proof that a device is actually playing.
"""
import copy
import hashlib
import hmac
import json
import random
import time
from datetime import datetime, timezone
from typing import Literal
from uuid import UUID

from fastapi import Depends, HTTPException, Query
from pydantic import BaseModel, ConfigDict, Field, model_validator
from sqlalchemy import func, select, update
from sqlalchemy.exc import IntegrityError
from sqlalchemy.orm import load_only

from .media import issue_ticket, resolve_asset, resolve_playable, media_revision
from .models import FileAsset, Library, ListenEvent, PlaybackCommandReceipt, PlaybackSession, ReleaseTrack, uid
from . import prepared
from .stream_quality import Context, QualityService

LEASE_SECONDS = 15
MAX_QUEUE = 20000
AUTODJ_WAIT_SECONDS = 60


class Input(BaseModel):
    model_config = ConfigDict(extra="forbid")


class CollectionSource(Input):
    kind: Literal['album', 'playlist']
    id: UUID
    expected_revision: str = Field(pattern='^[0-9a-f]{64}$')


class CatalogSource(Input):
    kind: Literal['library', 'album', 'artist']
    album_id: UUID | None = None
    artist: str | None = Field(default=None, min_length=1, max_length=500)
    artist_id: UUID | None = None

    @model_validator(mode='after')
    def scope_fields(self):
        if (self.album_id is not None) != (self.kind == 'album') or sum(v is not None for v in (self.artist, self.artist_id)) != int(self.kind == 'artist'):
            raise ValueError('재생 범위와 앨범/아티스트가 일치해야 합니다.')
        if self.artist is not None and not self.artist.strip():
            raise ValueError('아티스트 이름이 필요합니다.')
        return self


class QueueSource(Input):
    asset_ids: list[UUID] | None = Field(default=None, min_length=1, max_length=MAX_QUEUE)
    playlist_id: UUID | None = None
    expected_playlist_version: int | None = Field(default=None, ge=1)
    collection: CollectionSource | None = None
    catalog: CatalogSource | None = None
    catalog_query: dict | None = None

    @model_validator(mode="after")
    def single_source(self):
        if sum(x is not None for x in (self.asset_ids, self.playlist_id, self.collection, self.catalog, self.catalog_query)) != 1:
            raise ValueError("곡 목록 또는 저장된 재생목록 하나를 선택하세요.")
        if self.expected_playlist_version is not None and self.playlist_id is None:
            raise ValueError("재생목록 버전에는 재생목록 ID가 필요합니다.")
        return self


class CommandIdentity(Input):
    command_id: UUID
    expected_version: int = Field(ge=1)


class Command(CommandIdentity):
    action: Literal["replace", "append", "insert_next", "move", "remove", "clear", "select",
                    "play", "pause", "stop", "next", "previous", "seek", "release_output", "repeat", "shuffle"]
    source: QueueSource | None = None
    entry_id: UUID | None = None
    before_entry_id: UUID | None = None
    position: float | None = Field(default=None, ge=0, le=86400, allow_inf_nan=False)
    start_index: int | None = Field(default=None, ge=0, lt=MAX_QUEUE)
    start_asset_id: UUID | None = None
    repeat_mode: Literal["off", "all", "one"] | None = None
    shuffled: bool | None = None
    play_when_ready: bool | None = None
    random_start: bool | None = None

    @model_validator(mode="after")
    def action_fields(self):
        permitted = {"replace": {"source", "start_index", "start_asset_id", "play_when_ready", "random_start"}, "append": {"source"}, "insert_next": {"source"},
                     "move": {"entry_id", "before_entry_id"}, "remove": {"entry_id"},
                     "select": {"entry_id", "play_when_ready"}, "seek": {"position"}, "repeat": {"repeat_mode"}, "shuffle": {"shuffled"}}.get(self.action, set())
        supplied = {key for key in ("source", "entry_id", "before_entry_id", "position", "start_index", "start_asset_id", "repeat_mode", "shuffled", "play_when_ready", "random_start")
                    if getattr(self, key) is not None}
        required = permitted - {"before_entry_id", "start_index", "start_asset_id", "play_when_ready", "random_start"}
        if not required <= supplied or supplied - permitted:
            raise ValueError("재생 명령의 항목이 올바르지 않습니다.")
        if self.start_asset_id is not None and self.start_index is not None:
            raise ValueError('시작 곡과 시작 위치는 함께 지정할 수 없습니다.')
        if self.random_start and (self.start_index is not None or self.start_asset_id is not None):
            raise ValueError('랜덤 재생에는 시작 위치를 지정할 수 없습니다.')
        return self


class Claim(CommandIdentity):
    client_id: UUID
    label: str = Field(min_length=1, max_length=100)
    takeover: bool = False

    @model_validator(mode="after")
    def label_text(self):
        self.label = self.label.strip()
        if not self.label:
            raise ValueError("출력 장치 이름을 입력하세요.")
        return self


class Lease(Input):
    generation: int = Field(ge=1)
    lease_token: str = Field(min_length=32, max_length=128)


class Report(Lease):
    context: Context | None = None
    sequence: int = Field(ge=1)
    transport_revision: int = Field(ge=1)
    entry_id: UUID | None = None
    state: Literal["loading", "playing", "paused", "stopped", "ended", "blocked", "error"]
    position: float = Field(ge=0, le=86400, allow_inf_nan=False)
    error: Literal["autoplay", "media_unsupported", "network", "file_unavailable", "decode", "unknown", "track_level_pending", "track_level_failed"] | None = None


class PrepareNext(Lease):
    expected_version: int = Field(ge=1)


class StreamTicket(Lease):
    context: Context | None = None
    start: float = Field(default=0, ge=0, le=86400, allow_inf_nan=False)


class Transition(Lease, CommandIdentity):
    prepared_token: str = Field(min_length=64, max_length=2048)
    sequence: int = Field(ge=1)
    previous_position: float = Field(ge=0, le=86400, allow_inf_nan=False)
    position: float = Field(ge=0, le=15, allow_inf_nan=False)


class NewSession(Input):
    id: UUID
    name: str = Field(min_length=1, max_length=200)


def _hash(body):
    return hashlib.sha256(json.dumps(body, sort_keys=True, separators=(",", ":"), ensure_ascii=False).encode()).hexdigest()


def _snapshot(row):
    return {column.name: copy.deepcopy(getattr(row, column.name)) for column in PlaybackSession.__table__.columns}


class PlaybackService:
    def __init__(self, secret):
        self.secret = secret
        self.clock = time.time
        self.quality = QualityService()

    def stamp(self):
        return datetime.fromtimestamp(self.clock(), timezone.utc).isoformat()

    def recover(self, factory):
        # One service worker owns the browser leases. Restarts preserve queue and
        # observed position, but require a fresh output claim before audio resumes.
        with factory() as db:
            for row in db.scalars(select(PlaybackSession).where(PlaybackSession.output_id.is_not(None)).with_for_update()):
                position = self.position(row)
                row.desired_position = position
                row.desired_state = "paused" if row.current_entry_id else "stopped"
                row.version += 1
                row.transport_revision += 1
                row.seek_revision += 1
                row.output_generation += 1
                row.lease_digest = row.lease_until = None
                row.reported_state = "interrupted"
                state = _snapshot(row)
                self.cancel_continuation(state)
                row.auto_dj = state['auto_dj']
                row.updated_at = self.stamp()
            db.commit()

    def assets(self, db, actor, entries, *, require_available=False):
        ids = {entry["asset_id"] for entry in entries}
        rows = db.execute(select(FileAsset, Library).join(Library).where(FileAsset.id.in_(ids)).options(
            load_only(FileAsset.id, FileAsset.library_id, FileAsset.tags, FileAsset.status))).all() if ids else []
        found = {asset.id: (asset, library) for asset, library in rows}
        if len(found) != len(ids) or any(not actor.admin and asset.library_id not in actor.library_ids for asset, _ in rows):
            raise HTTPException(403, "이 세션의 음악에 접근할 권한이 없습니다.")
        if require_available and any(not self.available(asset, library) for asset, library in rows):
            raise HTTPException(409, "재생할 수 없는 곡이 있습니다. 파일 연결을 확인하고 큐를 다시 만드세요.")
        return found

    @staticmethod
    def available(asset, library):
        return asset.status == "available" and library.status not in {"unavailable", "not_scanned"}

    def authorize_queue(self, db, actor, queue):
        ids = {entry["asset_id"] for entry in queue}
        allowed = select(func.count()).select_from(FileAsset).where(FileAsset.id.in_(ids))
        if not actor.admin:
            allowed = allowed.where(FileAsset.library_id.in_(actor.library_ids))
        if ids and db.scalar(allowed) != len(ids):
            raise HTTPException(403, "이 세션의 음악에 접근할 권한이 없습니다.")

    def owned(self, db, actor, session_id, lock=False):
        query = select(PlaybackSession).where(PlaybackSession.id == session_id, PlaybackSession.owner_id == actor.user_id)
        row = db.scalar(query.with_for_update() if lock else query)
        if row is None:
            raise HTTPException(404, "재생 세션을 찾을 수 없습니다.")
        self.authorize_queue(db, actor, row.queue)
        return row

    def connected(self, row):
        return bool(row.output_id and row.lease_digest and row.lease_until and row.lease_until > self.clock())

    def awaiting_autodj(self, row):
        config = row.auto_dj or {}
        pending = config.get('continuation') or {}
        return bool(config.get('enabled') and row.desired_state == 'stopped' and
            row.repeat_mode == 'off' and not row.shuffled and self.connected(row) and
            pending.get('expires_at', 0) > self.clock() and
            pending.get('entry_id') == row.current_entry_id and
            pending.get('playback_id') == row.playback_id and
            pending.get('transport_revision') == row.transport_revision and
            pending.get('output_generation') == row.output_generation and
            row.queue and row.queue[-1]['id'] == row.current_entry_id)

    @staticmethod
    def cancel_continuation(state):
        if state['auto_dj'] and state['auto_dj'].get('continuation'):
            state['auto_dj'] = {**state['auto_dj'], 'message': '다음 곡 대기를 취소했습니다.'}
            state['auto_dj'].pop('continuation')

    @staticmethod
    def position(row):
        return row.reported_position if (row.reported_entry_id == row.current_entry_id and
            row.reported_revision == row.transport_revision) else row.desired_position

    def view(self, db, actor, row, known_version=None, known_queue_version=None):
        from .autodj import public_state
        unchanged = (known_queue_version == row.queue_version if known_queue_version is not None else known_version == row.version)
        current = next((entry for entry in row.queue if entry["id"] == row.current_entry_id), None)
        assets = self.assets(db, actor, ([current] if current else []) if unchanged else row.queue)
        from .artists import values_for
        artist_values = values_for(db, assets)
        def entry_data(entry):
            asset, library = assets[entry["asset_id"]]
            return {**entry, "track": {"id": asset.id, "library_id": asset.library_id,
                    "metadata": {**asset.tags, **artist_values.get(asset.id, {})}, "available": self.available(asset, library)}}
        connected = self.connected(row)
        acknowledged = (row.reported_revision == row.transport_revision and row.reported_entry_id == row.current_entry_id)
        observed = row.reported_state if connected and acknowledged else "pending" if connected else "offline"
        result = {"id": row.id, "name": row.name, "version": row.version,
                "prepared_transitions": True,
                "track_level_reporting": True,
                "repeat_mode": row.repeat_mode, "shuffled": row.shuffled,
                "auto_dj": public_state(row.auto_dj, self.awaiting_autodj(row)),
                "queue_version": row.queue_version,
                "queue": None if unchanged else [entry_data(entry) for entry in row.queue],
                "queue_count": len(row.queue), "current": entry_data(current) if current else None,
                "current_entry_id": row.current_entry_id, "playback_id": row.playback_id,
                "transport_revision": row.transport_revision, "seek_revision": row.seek_revision,
                "desired_state": row.desired_state, "desired_position": row.desired_position,
                "observed_state": observed, "position": self.position(row),
                "reported_at": row.reported_at, "reported_sequence": row.report_sequence,
                "reported_error": row.reported_error if acknowledged else None,
                "output": {"id": row.output_id, "label": row.output_label, "generation": row.output_generation,
                           "connected": connected, "expires_at": row.lease_until,
                           "quality": self.quality.view(db, row)},
                "server_time": self.clock(), "updated_at": row.updated_at}
        if events := getattr(self, 'events', None):
            events.publish(actor.user_id, result)
        return result

    def ensure_current(self, db, actor):
        row = db.scalar(select(PlaybackSession).where(PlaybackSession.owner_id == actor.user_id, PlaybackSession.name == "기본 세션"))
        if row is None:
            row = PlaybackSession(owner_id=actor.user_id, name="기본 세션")
            db.add(row)
            try:
                db.commit()
            except IntegrityError:
                db.rollback()
                row = db.scalar(select(PlaybackSession).where(PlaybackSession.owner_id == actor.user_id, PlaybackSession.name == "기본 세션"))
                if row is None:
                    raise
        return self.view(db, actor, row)

    def receipt(self, db, row, body, action):
        saved = db.get(PlaybackCommandReceipt, (row.id, str(body.command_id)))
        payload=body.model_dump(mode="json")
        if payload.get('play_when_ready') is None: payload.pop('play_when_ready', None)
        if (payload.get('source') or {}).get('catalog') and payload['source']['catalog'].get('artist_id') is None:
            payload['source']['catalog'].pop('artist_id', None)
        if payload.get('random_start') is None: payload.pop('random_start', None)
        if payload.get('start_asset_id') is None: payload.pop('start_asset_id', None)
        if isinstance(payload.get('source'), dict) and payload['source'].get('catalog_query') is None:
            payload['source'].pop('catalog_query', None)
        if isinstance(payload.get('source'), dict) and payload['source'].get('catalog') is None:
            payload['source'].pop('catalog', None)
        if isinstance(payload.get('source'), dict) and payload['source'].get('collection') is None:
            payload['source'].pop('collection', None)
        # Fixed seed is the pre-existing behavior; retain receipt identity for old clients.
        if action=='autodj' and payload.get('sonic_seed_mode')=='fixed':payload.pop('sonic_seed_mode')
        digest = _hash({"action": action, "body": payload})
        if saved and saved.request_hash != digest:
            raise HTTPException(409, "이미 사용한 명령 ID의 내용이 다릅니다.")
        return saved, digest

    def response(self, db, actor, row, receipt, duplicate=False, claim=None, known_queue_version=None):
        result = {"session": self.view(db, actor, row, known_queue_version=known_queue_version), "receipt": receipt, "duplicate": duplicate}
        if claim is not None:
            token = self.claim_token(row.id, claim.command_id)
            active = (self.connected(row) and row.output_id == str(claim.client_id) and
                      row.output_generation == receipt.get("output_generation") and
                      hmac.compare_digest(row.lease_digest, hashlib.sha256(token.encode()).hexdigest()))
            result["lease_token"] = token if active else None
            result["lease_seconds"] = max(0, row.lease_until - self.clock()) if active else 0
        return result

    def commit_command(self, db, actor, row, state, body, digest, action, claim=None, known_queue_version=None):
        receipt = {"command_id": str(body.command_id), "action": action, "applied_version": row.version + 1}
        if claim is not None:
            receipt["output_generation"] = state["output_generation"]
        original = _snapshot(row)
        self.queue_revision(row, state)
        state.update(version=row.version + 1, updated_at=self.stamp())
        values = {key: value for key, value in state.items() if value != original[key]}
        changed = db.execute(update(PlaybackSession).where(PlaybackSession.id == row.id, PlaybackSession.version == row.version)
                             .values(**values).execution_options(synchronize_session=False))
        if changed.rowcount != 1:
            db.rollback()
            current = self.owned(db, actor, row.id)
            saved, _ = self.receipt(db, current, body, action)
            if saved:
                return self.response(db, actor, current, saved.result, True, claim, known_queue_version)
            raise HTTPException(409, "다른 Controller가 세션을 변경했습니다. 최신 큐를 확인하세요.")
        db.add(PlaybackCommandReceipt(session_id=row.id, command_id=str(body.command_id), request_hash=digest, result=receipt))
        db.commit()
        db.expire_all()
        return self.response(db, actor, self.owned(db, actor, row.id), receipt, claim=claim, known_queue_version=known_queue_version)

    @staticmethod
    def queue_revision(row, state):
        # Every queue writer calls this inside the same optimistic transaction.
        state["queue_version"] = row.queue_version + int(state["queue"] != row.queue)

    @staticmethod
    def bump_transport(state, seek=False):
        state["transport_revision"] += 1
        if seek:
            state["seek_revision"] += 1

    def select_entry(self, state, entry_id, desired):
        state.update(current_entry_id=entry_id, desired_position=0, desired_state=desired if entry_id else "stopped",
                     playback_id=uid(), playback_started_at=self.stamp(), listened_seconds=0)
        self.bump_transport(state, seek=True)

    def advance(self, state, previous=False, ended=False):
        index = next((i for i, entry in enumerate(state["queue"]) if entry["id"] == state["current_entry_id"]), -1)
        if ended and state['repeat_mode'] == 'one' and index >= 0:
            self.select_entry(state, state['current_entry_id'], 'playing')
            return
        target = max(0, index - 1) if previous else index + 1
        if state['repeat_mode'] == 'all' and state['queue']:
            if previous and index == 0:
                target = len(state['queue']) - 1
            elif target >= len(state['queue']):
                if state['shuffled'] and len(state['queue']) > 1:
                    random.SystemRandom().shuffle(state['queue'])
                    if state['queue'][0]['id'] == state['current_entry_id']:
                        state['queue'][0], state['queue'][1] = state['queue'][1], state['queue'][0]
                target = 0
        if target >= len(state["queue"]):
            state.update(desired_state="stopped", desired_position=0)
            self.bump_transport(state, seek=True)
            if ended and index >= 0 and (state['auto_dj'] or {}).get('enabled') and state['repeat_mode'] == 'off' and not state['shuffled']:
                state['auto_dj'] = {**state['auto_dj'], 'message': '다음 곡을 기다립니다. 최대 60초.',
                    'continuation': {'entry_id': state['current_entry_id'], 'playback_id': state['playback_id'],
                        'transport_revision': state['transport_revision'], 'output_generation': state['output_generation'],
                        'expires_at': self.clock() + AUTODJ_WAIT_SECONDS}}
        else:
            self.select_entry(state, state["queue"][target]["id"], "playing" if state["desired_state"] == "playing" else "paused")

    def release(self, row, state):
        state.update(desired_position=self.position(row), desired_state="paused" if row.current_entry_id else "stopped",
                     output_id=None, output_label=None, output_generation=row.output_generation + 1,
                     lease_digest=None, lease_until=None, report_sequence=0)
        self.bump_transport(state, seek=True)

    def command(self, db, actor, session_id, body, resolve_source, known_queue_version=None):
        row = self.owned(db, actor, session_id, lock=True)
        saved, digest = self.receipt(db, row, body, body.action)
        if saved:
            return self.response(db, actor, row, saved.result, True, known_queue_version=known_queue_version)
        if row.version != body.expected_version:
            raise HTTPException(409, "다른 Controller가 세션을 변경했습니다. 최신 큐를 확인하세요.")
        state = _snapshot(row)
        # Every new user command wins over delayed automatic continuation. A replay
        # of an already acknowledged command returned above must not cancel it.
        self.cancel_continuation(state)
        queue = state["queue"]
        index = next((i for i, entry in enumerate(queue) if entry["id"] == row.current_entry_id), -1)
        action = body.action
        if action in {'replace','clear'} and row.auto_dj:
            state['auto_dj']={**state['auto_dj'],'enabled':False,'message':'큐를 바꿔 AutoDJ를 껐습니다.'}
        if action in {"replace", "append", "insert_next"}:
            ids, origin = resolve_source(db, actor, body.source)
            added = [{"id": uid(), "asset_id": str(asset_id), "origin": origin} for asset_id in ids]
            available = self.assets(db, actor, added, require_available=not body.random_start)
            if body.random_start:
                playable = [e for e in added if self.available(*available[e['asset_id']])]
                origin['skipped_unavailable'] = len(added) - len(playable)
                added = playable
            if not added:
                raise HTTPException(409, "재생할 수 있는 곡이 없습니다.")
            if len(added) + (0 if action == "replace" else len(queue)) > MAX_QUEUE:
                raise HTTPException(400, f"재생 큐는 최대 {MAX_QUEUE:,}곡까지 지원합니다. 범위를 줄여 주세요.")
            if action == "replace":
                start = body.start_index or 0
                if body.start_asset_id is not None:
                    start = next((i for i, entry in enumerate(added) if entry['asset_id'] == str(body.start_asset_id)), -1)
                    if start < 0:
                        raise HTTPException(409, "선택한 곡이 현재 검색·필터에 없습니다. 목록을 새로 불러오세요.")
                if start >= len(added):
                    raise HTTPException(400, "시작할 큐 항목이 없습니다.")
                state["queue"] = added
                if body.random_start:
                    state['shuffled'] = True
                    state['ordered_ids'] = [entry['id'] for entry in added]
                    state['queue'] = random.SystemRandom().sample(added, len(added))
                    self.select_entry(state, state['queue'][0]['id'], 'paused' if body.play_when_ready is False else 'playing')
                else:
                    self.select_entry(state, added[start]["id"], "paused" if body.play_when_ready is False else "playing")
                if state['shuffled'] and not body.random_start:
                    state['ordered_ids'] = [entry['id'] for entry in added]
                    rest = [entry for entry in added if entry['id'] != state['current_entry_id']]
                    random.SystemRandom().shuffle(rest)
                    state['queue'] = [added[start], *rest]
            else:
                at = index + 1 if action == "insert_next" else len(queue)
                state["queue"] = queue[:at] + added + queue[at:]
                if state['shuffled']:
                    original_at = (state['ordered_ids'].index(row.current_entry_id) + 1
                                   if action == 'insert_next' and row.current_entry_id in state['ordered_ids'] else len(state['ordered_ids']))
                    state['ordered_ids'][original_at:original_at] = [entry['id'] for entry in added]
                if row.current_entry_id is None:
                    self.select_entry(state, added[0]["id"], "paused")
        elif action in {"move", "remove", "select"}:
            selected = next((entry for entry in queue if entry["id"] == str(body.entry_id)), None)
            if selected is None:
                raise HTTPException(404, "큐 항목을 찾을 수 없습니다.")
            if action == "select":
                self.assets(db, actor, [selected], require_available=True)
                self.select_entry(state, selected["id"], "paused" if body.play_when_ready is False else "playing")
            elif action == "move":
                if body.before_entry_id is not None and not any(entry["id"] == str(body.before_entry_id) for entry in queue):
                    raise HTTPException(404, "이동할 위치가 없습니다.")
                if body.entry_id != body.before_entry_id:
                    remaining = [entry for entry in queue if entry["id"] != selected["id"]]
                    at = next((i for i, entry in enumerate(remaining) if entry["id"] == str(body.before_entry_id)), len(remaining))
                    state["queue"] = remaining[:at] + [selected] + remaining[at:]
                    state.update(shuffled=False, ordered_ids=[])
            else:
                state["queue"] = [entry for entry in queue if entry["id"] != selected["id"]]
                state['ordered_ids'] = [entry_id for entry_id in state['ordered_ids'] if entry_id != selected['id']]
                if selected["id"] == row.current_entry_id:
                    next_id = state["queue"][index]["id"] if index < len(state["queue"]) else None
                    self.select_entry(state, next_id, row.desired_state)
        elif action == "clear":
            state["queue"] = []
            state['ordered_ids'] = []
            self.select_entry(state, None, "stopped")
        elif action == 'repeat':
            state['repeat_mode'] = body.repeat_mode
        elif action == 'shuffle':
            if body.shuffled != row.shuffled:
                if body.shuffled:
                    state['ordered_ids'] = [entry['id'] for entry in queue]
                    # Keep the playing song, then shuffle the entire remaining
                    # queue. Selecting a song near the end must not leave an
                    # alphabetical prefix and almost nothing to shuffle.
                    rest = [entry for entry in queue if entry['id'] != row.current_entry_id]
                    random.SystemRandom().shuffle(rest)
                    state['queue'] = ([queue[index]] if index >= 0 else []) + rest
                else:
                    order = {entry_id: i for i, entry_id in enumerate(state['ordered_ids'])}
                    state['queue'] = sorted(queue, key=lambda entry: order.get(entry['id'], len(order)))
                    state['ordered_ids'] = []
                state['shuffled'] = body.shuffled
        elif action == "release_output":
            self.release(row, state)
        elif action in {"next", "previous"}:
            self.advance(state, action == "previous")
        elif action == "play":
            if not queue:
                raise HTTPException(409, "먼저 재생할 곡을 큐에 추가하세요.")
            selected = queue[index] if index >= 0 else queue[0]
            self.assets(db, actor, [selected], require_available=True)
            if index < 0 or row.desired_state == "stopped":
                self.select_entry(state, selected["id"], "playing")
            else:
                state.update(desired_state="playing", desired_position=self.position(row))
                retry = (row.reported_state == "error" and row.reported_entry_id == row.current_entry_id and
                         row.reported_revision == row.transport_revision)
                self.bump_transport(state, seek=retry)
        elif action in {"pause", "stop"}:
            state.update(desired_state="paused" if action == "pause" and row.current_entry_id else "stopped",
                         desired_position=self.position(row) if action == "pause" else 0)
            self.bump_transport(state, seek=action == "stop")
        elif action == "seek":
            if index < 0:
                raise HTTPException(409, "현재 재생할 곡이 없습니다.")
            asset = self.assets(db, actor, [queue[index]])[queue[index]["asset_id"]][0]
            duration = asset.tags.get("duration")
            if isinstance(duration, (int, float)) and duration > 0 and body.position > duration:
                raise HTTPException(400, "곡 길이 밖으로 이동할 수 없습니다.")
            state["desired_position"] = body.position
            self.bump_transport(state, seek=True)
        return self.commit_command(db, actor, row, state, body, digest, action, known_queue_version=known_queue_version)

    def claim_token(self, session_id, command_id):
        return hmac.new(self.secret.encode(), f"music-playback-lease/v1:{session_id}:{command_id}".encode(), hashlib.sha256).hexdigest()

    def claim(self, db, actor, session_id, body, known_queue_version=None):
        row = self.owned(db, actor, session_id, lock=True)
        saved, digest = self.receipt(db, row, body, "claim_output")
        if saved:
            return self.response(db, actor, row, saved.result, True, body, known_queue_version)
        if row.version != body.expected_version:
            raise HTTPException(409, "출력 상태가 변경됐습니다. 최신 세션을 확인하세요.")
        if self.connected(row) and row.output_id != str(body.client_id) and not body.takeover:
            raise HTTPException(409, "다른 기기가 재생을 담당하고 있습니다. 출력을 전환하려면 명시적으로 선택하세요.")
        token = self.claim_token(row.id, body.command_id)
        state = _snapshot(row)
        self.cancel_continuation(state)
        state.update(output_id=str(body.client_id), output_label=body.label, output_generation=row.output_generation + 1,
                     lease_digest=hashlib.sha256(token.encode()).hexdigest(), lease_until=self.clock() + LEASE_SECONDS,
                     report_sequence=0, reported_at=None, reported_error=None, desired_position=self.position(row))
        self.bump_transport(state, seek=True)
        return self.commit_command(db, actor, row, state, body, digest, "claim_output", body, known_queue_version)

    def verify_lease(self, row, body):
        digest = hashlib.sha256(body.lease_token.encode()).hexdigest()
        if not self.connected(row) or body.generation != row.output_generation or not hmac.compare_digest(digest, row.lease_digest):
            raise HTTPException(409, "출력 연결이 만료됐거나 다른 기기로 바뀌었습니다.")

    def listening(self, db, row, position, timestamp, ended=False):
        current = next((entry for entry in row.queue if entry['id'] == row.current_entry_id), None)
        listened = row.listened_seconds
        if (current and row.reported_at is not None and row.reported_revision == row.transport_revision and
                row.reported_entry_id == row.current_entry_id and row.reported_state == 'playing'):
            delta = position - row.reported_position
            wall = max(0, timestamp - row.reported_at)
            if 0 < delta <= wall + 1:
                listened += min(delta, wall)
        listen = None
        if current:
            asset = db.get(FileAsset, current['asset_id'])
            duration = asset.tags.get('duration')
            if isinstance(duration, (float, int)) and duration > 0:
                if position > duration + 1:
                    raise HTTPException(400, '보고한 재생 위치가 곡 길이를 벗어났습니다.')
                if ended and position < max(0, duration - 1):
                    raise HTTPException(400, '곡이 끝나기 전에 종료를 보고할 수 없습니다.')
                if listened >= min(duration / 2, 240) and db.get(ListenEvent, row.playback_id) is None:
                    recording = db.get(ReleaseTrack, asset.release_track_id).recording_id
                    listen = ListenEvent(event_id=row.playback_id, user_id=row.owner_id, recording_id=recording,
                                         source='core-browser-endpoint', session_id=row.id,
                                         played_at=row.playback_started_at, listened_seconds=listened)
        return listened, listen

    def prepare_next(self, db, actor, session_id, body):
        row = self.owned(db, actor, session_id)
        self.verify_lease(row, body)
        if row.version != body.expected_version:
            raise HTTPException(409, '큐가 변경됐습니다. 최신 상태를 확인하세요.')
        target = prepared.plan(row, self.secret)
        if target is None:
            return {'next': None}
        from .offline import checked_original
        entry = target['entry']
        asset = db.get(FileAsset, entry['asset_id'])
        if not asset.content_hash:
            return {'next': None}  # Remote content hashes are not inferred from metadata.
        checked_original(asset, db)
        # Original streams retain Media3's prepared transition. A live conversion
        # uses server time offsets and takes the normal ended/report path.
        current_stream = self.quality.runtime(row).get('stream') or {}
        if current_stream.get('profile') or self.quality.decision(db, row, asset)['profile']:
            return {'next': None}
        claims = {**prepared.fence(row), 'exp': self.clock() + prepared.TTL,
                  'entry': entry['id'], 'playback': target['playback'], 'command': target['command'],
                  'auth': actor.credential_digest, 'revision': asset.content_hash}
        # The media ticket is independently signed and remains valid when this exact
        # future playback becomes current. Pending authorization is only 90 seconds.
        binding = {k: v for k, v in claims.items() if k not in {'auth', 'command', 'revision'}}
        value = issue_ticket(self.secret, asset.id, actor.credential_digest, playback=binding, revision=asset.content_hash)
        return {'next': {'token': prepared.issue(self.secret, claims), 'command_id': target['command'],
                'expected_version': row.version, 'transport_revision': row.transport_revision,
                'from_playback_id': row.playback_id, 'playback_id': target['playback'], 'entry_id': entry['id'],
                'track': {'id': asset.id, 'metadata': asset.tags}, 'expires_in': prepared.TTL,
                'url': f'/api/media/{asset.id}?ticket={value}', 'sha256': asset.content_hash}}

    def transition(self, db, actor, session_id, body, known_queue_version=None):
        row = self.owned(db, actor, session_id, lock=True)
        self.verify_lease(row, body)
        saved, digest = self.receipt(db, row, body, 'natural_transition')
        if saved:
            return {**self.response(db, actor, row, saved.result, True, known_queue_version=known_queue_version),
                    'lease_seconds': max(0, row.lease_until - self.clock())}
        claims = prepared.verify(self.secret, body.prepared_token)
        target = prepared.plan(row, self.secret)
        timestamp = self.clock()
        if (not prepared.matches(row, claims, timestamp) or body.expected_version != row.version or
                claims.get('auth') != actor.credential_digest or not target or
                claims.get('entry') != target['entry']['id'] or claims.get('playback') != target['playback'] or
                claims.get('command') != target['command'] or str(body.command_id) != target['command'] or
                body.sequence <= row.report_sequence):
            raise HTTPException(409, '다음 곡 승인이 만료됐거나 재생 명령이 변경됐습니다.')
        from .offline import checked_original
        asset = db.get(FileAsset, target['entry']['asset_id'])
        checked_original(asset, db)
        next_decision = self.quality.decision(db, row, asset)
        if next_decision['profile']:
            raise HTTPException(409, '전송 설정이 변경됐습니다. 다음 곡을 다시 요청하세요.')
        if claims.get('revision') != asset.content_hash:
            raise HTTPException(409, '다음 곡 원본이 변경됐습니다. 최신 상태를 확인하세요.')
        duration = asset.tags.get('duration')
        if isinstance(duration, (float, int)) and duration > 0 and body.position > duration + 1:
            raise HTTPException(400, '보고한 재생 위치가 곡 길이를 벗어났습니다.')
        _, listen = self.listening(db, row, body.previous_position, timestamp - body.position, ended=True)
        state = _snapshot(row)
        self.cancel_continuation(state)
        self.select_entry(state, target['entry']['id'], 'playing')
        state.update(queue=target['queue'], playback_id=target['playback'],
                     desired_position=body.position, reported_position=body.position,
                     report_sequence=body.sequence, reported_entry_id=target['entry']['id'],
                     reported_revision=state['transport_revision'], reported_state='loading',
                     reported_error=None, reported_at=timestamp, lease_until=timestamp + LEASE_SECONDS,
                     version=row.version + 1, updated_at=self.stamp())
        receipt = {'command_id': str(body.command_id), 'action': 'natural_transition', 'applied_version': state['version']}
        self.queue_revision(row, state)
        values = {key: value for key, value in state.items() if value != getattr(row, key)}
        changed = db.execute(update(PlaybackSession).where(PlaybackSession.id == row.id,
            PlaybackSession.version == row.version, PlaybackSession.output_generation == body.generation,
            PlaybackSession.report_sequence == row.report_sequence).values(**values).execution_options(synchronize_session=False))
        if changed.rowcount != 1:
            db.rollback()
            current = self.owned(db, actor, session_id)
            saved, _ = self.receipt(db, current, body, 'natural_transition')
            if saved:
                return {**self.response(db, actor, current, saved.result, True, known_queue_version=known_queue_version),
                        'lease_seconds': max(0, (current.lease_until or 0) - self.clock())}
            raise HTTPException(409, '세션이 변경됐습니다. 최신 상태를 확인하세요.')
        if listen:
            db.add(listen)
        db.add(PlaybackCommandReceipt(session_id=row.id, command_id=str(body.command_id), request_hash=digest, result=receipt))
        db.commit()
        db.expire_all()
        current = self.owned(db, actor, session_id)
        if self.quality.runtime(current).get('context'):
            self.quality.remember(current, stream={**next_decision, 'start': 0})
        return {**self.response(db, actor, current, receipt, known_queue_version=known_queue_version), 'lease_seconds': LEASE_SECONDS}

    def report(self, db, actor, session_id, body, known_version=None, known_queue_version=None):
        row = self.owned(db, actor, session_id, lock=True)
        self.verify_lease(row, body)
        if body.sequence <= row.report_sequence:
            return {"accepted": False, "session": self.view(db, actor, row, known_version, known_queue_version), "lease_seconds": max(0, row.lease_until - self.clock())}
        if body.transport_revision != row.transport_revision or (str(body.entry_id) if body.entry_id else None) != row.current_entry_id:
            raise HTTPException(409, "재생 명령이 변경됐습니다. 최신 상태를 적용한 뒤 다시 보고하세요.")
        if body.state in {"playing", "ended"} and (row.desired_state != "playing" or row.current_entry_id is None):
            raise HTTPException(409, "요청된 재생 상태와 기기 상태가 다릅니다.")
        state = _snapshot(row)
        timestamp = self.clock()
        state.update(report_sequence=body.sequence, reported_entry_id=row.current_entry_id,
                     reported_revision=row.transport_revision, reported_state=body.state,
                     reported_position=body.position, reported_at=timestamp, reported_error=body.error,
                     lease_until=timestamp + LEASE_SECONDS, updated_at=self.stamp())
        state['listened_seconds'], listen = self.listening(db, row, body.position, timestamp, body.state == 'ended')
        if body.state == "ended":
            self.advance(state, ended=True)
            state["version"] += 1
        elif body.state in {'error', 'blocked'} and (state['auto_dj'] or {}).get('continuation'):
            self.cancel_continuation(state)
            state['version'] += 1
        self.queue_revision(row, state)
        values = {key: value for key, value in state.items() if value != getattr(row, key)}
        changed = db.execute(update(PlaybackSession).where(PlaybackSession.id == row.id, PlaybackSession.version == row.version,
                PlaybackSession.output_generation == body.generation, PlaybackSession.report_sequence == row.report_sequence)
                .values(**values).execution_options(synchronize_session=False))
        if changed.rowcount != 1:
            db.rollback()
            raise HTTPException(409, "세션이 변경됐습니다. 최신 상태를 다시 확인하세요.")
        if listen:
            db.add(listen)
        db.commit()
        db.expire_all()
        return {"accepted": True, "session": self.view(db, actor, self.owned(db, actor, session_id), known_version, known_queue_version), "lease_seconds": LEASE_SECONDS}


def install_playback_routes(app, service, auth, session, playlist_items, owned_playlist, collections, query_type=None, permitted=None):
    """Reuse the catalog/playlist authority; platform adapters use this same API."""
    def resolve_source(db, actor, source):
        if source.catalog_query is not None:
            from .catalog_sql import catalog_page
            from pydantic import ValidationError
            if set(source.catalog_query) - {'query','library_ids','rule','sort_by','descending','release_id','artist_id','artist_name'}:
                raise HTTPException(422, '재생 목록 범위에 페이지·표시 개수는 지정하지 마세요.')
            try:
                query = query_type(**source.catalog_query, include_unavailable=False)
            except ValidationError:
                raise HTTPException(422, '검색·필터 재생 범위가 올바르지 않습니다.') from None
            allowed = permitted(db, actor)
            if query.library_ids and not set(query.library_ids) <= set(allowed):
                raise HTTPException(403, '이 라이브러리에 접근할 권한이 없습니다.')
            count, ids = catalog_page(db, actor.user_id, query.library_ids or allowed, query, all_items=True, max_items=MAX_QUEUE + 1)
            if count > MAX_QUEUE:
                raise HTTPException(422, f'이 범위는 큐 한도 {MAX_QUEUE:,}곡을 넘습니다. 더 작은 범위를 선택하세요.')
            return ids, {'kind':'catalog_query', 'query':source.catalog_query, 'evaluated_at':service.stamp()}
        if source.catalog is not None:
            from .queue_catalog import catalog_queue
            scope = source.catalog
            return catalog_queue(db, actor, scope, MAX_QUEUE), {
                'kind': scope.kind, 'album_id': str(scope.album_id) if scope.album_id else None,
                'artist': scope.artist, 'evaluated_at': service.stamp()}
        if source.collection is not None:
            ref = source.collection
            result = collections.resolve(db, actor, ref.kind, str(ref.id))
            if result['revision'] != ref.expected_revision:
                raise HTTPException(409, '목록이 변경됐습니다. 다시 여세요.')
            return [t['id'] for t in result['items']], {'kind': ref.kind, 'collection_id': str(ref.id),
                'collection_name': result['name'], 'collection_revision': result['revision'], 'evaluated_at': service.stamp()}
        if source.asset_ids is not None:
            return source.asset_ids, {"kind": "selection", "evaluated_at": service.stamp()}
        item = owned_playlist(db, actor, str(source.playlist_id))
        if source.expected_playlist_version is not None and item.version != source.expected_playlist_version:
            raise HTTPException(409, "재생목록이 변경됐습니다. 최신 목록을 불러오세요.")
        result = playlist_items(item.id, actor, db)
        return [track["id"] for track in result["items"]], {"kind": item.kind.lower(), "playlist_id": item.id,
            "playlist_name": item.name, "playlist_version": item.version, "evaluated_at": service.stamp()}

    @app.put("/api/playback/current")
    def current(actor=Depends(auth), db=Depends(session)):
        return service.ensure_current(db, actor)

    @app.get("/api/playback/sessions")
    def sessions(actor=Depends(auth), db=Depends(session)):
        visible = []
        for row in db.scalars(select(PlaybackSession).where(PlaybackSession.owner_id == actor.user_id).order_by(PlaybackSession.name)):
            try:
                service.authorize_queue(db, actor, row.queue)
            except HTTPException as error:
                if error.status_code == 403:
                    continue
                raise
            visible.append({"id": row.id, "name": row.name, "version": row.version})
        return visible

    @app.post("/api/playback/sessions", status_code=201)
    def create(body: NewSession, actor=Depends(auth), db=Depends(session)):
        name = body.name.strip()
        if not name:
            raise HTTPException(400, "세션 이름을 입력하세요.")
        existing = db.get(PlaybackSession, str(body.id))
        if existing:
            if existing.owner_id != actor.user_id or existing.name != name:
                raise HTTPException(409, "이미 등록된 세션 ID입니다.")
            return service.view(db, actor, existing)
        row = PlaybackSession(id=str(body.id), owner_id=actor.user_id, name=name)
        db.add(row)
        db.commit()
        return service.view(db, actor, row)

    @app.get("/api/playback/sessions/{session_id}")
    def state(session_id: str, known_version: int | None = Query(default=None, ge=1), known_queue_version: int | None = Query(default=None, ge=1), actor=Depends(auth), db=Depends(session)):
        return service.view(db, actor, service.owned(db, actor, session_id), known_version, known_queue_version)

    @app.post("/api/playback/sessions/{session_id}/commands")
    def command(session_id: str, body: Command, known_queue_version: int | None = Query(default=None, ge=1), actor=Depends(auth), db=Depends(session)):
        return service.command(db, actor, session_id, body, resolve_source, known_queue_version)

    @app.post("/api/playback/sessions/{session_id}/output/claim")
    def claim(session_id: str, body: Claim, known_queue_version: int | None = Query(default=None, ge=1), actor=Depends(auth), db=Depends(session)):
        return service.claim(db, actor, session_id, body, known_queue_version)

    @app.post("/api/playback/sessions/{session_id}/output/report")
    def report(session_id: str, body: Report, known_version: int | None = Query(default=None, ge=1), known_queue_version: int | None = Query(default=None, ge=1), actor=Depends(auth), db=Depends(session)):
        result = service.report(db, actor, session_id, body, known_version, known_queue_version)
        if result['accepted'] and body.context is not None:
            row = service.owned(db, actor, session_id)
            service.quality.remember(row, body.context)
            result['session']['output']['quality'] = service.quality.view(db, row)
        return result

    @app.post('/api/playback/sessions/{session_id}/output/prepare-next')
    def prepare_next(session_id: str, body: PrepareNext, actor=Depends(auth), db=Depends(session)):
        return service.prepare_next(db, actor, session_id, body)

    @app.post('/api/playback/sessions/{session_id}/output/transition')
    def transition(session_id: str, body: Transition, known_queue_version: int | None = Query(default=None, ge=1), actor=Depends(auth), db=Depends(session)):
        return service.transition(db, actor, session_id, body, known_queue_version)

    @app.post('/api/playback/sessions/{session_id}/output/quality')
    def quality(session_id: str, body: StreamTicket, actor=Depends(auth), db=Depends(session)):
        """Negotiate without replacing the stream the output is actually playing."""
        row = service.owned(db, actor, session_id)
        service.verify_lease(row, body)
        current = next((entry for entry in row.queue if entry['id'] == row.current_entry_id), None)
        if current is None:
            raise HTTPException(409, '현재 재생할 곡이 없습니다.')
        asset = db.get(FileAsset, current['asset_id'])
        decision = service.quality.decision(db, row, asset, body.context)
        return {'playback_id': row.playback_id, 'entry_id': row.current_entry_id,
                'quality_version': service.quality.view(db, row)['version'], 'stream': decision}

    @app.post("/api/playback/sessions/{session_id}/output/ticket")
    def ticket(session_id: str, body: StreamTicket, actor=Depends(auth), db=Depends(session)):
        row = service.owned(db, actor, session_id)
        service.verify_lease(row, body)
        current = next((entry for entry in row.queue if entry["id"] == row.current_entry_id), None)
        if current is None:
            raise HTTPException(409, "현재 재생할 곡이 없습니다.")
        from .offline import checked_original
        asset = db.get(FileAsset, current['asset_id'])
        resolve_playable(asset, db, service.sources)
        decision = service.quality.decision(db, row, asset, body.context)
        duration = asset.tags.get('duration') or 0
        if duration and body.start > duration:
            raise HTTPException(400, '곡 길이 밖으로 이동할 수 없습니다.')
        # Leave a final frame available when the UI seeks to exactly the end.
        start = round(min(body.start, max(0, duration - .1)), 3) if duration else round(body.start, 3)
        stream = {'profile': decision['profile'], 'start': start} if decision['profile'] else None
        if body.context is not None or service.quality.runtime(row).get('context'):
            service.quality.remember(row, stream={**decision, 'start': start if stream else 0})
        def resource(item):
            return {'asset_id': item.id, 'sha256': item.content_hash, 'bytes': int(item.size),
                    'content_url': f'/api/offline/assets/{item.id}/content?revision={item.content_hash}'}
        upcoming = []
        index = next(i for i, entry in enumerate(row.queue) if entry['id'] == row.current_entry_id)
        candidates = row.queue[index+1:index+3]
        if row.repeat_mode == 'one':
            candidates = []
        elif row.repeat_mode == 'all' and not row.shuffled:
            candidates += row.queue[:max(0, 2-len(candidates))]
        seen = {asset.id}
        for entry in candidates:
            if entry['asset_id'] in seen:
                continue
            seen.add(entry['asset_id'])
            following = db.get(FileAsset, entry['asset_id'])
            try:
                checked_original(following, db)
                if not stream and not service.quality.decision(db, row, following)['profile']:
                    upcoming.append(resource(following))
            except HTTPException:
                pass  # A missing next file must not prevent the current song from playing.
        binding = {"session": row.id, "generation": row.output_generation, "playback": row.playback_id}
        value = issue_ticket(service.secret, current["asset_id"], actor.credential_digest, playback=binding, revision=media_revision(asset, db), stream=stream)
        return {"url": f"/api/media/{current['asset_id']}?ticket={value}", "entry_id": row.current_entry_id,
                "playback_id": row.playback_id, "transport_revision": row.transport_revision,
                "quality_version": service.quality.view(db, row)['version'],
                "stream": {**decision, 'start': start if stream else 0},
                "cache_current": None if stream or not asset.content_hash else resource(asset), "cache_next": upcoming}
