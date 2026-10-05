"""Actual artists.index_asset on disposable SQLite; no provider or music files.

Artist tables have deterministic identities and no timestamps. All fixtures use
fixed synthetic asset/track/library IDs; aliases are ordered TrackArtist rows.
"""
from copy import deepcopy
import hashlib
import json
from pathlib import Path

from sqlalchemy import select

from core import artists
from core.models import Artist, ArtistIndex, FileAsset, Library, Recording, Release, ReleaseTrack, TrackArtist, database
from core.remote_scan import metadata

LIBRARY = '00000000-0000-4000-8000-000000000001'
ASSET = '00000000-0000-4000-8000-000000000002'
TRACK = '00000000-0000-4000-8000-000000000003'
RELEASE = '00000000-0000-4000-8000-000000000004'
RECORDING = '00000000-0000-4000-8000-000000000005'
MBID_A = '12345678-1234-5678-9abc-123456789abc'
MBID_B = '87654321-4321-8765-abcd-cba987654321'


def snapshot(row):
    if row is None:
        return None
    return deepcopy(dict(source_hash=row.source_hash, values=row.values,
                         file_credits=row.file_credits, override=row.override, version=row.version))


def state(db):
    people = [dict(id=p.id, name=p.name, name_key=p.name_key, musicbrainz_id=p.musicbrainz_id)
              for p in db.scalars(select(Artist).order_by(Artist.id))]
    credits = [dict(asset_id=c.asset_id, role=c.role, position=c.position, release_track_id=c.release_track_id,
                    artist_id=c.artist_id, credited_name=c.credited_name, name_key=c.name_key, source=c.source)
               for c in db.scalars(select(TrackArtist).order_by(TrackArtist.role, TrackArtist.position))]
    aliases = sorted({(c['artist_id'], c['credited_name'], c['name_key']) for c in credits})
    return dict(artists=people, track_artists=credits,
                aliases=[dict(artist_id=a, name=n, name_key=k) for a, n, k in aliases])


def add(cases, name, song=None, tags_raw=None, seed_song=None, override=None, empty_override=False,
        evidence=False, stale_hash=False, repeat=False):
    engine, factory = database('sqlite:///:memory:')
    try:
        with factory() as db:
            db.add(Library(id=LIBRARY, name='Synthetic remote', root='synthetic://fixture', root_identity='fixture'))
            db.add(Recording(id=RECORDING))
            db.flush()
            db.add(Release(id=RELEASE, library_id=LIBRARY, grouping_key='fixture', title='Synthetic album'))
            db.flush()
            db.add(ReleaseTrack(id=TRACK, release_id=RELEASE, recording_id=RECORDING))
            db.flush()
            tags, raw = deepcopy(tags_raw) if tags_raw else metadata(song)
            first_tags, first_raw = metadata(seed_song) if seed_song else (tags, raw)
            asset = FileAsset(id=ASSET, library_id=LIBRARY, release_track_id=TRACK,
                              relative_path='synthetic-song', size='0', mtime_ns='0', content_hash='',
                              status='available', tags=first_tags, raw_tags=first_raw, search_text='', added_at='synthetic')
            db.add(asset)
            db.flush()
            if seed_song or override is not None or empty_override or evidence or repeat:
                artists.index_asset(db, asset)
            if override is not None or empty_override:
                artists.index_asset(db, asset, override_change=True, override=[] if empty_override else override)
            if evidence:
                metadata_hash = hashlib.sha256(json.dumps([first_tags, first_raw], sort_keys=True, ensure_ascii=False).encode()).hexdigest()
                artists.index_asset(db, asset, evidence_change=True, evidence={
                    'source_hash': metadata_hash,
                    'evidence': {'provider': 'synthetic', 'recording_id': MBID_A, 'title': 'Synthetic evidence'},
                    'credits': [dict(name='Evidence & Literal', role='primary', position=0, musicbrainz_id=MBID_B,
                                     source='musicbrainz_evidence')],
                })
            row = db.get(ArtistIndex, ASSET)
            if stale_hash and row:
                row.source_hash = 'synthetic-stale-index-hash'
                db.flush()
            old = snapshot(row)
            before = state(db)
            asset.tags, asset.raw_tags = deepcopy(tags), deepcopy(raw)
            db.flush()
            result = artists.index_asset(db, asset)
            db.flush()
            expected = snapshot(result)
            cases.append(dict(name=name, asset_id=ASSET, library_id=LIBRARY, release_track_id=TRACK,
                              tags=tags, raw=raw, old=old, before=before, expected=expected,
                              changed=old != expected, stored=state(db)))
    finally:
        engine.dispose()


def build():
    cases = []
    def song(**fields):
        return dict(id='synthetic-song', title='Synthetic 🎵', album='Synthetic album', albumId='synthetic-album', **fields)
    add(cases, 'structured joint names and punctuation remain literal', song(artists=[
        {'name':'Simon & Garfunkel'}, {'name':'Earth, Wind & Fire'}, {'name':'STEINS;GATE'},
        {'name':'A; B feat. C'}, {'name':'Singer (CV: A、B)'}, {'name':'불완전 (이름; 다음'}],
        albumArtists=[{'name':'Album with Guests'}], starred='private', playCount=50))
    add(cases, 'MBIDs and credited aliases keep role order', song(artists=[
        {'name':'First Alias','musicBrainzId':MBID_A}, {'name':'Second Alias','musicBrainzId':MBID_A},
        {'name':'Other','musicBrainzId':'{'+MBID_B.upper()+'}'}],
        albumArtists=[{'name':'First Alias'}, {'name':'Album Alias','musicBrainzId':MBID_B}]))
    add(cases, 'normalized role identity propagation', song(artists=[{'name':'Straße','musicBrainzId':MBID_A}],
        albumArtists=[{'name':'STRASSE'}], duration=1., bitRate=192, samplingRate=44100, year=2026))
    add(cases, 'invalid identifiers reject alignment for whole role', song(artists=[
        {'name':'A','musicBrainzId':MBID_A}, {'name':'B','musicBrainzId':'invalid'}],
        albumArtists=[{'name':'A','musicBrainzId':MBID_A}]))
    add(cases, 'truncated structured names produce MBID mismatch', song(artists=[{'name':'' ,'musicBrainzId':MBID_A},
        {'name':'Literal','musicBrainzId':MBID_B}]))
    add(cases, 'empty metadata has empty arrays', song())
    add(cases, 'canonical artist name survives later alias', song(artists=[{'name':'New Alias','musicBrainzId':MBID_A}]),
        seed_song=song(artists=[{'name':'First Canonical','musicBrainzId':MBID_A}]))
    add(cases, 'manual roles survive remote metadata change', song(artists=[{'name':'Remote Changed'}]),
        seed_song=song(artists=[{'name':'Remote Original'}]), override=[
            dict(name='Manual & Proper',role='primary',musicbrainz_id=MBID_A),
            dict(name='Manual Guest',role='featured',musicbrainz_id=None),
            dict(name='Manual Composer',role='composer',musicbrainz_id=None),
            dict(name='Manual Lyricist',role='lyricist',musicbrainz_id=None)])
    add(cases, 'empty manual override survives remote metadata change', song(artist='Remote Changed'),
        seed_song=song(artist='Remote Original'), empty_override=True)
    add(cases, 'unchanged artist source hash skips storage', song(artist='Same'), repeat=True)
    add(cases, 'valid evidence survives reindex', song(artists=[{'name':'Original'}],albumArtist='Album Artist'),
        evidence=True, stale_hash=True)
    add(cases, 'changed source drops stale evidence', song(artists=[{'name':'Changed'}]),
        seed_song=song(artists=[{'name':'Original'}]), evidence=True)
    add(cases, 'manual override takes precedence over valid evidence', song(artist='Original'),
        override=[dict(name='Manual',role='primary',musicbrainz_id=None)], evidence=True, stale_hash=True)
    # Direct parse fixtures cover legacy normalized tag aliases and Python UUID
    # inputs that can also arrive in structured remote MusicBrainz IDs.
    add(cases, 'fallback splits only explicit separators outside annotations', tags_raw=(
        {'artist':['A; B feat. C、D','Singer (CV: X、Y)','STEINS;GATE','Earth, Wind & Fire'], 'album_artist':[], 'composer':[]}, {}))
    add(cases, 'unicode whitespace and malformed brackets', tags_raw=(
        {'artist':['A；\u3000B\u00a0featuring\u2003C','A FEATURİNG B','A featurıng B','Literal [A; B','Literal ) A; B','A; ']}, {}))
    add(cases, 'legacy aliases and literal MBID boundary', tags_raw=(
        {'artist':['fallback'], 'album_artist':[], 'composer':['Composer']},
        {'TPE1':['A; B'], 'TXXX:MusicBrainz Artist Id':['urn:uuid:'+MBID_A],
         'TXXX:ALBUMARTISTS':['Album; Literal'],'musicbrainz_albumartistid':[MBID_B.replace('-','')],
         'TXXX:FEATUREDARTIST':['Guest; Other'], 'TCOM':['Composer'], 'musicbrainz_composerid':['{' + MBID_A + '}']}))
    add(cases, 'Python UUID unusual hyphens and whitespace', song(artists=[
        {'name':'  Whole Name  ','musicBrainzId':'  1234-5678123456789abc123456789abc  '}]))
    add(cases, 'source hash preserves JSON scalars and separators inside strings', song(artist='Comma, Colon: Quote"',
        duration=0., year=2026, custom={'large':18446744073709551615,'tiny':1e-8,'minus_zero':-0.,'newline':'\n🎵\u2028'}))
    return cases


if __name__ == '__main__':
    cases = build()
    path = Path(__file__).resolve().parents[1] / 'scan_artist_index_fixture.json'
    path.write_text(json.dumps(cases, ensure_ascii=True, separators=(',', ':'))+'\n', encoding='utf-8')
    print(f'{len(cases)} actual Python artist index cases')
