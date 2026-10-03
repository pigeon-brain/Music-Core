"""Bounded on-demand FFmpeg streams with shared, revision-keyed completion caches.

An unfinished stream has no fabricated Content-Length. A completed stream supports
HTTP ranges. Time seeking during conversion uses a separately signed start offset.
One application worker owns this directory, as with playback output leases.
"""
import asyncio
import os
import re
import shutil
from dataclasses import dataclass, field
from pathlib import Path

from fastapi import HTTPException
from starlette.responses import FileResponse, Response, StreamingResponse

from .stream_quality import fingerprint

HEADERS = {'Cache-Control': 'private, no-store', 'Referrer-Policy': 'no-referrer', 'X-Content-Type-Options': 'nosniff'}


def cache_key(revision, profile, start):
    return fingerprint({'revision': revision, 'profile': profile, 'start': start, 'encoder': 'music-core-1'})


def command(binary, source, profile, start, input_format=None):
    from .remote_media import RemoteMedia
    piped = isinstance(source, RemoteMedia)
    args = [binary, '-nostdin', '-hide_banner', '-loglevel', 'error', '-threads', '1',
            '-protocol_whitelist', 'file,pipe']
    # A remote input is unseekable. Decode/discard up to the signed offset; do
    # not claim input seeking or put the remote account in process arguments.
    args += ['-f', source.demuxer, '-i', 'pipe:0', '-ss', str(start)] if piped else [
        '-ss', str(start), *(['-f', input_format] if input_format else []), '-i', str(source)]
    args += [
            '-map', '0:a:0', '-vn', '-sn', '-dn', '-map_metadata', '-1', '-threads', '1']
    if profile['codec'] == 'mp3':
        args += ['-c:a', 'libmp3lame', '-b:a', str(profile['kbps']) + 'k', '-ar', str(profile['sample_rate']),
                 '-ac', str(profile['channels']), '-write_xing', '0', '-id3v2_version', '0', '-f', 'mp3']
    else:
        args += ['-c:a', 'flac', '-compression_level', '3', '-ar', str(profile['sample_rate']),
                 '-sample_fmt', 's32' if profile['bit_depth'] == 24 else 's16',
                 '-bits_per_raw_sample', str(profile['bit_depth']), '-f', 'flac']
    return args + ['pipe:1']


@dataclass
class Job:
    key: str
    path: Path
    readers: int = 0
    size: int = 0
    complete: bool = False
    failed: bool = False
    task: asyncio.Task | None = None
    changed: asyncio.Event = field(default_factory=asyncio.Event)


class Transcoder:
    def __init__(self, settings):
        self.directory = Path(settings.transcode_cache_dir)
        self.limit = settings.transcode_cache_bytes
        self.parallel = settings.transcode_max_jobs
        self.binary = settings.ffmpeg
        self.jobs = {}
        self.closed = False
        self.lock = asyncio.Lock()
        self.started = 0

    def prepare_directory(self):
        self.directory.mkdir(parents=True, exist_ok=True, mode=0o700)
        if self.directory.is_symlink():
            raise OSError('Invalid cache directory')

    def trim(self):
        files = []
        total = sum(j.size for j in self.jobs.values())
        for path in self.directory.iterdir():
            if re.fullmatch(r'[a-f0-9]{64}\.source', path.name) and not path.is_symlink() and path.stem not in self.jobs:
                path.unlink(missing_ok=True)
                continue
            if not re.fullmatch(r'[a-f0-9]{64}\.audio', path.name) or path.is_symlink() or path.stem in self.jobs:
                continue
            marker = path.with_suffix('.ready')
            stat = path.stat()
            if not marker.is_file():
                path.unlink(missing_ok=True)
                continue
            files.append((stat.st_mtime, stat.st_size, path))
            total += stat.st_size
        for _, size, path in sorted(files):
            if total <= self.limit:
                break
            path.with_suffix('.ready').unlink(missing_ok=True)
            path.unlink(missing_ok=True)
            total -= size

    async def acquire(self, source, revision, profile, start):
        key = cache_key(revision, profile, start)
        async with self.lock:
            if self.closed:
                raise HTTPException(503, '음원 변환 서비스가 종료 중입니다.')
            if key in self.jobs:
                job = self.jobs[key]
                job.readers += 1
                return job
            try:
                self.prepare_directory()
                path = self.directory / (key + '.audio')
                marker = path.with_suffix('.ready')
                if path.is_symlink() or marker.is_symlink():
                    raise OSError('Invalid cache file')
                if marker.is_file() and path.is_file() and path.stat().st_size > 0 and marker.read_text(encoding='ascii') == str(path.stat().st_size):
                    job = Job(key, path, readers=1, size=path.stat().st_size, complete=True)
                    self.jobs[key] = job
                    path.touch()
                    return job
                running = sum(not j.complete and not j.failed for j in self.jobs.values())
                if running >= self.parallel:
                    raise HTTPException(429, '서버가 다른 음원을 변환 중입니다. 잠시 후 다시 재생하세요.', headers={'Retry-After': '2'})
                if not shutil.which(self.binary):
                    raise HTTPException(503, 'FFmpeg를 사용할 수 없습니다. 서버의 음원 변환 설정을 확인하세요.')
                self.trim()
                if shutil.disk_usage(self.directory).free < 128 * 1024 * 1024:
                    raise HTTPException(507, '서버의 음원 변환 공간이 부족합니다.')
                marker.unlink(missing_ok=True)
                path.unlink(missing_ok=True)
                job = Job(key, path, readers=1)
                self.jobs[key] = job
                job.task = asyncio.create_task(self.produce(job, source, profile, start))
                return job
            except OSError:
                raise HTTPException(503, '서버의 음원 변환 캐시를 사용할 수 없습니다.') from None

    async def produce(self, job, source, profile, start):
        from .remote_media import RemoteMedia
        remote = isinstance(source, RemoteMedia)
        process, feeder = None, None
        spool, input_format = None, None
        try:
            if remote and source.codec in {'M4A', 'MP4', 'APE'}:
                input_format = source.demuxer
                spool = job.path.with_suffix('.source')
                if spool.is_symlink():
                    raise OSError('Invalid temporary source')
                spool.unlink(missing_ok=True)
                async with asyncio.timeout(180):
                    await source.materialize(spool, min(self.limit, 1024 * 1024**3))
                source, remote = spool, False
            before = None if remote else source.stat()
            # stderr can contain local filenames and metadata; never forward it to clients/logs.
            process = await asyncio.create_subprocess_exec(*command(self.binary, source, profile, start, input_format),
                stdin=asyncio.subprocess.PIPE if remote else asyncio.subprocess.DEVNULL,
                stdout=asyncio.subprocess.PIPE, stderr=asyncio.subprocess.DEVNULL,
                creationflags=0x08000000 if os.name == 'nt' else 0)
            if remote:
                feeder = asyncio.create_task(source.feed(process.stdin))
            self.started += 1
            async with asyncio.timeout(600):
                with job.path.open('wb') as out:
                    while chunk := await process.stdout.read(65536):
                        if job.size + len(chunk) > min(self.limit, 512 * 1024 * 1024):
                            raise OSError('Conversion size limit')
                        if shutil.disk_usage(self.directory).free < 64 * 1024 * 1024:
                            raise OSError('Conversion storage reserve')
                        out.write(chunk)
                        out.flush()
                        job.size += len(chunk)
                        job.changed.set()
                    if await process.wait() != 0 or job.size == 0:
                        raise OSError('Conversion failed')
                if feeder:
                    await feeder
                else:
                    after = source.stat()
                    if (before.st_size, before.st_mtime_ns) != (after.st_size, after.st_mtime_ns):
                        raise OSError('Source changed')
                job.path.with_suffix('.ready').write_text(str(job.size), encoding='ascii')
                job.complete = True
        except (Exception, asyncio.CancelledError):
            job.failed = True
        finally:
            if feeder:
                if not feeder.done():
                    feeder.cancel()
                await asyncio.gather(feeder, return_exceptions=True)
            if process is not None and process.returncode is None:
                try:
                    process.kill()
                except ProcessLookupError:
                    pass
                await process.wait()
            if spool:
                spool.unlink(missing_ok=True)
            job.changed.set()

    async def release(self, job):
        async with self.lock:
            job.readers -= 1
            if job.readers:
                return
            if job.task and not job.task.done():
                job.task.cancel()
                await job.task
            self.jobs.pop(job.key, None)
            if not job.complete:
                job.path.with_suffix('.ready').unlink(missing_ok=True)
                job.path.unlink(missing_ok=True)
            try:
                self.trim()
            except OSError:
                pass

    async def close(self):
        self.closed = True
        tasks = [j.task for j in self.jobs.values() if j.task and not j.task.done()]
        for task in tasks:
            task.cancel()
        if tasks:
            await asyncio.gather(*tasks, return_exceptions=True)

    async def wait(self, job):
        job.changed.clear()
        if not job.complete and not job.failed:
            try:
                await asyncio.wait_for(job.changed.wait(), timeout=1)
            except TimeoutError:
                pass

    def response(self, source, revision, profile, start):
        engine = self

        class ConvertedResponse(Response):
            async def __call__(self, scope, receive, send):
                job = await engine.acquire(source, revision, profile, start)
                mime = 'audio/mpeg' if profile['codec'] == 'mp3' else 'audio/flac'
                try:
                    # Probe before response headers so an encoder failure is an HTTP error.
                    async def first_byte():
                        while not job.size and not job.complete and not job.failed:
                            await engine.wait(job)
                    async def disconnected():
                        while (await receive())['type'] != 'http.disconnect':
                            pass
                    ready = asyncio.create_task(first_byte())
                    gone = asyncio.create_task(disconnected())
                    try:
                        done, _ = await asyncio.wait([ready, gone], return_when=asyncio.FIRST_COMPLETED)
                        if gone in done:
                            return
                    finally:
                        for task in (ready, gone):
                            if not task.done():
                                task.cancel()
                        await asyncio.gather(ready, gone, return_exceptions=True)
                    if job.failed:
                        raise HTTPException(502, '음원 변환에 실패했습니다. 원본 형식과 서버 설정을 확인하세요.')
                    if job.complete:
                        await FileResponse(job.path, media_type=mime, headers=HEADERS)(scope, receive, send)
                    elif scope['method'] == 'HEAD':
                        await Response(headers={**HEADERS, 'Content-Type': mime, 'Accept-Ranges': 'none'})(scope, receive, send)
                    else:
                        async def chunks():
                            with job.path.open('rb') as source_file:
                                while True:
                                    if job.failed:
                                        # Abort the body: a partial cache must never masquerade as success.
                                        raise OSError('음원 변환이 중단됐습니다.')
                                    chunk = source_file.read(65536)
                                    if chunk:
                                        yield chunk
                                    elif job.complete:
                                        break
                                    else:
                                        await engine.wait(job)
                        await StreamingResponse(chunks(), media_type=mime,
                            headers={**HEADERS, 'Accept-Ranges': 'none'})(scope, receive, send)
                finally:
                    await asyncio.shield(engine.release(job))
        return ConvertedResponse()
