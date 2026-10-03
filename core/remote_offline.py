"""Bounded, content-verified originals for Android offline downloads.

Provider metadata revisions are never presented as file checksums. A prepared
original is hashed while receiving it, atomically published, and keyed to the
registered source generation and catalog revision. Cached bytes are disposable;
the verified digest row survives eviction so a later download can re-fetch and
compare the exact same original before serving a range.
"""
import asyncio
import hashlib
import re
import secrets
import shutil
import time
from collections import Counter
from contextlib import asynccontextmanager
from pathlib import Path

from fastapi import HTTPException

from .models import FileAsset, Library, RemoteAsset, RemoteOriginal, RemoteSource
from .remote_media import RemoteMedia


# Rechecking requires downloading the whole original again. Keep the periodic
# cost bounded for large offline collections; catalog revision changes still
# invalidate immediately.
FRESH_SECONDS = 30 * 24 * 3600
HEX = re.compile(r'[0-9a-f]{64}')


class _Sink:
    def __init__(self, path: Path, limit: int):
        self.file = path.open('xb')
        self.limit = limit
        self.size = 0
        self.digest = hashlib.sha256()
        self.next_space_check = 0

    def write(self, chunk):
        self.size += len(chunk)
        if self.size > self.limit:
            raise HTTPException(413, '이 곡은 서버의 원격 오프라인 보관 한도를 초과합니다.')
        if self.size >= self.next_space_check:
            if shutil.disk_usage(self.file.name).free < 128 * 1024 * 1024:
                raise HTTPException(507, '서버의 원격 오프라인 임시 공간이 부족합니다.')
            self.next_space_check = self.size + 4 * 1024 * 1024
        self.digest.update(chunk)
        self.file.write(chunk)

    async def drain(self):
        pass

    def close(self):
        self.file.close()

    async def wait_closed(self):
        pass


class RemoteOfflineCache:
    def __init__(self, settings, factory, sources):
        self.directory = Path(settings.transcode_cache_dir) / 'remote-originals'
        self.limit = settings.remote_offline_cache_bytes
        self.factory = factory
        self.sources = sources
        self.guard = asyncio.Lock()
        self.locks = {}
        self.parallel = asyncio.Semaphore(2)
        self.leases = Counter()

    def valid(self, row, remote, source, *, fresh=True):
        if (row is None or row.source_revision != remote.revision or
                row.source_generation != source.generation or row.size <= 0 or
                not HEX.fullmatch(row.sha256) or
                fresh and row.verified_at < time.time() - FRESH_SECONDS):
            return None
        return row

    def metadata(self, asset_id, remote, source, db, *, fresh=True):
        return self.valid(db.get(RemoteOriginal, asset_id), remote, source, fresh=fresh)

    def path(self, sha256):
        if not HEX.fullmatch(sha256):
            raise ValueError('Invalid original checksum')
        return self.directory / (sha256 + '.audio')

    def available(self, row):
        path = self.path(row.sha256)
        return path.is_file() and not path.is_symlink() and path.stat().st_size == row.size

    def _directory(self):
        self.directory.mkdir(mode=0o700, parents=True, exist_ok=True)
        if self.directory.is_symlink() or not self.directory.is_dir():
            raise OSError('Invalid remote original cache')

    def trim(self, protected=()):
        protected = set(protected) | set(self.leases)
        files = []
        total = 0
        for path in self.directory.iterdir():
            if not re.fullmatch(r'[0-9a-f]{64}\.audio', path.name) or path.is_symlink() or not path.is_file():
                continue
            stat = path.stat()
            files.append((stat.st_mtime, stat.st_size, path))
            total += stat.st_size
        for _, size, path in sorted(files):
            if total <= self.limit:
                break
            if path.stem in protected:
                continue
            path.unlink(missing_ok=True)
            total -= size

    def acquire(self, sha256):
        self.leases[sha256] += 1

    async def release(self, sha256):
        self.leases[sha256] -= 1
        if self.leases[sha256] <= 0:
            del self.leases[sha256]

    @asynccontextmanager
    async def asset_lock(self, asset_id):
        async with self.guard:
            lock, users = self.locks.get(asset_id, (asyncio.Lock(), 0))
            self.locks[asset_id] = (lock, users + 1)
        try:
            async with lock:
                yield
        finally:
            async with self.guard:
                current, users = self.locks[asset_id]
                if users == 1:
                    del self.locks[asset_id]
                else:
                    self.locks[asset_id] = (current, users - 1)

    async def prepare(self, asset_id, expected=None):
        import httpx
        async with self.asset_lock(asset_id):
            with self.factory() as db:
                asset = db.get(FileAsset, asset_id)
                remote = db.get(RemoteAsset, asset_id)
                source = db.get(RemoteSource, remote.source_id) if remote else None
                library = db.get(Library, asset.library_id) if asset else None
                if (not asset or not remote or not source or not library or
                        asset.status != 'available' or library.status in {'unavailable', 'not_scanned'}):
                    raise HTTPException(409, '원격 저장소 목록을 갱신하세요.')
                provider = self.sources.adapter(source)
                row = self.metadata(asset_id, remote, source, db)
                if row and self.available(row):
                    if expected and expected != row.sha256:
                        raise HTTPException(503, '원본이 바뀌어 다운로드 목록을 다시 확인합니다.', headers={'Retry-After': '2'})
                    self.path(row.sha256).touch()
                    return row
                source_id, generation, revision = source.library_id, source.generation, remote.revision
                media = RemoteMedia(provider, remote.external_id, revision, int(asset.size), asset.tags.get('codec', ''))
            async with self.parallel:
                try:
                    self._directory()
                    if shutil.disk_usage(self.directory).free < 128 * 1024 * 1024:
                        raise HTTPException(507, '서버의 원격 오프라인 임시 공간이 부족합니다.')
                    temporary = self.directory / (asset_id + '.' + secrets.token_hex(8) + '.part')
                    sink = _Sink(temporary, self.limit)
                    try:
                        async with asyncio.timeout(180):
                            await media.feed(sink)
                        if sink.size <= 0:
                            raise HTTPException(502, '원격 음악 서버가 빈 원본을 보냈습니다.')
                        digest = sink.digest.hexdigest()
                        with self.factory() as db:
                            current = db.get(RemoteAsset, asset_id)
                            current_source = db.get(RemoteSource, source_id)
                            current_asset = db.get(FileAsset, asset_id)
                            if (not current or not current_source or not current_asset or
                                    current.revision != revision or current_source.generation != generation or
                                    not current_source.enabled or current_asset.status != 'available'):
                                raise HTTPException(409, '저장소 목록이나 연결이 변경됐습니다. 다시 갱신하세요.')
                            destination = self.path(digest)
                            if destination.is_symlink():
                                raise OSError('Invalid remote original cache entry')
                            temporary.replace(destination)
                            db.merge(RemoteOriginal(asset_id=asset_id, source_revision=revision,
                                source_generation=generation, sha256=digest, size=sink.size, verified_at=time.time()))
                            db.commit()
                            row = db.get(RemoteOriginal, asset_id)
                        self.trim(protected={digest})
                        if expected and expected != digest:
                            raise HTTPException(503, '원본이 바뀌어 다운로드 목록을 다시 확인합니다.', headers={'Retry-After': '2'})
                        return row
                    finally:
                        sink.close()
                        temporary.unlink(missing_ok=True)
                except TimeoutError:
                    raise HTTPException(504, '원격 원본 준비 시간이 초과됐습니다.') from None
                except (httpx.HTTPError, OSError):
                    raise HTTPException(502, '원격 원본을 준비하지 못했습니다. 저장소 연결을 확인하세요.') from None
