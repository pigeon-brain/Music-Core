"""Build derived credits. Original tables/files and playback are never mutated."""
import json
from pathlib import Path
from sqlalchemy import select, func
from core.models import Artist, ArtistIndex, TrackArtist, FileAsset, database
from core.settings import Settings
from core.artists import backfill, index_asset
from core.scanner import extract
from core.media import resolve_asset


def main():
    engine, factory = database(Settings.from_env().database_url)
    added = backfill(factory)
    repaired = 0
    with factory() as db:
        ids = list(db.scalars(select(FileAsset.id).where(FileAsset.status == 'available')))
    for asset_id in ids:
        with factory() as db:
            asset = db.get(FileAsset, asset_id)
            if Path(asset.relative_path).suffix.lower() not in ('.m4a', '.mp4'):
                index_asset(db, asset)
                db.commit()
                continue
            # Older extraction discarded MP4 freeform byte values. Re-read tags
            # only, with the normal mount and source revision checks.
            path = resolve_asset(asset, db)
            before = path.stat()
            _, raw = extract(path)
            after = path.stat()
            if (before.st_size, before.st_mtime_ns) != (after.st_size, after.st_mtime_ns):
                raise RuntimeError('Source changed during artist tag read')
            index_asset(db, asset, raw_override=raw)
            db.commit()
            repaired += 1
    with factory() as db:
        report = dict(indexed=added, mp4_tags_read=repaired,
                      artists=db.scalar(select(func.count()).select_from(Artist)),
                      credits=db.scalar(select(func.count()).select_from(TrackArtist)),
                      assets=db.scalar(select(func.count()).select_from(ArtistIndex)),
                      originals_modified=False)
    engine.dispose()
    print(json.dumps(report))


if __name__ == '__main__': main()
