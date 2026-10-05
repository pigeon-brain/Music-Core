"""Actual Python queue-source results over a synthetic in-memory catalog.

The nested production catalog functions are compiled unmodified from api.py's
AST; install_playback_routes supplies its actual resolve_source closure. No
server, filesystem music access, network or PostgreSQL connection is opened.
"""
import ast
from copy import deepcopy
from datetime import datetime, timezone
import json
from pathlib import Path
from types import SimpleNamespace
from uuid import UUID

from fastapi import HTTPException
from sqlalchemy import create_engine, insert, select
from sqlalchemy.orm import Session
from core import api
from core.collections import CollectionCatalog
from core.models import (Base, Library, Release, Recording, ReleaseTrack, FileAsset,
                         Playlist, TrackArtist, ArtistRedirect, ReleaseRedirect, CatalogIndex,
                         ArtistIndex, CoreUserState, ProviderUserState, ListenEvent)
from core.playback import Command, PlaybackService, install_playback_routes


def ident(value):
    return str(UUID(int=value))


NOW = datetime(2026, 10, 5, 12, 34, 56, 123456, tzinfo=timezone.utc)
STAMP = NOW.isoformat()
PUBLIC, PRIVATE, OFFLINE, NEW, REMOTE, BULK = [ident(i) for i in range(1, 7)]
ALBUM, ALIAS, MID, OTHER, BIG_ALBUM, NUMBER_ALBUM = [ident(i) for i in range(20, 26)]
ARTIST, ARTIST_ALIAS, HIDDEN_ARTIST = [ident(i) for i in range(30, 33)]
OWNER = 'synthetic-playback-sources'
engine = create_engine('sqlite:///:memory:')
Base.metadata.create_all(engine)
db = Session(engine)
rows = {}


def save(model, values):
    values = deepcopy(values)
    db.execute(insert(model), values)
    # Export only the columns used by temporary PostgreSQL fixture tables.
    rows.setdefault(model.__tablename__, []).append(values)


for id, status in ((PUBLIC, 'ready'), (PRIVATE, 'ready'), (OFFLINE, 'unavailable'),
                   (NEW, 'not_scanned'), (REMOTE, 'scanning'), (BULK, 'ready')):
    save(Library, dict(id=id, name='Synthetic', root='navidrome:synthetic' if id == REMOTE else 'synthetic/'+id,
                      root_identity=id, status=status))
for id, library in ((ALBUM, PUBLIC), (ALIAS, PUBLIC), (MID, PUBLIC), (OTHER, PUBLIC), (BIG_ALBUM, BULK), (NUMBER_ALBUM,PUBLIC)):
    save(Release, dict(id=id, library_id=library, grouping_key=id, title='Synthetic'))
save(ReleaseRedirect, dict(source_id=ALIAS, target_id=MID))
save(ReleaseRedirect, dict(source_id=MID, target_id=ALBUM))
save(ArtistRedirect, dict(source_id=ARTIST_ALIAS, target_id=ARTIST))


def asset(number, library=PUBLIC, status='available', duplicate=False, release=ALBUM, tags=None, indexed=True):
    id, track, recording = ident(number), ident(number+300000), ident(number+600000)
    save(Recording, dict(id=recording))
    save(ReleaseTrack, dict(id=track, release_id=release, recording_id=recording))
    metadata = dict(title='Song '+str(number), album='合成 🎵', artist=['Raw'], year=2024,
                    disc_number=1, track_number=number, duration=120)
    metadata.update(tags or {})
    save(FileAsset, dict(id=id, library_id=library, release_track_id=track, relative_path='synthetic/'+id+'.flac',
                        size='1', mtime_ns='1', content_hash='a'*64, status=status, catalog_duplicate=duplicate,
                        tags=metadata, raw_tags={}, search_text=api.normalize(metadata['title']), added_at=STAMP))
    if indexed:
        save(CatalogIndex, dict(asset_id=id, title=api.normalize(metadata['title'] or ''),
             artist='raw', album=api.normalize(metadata['album']), texts=api.catalog_index.normalized_texts(metadata)))
    return id


A = asset(100, tags=dict(title='Ａlpha Straße 100% literal_', disc_number='2', track_number='02'))
B = asset(101, tags=dict(title='Beta', disc_number=0, track_number=-1))
MISSING = asset(102, status='missing', tags=dict(title='Missing', disc_number=None, track_number='1_0'))
DUP = asset(103, duplicate=True, tags=dict(title='Duplicate'))
FOREIGN = asset(104, library=PRIVATE)
UNAVAILABLE = asset(105, library=OFFLINE)
UNSCANNED = asset(106, library=NEW)
REMOTE_ASSET = asset(107, library=REMOTE, release=OTHER)
NO_INDEX = asset(108, indexed=False, release=OTHER)
for number in range(200, 330):
    asset(number, release=OTHER, tags=dict(title='Page '+str(number), track_number=number))
for number,disc,track,title in ((350,'２','١٢','数字'), (351,1.9,10.9,102), (352,False,True,True),
                                (353,'-2',None,'Ａlpha'), (354,'1.0','bad','Beta'), (355,9007199254740993,-2,'Huge')):
    asset(number,release=NUMBER_ALBUM,tags=dict(title=title,disc_number=disc,track_number=track))
for id, artist, role, name in ((A, ARTIST, 'primary', 'strasse'), (B, ARTIST, 'composer', 'strasse'),
                                (FOREIGN, ARTIST, 'featured', 'strasse'), (DUP, ARTIST, 'album', 'strasse'),
                                (REMOTE_ASSET, HIDDEN_ARTIST, 'producer', 'ignored')):
    save(TrackArtist, dict(asset_id=id, release_track_id=ident(int(UUID(id))+300000), artist_id=artist, role=role, position=0, source='synthetic',
                          credited_name=name, name_key=name))
save(ArtistIndex, dict(asset_id=A, source_hash='a'*64, file_credits={}, values={'artist':['Indexed'], 'album_artist':['Ensemble']}, override=None))
save(CoreUserState, dict(user_id=OWNER, recording_id=ident(600100), values={'favorite':False,'rating':None}, version=1))
save(ProviderUserState, dict(user_id=OWNER, asset_id=A, instance='musicbee:synthetic',
                            values={'imported_play_count':7,'favorite':True,'rating':3}, version=1))
save(ListenEvent, dict(event_id=ident(90), user_id=OWNER, recording_id=ident(600101), played_at=STAMP,
                      source='synthetic', session_id='synthetic', listened_seconds=60))

STATIC, SMART, MANY, EMPTY, FOREIGN_PLAYLIST, BAD_REFS = [ident(i) for i in range(40,46)]
rule = {'kind':'condition', 'field':'year', 'op':'gte', 'value':2020}
for id, owner, name, kind, entries, criterion, sort, limit in (
    (STATIC,OWNER,'静的 🎵','STATIC',[B,MISSING,A,A,DUP,NO_INDEX],None,'title',100),
    (SMART,OWNER,'Smart counts','SMART',[],rule,'total_play_count',5000),
    (MANY,OWNER,'Full smart','SMART',[],rule,'title',5000),
    (EMPTY,OWNER,'Empty','STATIC',[],None,'title',100),
    (FOREIGN_PLAYLIST,'other','Foreign','STATIC',[A],None,'title',100),
    (BAD_REFS,OWNER,'Forbidden refs','STATIC',[A,FOREIGN],None,'title',100)):
    save(Playlist, dict(id=id,owner_id=owner,name=name,kind=kind,entries=entries,rule=criterion,
                       sort_by=sort,limit=limit,version=7))
db.commit()

# Execute these exact production function bodies, without copying their logic.
tree = ast.parse(Path(api.__file__).read_text(encoding='utf-8'))
create = next(n for n in tree.body if isinstance(n, ast.FunctionDef) and n.name == 'create_app')
selected = []
for name in ('allowed_ids', 'catalog', 'owned_playlist', 'playlist_items'):
    node = deepcopy(next(n for n in create.body if isinstance(n, ast.FunctionDef) and n.name == name))
    node.decorator_list = []
    if name == 'playlist_items':
        node.args.defaults = []  # Endpoint Depends defaults need no route closures here.
    selected.append(node)
namespace = dict(vars(api))
exec(compile(ast.fix_missing_locations(ast.Module(body=selected, type_ignores=[])), str(api.__file__), 'exec'), namespace)
collections = CollectionCatalog(namespace['playlist_items'], namespace['owned_playlist'],
    lambda session, actor, release: namespace['catalog'](session, actor, api.CatalogQuery(release_id=release,limit=5000)))


class App:
    def __init__(self):
        self.routes = {}
    def route(self, path, **_):
        def register(function):
            self.routes[path] = function
            return function
        return register
    get = put = post = route


class Service:
    stamp = lambda _: STAMP
    def command(self, session, actor, session_id, body, resolve, known_queue_version=None):
        return resolve(session, actor, body.source)


app = App()
install_playback_routes(app, Service(), lambda:None, lambda:None, namespace['playlist_items'],
                        namespace['owned_playlist'], collections, api.CatalogQuery, namespace['allowed_ids'])
resolve = app.routes['/api/playback/sessions/{session_id}/commands']
actors = {
    'regular':dict(user_id=OWNER, library_ids=[PUBLIC,OFFLINE,NEW,REMOTE], admin=False),
    'narrow':dict(user_id=OWNER, library_ids=[PUBLIC], admin=False),
    'owner_name':dict(user_id='owner', library_ids=[PUBLIC], admin=False),
    'admin':dict(user_id=OWNER, library_ids=[], admin=True),
    'empty':dict(user_id=OWNER, library_ids=[], admin=False),
    'bulk':dict(user_id=OWNER, library_ids=[BULK], admin=False),
}
cases = []


def add(name, source, actor='regular', phase='small'):
    body = Command(command_id=ident(999),expected_version=1,action='replace',source=deepcopy(source))
    record = dict(name=name,source=body.source.model_dump(mode='json'),actor=actor,phase=phase)
    principal = SimpleNamespace(**actors[actor])
    try:
        ids, origin = resolve(ident(998),body,None,principal,db)
        record.update(ids=[str(id) for id in ids],origin=origin)
    except HTTPException as error:
        record['error'] = dict(status=error.status_code,detail=error.detail)
    cases.append(record)


add('selection duplicates and no availability preflight',dict(asset_ids=[A,MISSING,A,FOREIGN,ident(888)]))
for id in (STATIC,SMART,MANY,EMPTY,FOREIGN_PLAYLIST,BAD_REFS,ident(777)):
    add('playlist '+id,dict(playlist_id=id))
for version in (None,7,6,8,9007199254740993):
    add('playlist expected '+str(version),dict(playlist_id=STATIC,expected_playlist_version=version))
for actor in ('regular','narrow','admin','empty','owner_name'):
    add('catalog library '+actor,dict(catalog=dict(kind='library')),actor)
    add('catalog album redirect '+actor,dict(catalog=dict(kind='album',album_id=ALIAS)),actor)
    add('catalog artist name '+actor,dict(catalog=dict(kind='artist',artist=' Straße ')),actor)
    add('catalog artist redirect '+actor,dict(catalog=dict(kind='artist',artist_id=ARTIST_ALIAS)),actor)
add('artist ignored producer',dict(catalog=dict(kind='artist',artist_id=HIDDEN_ARTIST)))
add('unknown album returns empty',dict(catalog=dict(kind='album',album_id=ident(777))))
queries = [{}, {'query':'100% literal_'}, {'query':'STRASSE'}, {'query':'no-match'},
           {'artist_name':' Straße '}, {'artist_id':ARTIST_ALIAS}, {'release_id':ALIAS},
           {'rule':rule}, {'library_ids':[REMOTE]}, {'library_ids':[PRIVATE]}, {'library_ids':[]},
           {'descending':'yes'}, {'descending':0}, {'query':None}, {'artist_id':'bad'},
           {'library_ids':None}, {'library_ids':list(map(str,range(101)))}, {'sort_by':'invalid'},
           {'artist_name':'x'*501}, {'rule':{'kind':'condition','field':'bad','op':'eq','value':1}}]
for key in ('limit','offset','asset_ids','include_unavailable','unknown'):
    queries.append({key:None})
for sort in ('title','artist','album','year','added_at','play_count','total_play_count'):
    for descending in (False,True):
        queries.append(dict(sort_by=sort,descending=descending))
for index, query in enumerate(queries):
    add('catalog query '+str(index),dict(catalog_query=query))
for actor in ('admin','empty','owner_name'):
    add('catalog query grants '+actor,dict(catalog_query={'library_ids':[PRIVATE]}),actor)
for kind,id in (('playlist',STATIC),('playlist',SMART),('playlist',EMPTY),('album',ALBUM),('album',ALIAS),('album',NUMBER_ALBUM),('album',ident(777))):
    try:
        result = collections.resolve(db,SimpleNamespace(**actors['regular']),kind,id)
        revision = result['revision']
    except HTTPException:
        revision = 'a'*64
    add('collection '+kind+' '+id,dict(collection=dict(kind=kind,id=id,expected_revision=revision)))
    add('collection stale '+kind+' '+id,dict(collection=dict(kind=kind,id=id,expected_revision='0'*64)))
add('collection unauthorized static',dict(collection=dict(kind='playlist',id=BAD_REFS,expected_revision='0'*64)))

# Large fixtures retain actual Python evaluation, storing only a deterministic
# ID range instead of 20,000 repeated UUID strings. PostgreSQL test expands it.
bulk_start, bulk_count = 10000, 20000
bulk_track, bulk_recording = ident(900000),ident(900001)
save(Recording,dict(id=bulk_recording))
save(ReleaseTrack,dict(id=bulk_track,release_id=BIG_ALBUM,recording_id=bulk_recording))
bulk_template = dict(library_id=BULK,release_track_id=bulk_track,relative_path='',size='1',mtime_ns='1',content_hash='b'*64,
                     status='available',catalog_duplicate=False,tags={'title':'Bulk','album':'Bulk','year':2024},raw_tags={},
                     search_text='bulk',added_at=STAMP)
db.execute(insert(FileAsset),[{**bulk_template,'id':ident(bulk_start+i),'relative_path':'bulk/'+str(i)} for i in range(bulk_count)])
db.execute(insert(CatalogIndex),[dict(asset_id=ident(bulk_start+i),title='bulk',artist='',album='bulk',texts={'title':['bulk']}) for i in range(bulk_count)])
db.commit()
add('catalog exact maximum',dict(catalog=dict(kind='library')),'bulk','maximum')
add('catalog query exact maximum',dict(catalog_query={}),'bulk','maximum')
add('album collection exceeds 5000',dict(collection=dict(kind='album',id=BIG_ALBUM,expected_revision='0'*64)),'bulk','maximum')
extra = {**bulk_template,'id':ident(bulk_start+bulk_count),'relative_path':'bulk/extra'}
db.execute(insert(FileAsset),extra)
db.execute(insert(CatalogIndex),dict(asset_id=extra['id'],title='bulk',artist='',album='bulk',texts={'title':['bulk']}))
db.commit()
add('catalog above maximum',dict(catalog=dict(kind='library')),'bulk','overflow')
add('catalog query above maximum',dict(catalog_query={}),'bulk','overflow')
for record in cases:
    if record.get('phase') == 'maximum' and 'ids' in record:
        assert record['ids'] == [ident(bulk_start+i) for i in range(bulk_count)]
        del record['ids']
        record['ids_range'] = dict(start=bulk_start,count=bulk_count)

# The PostgreSQL temporary schemas are intentionally smaller than ORM models.
columns = {
    'libraries':('id','status'), 'release_tracks':('id','release_id','recording_id'),
    'file_assets':('id','library_id','release_track_id','relative_path','status','tags','added_at','search_text','catalog_duplicate'),
    'catalog_index':('asset_id','title','artist','album','texts'),
    'track_artists':('asset_id','artist_id','name_key','role'), 'artist_redirects':('source_id','target_id'),
    'release_redirects':('source_id','target_id'), 'artist_indexes':('asset_id','values'),
    'core_user_state':('user_id','recording_id','values'), 'provider_user_state':('user_id','asset_id','instance','values'),
    'listen_events':('event_id','user_id','recording_id','played_at'),
    'playlists':('id','owner_id','name','kind','rule','entries','sort_by','limit','version'),
}
dataset = {table:[{key:row.get(key) for key in keys} for row in rows.get(table,[])] for table,keys in columns.items()}
fixture = dict(now=STAMP,actors=actors,dataset=dataset,cases=cases,
               bulk=dict(start=bulk_start,count=bulk_count,template={key:bulk_template[key] for key in columns['file_assets'] if key not in ('id','relative_path')}))
# Read the actual nested number() helper used by CollectionCatalog.resolve so
# local tests can check old tag coercions without needing PostgreSQL.
collection_tree = ast.parse(Path(__import__('core.collections',fromlist=['__file__']).__file__).read_text(encoding='utf-8'))
number_node = next(n for n in ast.walk(collection_tree) if isinstance(n,ast.FunctionDef) and n.name == 'number')
number_namespace = {}
exec(compile(ast.fix_missing_locations(ast.Module(body=[deepcopy(number_node)],type_ignores=[])),'collection_number','exec'),number_namespace)
fixture['numbers'] = [dict(value=value,fallback=fallback,expected=str(number_namespace['number'](value,fallback)))
    for fallback in (0,1) for value in (None,True,False,1.9,-1.9,9007199254740993,'２','١٢','𝟠','1_0','1.0','-2','bad')]
target = Path(__file__).resolve().parents[1]/'playback_sources_fixture.json'
target.write_text(json.dumps(fixture,ensure_ascii=True,separators=(',',':'))+'\n',encoding='utf-8')
db.close()
engine.dispose()
print(f'{len(cases)} actual Python queue-source cases; synthetic catalog only')
