import asyncio
import hashlib
import sys
from types import SimpleNamespace
from uuid import uuid4

import pytest
from fastapi import HTTPException
from sqlalchemy import select

from core.models import FileAsset
from core.settings import Settings
from core.stream_quality import Context, Preferences, decide
from core.transcode import Transcoder, cache_key
from test_playback import setup, changed, claim, report


def asset(codec='FLAC', bitrate=1400000, rate=96000):
    return SimpleNamespace(size=str(bitrate * 60 // 8), tags={'codec': codec, 'duration': 60,
        'bitrate': bitrate, 'sample_rate': rate, 'bit_depth': 24, 'channels': 2})


def context(**kwargs):
    return Context(profile_id=uuid4(), network='unmetered', **kwargs)


def test_policy_never_confuses_bluetooth_budget_with_pcm_or_upscales_low_bitrate():
    bt = context(route='bluetooth', route_verified=True, max_sample_rate=48000, pcm_sample_rate=48000)
    auto = decide(asset(), Preferences(), bt)
    assert auto['profile'] == {'codec': 'mp3', 'kbps': 256, 'sample_rate': 48000, 'channels': 2}
    assert '링크 속도 측정값 아님' in auto['reasons'][0]
    assert decide(asset(), Preferences(mode='original'), bt)['profile'] is None
    assert decide(asset(), Preferences(mode='custom', custom_kbps=320), bt)['profile']['kbps'] == 320
    assert decide(asset('MP3', 128000, 44100), Preferences(), bt)['profile'] is None
    # An adapter's file bandwidth ceiling can constrain automatic mode; manual mode overrides it.
    bounded = context(max_stream_kbps=180)
    assert decide(asset(), Preferences(), bounded)['profile']['kbps'] == 160
    assert decide(asset(), Preferences(mode='custom'), bounded)['profile']['kbps'] == 320
    # The PCM format of the current AudioTrack is not the physical device's ceiling.
    assert decide(asset(), Preferences(), context(pcm_sample_rate=48000))['profile'] is None
    assert decide(asset(), Preferences(), context(max_sample_rate=48000, route_verified=True))['profile'] == {
        'codec': 'flac', 'sample_rate': 48000, 'bit_depth': 24}
    # A paired, but unverified, Bluetooth device must not impose a limit.
    assert decide(asset(), Preferences(), context(route='bluetooth'))['profile'] is None


def test_metered_unknown_and_user_network_override():
    ctx = Context(profile_id=uuid4(), network='metered')
    assert decide(asset(), Preferences(), ctx)['profile']['kbps'] == 192
    assert decide(asset(), Preferences(network_mode='unmetered'), ctx)['profile'] is None
    assert decide(asset(), Preferences(), Context(profile_id=uuid4()))['profile']['kbps'] == 192
    assert decide(asset(), Preferences(metered_kbps=0), ctx)['profile'] is None


def test_native_os_format_only_limits_verified_routes_and_not_manual_mode():
    ctx = context(platform='windows', os_sample_rate=48000, mix_sample_rate=48000,
                  os_encoding='PCM 24 bit', route_verified=False)
    assert decide(asset(), Preferences(), ctx)['profile'] is None
    ctx.route_verified = True
    assert decide(asset(), Preferences(), ctx)['profile'] == {'codec': 'flac', 'sample_rate': 48000, 'bit_depth': 24}
    assert decide(asset(), Preferences(mode='original'), ctx)['profile'] is None
    assert decide(asset(), Preferences(mode='custom'), ctx)['profile']['codec'] == 'mp3'
    # Codec configuration is not a measured bitrate ceiling or an OS output setting.
    bt = context(route='bluetooth', route_verified=True, bluetooth_codec='LDAC', bluetooth_sample_rate=48000)
    assert decide(asset(), Preferences(bluetooth_kbps=0), bt)['profile'] is None


def configured(environment):
    client, ids, state, app = setup(environment)
    state = changed(client, state, 'replace', source={'asset_ids': ids})
    held = claim(client, state)
    profile = str(uuid4())
    ctx = {'profile_id': profile, 'network': 'metered'}
    with app.state.factory() as db:
        for row in db.scalars(select(FileAsset)):
            row.tags = {**row.tags, 'duration': 60, 'bitrate': 1400000, 'sample_rate': 96000, 'channels': 2}
        db.commit()
    lease = {'generation': held['session']['output']['generation'], 'lease_token': held['lease_token']}
    endpoint = f"/api/playback/sessions/{state['id']}/output/ticket"
    return client, app, state, held, profile, ctx, lease, endpoint


def test_preferences_cas_persistence_and_ticket_permissions(environment):
    client, app, state, held, profile, ctx, lease, endpoint = configured(environment)
    path = f'/api/stream-settings/{profile}'
    default = client.get(path).json()
    assert default['version'] == 0 and default['preferences']['mode'] == 'auto'
    first = client.post(endpoint, json={**lease, 'context': ctx, 'start': 12}).json()
    assert first['stream']['profile']['kbps'] == 192 and first['stream']['start'] == 12
    assert first['cache_current'] is None and first['cache_next'] == []
    assert client.post(endpoint, json={**lease, 'context': ctx, 'start': 61}).status_code == 400
    bad = client.get(first['url'].replace('ticket=', 'ticket=x'))
    assert bad.status_code == 401
    # Stale leases never enter the conversion service.
    newer = claim(client, held['session'], takeover=True)
    assert client.get(first['url']).status_code == 409
    assert not app.state.transcoder.jobs and app.state.transcoder.started == 0
    prefs = {**default['preferences'], 'mode': 'original'}
    assert client.put(path, json={'expected_version': 0, 'preferences': prefs}).status_code == 200
    assert client.put(path, json={'expected_version': 0, 'preferences': prefs}).status_code == 409
    assert client.put(path, json={'expected_version': 1, 'preferences': {**prefs, 'custom_kbps': 999}}).status_code == 422
    lease['generation'] = newer['session']['output']['generation']
    lease['lease_token'] = newer['lease_token']
    original = client.post(endpoint, json={**lease, 'context': ctx}).json()
    assert original['stream']['profile'] is None and original['cache_current']['sha256']
    delivered = client.get(original['url'])
    assert hashlib.sha256(delivered.content).hexdigest() == original['cache_current']['sha256']
    assert client.get(original['url'], headers={'Range': 'bytes=0-9'}).status_code == 206
    assert client.get(path).json()['version'] == 1


def test_native_output_context_round_trips_without_device_addresses(environment):
    client, app, state, held, profile, ctx, lease, endpoint = configured(environment)
    ctx.update(platform='linux', route='bluetooth', route_verified=True, device_name='Test output',
               os_sample_rate=48000, os_encoding='S24LE', os_channels=2,
               os_format_source='PipeWire 장치 협상 형식', bluetooth_codec='ldac',
               bluetooth_status='OS 코덱 구성 조회 성공 · 실제 링크 비트레이트 미측정')
    reply = client.post(endpoint, json={**lease, 'context': ctx})
    assert reply.status_code == 200
    snapshot = client.get(f"/api/playback/sessions/{state['id']}").json()['output']['quality']['context']
    assert snapshot['os_sample_rate'] == 48000 and snapshot['bluetooth_codec'] == 'ldac'
    assert snapshot['max_stream_kbps'] is None
    assert client.post(endpoint, json={**lease, 'context': {**ctx, 'address': '00:11:22:33:44:55'}}).status_code == 422


def test_report_context_and_prepared_transcodes_use_normal_transition(environment):
    client, app, state, held, profile, ctx, lease, endpoint = configured(environment)
    assert report(client, held, context=ctx).status_code == 200
    value = client.get(f"/api/playback/sessions/{state['id']}").json()
    assert value['output']['quality']['context']['network'] == 'metered'
    client.post(endpoint, json={**lease, 'context': ctx})
    next_track = client.post(f"/api/playback/sessions/{state['id']}/output/prepare-next", json={
        **lease, 'expected_version': held['session']['version']})
    assert next_track.status_code == 200 and next_track.json()['next'] is None


def test_quality_negotiation_preserves_playing_stream_and_checks_lease(environment):
    client, app, state, held, profile, ctx, lease, endpoint = configured(environment)
    initial = client.post(endpoint, json={**lease, 'context': ctx, 'start': 12}).json()
    check = endpoint.removesuffix('ticket') + 'quality'
    bt = {**ctx, 'route': 'bluetooth', 'route_verified': True, 'max_sample_rate': 48000}
    proposed = client.post(check, json={**lease, 'context': bt}).json()
    assert proposed['stream']['profile'] == initial['stream']['profile']
    assert proposed['playback_id'] == initial['playback_id']
    changed = client.post(check, json={**lease, 'context': {**bt, 'network': 'unmetered'}}).json()
    assert changed['stream']['profile']['kbps'] == 256
    observed = client.get(f"/api/playback/sessions/{state['id']}").json()['output']['quality']
    assert observed['stream']['profile'] == initial['stream']['profile']
    assert observed['stream']['start'] == 12  # Proposal is not a playback acknowledgement.
    assert app.state.transcoder.started == 0
    claim(client, held['session'], takeover=True)
    assert client.post(check, json={**lease, 'context': bt}).status_code == 409


def test_conversion_cache_coalesces_cancels_and_never_adopts_partial(tmp_path, monkeypatch):
    import core.transcode as module
    source = tmp_path / 'source.wav'
    source.write_bytes(b'original')
    profile = {'codec': 'mp3', 'kbps': 192, 'sample_rate': 44100, 'channels': 2}
    script = 'import sys,time;sys.stdout.buffer.write(b"a"*65536);sys.stdout.flush();time.sleep(.5);sys.stdout.buffer.write(b"b"*65536)'
    monkeypatch.setattr(module, 'command', lambda *args: [sys.executable, '-c', script])
    settings = Settings('sqlite://', 'x' * 32, ffmpeg=sys.executable, transcode_cache_dir=str(tmp_path / 'cache'), transcode_max_jobs=1)

    async def run():
        engine = Transcoder(settings)
        a = await engine.acquire(source, 'a' * 64, profile, 0)
        b = await engine.acquire(source, 'a' * 64, profile, 0)
        assert a is b and a.readers == 2
        with pytest.raises(HTTPException) as error:
            await engine.acquire(source, 'a' * 64, profile, 2)
        assert error.value.status_code == 429
        while not a.size:
            await engine.wait(a)
        assert not a.complete  # Bytes are available before the producer exits.
        await engine.release(a)
        assert not b.failed
        await b.task
        assert b.complete and b.path.read_bytes() == b'a' * 65536 + b'b' * 65536
        await engine.release(b)
        cached = await engine.acquire(source, 'a' * 64, profile, 0)
        assert cached.complete and engine.started == 1
        await engine.release(cached)
        cancel = await engine.acquire(source, 'a' * 64, profile, 10)
        while not cancel.size:
            await engine.wait(cancel)
        await engine.release(cancel)
        assert cancel.failed and not cancel.path.exists() and not cancel.path.with_suffix('.ready').exists()
        assert cache_key('a' * 64, profile, 0) != cache_key('a' * 64, {**profile, 'kbps': 320}, 0)
        await engine.close()
    asyncio.run(run())


def test_conversion_http_cache_ranges_and_revoked_source_authority(environment, tmp_path, monkeypatch):
    import core.transcode as module
    client, app, state, held, profile_id, ctx, lease, endpoint = configured(environment)
    app.state.transcoder.directory = tmp_path / 'cache'
    app.state.transcoder.binary = sys.executable
    monkeypatch.setattr(module, 'command', lambda *args: [sys.executable, '-c',
        'import sys,time;sys.stdout.buffer.write(b"a"*65536);sys.stdout.flush();time.sleep(.1);sys.stdout.buffer.write(b"b"*1024)'])
    ticket = client.post(endpoint, json={**lease, 'context': ctx}).json()
    first = client.get(ticket['url'])
    assert first.status_code == 200 and first.content == b'a' * 65536 + b'b' * 1024
    assert first.headers['content-type'] == 'audio/mpeg'
    cached = client.get(ticket['url'], headers={'Range': 'bytes=2-9'})
    assert cached.status_code == 206 and cached.content == b'a' * 8
    assert app.state.transcoder.started == 1
    with app.state.factory() as db:
        row = db.get(FileAsset, state['current']['asset_id'])
        row.status = 'missing'
        db.commit()
    assert client.get(ticket['url']).status_code == 409


def test_encoder_failure_returns_error_without_falling_back_to_original(environment, tmp_path, monkeypatch):
    import core.transcode as module
    client, app, state, held, profile, ctx, lease, endpoint = configured(environment)
    app.state.transcoder.directory = tmp_path / 'cache'
    app.state.transcoder.binary = sys.executable
    monkeypatch.setattr(module, 'command', lambda *args: [sys.executable, '-c', 'raise SystemExit(1)'])
    ticket = client.post(endpoint, json={**lease, 'context': ctx}).json()
    failure = client.get(ticket['url'])
    assert failure.status_code == 502
    assert not list((tmp_path / 'cache').glob('*.ready'))
