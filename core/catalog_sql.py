"""Permission-scoped IDs, SQL rules, count/order/limit before hydration."""
from datetime import datetime, timedelta, timezone
from sqlalchemy import select, func, case, cast, Float, DateTime, and_, or_, not_, literal
from .models import FileAsset, ReleaseTrack, Library, CatalogIndex, CatalogUserTags, CoreUserState, ProviderUserState, ListenEvent
from .rules import FIELDS, normalize
from . import artists


def rule_fields(rule):
    if not rule:
        return set()
    return {rule.field} if rule.kind == 'condition' else set().union(*(rule_fields(c) for c in rule.children))


class CatalogSQL:
    def __init__(self, db, user_id, scope, query, *, releases=None):
        self.db, self.user = db, user_id
        self.scope = scope
        self.pg = db.bind.dialect.name == 'postgresql'
        self.statement = select(FileAsset.id).join(ReleaseTrack).join(Library, FileAsset.library_id == Library.id)
        self.statement = self.statement.where(FileAsset.library_id.in_(scope))
        if not query.asset_ids and not getattr(query,'include_duplicates',False):
            self.statement = self.statement.where(FileAsset.catalog_duplicate.is_(False))
        if query.asset_ids:
            self.statement = self.statement.where(FileAsset.id.in_(query.asset_ids))
        if query.release_id:
            from .album_groups import canonical_release
            self.statement = self.statement.where(ReleaseTrack.release_id == canonical_release(db,query.release_id))
        if releases is not None:
            self.statement = self.statement.where(ReleaseTrack.release_id.in_(releases))
        if query.artist_id or query.artist_name:
            self.statement = self.statement.where(FileAsset.id.in_(artists.artist_assets(query.artist_id, query.artist_name)))
        if query.query:
            from .models import TrackArtist
            self.statement = self.statement.where(FileAsset.search_text.contains(normalize(query.query), autoescape=True) |
                FileAsset.id.in_(select(TrackArtist.asset_id).where(TrackArtist.name_key.contains(normalize(query.query), autoescape=True))))
        if not query.include_unavailable:
            self.statement = self.statement.where(FileAsset.status == 'available', Library.status.not_in(['unavailable', 'not_scanned']))
        # Freeze the candidate scope BEFORE statistics/rule joins. Restrict the
        # aggregate input, not just the rows left after an expensive GROUP BY.
        # Rules remain outside: pushing only one branch of an OR is incorrect.
        self.candidates = self.statement
        self.fields = rule_fields(query.rule)
        # Count filters need their joins; a sort-only join is added after count.
        self.joined = set()
        if query.rule:
            condition = self.condition(query.rule)
            self.statement = self.statement.where(condition)

    def join(self, name):
        if name in self.joined:
            return
        self.joined.add(name)
        if name == 'index':
            self.statement = self.statement.join(CatalogIndex, CatalogIndex.asset_id == FileAsset.id)
        elif name == 'tags':
            self.statement = self.statement.outerjoin(CatalogUserTags,
                (CatalogUserTags.recording_id == ReleaseTrack.recording_id) & (CatalogUserTags.user_id == self.user))
        elif name == 'core':
            self.statement = self.statement.outerjoin(CoreUserState,
                (CoreUserState.recording_id == ReleaseTrack.recording_id) & (CoreUserState.user_id == self.user))
        elif name == 'history':
            self.history = select(ListenEvent.recording_id.label('recording'), func.count().label('count'),
                func.max(ListenEvent.played_at).label('last')).where(ListenEvent.user_id == self.user,
                    ListenEvent.recording_id.in_(self.candidates.with_only_columns(ReleaseTrack.recording_id)
                        .correlate(None))).group_by(ListenEvent.recording_id).subquery()
            self.statement = self.statement.outerjoin(self.history, self.history.c.recording == ReleaseTrack.recording_id)
        elif name == 'source':
            v = ProviderUserState.values
            service = case((ProviderUserState.instance.startswith('musicbee:', autoescape=True), 'musicbee'), else_='navidrome')
            counts = func.coalesce(v['imported_play_count'].as_integer(), v['navidrome_play_count'].as_integer(), 0)
            counts = case((counts < 0, 0), else_=counts)
            last = func.coalesce(v['imported_last_played'].as_string(), v['navidrome_last_played'].as_string())
            per_service = select(ProviderUserState.asset_id.label('asset'), service.label('service'),
                func.max(counts).label('count'), func.max(last).label('last'),
                func.max(case((v['favorite'].as_boolean().is_(True), 1), (self.present(v, 'favorite'), 0), else_=None)).label('favorite'),
                func.max(v['rating'].as_float()).label('rating')).where(ProviderUserState.user_id == self.user,
                    ProviderUserState.asset_id.in_(self.candidates.correlate(None)))
            per_service = per_service.group_by(ProviderUserState.asset_id, service).subquery()
            self.source = select(per_service.c.asset, func.sum(per_service.c.count).label('imported_play_count'),
                func.max(per_service.c.last).label('imported_last_played'),
                func.max(per_service.c.favorite).label('favorite'), func.max(per_service.c.rating).label('rating'),
                *[func.max(case((per_service.c.service == svc, col), else_=None)).label(svc + '_' + field)
                  for svc in ('musicbee', 'navidrome') for field, col in [('play_count', per_service.c.count), ('last_played', per_service.c.last)]]
                ).group_by(per_service.c.asset).subquery()
            self.statement = self.statement.outerjoin(self.source, self.source.c.asset == FileAsset.id)

    def present(self, values, field):
        if self.pg:
            from sqlalchemy.dialects.postgresql import JSONB
            return cast(values, JSONB).has_key(field)  # noqa: W601
        return func.json_type(values, '$.' + field).is_not(None)

    def value(self, field):
        if field == 'added_at':
            return FileAsset.added_at
        if field in ('play_count', 'last_played', 'total_play_count', 'total_last_played'):
            self.join('history')
            own = func.coalesce(self.history.c.count, 0) if field.endswith('play_count') else self.history.c.last
            if field.startswith('total_'):
                self.join('source')
                imported = self.source.c.imported_play_count if field.endswith('play_count') else self.source.c.imported_last_played
                if field.endswith('play_count'):
                    return own + func.coalesce(imported, 0)
                return case((own.is_(None), imported), (imported.is_(None), own), (own >= imported, own), else_=imported)
            return own
        if field.startswith(('imported_', 'musicbee_', 'navidrome_')):
            self.join('source')
            return self.source.c[field]
        if field in ('rating', 'favorite'):
            self.join('core'); self.join('source')
            own = CoreUserState.values[field].as_float() if field == 'rating' else CoreUserState.values[field].as_boolean()
            imported = self.source.c[field] if field == 'rating' else cast(self.source.c[field], Float) == 1
            original = FileAsset.tags[field].as_float() if field == 'rating' else FileAsset.tags[field].as_boolean()
            return case((self.present(CoreUserState.values, field), own), else_=func.coalesce(imported, original))
        return FileAsset.tags[field].as_float()

    def condition(self, rule):
        if rule.kind != 'condition':
            conditions = [self.condition(c) for c in rule.children]
            return not_(conditions[0]) if rule.kind == 'not' else and_(*conditions) if rule.kind == 'all' else or_(*conditions)
        field, op, expected = rule.field, rule.op, rule.value
        if field.startswith('user.') or FIELDS[field] == 'text':
            custom = field.startswith('user.')
            self.join('tags' if custom else 'index')
            values = CatalogUserTags.texts if custom else CatalogIndex.texts
            key = field[5:] if custom else field
            if self.pg:
                from sqlalchemy.dialects.postgresql import JSONB
                array = cast(values, JSONB)[key]
                items = func.jsonb_array_elements_text(array).table_valued('value').alias()
                absent = or_(array.is_(None), array == cast(literal('[]'), JSONB))
            else:
                array = func.json_extract(values, '$.' + key)
                items = func.json_each(array).table_valued('value').alias()
                absent = or_(array.is_(None), func.json_array_length(array) == 0)
            if op in ('exists', 'missing'):
                return absent if op == 'missing' else not_(absent)
            expected = normalize(expected)
            match = items.c.value.contains(expected, autoescape=True) if op in ('contains', 'not_contains') else items.c.value == expected
            matched = select(literal(1)).select_from(items).where(match).correlate(CatalogIndex if not custom else CatalogUserTags).exists()
            return case((absent, None), else_=not_(matched) if op in ('ne', 'not_contains') else matched)
        value = self.value(field)
        if op in ('exists', 'missing'):
            return value.is_(None) if op == 'missing' else value.is_not(None)
        if FIELDS[field] == 'date':
            cutoff = datetime.now(timezone.utc) - timedelta(days=expected)
            left = cast(value, DateTime(timezone=True)) if self.pg else func.julianday(value)
            right = cutoff if self.pg else func.julianday(cutoff.isoformat())
            return left < right if op == 'older_than_days' else left > right
        return {'eq': lambda: value == expected, 'ne': lambda: value != expected,
            'gt': lambda: value > expected, 'gte': lambda: value >= expected,
            'lt': lambda: value < expected, 'lte': lambda: value <= expected}[op]()

    def ordered(self, query):
        if query.sort_by in ('title', 'artist', 'album'):
            self.join('index')
            value = getattr(CatalogIndex, query.sort_by)
        else:
            value = self.value(query.sort_by)
        # Preserve Python's (missing, value, id) ordering, including reverse ties.
        order = lambda x: x.desc() if query.descending else x.asc()
        return self.statement.order_by(order(case((value.is_(None), 1), else_=0)), order(value), order(FileAsset.id))

    def selection_storage(self, query):
        sizes = self.ordered(query).with_only_columns(FileAsset.size, maintain_column_froms=True).limit(query.selection_limit)
        known_bytes = selected = unknown = 0
        for size in self.db.scalars(sizes):
            selected += 1
            value = int(size) if size and size.isascii() and size.isdecimal() else 0
            if value > 0:
                known_bytes += value
            else:
                unknown += 1
        return {'selected_count': selected, 'known_bytes': str(known_bytes), 'unknown_count': unknown}

    def page(self, query, all_items=False, max_items=None):
        count = self.db.scalar(select(func.count()).select_from(self.statement.subquery()))
        if not count:
            return 0, []
        statement = self.ordered(query)
        if not all_items:
            statement = statement.offset(query.offset).limit(query.limit)
        elif max_items is not None:
            statement = statement.limit(max_items)
        return count, list(self.db.scalars(statement))


def catalog_page(db, user, scope, query, all_items=False, max_items=None):
    planner = CatalogSQL(db, user, scope, query)
    return planner.page(query, all_items, max_items)
