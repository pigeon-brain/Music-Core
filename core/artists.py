"""Artist identities and ordered credits, derived without writing music files.

Structured tags and unambiguous credit separators define people. Ambiguous
punctuation requires an explicit user split; MusicBrainz IDs align one-to-one.
"""
import hashlib
import copy
import json
import re
from collections import defaultdict
from uuid import UUID, uuid5, NAMESPACE_URL

from fastapi import HTTPException
from sqlalchemy import select, delete, update, func
from .models import Artist, ArtistIndex, ArtistRedirect, TrackArtist, FileAsset, ReleaseTrack, Library
from .rules import normalize

ROLES = ('primary', 'featured', 'album', 'composer', 'lyricist', 'remixer', 'conductor')
PERFORMERS = ('primary', 'featured', 'remixer')
VERSION = 5

_BRACKETS = dict(zip('([｛（［{「『【〈《', ')]｝）］}」』】〉》'))
_EXPLICIT = re.compile(r'[;；]\s+|、\s*|\s+(?:feat\.?|ft\.?|featuring)\s+', re.I)
_AMBIGUOUS = re.compile(r'\s*[&＆]\s*|[,，;；]\s*|\s+with\s+', re.I)
_DERIVED_CREDIT_SOURCES = ('split_tag', 'identified_name')
_PRIMARY_TAGS = (('artists', 'TXXX:ARTISTS', '----:com.apple.iTunes:ARTISTS'), ('artist', 'TPE1', '©ART'))
_ALBUM_TAGS = (('albumartists', 'TXXX:ALBUMARTISTS', '----:com.apple.iTunes:ALBUMARTISTS'), ('albumartist', 'album artist', 'TPE2', 'aART'))
_COMPOSER_TAGS = ('composer', 'TCOM', '©wrt')


def _id_tags(field, title):
    return ('musicbrainz_' + field, 'TXXX:MusicBrainz ' + title + ' Id',
            '----:com.apple.iTunes:MusicBrainz ' + title + ' Id')


_SLOT_TAGS = frozenset(map(normalize, (*_PRIMARY_TAGS[0], *_PRIMARY_TAGS[1], *_ALBUM_TAGS[0], *_ALBUM_TAGS[1],
                                      *_COMPOSER_TAGS, *_id_tags('artistid', 'Artist'),
                                      *_id_tags('albumartistid', 'Album Artist'), *_id_tags('composerid', 'Composer'))))


def _outside_parts(name, separator):
    """Keep nested credit annotations intact; malformed brackets stay literal."""
    stack, cuts, offset = [], [], 0
    while offset < len(name):
        char = name[offset]
        if char in _BRACKETS:
            stack.append(_BRACKETS[char])
        elif char in _BRACKETS.values():
            if not stack or stack.pop() != char:
                return [name]
        elif not stack:
            match = separator.match(name, offset)
            if match:
                cuts.append((offset, match.end()))
                offset = match.end()
                continue
        offset += 1
    if stack:
        return [name]
    values, start = [], 0
    for begin, end in cuts:
        values.append(name[start:begin].strip()); start = end
    values.append(name[start:].strip())
    return values if all(values) else [name]


def collaboration_parts(name, known):
    """Split ambiguous punctuation only when every member already exists.

    Explicit structured names/MBIDs are protected before calling this function.
    Parenthetical credits are kept together, including punctuation inside CVs.
    """
    explicit = split_name(name)
    if len(explicit) > 1:
        return explicit
    candidates = _outside_parts(name, _AMBIGUOUS)
    return candidates if len(candidates)>1 and all(normalize(n) in known for n in candidates) else [name]


def resolution_context(db, exclude_asset_id=None):
    known, identified, literal = set(), defaultdict(set), set()
    statement=select(TrackArtist.credited_name,TrackArtist.source,Artist.musicbrainz_id).join(Artist,TrackArtist.artist_id==Artist.id).distinct()
    if exclude_asset_id:statement=statement.where(TrackArtist.asset_id!=exclude_asset_id)
    rows=db.execute(statement)
    for name,source,ident in rows:
        # A derived credit cannot supply independent evidence for itself.
        if source in _DERIVED_CREDIT_SOURCES:
            continue
        key=normalize(name)
        if source in ('artists_tag','manual') or ident:literal.add(key)
        if ident:identified[key].add(ident)
        if not _AMBIGUOUS.search(name) or key in literal:known.add(key)
    return known, {k:next(iter(v)) for k,v in identified.items() if len(v)==1}, literal


def split_name(name):
    # Require space after semicolon: STEINS;GATE is a real unsplit name.
    return _outside_parts(name, _EXPLICIT)


def strings(value):
    return [slot for slot in _slots(value) if slot]


def _slots(value):
    return [v.strip() if isinstance(v, str) else '' for v in (value if isinstance(value, (list, tuple)) else [value])]


def mbid(value):
    try:
        return str(UUID(value.strip()))
    except (ValueError, AttributeError):
        return None


def identity(name, musicbrainz_id=None):
    return str(uuid5(NAMESPACE_URL, 'music-core:artist:' +
                    ('mbid:' + musicbrainz_id if musicbrainz_id else 'name:' + normalize(name.strip()))))


def parse(tags, raw):
    lookup = {}
    for key, value in raw.items():
        key = normalize(key)
        slots = _slots(value)
        previous = lookup.get(key)
        if previous is not None and previous != slots and strings(previous) == strings(slots):
            slots = strings(slots) + ['']
        lookup[key] = slots

    def get(*keys):
        for key in keys:
            values = lookup.get(normalize(key), [])
            if any(values):
                return values
        return []
    def names(field, multi, single):
        values = get(*multi)
        return (values, 'artists_tag') if values else (get(*single) or strings(tags.get(field)), 'artist_tag')

    def ids(field, title):
        return next((values for key in _id_tags(field, title) if (values := lookup.get(normalize(key)))), [])

    specs = [
        ('primary', *names('artist', *_PRIMARY_TAGS), ids('artistid', 'Artist')),
        ('album', *names('album_artist', *_ALBUM_TAGS), ids('albumartistid', 'Album Artist')),
        ('featured', get('featuredartist', 'featured artist', 'guestartist', 'TXXX:FEATUREDARTIST'), 'featured_tag', []),
        ('composer', get(*_COMPOSER_TAGS) or strings(tags.get('composer')), 'composer_tag', ids('composerid', 'Composer')),
    ]
    credits, issues = [], []
    for role, values, source, identifiers in specs:
        has_name_gap = '' in values
        values = [value for value in values if value]
        aligned = not has_name_gap and len(values) == len(identifiers) and all(mbid(v) for v in identifiers)
        # Explicit multi-value tags and a valid single MBID identify a literal
        # name. Never destroy these boundaries with punctuation heuristics.
        if source != 'artists_tag' and not (aligned and identifiers):
            values = [part for value in values for part in split_name(value)]
        aligned = not has_name_gap and len(values) == len(identifiers) and all(mbid(v) for v in identifiers)
        if identifiers and not aligned:
            issues.append(role + ':mbid_mismatch')
        for position, name in enumerate(values):
            credits.append(dict(name=name, role=role, position=position,
                                musicbrainz_id=mbid(identifiers[position]) if aligned else None, source=source))
    identified = defaultdict(set)
    for c in credits:
        if c['musicbrainz_id']: identified[normalize(c['name'])].add(c['musicbrainz_id'])
    for c in credits:
        same_name = identified[normalize(c['name'])]
        if c['musicbrainz_id'] is None and len(same_name) == 1 and c['role'] + ':mbid_mismatch' not in issues:
            c['musicbrainz_id'] = next(iter(same_name))
    return credits, issues


def _insert(db, model, values):
    known = db.info.setdefault('artist_ids', set())
    if values['id'] in known:
        return
    if db.bind.dialect.name == 'postgresql':
        from sqlalchemy.dialects.postgresql import insert
    else:
        from sqlalchemy.dialects.sqlite import insert
    db.execute(insert(model).values(**values).on_conflict_do_nothing())
    known.add(values['id'])


def project(credits, tags, issues):
    result = {'artist_credits': credits, 'artist_credit_issues': issues,
              'artist_display': strings(tags.get('artist')), 'album_artist_display': strings(tags.get('album_artist'))}
    for key, roles in [('artist', ('primary', 'featured')), ('album_artist', ('album',)), ('composer', ('composer',))]:
        selected = {}
        for c in credits:
            if c['role'] in roles: selected.setdefault(c['id'], c['name'])
        result[key] = list(selected.values())
        result[key + '_ids'] = list(selected)
    return result


def index_asset(db, asset, *, override_change=False, override=None, expected=None, raw_override=None, resolution=None, force=False, evidence_change=False, evidence=None):
    raw = asset.raw_tags if raw_override is None else raw_override
    old = db.get(ArtistIndex, asset.id)
    saved_evidence=evidence if evidence_change else (old.file_credits or {}).get('evidence') if old else None
    metadata_hash=hashlib.sha256(json.dumps([asset.tags,raw],sort_keys=True,ensure_ascii=False).encode()).hexdigest()
    if saved_evidence and saved_evidence.get('source_hash')!=metadata_hash:saved_evidence=None
    source = [VERSION, asset.tags, raw, saved_evidence]
    if any(normalize(key) in _SLOT_TAGS and '' in _slots(value) for key, value in raw.items()):
        source.append('artist-credit-slots-v1')
    source_hash = hashlib.sha256(json.dumps(source, sort_keys=True, ensure_ascii=False).encode()).hexdigest()
    if not force and not override_change and not evidence_change and old and old.source_hash == source_hash:
        return old
    chosen = override if override_change else old.override if old else None
    if override_change and old:
        source_hash = old.source_hash
        file_credits = copy.deepcopy(old.file_credits)
        credits, issues = file_credits['credits'], file_credits['issues']
    else:
        credits, issues = parse(asset.tags, raw)
        file_credits = copy.deepcopy({'credits': credits, 'issues': issues})
    if saved_evidence:file_credits['evidence']=copy.deepcopy(saved_evidence)
    else:file_credits.pop('evidence',None)
    if chosen is not None:
        positions = defaultdict(int)
        credits = []
        for value in chosen:
            role = value['role']
            credits.append({**value, 'position': positions[role], 'source': 'manual'})
            positions[role] += 1
        issues = []
    elif saved_evidence:
        # Keep the original file credits separately. A confirmed recording's
        # entity array replaces only the roles explicitly supplied by evidence.
        external=copy.deepcopy(saved_evidence['credits'])
        roles={c['role'] for c in external}
        credits=[c for c in credits if c['role'] not in roles]+external
        positions=defaultdict(int)
        for c in credits:
            c['position']=positions[c['role']];positions[c['role']]+=1
    elif resolution:
        known,identified,literal=resolution
        resolved=[];positions=defaultdict(int)
        for c in credits:
            protected=c['musicbrainz_id'] or c['source']=='artists_tag' or normalize(c['name']) in literal
            parts=[c['name']] if protected else collaboration_parts(c['name'],known)
            for name in parts:
                ident = c['musicbrainz_id']
                if ident is None and c['role'] + ':mbid_mismatch' not in issues:
                    ident = identified.get(normalize(name))
                source='split_tag' if len(parts)>1 else c['source']
                if ident and not c['musicbrainz_id']:source='identified_name'
                resolved.append({**c,'name':name,'musicbrainz_id':ident,'source':source,'position':positions[c['role']]})
                positions[c['role']]+=1
        credits=resolved
    for credit in credits:
        credit['id'] = identity(credit['name'], credit['musicbrainz_id'])
    values = project(credits, asset.tags, issues)
    if saved_evidence:values['artist_evidence']=copy.deepcopy(saved_evidence['evidence'])
    if (force or evidence_change) and old and old.values==values and old.file_credits==file_credits:return old
    if old:
        if override_change and old.override == chosen:
            return old  # A lost save response may be retried without a second write.
        version = old.version if expected is None else expected
        changed = db.execute(update(ArtistIndex).where(ArtistIndex.asset_id == asset.id, ArtistIndex.version == version)
                             .values(source_hash=source_hash, values=values, file_credits=file_credits, override=chosen, version=version + 1))
        if changed.rowcount != 1:
            raise HTTPException(409, '아티스트 정보가 변경됐습니다. 다시 열어 주세요.')
    else:
        if expected not in (None, 0):
            raise HTTPException(409, '아티스트 정보가 변경됐습니다. 다시 열어 주세요.')
        db.add(ArtistIndex(asset_id=asset.id, source_hash=source_hash, values=values, file_credits=file_credits, override=chosen, version=1))
        db.flush()
    db.execute(delete(TrackArtist).where(TrackArtist.asset_id == asset.id))
    for c in credits:
        _insert(db, Artist, dict(id=c['id'], name=c['name'], name_key=normalize(c['name']), musicbrainz_id=c['musicbrainz_id']))
        db.add(TrackArtist(asset_id=asset.id, release_track_id=asset.release_track_id, artist_id=c['id'],
                           role=c['role'], position=c['position'], credited_name=c['name'],
                           name_key=normalize(c['name']), source=c['source']))
    db.flush()
    if old:
        db.expire(old)
        # Manual credit changes use an optimistic bulk UPDATE, outside ORM hooks.
        from .catalog_index import refresh_assets
        refresh_assets(db, [asset.id])
    if override_change:
        from .queue_revision import catalog_changed
        catalog_changed(db)
    return db.get(ArtistIndex, asset.id)


def backfill(factory):
    """Only absent index rows. Scanner handles later source revisions."""
    with factory() as db:
        ids = list(db.scalars(select(FileAsset.id).outerjoin(ArtistIndex).where(ArtistIndex.asset_id.is_(None))))
    for start in range(0, len(ids), 200):
        with factory() as db:
            for asset in db.scalars(select(FileAsset).where(FileAsset.id.in_(ids[start:start + 200]))):
                index_asset(db, asset)
            db.commit()
    return len(ids)


def refresh_split_candidates(factory):
    """Upgrade only affected file-derived credits, without a music rescan."""
    changed = 0
    with factory() as db:
        ids = list(db.scalars(select(TrackArtist.asset_id).where(
            TrackArtist.credited_name.contains('; ') | TrackArtist.name_key.contains(' feat') |
            TrackArtist.name_key.contains(' ft.') | TrackArtist.name_key.contains(' featuring') |
            TrackArtist.credited_name.contains('、') | TrackArtist.name_key.contains('; ') |
            TrackArtist.credited_name.contains('(') | TrackArtist.credited_name.contains('（')).distinct()))
    for start in range(0, len(ids), 100):
        with factory() as db:
            for asset in db.scalars(select(FileAsset).where(FileAsset.id.in_(ids[start:start+100]))):
                old = db.get(ArtistIndex, asset.id)
                before = old.values if old else None
                row = index_asset(db, asset)
                changed += row.values != before
            db.commit()
    if changed:
        from .queue_revision import catalog_changed
        with factory() as db:
            catalog_changed(db)
            db.commit()
    with factory() as db:
        changed += reconcile(db)
        db.commit()
    return changed


def reconcile(db):
    """Rebuild only affected derived rows, preserving files and manual credits."""
    known,identified,literal=resolution_context(db)
    candidates=set()
    redirects={}
    for aid,name,source,artist_id,ident in db.execute(select(TrackArtist.asset_id,TrackArtist.credited_name,
            TrackArtist.source,TrackArtist.artist_id,Artist.musicbrainz_id).join(Artist,TrackArtist.artist_id==Artist.id)):
        key=normalize(name)
        # Re-read the original compound spelling even if its split components
        # still have the same names or inferred MBIDs.
        if source in _DERIVED_CREDIT_SOURCES or (ident is None and key in identified):
            candidates.add(aid)
        elif not ident and source!='artists_tag' and key not in literal and len(collaboration_parts(name,known))>1:
            candidates.add(aid)
    manual_ids=set(db.scalars(select(TrackArtist.artist_id).where(TrackArtist.source=='manual')))
    for artist_id,name,key in db.execute(select(Artist.id,Artist.name,Artist.name_key).where(Artist.musicbrainz_id.is_(None))):
        if key in identified and artist_id not in manual_ids:redirects[artist_id]=identity(name,identified[key])
    # Preserve old one-person links; ambiguity on a later scan removes inference.
    changed=0
    candidates=sorted(candidates)
    for start in range(0,len(candidates),100):
        ids=candidates[start:start+100]
        assets=db.scalars(select(FileAsset).join(ArtistIndex).where(FileAsset.id.in_(ids)))
        for asset in assets:
            old=db.get(ArtistIndex,asset.id)
            if old.override is not None:continue
            version=old.version
            index_asset(db,asset,resolution=(known,identified,literal),force=True)
            issues = old.values['artist_credit_issues']
            for credit in old.values['artist_credits']:
                if credit['musicbrainz_id'] is None and credit['role'] + ':mbid_mismatch' in issues:
                    redirects.pop(credit['id'], None)
            changed+=old.version!=version
    db.flush()
    existing=dict(db.execute(select(ArtistRedirect.source_id,ArtistRedirect.target_id)).all())
    for source in existing.keys()-redirects.keys():db.execute(delete(ArtistRedirect).where(ArtistRedirect.source_id==source))
    for source,target in redirects.items():
        if existing.get(source)==target:continue
        if db.get(Artist,target):
            if source in existing:db.execute(update(ArtistRedirect).where(ArtistRedirect.source_id==source).values(target_id=target))
            else:db.add(ArtistRedirect(source_id=source,target_id=target))
    if changed:
        from .queue_revision import catalog_changed
        catalog_changed(db)
    return changed


def canonical_id(db, artist_id):
    return db.scalar(select(ArtistRedirect.target_id).where(ArtistRedirect.source_id==str(artist_id))) or str(artist_id)


def values_for(db, asset_ids):
    ids = list(dict.fromkeys(asset_ids))
    result = {}
    for start in range(0, len(ids), 500):
        for asset_id, values in db.execute(select(ArtistIndex.asset_id, ArtistIndex.values).where(ArtistIndex.asset_id.in_(ids[start:start+500]))):
            result[asset_id] = {k: v for k, v in values.items() if k in
                               ('artist', 'album_artist', 'composer', 'artist_ids', 'album_artist_ids', 'composer_ids')}
    return result


def artist_assets(artist_id=None, name=None, roles=ROLES):
    statement = select(TrackArtist.asset_id).where(TrackArtist.role.in_(roles))
    if artist_id:
        target=func.coalesce(select(ArtistRedirect.target_id).where(ArtistRedirect.source_id==str(artist_id)).scalar_subquery(),str(artist_id))
        statement = statement.where(TrackArtist.artist_id == target)
    elif name:
        statement = statement.where(TrackArtist.name_key == normalize(name.strip()))
    return statement


def browse(db, permitted, query, offset, limit):
    scope = select(TrackArtist.artist_id.label('id'), TrackArtist.credited_name.label('name'), TrackArtist.name_key.label('name_key'),
                   FileAsset.id.label('asset'), ReleaseTrack.release_id.label('album')).join(
        FileAsset, TrackArtist.asset_id == FileAsset.id).join(ReleaseTrack, FileAsset.release_track_id == ReleaseTrack.id).join(
        Library, FileAsset.library_id == Library.id).where(FileAsset.library_id.in_(permitted),
        FileAsset.status == 'available', FileAsset.catalog_duplicate.is_(False), Library.status.not_in(['unavailable', 'not_scanned']), TrackArtist.role.in_(PERFORMERS))
    if query:
        # Search credited aliases as well as the canonical name, within access scope.
        matching = scope.where(TrackArtist.name_key.contains(normalize(query), autoescape=True)).with_only_columns(TrackArtist.artist_id).correlate(None)
        scope = scope.where(TrackArtist.artist_id.in_(matching))
    scope = scope.subquery()
    groups = select(scope.c.id, func.min(scope.c.name).label('name'), func.min(scope.c.name_key).label('name_key'), func.count(func.distinct(scope.c.asset)).label('tracks'),
                    func.count(func.distinct(scope.c.album)).label('albums'), func.min(scope.c.asset).label('cover_id')).group_by(scope.c.id).subquery()
    total = db.scalar(select(func.count()).select_from(groups))
    homonym = (func.count().over(partition_by=groups.c.name) > 1).label('homonym')
    rows = db.execute(select(Artist.id, groups.c.name, Artist.musicbrainz_id, groups.c.tracks, groups.c.albums, groups.c.cover_id, homonym)
                      .join(groups, Artist.id == groups.c.id).order_by(groups.c.name_key, Artist.id).offset(offset).limit(limit))
    return {'total': total, 'items': [dict(r._mapping) for r in rows]}


class ArtistCatalog:
    """Bounded scalar list projection, shared by pages, never external lookups."""
    def __init__(self,max_bytes=4*1024*1024):
        from collections import OrderedDict
        from threading import RLock
        self.cache=OrderedDict();self.lock=RLock();self.bytes=0;self.max_bytes=max_bytes

    def browse(self,db,permitted,query,offset,limit):
        from .albums import retained_size
        key=tuple(tuple(r) for r in db.execute(select(Library.id,Library.catalog_revision,Library.status)
            .where(Library.id.in_(permitted)).order_by(Library.id)))
        with self.lock:
            for previous in tuple(self.cache):
                if previous!=key and tuple(r[0] for r in previous)==tuple(r[0] for r in key):self.bytes-=self.cache.pop(previous)[1]
            if key not in self.cache:
                page=browse(db,permitted,'',0,20001)
                rows=page['items'];size=retained_size((key,rows))
                if page['total']>20000 or size>self.max_bytes:
                    return browse(db,permitted,query,offset,limit)
                if size<=self.max_bytes:
                    self.cache[key]=(rows,size);self.bytes+=size
                    while self.bytes>self.max_bytes or len(self.cache)>4:self.bytes-=self.cache.popitem(last=False)[1][1]
            else:rows=self.cache[key][0];self.cache.move_to_end(key)
            needle=normalize(query)
            # Credited aliases remain searchable; query path uses the scoped SQL.
            if needle:return browse(db,permitted,query,offset,limit)
            return {'total':len(rows),'items':[dict(row) for row in rows[offset:offset+limit]]}
