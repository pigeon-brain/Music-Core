"""Verify grouping on a clone and while the real service is stopped."""
import os,json,hashlib,time
from sqlalchemy import select,func
from core.models import database,FileAsset,ReleaseTrack,Library,ArtistIndex,UserTags,CoreUserState,ProviderUserState,ListenEvent,Playlist
from core.album_groups import reconcile
from core.settings import Settings
from core.api import create_app
from fastapi.testclient import TestClient
engine,factory=database(os.environ['MUSIC_DATABASE_URL'])

def invariant():
    digest=hashlib.sha256()
    with factory() as db:
        for row in db.execute(select(FileAsset.id,FileAsset.relative_path,FileAsset.status,FileAsset.content_hash,FileAsset.size,FileAsset.mtime_ns,FileAsset.tags,FileAsset.raw_tags,ReleaseTrack.recording_id).join(ReleaseTrack).order_by(FileAsset.id)):
            digest.update(json.dumps(tuple(row),sort_keys=True,ensure_ascii=False).encode())
        for model,fields in ((ArtistIndex,['asset_id','override']), (UserTags,['user_id','recording_id','values','version']),
                             (CoreUserState,['user_id','recording_id','values','version']), (ProviderUserState,['user_id','asset_id','instance','values']),
                             (ListenEvent,['event_id','recording_id','user_id','played_at']), (Playlist,['id','owner_id','name','kind','entries','rule','version'])):
            columns=[getattr(model,k) for k in fields]
            for row in db.execute(select(*columns).order_by(*model.__table__.primary_key.columns)):
                digest.update(json.dumps(tuple(row),sort_keys=True,ensure_ascii=False).encode())
        return {'files':db.scalar(select(func.count()).select_from(FileAsset)),'immutable_hash':digest.hexdigest()}

before=invariant();results=[];start=time.perf_counter()
with factory() as db:
    if os.environ.get('ALBUM_RESTORE_BOUNDARIES')=='1':
        namespace={};exec(os.environ['ALBUM_RESTORE_SOURCE'],namespace)
        restored=namespace['restore_boundaries'](db)
    for library in db.scalars(select(Library).where(Library.status=='complete')):
        if library.root.startswith(('navidrome:','subsonic:')):continue
        result=reconcile(db,library.id)
        library.scan_report={**(library.scan_report or {}),'album_group_version':1,'album_groups':result}
        results.append(result)
    if os.environ.get('ALBUM_RESTORE_BOUNDARIES')=='1':namespace['preserve_aliases'](db,restored)
    db.commit()
elapsed=time.perf_counter()-start
after=invariant();assert before==after
settings=Settings.from_env();settings.artwork_precache=False;settings.scan_on_startup=False;settings.scan_interval_seconds=0
app=create_app(settings)
checks={}
with TestClient(app) as client:
    client.headers['Authorization']='Bearer '+settings.admin_token
    total=client.get('/api/browse/albums?limit=1').json()['total']
    for title in ('eau de parfum','Entanglement','In:Side','超常体験'):
        response=client.get('/api/browse/albums',params={'query':title,'limit':100});assert response.status_code==200
        items=response.json()['items'];assert len(items)==1,(title,len(items))
        album=items[0];view=client.get('/api/browse/collections/album/'+album['id']).json()
        discs={}
        for track in view['items']:
            disc=str(track['metadata'].get('disc_number') or 1);discs[disc]=discs.get(disc,0)+1
        if title=='eau de parfum':assert discs=={'1':7,'2':1},discs
        checks[title]={'id':album['id'],'count':album['count'],'discs':discs}
    alias=client.get('/api/browse/collections/album/5798eb96-0d55-4585-9435-15dfc79242c0')
    assert alias.status_code==200 and alias.json()['total']==8
assert invariant()==before
print(json.dumps({'invariants':before,'files':after['files'],'originals_preserved':True,
                  'groups':results,'reconcile_seconds':elapsed,'active_albums':total,'checks':checks,'old_disc_link_works':True},ensure_ascii=False))
engine.dispose()
