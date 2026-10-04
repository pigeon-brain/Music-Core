"""Reusable SQL shape for album preferences; results are always read afresh.

Candidate files are selected once for the authorized album scope. Import aliases
are collapsed per service, recordings per album, then albums are aggregated.
No user values, permissions or query results are retained by the statement cache.
"""
from functools import lru_cache
from sqlalchemy import select, func, case, cast, Float, bindparam
from .models import FileAsset, ReleaseTrack, Library, CoreUserState, ProviderUserState, ListenEvent


@lru_cache(maxsize=4)
def statement(postgres, all_releases):
    user = bindparam('album_stats_user')
    scope = bindparam('album_stats_scope', expanding=True)
    candidates = select(FileAsset.id.label('asset'), ReleaseTrack.release_id.label('release'),
        ReleaseTrack.recording_id.label('recording'),
        FileAsset.tags['favorite'].as_boolean().label('favorite'),
        FileAsset.tags['rating'].as_float().label('rating')).join(ReleaseTrack).join(
            Library, FileAsset.library_id == Library.id).where(FileAsset.library_id.in_(scope),
                FileAsset.status == 'available', Library.status.notin_(['unavailable', 'not_scanned']))
    # Include alternate encodings, as the existing per-recording MAX contract
    # merges their preferences and imported history without double-counting.
    if not all_releases:
        candidates = candidates.where(ReleaseTrack.release_id.in_(bindparam('album_stats_releases', expanding=True)))
    candidates = candidates.cte('album_candidates')
    if postgres:
        candidates = candidates.prefix_with('MATERIALIZED')
    files = candidates.c
    history = select(ListenEvent.recording_id.label('recording'), func.count().label('plays')).where(
        ListenEvent.user_id == user,
        ListenEvent.recording_id.in_(select(files.recording))).group_by(ListenEvent.recording_id).subquery()
    values = ProviderUserState.values
    def present(value, field):
        if postgres:
            from sqlalchemy.dialects.postgresql import JSONB
            return cast(value, JSONB).has_key(field)  # noqa: W601
        return func.json_type(value, '$.' + field).is_not(None)
    service = case((ProviderUserState.instance.startswith('musicbee:', autoescape=True), 'musicbee'), else_='navidrome')
    count = func.coalesce(values['imported_play_count'].as_integer(), values['navidrome_play_count'].as_integer(), 0)
    by_service = select(ProviderUserState.asset_id.label('asset'), service.label('service'),
        func.max(case((count < 0, 0), else_=count)).label('plays'),
        func.max(case((values['favorite'].as_boolean().is_(True), 1), (present(values, 'favorite'), 0), else_=None)).label('favorite'),
        func.max(values['rating'].as_float()).label('rating')).where(ProviderUserState.user_id == user,
            ProviderUserState.asset_id.in_(select(files.asset))).group_by(ProviderUserState.asset_id, service).subquery()
    imported = select(by_service.c.asset, func.sum(by_service.c.plays).label('plays'),
        func.max(by_service.c.favorite).label('favorite'), func.max(by_service.c.rating).label('rating')
        ).group_by(by_service.c.asset).subquery()
    own = CoreUserState.values
    favorite = case((present(own, 'favorite'), own['favorite'].as_boolean()),
        else_=func.coalesce(cast(imported.c.favorite, Float) == 1, files.favorite))
    rating = case((present(own, 'rating'), own['rating'].as_float()),
        else_=func.coalesce(imported.c.rating, files.rating))
    records = select(files.release, files.recording,
        func.max(func.coalesce(history.c.plays, 0) + func.coalesce(imported.c.plays, 0)).label('plays'),
        func.max(case((favorite.is_(True), 1), else_=0)).label('favorite'), func.max(rating).label('rating')
        ).select_from(candidates).outerjoin(history, history.c.recording == files.recording).outerjoin(
            imported, imported.c.asset == files.asset).outerjoin(CoreUserState,
                (CoreUserState.recording_id == files.recording) & (CoreUserState.user_id == user))
    records = records.group_by(files.release, files.recording).subquery()
    return select(records.c.release, func.sum(records.c.plays), func.max(records.c.favorite),
        func.max(records.c.rating)).group_by(records.c.release)


def read(db, permitted, user_id, releases, all_releases=False):
    params = {'album_stats_user':user_id, 'album_stats_scope':list(permitted)}
    if not all_releases:
        params['album_stats_releases'] = list(releases)
    return db.execute(statement(db.bind.dialect.name == 'postgresql', all_releases), params)
