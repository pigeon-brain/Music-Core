"""One ordered, revision-checked collection contract for platform media browsers."""
import hashlib
import json
from typing import Literal
from uuid import UUID

from fastapi import Depends, HTTPException, Query
from .rules import normalize


class CollectionCatalog:
    def __init__(self, playlist_items, owned_playlist, album_items):
        self.playlist_items, self.owned_playlist, self.album_items = playlist_items, owned_playlist, album_items

    def resolve(self, db, actor, kind, collection_id):
        version = None
        if kind == 'playlist':
            item = self.owned_playlist(db, actor, collection_id)
            result = self.playlist_items(collection_id, actor, db)
            rows, name, version = result['items'], item.name, item.version
        else:
            result = self.album_items(db, actor, collection_id)
            if result['total'] > 5000:
                raise HTTPException(422, '앨범은 최대 5,000곡까지 지원합니다.')
            rows = result['items']
            if not rows:
                raise HTTPException(404, '앨범을 찾을 수 없습니다.')
            def number(value, default):
                try: return max(0, int(value))
                except (TypeError, ValueError): return default
            rows.sort(key=lambda t: (number(t['metadata'].get('disc_number'), 1) or 1,
                number(t['metadata'].get('track_number'), 0), normalize(t['metadata'].get('title') or ''), t['id']))
            name = rows[0]['metadata'].get('album') or '알 수 없는 앨범'
        # Availability is part of the revision: filtering a missing track must not shift
        # a cached browser index onto a different occurrence without a conflict.
        identity = {'kind': kind, 'id': collection_id, 'version': version,
                    'entries': [[r['id'], r['available']] for r in rows]}
        revision = hashlib.sha256(json.dumps(identity, sort_keys=True, separators=(',', ':')).encode()).hexdigest()
        available = [r for r in rows if r['available']]
        return {'kind': kind, 'id': collection_id, 'name': name, 'version': version, 'revision': revision,
                'total': len(available), 'unavailable_count': len(rows) - len(available), 'items': available}


def install_collection_routes(app, collections, auth, session):
    @app.get('/api/browse/collections/{kind}/{collection_id}')
    def collection(kind: Literal['album', 'playlist'], collection_id: UUID,
                   offset: int = Query(default=0, ge=0), limit: int = Query(default=100, ge=1, le=100),
                   expected_revision: str | None = Query(default=None, pattern='^[0-9a-f]{64}$'),
                   actor=Depends(auth), db=Depends(session)):
        result = collections.resolve(db, actor, kind, str(collection_id))
        if expected_revision is not None and expected_revision != result['revision']:
            raise HTTPException(409, '목록이 변경됐습니다. 다시 여세요.')
        return {**result, 'offset': offset, 'items': result['items'][offset:offset+limit]}
