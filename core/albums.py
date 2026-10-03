"""Bounded album projections. Authorization is resolved before every lookup.

The scanner commits a library revision together with its catalog. Manual artist
edits increment ArtistIndex.version. Both are checked in SQL on every request;
we do not cache tokens, permissions, or user-specific preferences here.
"""
from collections import OrderedDict
import json
from threading import RLock
from time import monotonic
import hashlib
import sys

from sqlalchemy import select, func, case, exists, cast, BigInteger, Integer
from sqlalchemy.orm import aliased
from .models import FileAsset, ReleaseTrack, Library, ArtistIndex, Artist, TrackArtist, CoreUserState, ProviderUserState, AlbumUserState
from . import artists
from .rules import normalize


def retained_size(value):
    """Count reachable projection objects once, without serializing a copy.

    This bounds retained Python objects, not allocator/native process memory.
    Counting shared objects in separate cache entries again is conservative.
    """
    seen = set()
    def visit(item):
        identity = id(item)
        if identity in seen:
            return 0
        seen.add(identity)
        result = sys.getsizeof(item)
        if isinstance(item, dict):
            result += sum(visit(k) + visit(v) for k,v in item.items())
        elif isinstance(item, (list, tuple, set, frozenset)):
            result += sum(visit(v) for v in item)
        return result
    return visit(value)


class AlbumCatalog:
    def __init__(self, max_bytes=16 * 1024 * 1024, max_entries=8):
        self.cache = OrderedDict()
        self.lock = RLock()
        self.bytes = 0
        self.max_bytes = max_bytes
        self.max_entries = max_entries

    def browse(self, db, permitted, query, offset, limit, sort, artist=None, artist_id=None,
               seed='', genre=None, year=None, library_id=None, format=None, favorite=None, min_rating=None, user_id=None, descending=None,
               *, include_disc_summary=True):
        if artist_id:artist_id=artists.canonical_id(db,artist_id)
        permitted = tuple(sorted(permitted))
        libraries = tuple(tuple(row) for row in db.execute(select(Library.id, Library.last_scan, Library.status, Library.catalog_revision)
                          .where(Library.id.in_(permitted)).order_by(Library.id)))
        # Scalar aggregates never deserialize the track tags or artist credits.
        key = libraries
        with self.lock:
            # A changed library revision replaces the old projection for this
            # permission scope, instead of retaining up to eight generations.
            scope = tuple(row[0] for row in libraries)
            for previous in list(self.cache):
                if previous != key and tuple(row[0] for row in previous) == scope:
                    self.bytes -= self.cache.pop(previous)[2]
            entry = self.cache.get(key)
            if entry is None:
                members = {}
                items = self.build(db, permitted, members)
                size = retained_size((key, items, members))
                if entry:
                    self.bytes -= self.cache.pop(key)[2]
                entry = (monotonic(), items, size, members)
                if size <= self.max_bytes:
                    self.cache[key] = entry
                    self.bytes += size
                    while self.bytes > self.max_bytes or len(self.cache) > self.max_entries:
                        self.bytes -= self.cache.popitem(last=False)[1][2]
            elif key in self.cache:
                self.cache.move_to_end(key)
            result = entry[1]
        if artist_id or artist:
            releases = entry[3].get(('id', str(artist_id)) if artist_id else ('name', normalize(artist.strip())), set())
            result = [g for g in result if g['id'] in releases]
        needle = normalize(query)
        if needle:
            result = [g for g in result if needle in normalize(' '.join([g['title'], *g['artists'], *g['genres']]))]
        if genre:
            result = [g for g in result if any(normalize(v)==normalize(genre) for v in g['genres'])]
        if year is not None:
            result = [g for g in result if str(g['year'])==str(year)]
        if library_id:
            result = [g for g in result if str(library_id) in g['library_ids']]
        if format:
            result = [g for g in result if format.upper() in g['formats']]
        # Only ranking/filtering needs all per-user aggregates. Ordinary pages
        # hydrate preferences for their own album IDs, never whole file objects.
        ranked = sort in ('play_count', 'rating', 'favorite') or favorite is not None or min_rating is not None
        stats = self.user_stats(db, permitted, user_id, [g['id'] for g in result], all_releases=len(result)==len(entry[1])) if user_id and ranked else {}
        if favorite is not None:
            result = [g for g in result if stats.get(g['id'], {}).get('favorite', False) == favorite]
        if min_rating is not None:
            result = [g for g in result if stats.get(g['id'], {}).get('rating', 0) >= min_rating]
        def ordering(g):
            if sort == 'random': return hashlib.sha256(f"{seed}:{g['id']}".encode()).digest()
            value = ' '.join(g['artists']) if sort == 'artist' else stats.get(g['id'], {}).get(sort, 0) if sort in ('play_count','rating','favorite') else g.get(sort)
            return (value is None, normalize(value) if sort in ('title','artist') else value or 0, g['id'])
        result = sorted(result, key=ordering, reverse=sort == 'added' if descending is None else descending)
        page = result[offset:offset + limit]
        if user_id and not ranked: stats = self.user_stats(db, permitted, user_id, [g['id'] for g in page])
        discs = self.disc_summaries(db, permitted, [g['id'] for g in page]) if include_disc_summary else {}
        return {'total': len(result), 'items': [{**g, **stats.get(g['id'], {}), **discs.get(g['id'], {})} for g in page]}

    @staticmethod
    def disc_summaries(db, permitted, releases):
        """One scalar query for this page; never load track objects or tag blobs.

        Release identity is authoritative. A matching title or a lone disc 2 tag
        does not create a second disc or combine separate album editions.
        """
        if not releases: return {}
        tagged = cast(FileAsset.tags['disc_number'].as_integer(), Integer)
        number = case((tagged > 0, tagged), else_=1)
        statement = select(ReleaseTrack.release_id, number.label('disc'), func.count(),
            func.min(FileAsset.id),
            func.min(case((FileAsset.tags['has_embedded_art'].as_boolean().is_(True), FileAsset.id), else_=None)))
        statement = statement.join(FileAsset).join(Library, FileAsset.library_id==Library.id).where(
            ReleaseTrack.release_id.in_(releases), FileAsset.library_id.in_(permitted),
            FileAsset.status=='available', FileAsset.catalog_duplicate.is_(False),
            Library.status.notin_(['unavailable', 'not_scanned'])).group_by(ReleaseTrack.release_id, number)
        groups = {}
        for rid, disc, count, first, art in db.execute(statement):
            groups.setdefault(rid, []).append(dict(number=int(disc), label=f'CD {disc}', count=count, cover_id=art or first))
        return {rid:dict(disc_count=len(values), discs=sorted(values, key=lambda d:d['number']))
                for rid,values in groups.items() if len(values)>1}

    @staticmethod
    def user_stats(db, permitted, user_id, releases, *, all_releases=False):
        if not releases: return {}
        from types import SimpleNamespace
        from .catalog_sql import CatalogSQL
        query = SimpleNamespace(asset_ids=[],release_id=None,artist_id=None,artist_name=None,query='',include_unavailable=False,rule=None,include_duplicates=True)
        planner = CatalogSQL(db,user_id,permitted,query,releases=None if all_releases else releases)
        count, favorite, rating = planner.value('total_play_count'), planner.value('favorite'), planner.value('rating')
        # Repeated encodings of one recording must not multiply listening counts.
        tracks = planner.statement.with_only_columns(ReleaseTrack.release_id.label('release'), ReleaseTrack.recording_id.label('recording'),
            func.max(count).label('plays'), func.max(case((favorite.is_(True),1),else_=0)).label('favorite'),
            func.max(rating).label('rating')).group_by(ReleaseTrack.release_id,ReleaseTrack.recording_id).subquery()
        result = {rid:dict(play_count=int(plays or 0),favorite=bool(fav),rating=float(stars or 0),preference_version=0)
            for rid,plays,fav,stars in db.execute(select(tracks.c.release,func.sum(tracks.c.plays),func.max(tracks.c.favorite),func.max(tracks.c.rating)).group_by(tracks.c.release))}
        for rid,values,version in db.execute(select(AlbumUserState.release_id,AlbumUserState.values,AlbumUserState.version)
                .where(AlbumUserState.user_id==user_id,AlbumUserState.release_id.in_(releases))):
            result.setdefault(rid,dict(play_count=0,favorite=False,rating=0)).update(**values,preference_version=version)
        return result

    def facets(self, db, permitted):
        albums = self.browse(db, permitted, '', 0, 1000000, 'title', include_disc_summary=False)['items']
        refs = db.execute(select(Artist.id, Artist.name).join(TrackArtist).join(FileAsset)
            .where(FileAsset.library_id.in_(permitted), FileAsset.status=='available').distinct().order_by(Artist.name, Artist.id))
        return {'artists':[{'id':a,'name':n} for a,n in refs],
                'genres':sorted({v for a in albums for v in a['genres']},key=normalize),
                'years':sorted({int(a['year']) for a in albums if str(a['year']).isdigit()},reverse=True),
                'formats':sorted({v for a in albums for v in a['formats']}),
                'libraries':[{'id':l.id,'name':l.name} for l in db.scalars(select(Library).where(Library.id.in_(permitted)).order_by(Library.name))]}

    @staticmethod
    def build(db, permitted, members=None):
        scope = (FileAsset.library_id.in_(permitted), FileAsset.status == 'available', FileAsset.catalog_duplicate.is_(False),
                 Library.status.notin_(['unavailable', 'not_scanned']))
        # Aggregate track counts/duration/revisions in the DB. Fetch one compact
        # representative per album, rather than thousands of complete tag JSONs.
        aggregate = select(ReleaseTrack.release_id.label('release'), func.min(FileAsset.id).label('first'),
            func.min(case((FileAsset.tags['has_embedded_art'].as_boolean().is_(True), FileAsset.id), else_=None)).label('art'),
            func.count().label('count'), func.sum(FileAsset.tags['duration'].as_float()).label('duration'),
            func.max(FileAsset.added_at).label('added'),func.sum(cast(FileAsset.size,BigInteger)).label('size_bytes')).join(FileAsset).join(Library, FileAsset.library_id==Library.id)
        aggregate = aggregate.where(*scope).group_by(ReleaseTrack.release_id).subquery()
        rows=db.execute(select(aggregate, FileAsset.tags['album'].as_string(),FileAsset.tags['year'].as_integer(),FileAsset.library_id)
            .join(FileAsset, FileAsset.id==aggregate.c.first))
        groups = {}
        for release, first, art, count, duration, added, size_bytes, title, year, library in rows:
            groups[release]=dict(id=release,title=title or '알 수 없는 앨범',artists=set(),genres=set(),year=year,
                count=count,duration=duration or 0,size_bytes=size_bytes or 0,cover_id=art or first,has_art=bool(art),added=added,
                artist_refs={},library_ids={library},formats=set())
        # Genres/formats only, distinct in SQL; no complete file tags or raw
        # artist credits enter Python during cache construction.
        values=select(ReleaseTrack.release_id,FileAsset.tags['genre'].as_string(),FileAsset.tags['codec'].as_string())
        values=values.join(FileAsset).join(Library,FileAsset.library_id==Library.id).where(*scope).distinct()
        for rid,genre,codec in db.execute(values):
            if genre:
                decoded=json.loads(genre) if isinstance(genre,str) and genre.startswith('[') else [genre]
                groups[rid]['genres'].update(decoded)
            if codec:groups[rid]['formats'].add(codec.upper())
        album_credit=aliased(TrackArtist)
        has_album=exists(select(1).where(album_credit.asset_id==FileAsset.id,album_credit.role=='album'))
        display_credit=(TrackArtist.role=='album')|(~has_album&TrackArtist.role.in_(['primary','featured']))
        credits=select(ReleaseTrack.release_id,TrackArtist.artist_id,TrackArtist.credited_name,
            TrackArtist.name_key,display_credit).join(FileAsset,
            TrackArtist.asset_id==FileAsset.id).join(ReleaseTrack,FileAsset.release_track_id==ReleaseTrack.id)
        credits=credits.join(Library,FileAsset.library_id==Library.id).where(*scope,TrackArtist.role.in_(artists.ROLES)).distinct()
        for rid,aid,name,name_key,display in db.execute(credits):
            if members is not None:
                members.setdefault(('id',aid),set()).add(rid)
                members.setdefault(('name',name_key),set()).add(rid)
            if display:
                groups[rid]['artists'].add(name);groups[rid]['artist_refs'][aid]=name
        for g in groups.values():
            g['artists'] = sorted(g['artists'], key=normalize)
            g['genres'] = sorted(g['genres'], key=normalize)
            g['artist_refs'] = [dict(id=aid, name=name) for aid, name in g['artist_refs'].items()]
            g['library_ids'] = sorted(g['library_ids'])
            g['formats'] = sorted(g['formats'])
        return list(groups.values())
