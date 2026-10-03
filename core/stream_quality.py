"""Per-controller transmission policy. PCM rates and Bluetooth link rates are distinct."""
import hashlib
import json
import threading
import time
from typing import Literal
from uuid import UUID

from fastapi import Depends, HTTPException
from pydantic import BaseModel, ConfigDict, Field
from sqlalchemy import update
from sqlalchemy.exc import IntegrityError

from .models import StreamPreference

BITRATES = (64, 96, 128, 160, 192, 256, 320)


class Strict(BaseModel):
    model_config = ConfigDict(extra='forbid')


class Preferences(Strict):
    mode: Literal['auto', 'original', 'custom'] = 'auto'
    network_mode: Literal['auto', 'metered', 'unmetered'] = 'auto'
    metered_kbps: Literal[0, 64, 96, 128, 160, 192, 256, 320] = 192
    unmetered_kbps: Literal[0, 64, 96, 128, 160, 192, 256, 320] = 0
    bluetooth_kbps: Literal[0, 64, 96, 128, 160, 192, 256, 320] = 256
    custom_kbps: Literal[64, 96, 128, 160, 192, 256, 320] = 320


class Context(Strict):
    profile_id: UUID
    network: Literal['metered', 'unmetered', 'unknown'] = 'unknown'
    network_status: str | None = Field(default=None, max_length=240)
    route: Literal['bluetooth', 'usb', 'wired', 'speaker', 'hdmi', 'unknown'] = 'unknown'
    device_name: str = Field(default='', max_length=160)
    route_verified: bool = False
    # These describe PCM capabilities, NEVER a Bluetooth encoded link bitrate.
    max_sample_rate: int | None = Field(default=None, ge=8000, le=768000)
    pcm_sample_rate: int | None = Field(default=None, ge=8000, le=768000)
    pcm_encoding: str | None = Field(default=None, max_length=32)
    # Future platform adapters may know a file transport/decoder bitrate ceiling.
    # Android Bluetooth adapters leave this null: codec status is privileged.
    max_stream_kbps: int | None = Field(default=None, ge=8, le=100000)
    platform: Literal['android', 'windows', 'linux', 'browser'] | None = None
    route_status: str | None = Field(default=None, max_length=240)
    os_sample_rate: int | None = Field(default=None, ge=8000, le=768000)
    os_encoding: str | None = Field(default=None, max_length=64)
    os_channels: int | None = Field(default=None, ge=1, le=64)
    os_format_source: str | None = Field(default=None, max_length=80)
    mix_sample_rate: int | None = Field(default=None, ge=8000, le=768000)
    mix_encoding: str | None = Field(default=None, max_length=64)
    bluetooth_codec: str | None = Field(default=None, max_length=64)
    bluetooth_sample_rate: int | None = Field(default=None, ge=8000, le=768000)
    bluetooth_bit_depth: int | None = Field(default=None, ge=8, le=64)
    bluetooth_status: str | None = Field(default=None, max_length=240)


def fingerprint(value):
    return hashlib.sha256(json.dumps(value, sort_keys=True, separators=(',', ':')).encode()).hexdigest()


def decide(asset, prefs: Preferences, context: Context | None, bitrate_override=None):
    tags = asset.tags
    duration = tags.get('duration') or 0
    rate = tags.get('sample_rate') or 0
    bitrate = bitrate_override or tags.get('bitrate') or (int(asset.size) * 8 / duration if duration > 0 else 0)
    source = {'codec': tags.get('codec'), 'sample_rate': rate or None,
              'bit_depth': tags.get('bit_depth'), 'kbps': round(bitrate / 1000) if bitrate else None}
    reasons, limits = [], []
    if prefs.mode == 'custom':
        limits.append(prefs.custom_kbps)
        reasons.append('사용자 지정 전송 상한')
    elif prefs.mode == 'auto':
        net = prefs.network_mode if prefs.network_mode != 'auto' else context.network if context else 'unknown'
        # Unknown is conservative (e.g. browsers without the Network Information API).
        cap = prefs.unmetered_kbps if net == 'unmetered' else prefs.metered_kbps
        if cap:
            limits.append(cap)
            reasons.append('무제한 네트워크 설정' if net == 'unmetered' else '종량제 네트워크 설정' if net == 'metered' else '네트워크 확인 불가: 종량제 설정 적용')
        if context and context.route_verified and context.route == 'bluetooth' and prefs.bluetooth_kbps:
            limits.append(prefs.bluetooth_kbps)
            reasons.append('Bluetooth 전송 설정 (링크 속도 측정값 아님)')
        if context and context.max_stream_kbps:
            limits.append(context.max_stream_kbps)
            reasons.append('출력 어댑터가 보고한 전송 상한')
    cap = min(limits) if limits else None
    rates = [r for r in (context.max_sample_rate, context.os_sample_rate) if r] if prefs.mode == 'auto' and context and context.route_verified else []
    rate_cap = min(rates) if rates else None
    reduce_rate = bool(rate and rate_cap and rate > rate_cap)
    transcode = bool(cap and (not bitrate or bitrate > cap * 1000))
    profile = None
    if transcode:
        allowed = [b for b in BITRATES if b <= cap]
        if not allowed:
            raise HTTPException(422, '보고된 전송 상한이 지원되는 최소 MP3 64 kbps보다 낮습니다. 전송 설정을 직접 지정하세요.')
        sample = min(rate or 44100, rate_cap or 48000, 48000)
        sample = max(v for v in (8000, 11025, 12000, 16000, 22050, 24000, 32000, 44100, 48000) if v <= sample)
        kbps = min(max(allowed), 160 if sample < 32000 else 320)
        profile = {'codec': 'mp3', 'kbps': kbps, 'sample_rate': sample, 'channels': min(tags.get('channels') or 2, 2)}
    elif reduce_rate:
        # A lower PCM sample-rate ceiling alone does not justify lossy compression.
        profile = {'codec': 'flac', 'sample_rate': rate_cap, 'bit_depth': 24 if (tags.get('bit_depth') or 16) > 16 else 16}
        reasons.append('확인된 출력 설정·지원 샘플레이트에 맞춤')
    return {'mode': prefs.mode, 'source': source, 'profile': profile, 'limit_kbps': cap,
            'reasons': reasons if profile else ['원본 전송 선택' if prefs.mode == 'original' else '원본이 적용 한도 이내'],
            'lossy': bool(profile and profile['codec'] == 'mp3')}


class QualityService:
    def __init__(self):
        self.default_preferences = {}
        self.lock = threading.Lock()
        self.outputs = {}
        self.bitrates = {}

    def remember(self, row, context=None, stream=None):
        key = (row.id, row.output_generation)
        with self.lock:
            now = time.monotonic()
            self.outputs = {k: v for k, v in self.outputs.items() if now - v['at'] < 120}
            item = self.outputs.setdefault(key, {})
            item['at'] = now
            if context is not None:
                item['context'] = context.model_dump(mode='json')
            if stream is not None:
                item['stream'] = {**stream, 'playback_id': row.playback_id}

    def runtime(self, row):
        with self.lock:
            value = self.outputs.get((row.id, row.output_generation), {})
            if time.monotonic() - value.get('at', 0) >= 120:
                return {}
            return dict(value)

    def preferences(self, db, owner, profile_id):
        row = db.get(StreamPreference, (owner, str(profile_id)))
        return {'version': row.version if row else 0, 'preferences': Preferences.model_validate(row.preferences if row else self.default_preferences).model_dump()}

    def view(self, db, row):
        runtime = self.runtime(row)
        context = runtime.get('context')
        preference = self.preferences(db, row.owner_id, context['profile_id'] if context else row.output_id or '')
        stream = runtime.get('stream')
        if stream and stream['playback_id'] != row.playback_id:
            stream = None
        return {**preference, 'context': context, 'stream': stream}

    def decision(self, db, row, asset, context=None):
        if context is not None:
            self.remember(row, context)
        raw = self.runtime(row).get('context')
        ctx = Context.model_validate(raw) if raw else None
        prefs = self.preferences(db, row.owner_id, ctx.profile_id if ctx else row.output_id or '')
        # Old adapters retain original delivery until they negotiate this protocol.
        selected = Preferences.model_validate(prefs['preferences']) if ctx else Preferences(mode='original')
        bitrate = None
        if asset.content_hash and not asset.tags.get('bitrate') and asset.tags.get('codec', '').upper() in {'MP3', 'M4A', 'MP4', 'OGG', 'OPUS'}:
            # Existing indexes predate bitrate extraction. Read the codec header once;
            # embedded cover bytes must not make a low-bitrate MP3 look high bitrate.
            key = (asset.id, asset.content_hash)
            with self.lock:
                bitrate = self.bitrates.get(key)
            if bitrate is None:
                import mutagen
                from .media import resolve_asset
                try:
                    audio = mutagen.File(resolve_asset(asset, db))
                    bitrate = int(getattr(getattr(audio, 'info', None), 'bitrate', 0))
                except (mutagen.MutagenError, OSError, ValueError):
                    bitrate = 0
                with self.lock:
                    if len(self.bitrates) >= 1024:
                        self.bitrates.pop(next(iter(self.bitrates)))
                    self.bitrates[key] = bitrate
        return decide(asset, selected, ctx, bitrate)


class SavePreferences(Strict):
    expected_version: int = Field(ge=0)
    preferences: Preferences


def install_routes(app, service, auth, session):
    @app.get('/api/stream-settings/{profile_id}')
    def get(profile_id: UUID, actor=Depends(auth), db=Depends(session)):
        return service.preferences(db, actor.user_id, profile_id)

    @app.put('/api/stream-settings/{profile_id}')
    def put(profile_id: UUID, body: SavePreferences, actor=Depends(auth), db=Depends(session)):
        key = (actor.user_id, str(profile_id))
        values = body.preferences.model_dump()
        if body.expected_version == 0:
            db.add(StreamPreference(owner_id=key[0], profile_id=key[1], version=1, preferences=values))
            try:
                db.commit()
            except IntegrityError:
                db.rollback()
                raise HTTPException(409, '전송 설정이 변경됐습니다. 다시 불러오세요.') from None
        else:
            count = db.execute(update(StreamPreference).where(StreamPreference.owner_id == key[0],
                StreamPreference.profile_id == key[1], StreamPreference.version == body.expected_version)
                .values(preferences=values, version=body.expected_version + 1)).rowcount
            if count != 1:
                db.rollback()
                raise HTTPException(409, '전송 설정이 변경됐습니다. 다시 불러오세요.')
            db.commit()
        return service.preferences(db, actor.user_id, profile_id)
