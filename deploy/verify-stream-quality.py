"""Exercise real source/FFmpeg bytes in an isolated user session, then remove that user."""
import argparse
import asyncio
import hashlib
import json
import subprocess
import tempfile
import time
import wave
import random
from pathlib import Path
from uuid import uuid4

import httpx
from sqlalchemy import delete, select

from core.api import create_app
from core.media import resolve_asset
from core.models import ApiToken, FileAsset, ListenEvent, PlaybackCommandReceipt, PlaybackSession, StreamPreference, database
from core.settings import Settings
from core.transcode import Transcoder, command as transcode_command


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--in-process', action='store_true')
    parser.add_argument('--report', required=True)
    args = parser.parse_args()
    settings = Settings.from_env()
    engine, factory = database(settings.database_url)
    if args.in_process:
        from fastapi.testclient import TestClient
        app = create_app(settings)
        client = TestClient(app)  # Do not run lifespan/recover on the live database.
    else:
        client = httpx.Client(base_url='http://127.0.0.1:8780', timeout=60)
    user = 'verify_quality_' + uuid4().hex
    headers = {'Authorization': 'Bearer ' + settings.admin_token}
    def call(method, path, body=None):
        result = client.request(method, '/api' + path, headers=headers, json=body)
        assert result.status_code < 300, (path, result.status_code)
        return result.json()
    try:
        with factory() as db:
            rows = db.scalars(select(FileAsset).where(FileAsset.status == 'available')).all()
            song = next(row for row in rows if row.tags.get('codec') == 'FLAC' and 60 < (row.tags.get('duration') or 0) < 360
                        and int(row.size) * 8 / row.tags['duration'] > 400000)
            asset_id, library_id, revision = song.id, song.library_id, song.content_hash
            duration, size = song.tags['duration'], int(song.size)
            source = resolve_asset(song, db)
        token = call('POST', '/tokens', {'user_id': user, 'library_ids': [library_id]})
        headers = {'Authorization': 'Bearer ' + token['token']}
        state = call('PUT', '/playback/current')
        sid = state['id']
        prefix = f'/playback/sessions/{sid}'
        state = call('POST', prefix + '/commands', {'command_id': str(uuid4()), 'expected_version': state['version'],
            'action': 'replace', 'source': {'asset_ids': [asset_id]}, 'play_when_ready': False})['session']
        profile = str(uuid4())
        def claim():
            nonlocal state
            result = call('POST', prefix + '/output/claim', {'command_id': str(uuid4()), 'expected_version': state['version'],
                'client_id': profile, 'label': '변환 검증', 'takeover': True})
            state = result['session']
            return {'generation': state['output']['generation'], 'lease_token': result['lease_token']}
        lease = claim()
        pref = call('GET', '/stream-settings/' + profile)
        ctx = {'profile_id': profile, 'network': 'metered', 'route': 'bluetooth', 'route_verified': True, 'device_name': '검증 출력', 'max_sample_rate': 48000}
        ctx.update(platform='linux', os_sample_rate=48000, os_encoding='S24LE', os_channels=2,
                   os_format_source='검증용 PipeWire 정보', bluetooth_codec='test-codec',
                   bluetooth_status='검증용 보고 · 실제 링크 미측정')
        results = []
        with tempfile.TemporaryDirectory(prefix='music-quality-') as folder:
            folder = Path(folder)
            for mode, kbps, offset in [('auto', 192, 0), ('custom', 320, 21), ('original', 0, 0)]:
                pref = call('PUT', '/stream-settings/' + profile, {'expected_version': pref['version'],
                    'preferences': {**pref['preferences'], 'mode': mode, 'custom_kbps': kbps or 320}})
                lease = claim()
                ticket = call('POST', prefix + '/output/ticket', {**lease, 'context': ctx, 'start': offset})
                proposal = call('POST', prefix + '/output/quality', {**lease, 'context': {**ctx, 'device_name': '변경된 표시 이름'}})
                assert proposal['stream']['profile'] == ticket['stream']['profile']
                active = call('GET', prefix)['output']['quality']['stream']
                assert active['start'] == ticket['stream']['start'] and active['profile'] == ticket['stream']['profile']
                observed = call('GET', prefix)['output']['quality']['context']
                assert observed['os_sample_rate'] == 48000 and observed['bluetooth_codec'] == 'test-codec'
                started = time.perf_counter()
                response = client.get(ticket['url'], headers=headers)
                elapsed = time.perf_counter() - started
                assert response.status_code == 200
                out = folder / (mode + ('.mp3' if kbps else '.flac'))
                out.write_bytes(response.content)
                if not kbps:
                    assert hashlib.sha256(response.content).hexdigest() == revision
                    assert ticket['stream']['profile'] is None
                else:
                    assert ticket['cache_current'] is None
                    assert ticket['stream']['profile']['kbps'] == kbps
                    assert len(response.content) < size
                probe = json.loads(subprocess.check_output(['ffprobe', '-v', 'error', '-show_streams', '-show_format', '-of', 'json', str(out)]))
                audio = next(s for s in probe['streams'] if s['codec_type'] == 'audio')
                actual_duration = float(probe['format']['duration'])
                assert abs(actual_duration - (duration - offset)) < .3
                if kbps:
                    assert audio['codec_name'] == 'mp3' and int(audio['bit_rate']) == kbps * 1000
                    assert int(audio['sample_rate']) <= 48000
                partial = client.get(ticket['url'], headers={**headers, 'Range': 'bytes=13-312'})
                assert partial.status_code == 206 and partial.content == response.content[13:313]
                results.append({'mode': mode, 'kbps': kbps, 'bytes': len(response.content), 'source_bytes': size,
                    'seconds': round(elapsed, 3), 'duration': actual_duration, 'offset': offset,
                    'range_exact': True, 'sample_rate': int(audio['sample_rate']), 'codec': audio['codec_name']})
            # A real FFmpeg process must expose data before completion, coalesce
            # concurrent readers, and stop when the final reader disconnects.
            async def lifecycle():
                settings.transcode_cache_dir = str(folder / 'lifecycle')
                worker = Transcoder(settings)
                profile = {'codec': 'mp3', 'kbps': 192, 'sample_rate': 44100, 'channels': 2}
                began = time.perf_counter()
                one = await worker.acquire(source, revision, profile, 0)
                two = await worker.acquire(source, revision, profile, 0)
                assert one is two
                while not one.size and not one.failed:
                    await worker.wait(one)
                first_ms = round((time.perf_counter() - began) * 1000, 1)
                assert not one.failed and not one.complete
                await worker.release(one)
                assert not two.failed
                await worker.release(two)
                assert not worker.jobs and not two.path.exists()
                await worker.close()
                return {'first_bytes_ms': first_ms, 'coalesced': True, 'cancelled_and_partial_removed': True}
            live = asyncio.run(lifecycle())
            async def cold_start():
                settings.transcode_cache_dir = str(folder / 'cold-start')
                worker = Transcoder(settings)
                profile = {'codec': 'mp3', 'kbps': 192, 'sample_rate': 44100, 'channels': 2}
                began = time.perf_counter()
                job = await worker.acquire(source, revision, profile, 0)
                first = buffered = None
                try:
                    while not job.complete and not job.failed:
                        elapsed = time.perf_counter() - began
                        if job.size and first is None: first = elapsed
                        if job.size >= 192000 / 8 * 3 and buffered is None: buffered = elapsed
                        await worker.wait(job)
                    elapsed = time.perf_counter() - began
                    assert job.complete and not job.failed and buffered is not None
                    assert elapsed < duration, 'Conversion cannot keep up with real time'
                    return {'first_bytes_ms': round(first*1000, 1), 'three_seconds_buffer_ms': round(buffered*1000, 1),
                            'source_seconds': duration, 'conversion_seconds': round(elapsed, 3),
                            'realtime_multiple': round(duration/elapsed, 1), 'bytes': job.size}
                finally:
                    await worker.release(job)
                    await worker.close()
            cold = asyncio.run(cold_start())
            # A generated 24-bit source checks that the FLAC path preserves PCM
            # precision, and that rate-only limiting does not invoke a lossy codec.
            pcm = random.Random(492).randbytes(96000 * 2 * 3)
            wav = folder / 'precision.wav'
            with wave.open(str(wav), 'wb') as output:
                output.setnchannels(2); output.setsampwidth(3); output.setframerate(96000); output.writeframes(pcm)
            for sample_rate in (96000, 48000):
                profile = {'codec': 'flac', 'sample_rate': sample_rate, 'bit_depth': 24}
                flac = folder / f'precision-{sample_rate}.flac'
                flac.write_bytes(subprocess.check_output(transcode_command(settings.ffmpeg, wav, profile, 0)))
                info = json.loads(subprocess.check_output(['ffprobe', '-v', 'error', '-show_streams', '-of', 'json', str(flac)]))['streams'][0]
                assert info['codec_name'] == 'flac' and int(info['sample_rate']) == sample_rate and int(info['bits_per_raw_sample']) == 24
                decoded = subprocess.check_output(['ffmpeg', '-v', 'error', '-i', str(flac), '-f', 's24le', '-acodec', 'pcm_s24le', 'pipe:1'])
                assert len(decoded) == sample_rate * 2 * 3
                if sample_rate == 96000:
                    assert decoded == pcm
        result = {'in_process': args.in_process, 'transfers': results, 'lifecycle': live, 'cold_start': cold,
                  'quality_negotiation_preserves_stream': True,
                  'original_sha256_exact': True, 'pcm_24bit_flac_exact': True, 'resampled_flac_24bit_48k': True,
                  'native_context_roundtrip': True, 'owner_session_modified': False}
    finally:
        with factory() as db:
            sessions = select(PlaybackSession.id).where(PlaybackSession.owner_id == user)
            db.execute(delete(PlaybackCommandReceipt).where(PlaybackCommandReceipt.session_id.in_(sessions)))
            db.execute(delete(PlaybackSession).where(PlaybackSession.owner_id == user))
            db.execute(delete(ListenEvent).where(ListenEvent.user_id == user))
            db.execute(delete(StreamPreference).where(StreamPreference.owner_id == user))
            db.execute(delete(ApiToken).where(ApiToken.user_id == user))
            db.commit()
        client.close()
        engine.dispose()
        if args.in_process:
            app.state.engine.dispose()
    Path(args.report).write_text(json.dumps(result, indent=2) + '\n', encoding='utf-8')
    print(json.dumps(result))


if __name__ == '__main__':
    main()
