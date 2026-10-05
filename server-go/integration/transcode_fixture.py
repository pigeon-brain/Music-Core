"""Generate contracts by calling the unmodified Python transcode service.

Only synthetic bytes/profile/revision values are recorded. No DB or remote host
is accessed. Run from the repository with PYTHONPATH=.; an optional --ffmpeg
performs a real local synthetic WAV encode in addition to fixture generation.
"""
import argparse
import asyncio
import hashlib
import json
import math
import struct
import sys
import tempfile
import wave
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

import httpx
from fastapi import FastAPI, Request

from core.transcode import Transcoder, cache_key, command


def pure_cases():
    cases = []
    profiles = [
        {'codec': 'mp3', 'kbps': 64, 'sample_rate': 8000, 'channels': 1},
        {'codec': 'mp3', 'kbps': 160, 'sample_rate': 24000, 'channels': 2},
        {'codec': 'mp3', 'kbps': 192, 'sample_rate': 44100, 'channels': 2},
        {'codec': 'mp3', 'kbps': 320, 'sample_rate': 48000, 'channels': 1},
        {'codec': 'flac', 'sample_rate': 96000, 'bit_depth': 16},
        {'codec': 'flac', 'sample_rate': 192000, 'bit_depth': 24},
        {'codec': 'mp3', 'kbps': 192.0, 'sample_rate': 44100.0, 'channels': 2.0},
        {'codec': 'flac', 'sample_rate': 96000.0, 'bit_depth': 24.0},
    ]
    for i, profile in enumerate(profiles):
        for start in [0.0, -0.0, 0.125, 1e-7, 1e-4, 42.75, 1e16]:
            revision = f'합성 音楽 🎵 "\\\n-{i}'
            cases.append({'revision': revision, 'profile': profile, 'start': start,
                          'key': cache_key(revision, profile, start),
                          'command': command('synthetic-ffmpeg', '/proc/self/fd/3', profile, start)})
    return cases


async def cached_http_cases():
    # This runs the real Python producer with a real child process. Its command
    # alone is replaced so the contract does not require FFmpeg on Windows.
    body = b'a' * 65536 + b'b' * 1024
    profile = {'codec': 'mp3', 'kbps': 192, 'sample_rate': 44100, 'channels': 2}
    with tempfile.TemporaryDirectory(prefix='musiccore-go-transcode-fixture-') as folder:
        source = Path(folder) / 'synthetic.input'
        source.write_bytes(b'validated-input')
        service = Transcoder(SimpleNamespace(transcode_cache_dir=Path(folder) / 'cache',
                                             transcode_cache_bytes=16 << 20,
                                             transcode_max_jobs=2, ffmpeg=sys.executable))
        fake = lambda *_args: [sys.executable, '-c',
                               "import sys;sys.stdout.buffer.write(b'a'*65536+b'b'*1024);sys.stdout.flush()"]
        app = FastAPI()

        @app.api_route('/synthetic', methods=['GET', 'HEAD'])
        async def endpoint(request: Request):
            return service.response(source, 'synthetic-revision', profile, 0.0)

        try:
            with patch('core.transcode.command', fake):
                job = await service.acquire(source, 'synthetic-revision', profile, 0.0)
                await job.task
                assert job.complete and not job.failed
                await service.release(job)
                result = []
                transport = httpx.ASGITransport(app=app)
                async with httpx.AsyncClient(transport=transport, base_url='http://synthetic') as client:
                    for method, request_headers in [
                        ('GET', {}), ('HEAD', {}), ('GET', {'Range': 'bytes=0-7'}),
                        ('HEAD', {'Range': 'bytes=3-10'}), ('GET', {'Range': 'bytes=-10'}),
                        ('GET', {'Range': 'bytes=65536-'}), ('GET', {'Range': 'bytes=2-6,4-10'}),
                        ('GET', {'Range': 'bytes=999999-'}), ('GET', {'Range': 'invalid'}),
                        ('GET', {'Range': 'units=0-1'}), ('GET', {'Range': 'bytes=4-2'}),
                        ('GET', {'Range': 'bytes=0-3', 'If-Range': 'not-the-validator'}),
                        ('GET', {'If-None-Match': '*'})
                    ]:
                        response = await client.request(method, '/synthetic', headers=request_headers)
                        headers = {k: v for k, v in response.headers.items()
                                   if k in {'content-type', 'content-length', 'content-range', 'accept-ranges',
                                            'cache-control', 'referrer-policy', 'x-content-type-options'}}
                        result.append({'method': method, 'request_headers': request_headers,
                                       'status': response.status_code, 'headers': headers,
                                       'body_length': len(response.content),
                                       'body_sha256': hashlib.sha256(response.content).hexdigest()})
                assert service.started == 1
                return {'body_length': len(body), 'cases': result}
        finally:
            await service.close()


async def real_encode(binary):
    import mutagen
    with tempfile.TemporaryDirectory(prefix='musiccore-go-transcode-real-') as folder:
        source = Path(folder) / 'synthetic.wav'
        with wave.open(str(source), 'wb') as output:
            output.setparams((2, 2, 44100, 0, 'NONE', 'not compressed'))
            output.writeframes(b''.join(struct.pack('<hh', int(12000 * math.sin(i * 2 * math.pi * 440 / 44100)),
                                                     int(12000 * math.sin(i * 2 * math.pi * 660 / 44100)))
                                         for i in range(44100 * 2)))
        profiles = [{'codec': 'mp3', 'kbps': 192, 'sample_rate': 44100, 'channels': 2},
                    {'codec': 'flac', 'sample_rate': 22050, 'bit_depth': 16},
                    {'codec': 'flac', 'sample_rate': 48000, 'bit_depth': 24}]
        service = Transcoder(SimpleNamespace(transcode_cache_dir=Path(folder) / 'cache',
                                             transcode_cache_bytes=16 << 20,
                                             transcode_max_jobs=2, ffmpeg=binary))
        metrics = []
        try:
            for profile in profiles:
                job = await service.acquire(source, 'synthetic-revision', profile, 0.125)
                await job.task
                assert job.complete and job.size > 0
                audio = mutagen.File(job.path)
                assert audio.info.sample_rate == profile['sample_rate']
                if profile['codec'] == 'flac':
                    assert audio.info.bits_per_sample == profile['bit_depth']
                else:
                    assert audio.info.channels == profile['channels']
                metrics.append({'codec': profile['codec'], 'sample_rate': audio.info.sample_rate,
                                'encoded_bytes': job.size})
                await service.release(job)
            return metrics
        finally:
            await service.close()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--ffmpeg')
    args = parser.parse_args()
    fixture = {'pure_cases': pure_cases(), 'cached_http': asyncio.run(cached_http_cases())}
    path = Path(__file__).resolve().parents[1] / 'transcode_fixture.json'
    path.write_text(json.dumps(fixture, ensure_ascii=False, indent=2) + '\n', encoding='utf-8')
    metrics = asyncio.run(real_encode(args.ffmpeg)) if args.ffmpeg else []
    print(json.dumps({'pure_cases': len(fixture['pure_cases']),
                      'cached_http_cases': len(fixture['cached_http']['cases']), 'real_encode': metrics}))


if __name__ == '__main__':
    main()
