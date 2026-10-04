"""Small metadata requests, isolated by registered source and remote revision."""
import time
from collections import OrderedDict
from threading import RLock

from fastapi import HTTPException

from .artwork import image_type, resize_artwork
from .models import RemoteAsset, RemoteSource


class RemoteArtwork:
    def __init__(self, sources, renderer=None):
        self.sources = sources
        self.cache = OrderedDict()
        self.bytes = 0
        self.lock = RLock()
        self.renderer = renderer or resize_artwork

    def get(self, asset, db, size):
        import httpx
        remote = db.get(RemoteAsset, asset.id)
        source = db.get(RemoteSource, remote.source_id)
        # Check source permission/state even if the image is already cached.
        provider = self.sources.adapter(source)
        if not remote.cover_id:
            return None
        key = (source.library_id, source.generation, remote.cover_id, size)
        with self.lock:
            cached = self.cache.get(key) if size else None
            if cached and cached[0] > time.monotonic():
                self.cache.move_to_end(key)
                return cached[1]
        data = bytearray()
        deadline = time.monotonic() + 20
        byte_limit = (8 if size else 32) * 1024 * 1024
        try:
            parameters = {'id': remote.cover_id}
            if size:
                parameters['size'] = size
            with httpx.Client(timeout=httpx.Timeout(10, connect=5), follow_redirects=False, transport=provider.transport) as client:
                with client.stream('POST', provider.url + '/rest/getCoverArt.view',
                        data=provider._parameters(parameters),
                        headers={'Accept-Encoding': 'identity'}) as response:
                    response.raise_for_status()
                    for chunk in response.iter_bytes():
                        if len(data) + len(chunk) > byte_limit:
                            if not size:
                                raise HTTPException(413, '원본 사진은 32MiB까지 지원합니다.', headers={'Cache-Control': 'private, no-store'})
                            raise ValueError()
                        if time.monotonic() > deadline:
                            raise ValueError()
                        data.extend(chunk)
            if not image_type(data):
                raise ValueError()
            art = (bytes(data), image_type(data))
            if size:
                art = self.renderer(art, size)
            if art is None:
                raise ValueError()
        except (httpx.HTTPError, ValueError, OSError, RuntimeError):
            raise HTTPException(502, '원격 앨범 커버를 불러오지 못했습니다.') from None
        if not size:
            return art
        with self.lock:
            previous = self.cache.pop(key, None)
            if previous:
                self.bytes -= len(previous[1][0])
            self.cache[key] = (time.monotonic() + 300, art)
            self.bytes += len(art[0])
            while self.bytes > 8 * 1024 * 1024 or len(self.cache) > 256:
                _, (_, evicted) = self.cache.popitem(last=False)
                self.bytes -= len(evicted[0])
        return art


def lyrics(sources, asset, db):
    remote = db.get(RemoteAsset, asset.id)
    provider = sources.adapter(db.get(RemoteSource, remote.source_id))
    response = provider.call('getLyricsBySongId', {'id': remote.external_id}, deadline=time.monotonic()+20)
    rows = response.get('lyricsList', {}).get('structuredLyrics', [])
    result = {'source': None, 'synced': False, 'lines': [], 'text': ''}
    if not isinstance(rows, list):
        return result
    for row in rows:
        if not isinstance(row, dict) or not isinstance(row.get('line'), list):
            continue
        lines, texts, length = [], [], 0
        synced = row.get('synced') is True
        offset = row.get('offset', 0)
        if type(offset) is not int:
            offset = 0
        for line in row['line'][:5000]:
            if not isinstance(line, dict) or not isinstance(line.get('value'), str):
                continue
            value = line['value'][:min(8192, 262144-length)]
            length += len(value) + 1
            texts.append(value)
            start = line.get('start')
            if synced and type(start) is int and start >= 0:
                lines.append({'time': max(0, (start+offset)/1000), 'text': value})
            if length >= 262144:
                break
        if texts:
            return {'source': 'opensubsonic', 'synced': bool(lines),
                    'lines': sorted(lines, key=lambda item: item['time']), 'text': '\n'.join(texts)}
    return result
