"""Normalize once when metadata changes, never for every catalog request.

Navidrome's order_* columns and SQL criteria are the behavioral reference.
No GPL source is copied. SQLAlchemy keeps PostgreSQL and local SQLite aligned.
"""
from sqlalchemy import event, select, delete, update
from sqlalchemy.orm import Session
from sqlalchemy.dialects.sqlite import insert as sqlite_insert
from sqlalchemy.dialects.postgresql import insert as pg_insert
from .models import FileAsset, ArtistIndex, CatalogIndex, CatalogUserTags, UserTags, Library
from .rules import FIELDS, normalize


def normalized_texts(values, custom=False):
    return {key: [normalize(v) for v in (raw if isinstance(raw, list) else [raw])]
            for key, raw in values.items()
            if (custom or FIELDS.get(key) == 'text') and raw is not None and raw != '' and raw != []}


def upsert(db, model, rows, keys):
    if not rows:
        return
    insert = pg_insert if db.bind.dialect.name == 'postgresql' else sqlite_insert
    statement = insert(model).values(rows)
    db.execute(statement.on_conflict_do_update(index_elements=keys,
        set_={column.name: getattr(statement.excluded, column.name) for column in model.__table__.columns
              if column.name not in keys}))


def refresh_assets(db, ids):
    ids = list(dict.fromkeys(ids))
    for start in range(0, len(ids), 200):
        rows = []
        for asset_id, tags, credit in db.execute(select(FileAsset.id, FileAsset.tags, ArtistIndex.values)
                .outerjoin(ArtistIndex).where(FileAsset.id.in_(ids[start:start + 200]))):
            values = {**tags, **(credit or {})}
            rows.append(dict(asset_id=asset_id, texts=normalized_texts(values),
                **{key: None if values.get(key) is None else normalize(values.get(key) or '')
                   for key in ('title', 'artist', 'album')}))
        upsert(db, CatalogIndex, rows, ['asset_id'])
        db.execute(update(Library).where(Library.id.in_(select(FileAsset.library_id).where(FileAsset.id.in_(ids[start:start + 200]))))
            .values(catalog_revision=Library.catalog_revision + 1).execution_options(synchronize_session=False))


def backfill(factory):
    """Only missing projections, bounded batches, no per-request rebuild."""
    count = 0
    while True:
        with factory() as db:
            ids = list(db.scalars(select(FileAsset.id).outerjoin(CatalogIndex)
                .where(CatalogIndex.asset_id.is_(None)).limit(200)))
            if not ids:
                break
            refresh_assets(db, ids)
            count += len(ids)
            db.commit()
    with factory() as db:
        rows = db.execute(select(UserTags.user_id, UserTags.recording_id, UserTags.values)
            .outerjoin(CatalogUserTags, (CatalogUserTags.user_id == UserTags.user_id) &
                       (CatalogUserTags.recording_id == UserTags.recording_id))
            .where(CatalogUserTags.recording_id.is_(None))).yield_per(200)
        batch = []
        for user, recording, values in rows:
            batch.append(dict(user_id=user, recording_id=recording, texts=normalized_texts(values, True)))
            if len(batch) == 200:
                upsert(db, CatalogUserTags, batch, ['user_id', 'recording_id']); batch = []
        upsert(db, CatalogUserTags, batch, ['user_id', 'recording_id'])
        db.commit()
    return count


@event.listens_for(Session, 'before_flush')
def changed(db, *_):
    assets, tags = [], []
    for item in db.new | db.dirty:
        if isinstance(item, (FileAsset, ArtistIndex)) and (item in db.new or db.is_modified(item, include_collections=False)):
            assets.append(item)
        elif isinstance(item, UserTags):
            tags.append(item)
    db.info['_catalog_changes'] = (assets, tags, [t for t in db.deleted if isinstance(t, UserTags)],
                                  {t.library_id for t in db.deleted if isinstance(t, FileAsset)})


@event.listens_for(Session, 'after_flush_postexec')
def project(db, *_):
    assets, tags, deleted, removed_libraries = db.info.pop('_catalog_changes', ([], [], [], set()))
    refresh_assets(db, [a.id if isinstance(a, FileAsset) else a.asset_id for a in assets])
    upsert(db, CatalogUserTags, [dict(user_id=t.user_id, recording_id=t.recording_id,
        texts=normalized_texts(t.values, True)) for t in tags], ['user_id', 'recording_id'])
    for item in deleted:
        db.execute(delete(CatalogUserTags).where(CatalogUserTags.user_id == item.user_id,
            CatalogUserTags.recording_id == item.recording_id))
    if removed_libraries:
        db.execute(update(Library).where(Library.id.in_(removed_libraries)).values(catalog_revision=Library.catalog_revision+1)
            .execution_options(synchronize_session=False))
