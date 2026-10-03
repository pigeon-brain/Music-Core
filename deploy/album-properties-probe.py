"""Runs after migration on an isolated clone and read-only on the real DB."""
import os,json,hashlib
from sqlalchemy import select,func
from core.models import database,FileAsset,ArtistIndex,ArtworkOverride
from core.settings import Settings
from core.api import create_app
from fastapi.testclient import TestClient
engine,factory=database(os.environ['MUSIC_DATABASE_URL'])
def invariant():
    digest=hashlib.sha256()
    with factory() as db:
        for row in db.execute(select(FileAsset.id,FileAsset.content_hash,FileAsset.tags,FileAsset.raw_tags).order_by(FileAsset.id)):
            digest.update(json.dumps(tuple(row),sort_keys=True,ensure_ascii=False).encode())
        artists=hashlib.sha256()
        for row in db.execute(select(ArtistIndex.asset_id,ArtistIndex.override).order_by(ArtistIndex.asset_id)):
            artists.update(json.dumps(tuple(row),sort_keys=True,ensure_ascii=False).encode())
        return dict(files=db.scalar(select(func.count()).select_from(FileAsset)),file_tag_hash=digest.hexdigest(),artist_override_hash=artists.hexdigest())
before=invariant()
settings=Settings.from_env();settings.artwork_precache=False;settings.scan_on_startup=False;settings.scan_interval_seconds=0
app=create_app(settings)
with TestClient(app) as client:
    client.headers['Authorization']='Bearer '+settings.admin_token
    albums=client.get('/api/browse/albums?query=DVD%20vol.&limit=100').json()['items']
    checks=[]
    for album in albums:
        asset=album['cover_id'];route='/api/assets/'+asset
        response=client.get(route+'/artwork?size=384')
        assert response.status_code==200,(album['title'],response.status_code)
        props=client.get(route+'/properties?album=true')
        assert props.status_code==200
        value=props.json();assert value['total_tracks']==album['count'] and value['size_bytes']>0
        assert 'windows_root' in client.get(route+'/file-location').json()
        checks.append(dict(title=album['title'],asset_id=asset,thumbnail_bytes=len(response.content),tracks=value['total_tracks']))
    assert len(checks)>=12
    # Rehearse only on the clone: upload, stale version, reset. Production stays read-only.
    if 'musiccore_album_' in settings.database_url:
        route='/api/assets/'+checks[0]['asset_id']
        value=client.get(route+'/properties').json()
        image=value['artwork_candidates'][0]['filename']
        version=value['artwork_state']['version']
        assert client.put(route+'/artwork-override',json={'filename':image,'expected_version':version}).status_code==200
        assert client.put(route+'/artwork-override',json={'reset':True,'expected_version':version}).status_code==409
        assert client.put(route+'/artwork-override',json={'reset':True,'expected_version':version+1}).status_code==200
after=invariant();assert before==after
print(json.dumps(dict(invariants=before,files=after['files'],covers=checks,originals_preserved=True),ensure_ascii=False))
engine.dispose()
