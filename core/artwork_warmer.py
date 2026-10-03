"""Precache committed albums, following Navidrome's scanner/cache-warmer flow.

See docs/reference-review.ko.md for the upstream revision and source paths.
This worker only reads local libraries; it never rescans or changes music files.
"""
from collections import OrderedDict
from concurrent.futures import ThreadPoolExecutor
from threading import Event, Lock, Thread
from time import monotonic

from sqlalchemy import select, func, case
from sqlalchemy.orm import load_only

from .media import resolve_asset
from .models import FileAsset, Library, RemoteSource, ReleaseTrack


class ArtworkWarmer:
    def __init__(self, factory, cache, enabled=True, workers=2):
        self.factory, self.cache, self.enabled = factory, cache, enabled
        self.workers = min(2, workers)
        self.pending = OrderedDict()
        self.lock, self.wake, self.stopping = Lock(), Event(), Event()
        self.worker = None
        self.completed = self.failed = 0
        self.active = False
        self.foreground_until = 0.0

    def foreground(self):
        # Defer NAS reads while a person is browsing. Never cache permission or
        # mount checks; only scheduling changes. Two in-flight jobs may finish.
        with self.lock:
            self.foreground_until = monotonic() + 2.0

    def _wait_for_idle(self):
        while not self.stopping.is_set():
            with self.lock:
                remaining = self.foreground_until - monotonic()
            if remaining <= 0:
                return True
            self.stopping.wait(remaining)
        return False

    def submit(self, library_id=None):
        if not self.enabled or self.stopping.is_set():
            return
        with self.lock:
            # None is one startup recovery job, not one job per existing track.
            if len(self.pending) < 256 or library_id in self.pending:
                self.pending[library_id] = None
        self.wake.set()

    def start(self):
        if self.enabled:
            self.worker = Thread(target=self._work, name='music-artwork-precache', daemon=True)
            self.worker.start()
            self.submit()

    def stop(self):
        self.stopping.set()
        self.wake.set()
        if self.worker:
            self.worker.join(timeout=2)

    def status(self):
        with self.lock:
            return dict(enabled=self.enabled, active=self.active, pending_libraries=len(self.pending),
                        completed=self.completed, failed=self.failed, workers=self.workers)

    def _warm_asset(self, asset_id):
        if self.stopping.is_set():
            return
        try:
            with self.factory() as db:
                row = db.execute(select(FileAsset, Library, FileAsset.tags['has_embedded_art'].as_boolean()).join(Library)
                    .options(load_only(FileAsset.id, FileAsset.library_id, FileAsset.relative_path,
                                       FileAsset.status, FileAsset.content_hash))
                    .where(FileAsset.id == asset_id)).first()
                if row is None:
                    return
                asset, _library, embedded = row
                # Same mount, symlink and availability checks as an API request.
                path = resolve_asset(asset, db)
                self.cache.warm(path, 384, embedded=embedded is True,
                               revision=asset.content_hash)
            with self.lock:
                self.completed += 1
        except Exception:
            # NAS/image errors must not fail a committed catalog or leak paths.
            with self.lock:
                self.failed += 1

    def warm_library(self, library_id=None):
        with self.factory() as db:
            query = select(Library.id).outerjoin(RemoteSource, RemoteSource.library_id == Library.id).where(
                RemoteSource.library_id.is_(None), Library.status.not_in(['unavailable', 'not_scanned']))
            if library_id is not None:
                query = query.where(Library.id == library_id)
            libraries = list(db.scalars(query))
            # Only the cover ID and newest date are needed, not every album's
            # metadata, credits, genres and retained-size projection.
            covers = select(func.coalesce(func.min(case((FileAsset.tags['has_embedded_art'].as_boolean().is_(True), FileAsset.id), else_=None)),
                func.min(FileAsset.id))).join(ReleaseTrack).where(FileAsset.library_id.in_(libraries), FileAsset.status == 'available', FileAsset.catalog_duplicate.is_(False))
            ids = list(db.scalars(covers.group_by(ReleaseTrack.release_id).order_by(func.max(FileAsset.added_at).desc())))
        # Newest albums first. Use the same cover selection as the actual grid.
        with ThreadPoolExecutor(max_workers=self.workers, thread_name_prefix='music-artwork') as pool:
            for offset in range(0, len(ids), self.workers):
                if not self._wait_for_idle():
                    break
                list(pool.map(self._warm_asset, ids[offset:offset + self.workers]))

    def _work(self):
        while not self.stopping.is_set():
            self.wake.wait()
            self.wake.clear()
            while not self.stopping.is_set():
                with self.lock:
                    if not self.pending:
                        self.active = False
                        break
                    library_id, _ = self.pending.popitem(last=False)
                    self.active = True
                try:
                    self.warm_library(library_id)
                except Exception:
                    with self.lock:
                        self.failed += 1


class ForegroundArtworkPriority:
    """ASGI pass-through: does not buffer audio or event streams."""
    def __init__(self, app, warmer):
        self.app, self.warmer = app, warmer

    async def __call__(self, scope, receive, send):
        path = scope.get('path', '')
        if scope['type'] == 'http' and (
            path.startswith(('/api/browse/', '/api/catalog/', '/rest/')) or
            path.startswith('/api/assets/') and path.endswith('/artwork')
        ):
            self.warmer.foreground()
        await self.app(scope, receive, send)
