"""Migration bridge: derive once per catalog revision, keep user state live.

The Go reader never loads a whole album catalog into its process. This producer
uses the existing, tested grouping/artist/disc contract until indexing moves to
Go. Derived rows can be deleted and rebuilt; source metadata is never changed.
"""
import hashlib
from sqlalchemy import select, delete, insert, text
from .albums import AlbumCatalog
from .models import AlbumProjectionScope, AlbumProjectionItem, Library, now
from .rules import normalize


def scope_id(permitted):
    return hashlib.sha256(('1\n' + '\n'.join(sorted(set(permitted)))).encode()).hexdigest()


def prepare(db, permitted):
    permitted = sorted(set(permitted))
    key = scope_id(permitted)
    if db.bind.dialect.name == 'postgresql':
        # The caller starts a repeatable-read transaction. An advisory lock
        # serializes publication and pruning, including concurrent workers.
        # A blocked stale snapshot may get a serialization failure; no partial
        # projection is committed and the reader can use the legacy endpoint.
        db.execute(text('SELECT pg_advisory_xact_lock(714260100)'))
    stamp = [list(row) for row in db.execute(select(Library.id, Library.last_scan, Library.status, Library.catalog_revision)
        .where(Library.id.in_(permitted)).order_by(Library.id))]
    previous = db.get(AlbumProjectionScope, key)
    if previous is not None and previous.libraries == stamp:
        return {'scope_id': key, 'rebuilt': False}
    members = {}
    items = AlbumCatalog(max_bytes=0).build(db, permitted, members)
    ids, names = {}, {}
    for (kind, value), releases in members.items():
        target = ids if kind == 'id' else names
        for rid in releases:
            target.setdefault(rid, []).append(value)
    if previous is None:
        previous = AlbumProjectionScope(id=key, libraries=stamp)
        db.add(previous)
        db.flush()
    else:
        previous.libraries = stamp
    previous.updated_at = now()
    db.execute(delete(AlbumProjectionItem).where(AlbumProjectionItem.scope_id == key))
    for start in range(0, len(items), 200):
        db.execute(insert(AlbumProjectionItem), [dict(scope_id=key, release_id=g['id'], payload=g,
            title_key=normalize(g['title']), artist_key=normalize(' '.join(g['artists'])),
            search_text=normalize(' '.join([g['title'], *g['artists'], *g['genres']])),
            genres=[normalize(v) for v in g['genres']], artist_ids=sorted(ids.get(g['id'], [])),
            artist_names=sorted(names.get(g['id'], []))) for g in items[start:start + 200]])
    db.flush()
    # Scope variants are bounded on disk, not an unbounded per-token cache.
    obsolete = list(db.scalars(select(AlbumProjectionScope.id).where(AlbumProjectionScope.id != key)
        .order_by(AlbumProjectionScope.updated_at.desc(), AlbumProjectionScope.id).offset(7)))
    if obsolete:
        db.execute(delete(AlbumProjectionScope).where(AlbumProjectionScope.id.in_(obsolete)))
    if db.bind.dialect.name == 'postgresql':
        # This table is bulk replaced, including on its first publication.
        # Waiting for auto-analyze can misestimate a full library as a handful
        # of releases and choose thousands of per-recording index probes.
        db.execute(text('ANALYZE album_projection_items'))
        db.execute(text('ANALYZE album_projection_scopes'))
    return {'scope_id': key, 'rebuilt': True, 'count': len(items)}
