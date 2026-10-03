"""Invalidate queue metadata in the transaction that changes the catalog."""
from sqlalchemy import update
from .models import PlaybackSession


def catalog_changed(db):
    # Catalog edits are infrequent. A global revision avoids rescanning queue JSON
    # per library and also fences concurrent transport/AutoDJ snapshots.
    db.execute(update(PlaybackSession).values(
        queue_version=PlaybackSession.queue_version + 1,
        version=PlaybackSession.version + 1).execution_options(synchronize_session=False))
