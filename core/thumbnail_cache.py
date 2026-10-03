"""Revision-keyed thumbnails on local disk; source permission checks stay at the API."""
import hashlib
import json
import os
import re
import time
from collections import OrderedDict
from concurrent.futures import Future
from functools import lru_cache
from pathlib import Path
from threading import Lock, Semaphore
from uuid import uuid4

from .artwork import embedded_art, artwork_for, resize_artwork, image_type

MISSING = object()
NAMES = {stem + suffix for stem in ('front', 'cover', 'folder') for suffix in ('.jpg', '.jpeg', '.png', '.webp')}


@lru_cache(maxsize=512)
def folder_candidates(directory, mtime_ns, inode):
    # Directory mtime invalidates additions/removals; candidate stats below also
    # catch image-content changes which do not update directory mtime.
    return tuple(p.name for p in Path(directory).iterdir() if p.name.casefold() in NAMES)


def source_key(path, size, embedded, revision):
    info = path.stat()
    key = [str(path), info.st_mtime_ns, info.st_size, size, revision, 'webp-v2-jpeg-draft']
    if embedded:
        return tuple(key + ['embedded'])
    directory = path.parent.stat()
    images = []
    for name in folder_candidates(str(path.parent), directory.st_mtime_ns, directory.st_ino):
        candidate = path.parent / name
        if candidate.is_symlink() or not candidate.is_file():
            continue
        stat = candidate.stat()
        images.append((name, stat.st_mtime_ns, stat.st_size))
    return tuple(key + [directory.st_mtime_ns, tuple(sorted(images))])


class ThumbnailCache:
    def __init__(self, directory=None, max_bytes=256 * 1024 * 1024, jobs=4, renderer=None):
        self.directory = Path(directory) if directory else None
        self.max_bytes = max_bytes
        self.lock = Lock()
        self.jobs = Semaphore(jobs)
        self.items = OrderedDict()
        self.bytes = 0
        self.pending = {}
        self.last_clean = 0
        self.disk_lock = Lock()
        self.disk_bytes = None
        self.disk_count = 0
        self.renderer = renderer or resize_artwork

    def _remember(self, key, art):
        with self.lock:
            old = self.items.pop(key, None)
            if old and old[0]:
                self.bytes -= len(old[0][0])
            self.items[key] = (art, time.monotonic() + 60 if art is None else float('inf'))
            self.bytes += len(art[0]) if art else 0
            while self.bytes > 8 * 1024 * 1024 or len(self.items) > 256:
                evicted = self.items.popitem(last=False)[1][0]
                self.bytes -= len(evicted[0]) if evicted else 0

    def _disk_path(self, key):
        digest = hashlib.sha256(json.dumps(key, ensure_ascii=False).encode()).hexdigest()
        return self.directory / (digest + ('.art' if key[3] == 0 else '.webp'))

    def _read(self, key):
        if not self.directory or self.directory.is_symlink():
            return MISSING
        try:
            path = self._disk_path(key)
            if path.is_symlink() or not path.is_file() or path.stat().st_size > 8 * 1024 * 1024:
                return MISSING
            data = path.read_bytes()
            mime = image_type(data)
            if mime is None or (key[3] != 0 and mime != 'image/webp'):
                return MISSING
            if time.time() - path.stat().st_mtime > 60:
                path.touch()
            return data, mime
        except OSError:
            return MISSING

    def _write(self, key, art):
        if not self.directory or not art or len(art[0]) > min(self.max_bytes,8*1024*1024):
            return
        # Serialize only tiny SSD writes/eviction; decoding and cache hits stay
        # independent. Recheck budget after each completed atomic write.
        with self.disk_lock:
            self._write_locked(key, art)

    def _write_locked(self, key, art):
        temp = None
        try:
            self.directory.mkdir(parents=True, exist_ok=True, mode=0o700)
            if self.directory.is_symlink():
                return
            destination = self._disk_path(key)
            previous = destination.stat().st_size if destination.is_file() else 0
            temp = self.directory / ('.' + uuid4().hex + '.tmp')
            with temp.open('xb') as output:
                output.write(art[0])
            os.replace(temp, destination)
            if self.disk_bytes is not None:
                self.disk_bytes += len(art[0]) - previous
                self.disk_count += int(previous == 0)
            clean = self.disk_bytes is None or self.disk_bytes > self.max_bytes or self.disk_count > 4096 or time.monotonic() - self.last_clean > 60
            if clean:
                self.last_clean = time.monotonic()
                files = [(p, p.stat()) for p in self.directory.iterdir() if re.fullmatch(r'[0-9a-f]{64}\.(webp|art)', p.name) and not p.is_symlink() and p.is_file()]
                total = sum(stat.st_size for _, stat in files)
                count = len(files)
                # Full originals must not evict the small grid thumbnails that
                # the warmer just prepared for every album.
                for path, stat in sorted(files, key=lambda item: (item[0].suffix != '.art', item[1].st_mtime)):
                    if total <= self.max_bytes and count <= 4096:
                        break
                    path.unlink(missing_ok=True)
                    total -= stat.st_size
                    count -= 1
                self.disk_bytes, self.disk_count = total, count
        except OSError:
            # An unavailable/full cache never makes the library unavailable.
            pass
        finally:
            if temp:
                try:
                    temp.unlink(missing_ok=True)
                except OSError:
                    pass

    def _original(self, path, key, embedded, persist=True):
        # Navidrome reader_resized.go resolves its cached original before
        # deriving another size. Share this layer between 384/960 requests.
        original_key = key[:3] + (0,) + key[4:]
        def read():
            if embedded:
                info = path.stat()
                return embedded_art(str(path), info.st_mtime_ns, info.st_size)
            return artwork_for(path)
        return self._get(original_key, read, remember=False, persist=persist)

    def _get(self, key, render, *, remember=True, persist=True):
        with self.lock:
            cached = self.items.get(key)
            if cached and cached[1] > time.monotonic():
                self.items.move_to_end(key)
                return cached[0]
            pending = self.pending.get(key)
            owner = pending is None
            if owner:
                pending = Future()
                self.pending[key] = pending
        if not owner:
            return pending.result()
        try:
            art = self._read(key)
            if art is MISSING:
                art = render()
                if persist:
                    self._write(key, art)
            if remember:
                self._remember(key, art)
            pending.set_result(art)
            return art
        except BaseException as error:
            pending.set_exception(error)
            raise
        finally:
            with self.lock:
                self.pending.pop(key, None)

    def get(self, path, size, *, embedded=False, revision='', remember=True):
        key = source_key(path, size, embedded, revision)
        def render():
            with self.jobs:
                original = self._original(path, key, embedded, persist=remember)
                return self.renderer(original, size) if size else original
        if size:
            art = self._get(key, render, remember=remember)
        else:
            with self.jobs:
                art = self._original(path, key, embedded)
                if art:
                    from io import BytesIO
                    from PIL import Image
                    import warnings
                    with warnings.catch_warnings():
                        warnings.simplefilter('ignore', Image.DecompressionBombWarning)
                        try:
                            with Image.open(BytesIO(art[0])) as image:
                                large = image.width * image.height > 20_000_000 or len(art[0]) > 8 * 1024 * 1024
                        except (OSError, ValueError, Image.DecompressionBombError):
                            large = True
                    if large:
                        # Copy/save/lightbox receives a bounded derivative for large scans.
                        art = self._get(key[:3]+(960,)+key[4:], lambda: self.renderer(art, 960), remember=remember)
        # Check even on a negative cache hit; folder art has a separate revision
        # and may be added after the scanner's embedded-art hint became stale.
        if embedded and art is None:
            art = self.get(path, size, embedded=False, revision=revision, remember=remember)
        return art

    def warm(self, path, size, *, embedded=False, revision=''):
        # Warming an existing SSD entry must not load its bytes or populate RAM.
        if not self.directory:
            return
        key = source_key(path, size, embedded, revision)
        try:
            cached = self._disk_path(key)
            if not self.directory.is_symlink() and not cached.is_symlink() and 0 < cached.stat().st_size <= 8 * 1024 * 1024:
                with cached.open('rb') as source:
                    if image_type(source.read(16)) == 'image/webp':
                        return
        except OSError:
            pass
        self.get(path, size, embedded=embedded, revision=revision, remember=False)
