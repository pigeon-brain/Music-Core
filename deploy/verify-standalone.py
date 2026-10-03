"""Runs only in a private network namespace and a disposable DB/cache directory."""
import io
import json
import math
import os
import secrets
import socket
import struct
import subprocess
import sys
import wave
from dataclasses import replace
from datetime import datetime, timezone
from pathlib import Path
from uuid import uuid4

import httpx
from fastapi.testclient import TestClient
from mutagen.id3 import TALB, TCON, TIT2, TPE1
from mutagen.wave import WAVE
from PIL import Image
from sqlalchemy import func, select
from sqlalchemy.engine import make_url

from core.api import create_app
from core.models import FileAsset, Library, ProviderMapping, ProviderUserState
from core.settings import Settings


def main():
    case, directory = sys.argv[1], Path(sys.argv[2]).resolve()
    assert directory.parent.name.startswith('musiccore-independence-')
    assert os.readlink('/proc/self/ns/net') != os.environ['INDEPENDENCE_HOST_NETNS']
    assert json.loads(subprocess.check_output(['ip', '-j', 'route'])) == []
    with socket.socket() as test:
        test.settimeout(.2)
        assert test.connect_ex(('192.0.2.1', 4533)) != 0
    directory.mkdir()
    base = Settings.from_env()
    assert make_url(base.database_url).database.startswith('musiccore_independence_')
    if case == 'fresh':
        assert not base.navidrome_url
        migration=subprocess.run([sys.executable,'-m','alembic','upgrade','head'],cwd='/opt/music-core',
                                 capture_output=True,text=True,timeout=60)
        assert migration.returncode==0, 'Fresh PostgreSQL migration failed'
        music = directory/'music'
        music.mkdir()
        samples = struct.pack('<'+'h'*32000, *(int(900*math.sin(i*2*math.pi*440/8000)) for i in range(32000)))
        for i in range(6):
            path = music/f'fixture-{i}.wav'
            with wave.open(str(path), 'wb') as audio:
                audio.setnchannels(1); audio.setsampwidth(2); audio.setframerate(8000); audio.writeframes(samples)
            tags = WAVE(path); tags.add_tags()
            for frame in (TIT2(encoding=3,text=f'Fixture {i}'),TALB(encoding=3,text=f'Album {i//2}'),
                          TPE1(encoding=3,text=f'Artist {i//2}'),TCON(encoding=3,text='Jazz')):
                tags.tags.add(frame)
            tags.save()
            path.with_suffix('.lrc').write_text('[00:00.00]Fixture lyric\n[00:02.00]Second line\n')
        Image.new('RGB',(64,64),'#6b58d9').save(music/'cover.png')
        settings = replace(base,allowed_roots=[music],
                           navidrome_url='',navidrome_user='',navidrome_password='',navidrome_music_root='')
    else:
        assert case == 'clone' and make_url(base.database_url).database.startswith('musiccore_independence_')
        settings = replace(base,navidrome_url='http://192.0.2.1:4533',navidrome_user='fixture',
                           navidrome_password='fixture-unused',navidrome_music_root='')
    settings = replace(settings,admin_token=secrets.token_urlsafe(32),scan_on_startup=False,
                       artwork_precache=False,artwork_cache_dir=str(directory/'covers'),
                       transcode_cache_dir=str(directory/'transcodes'))
    outgoing = []
    original_send = httpx.Client.send
    def send(client, request, *args, **kwargs):
        if request.url.host != 'testserver':
            outgoing.append(request.url.path)
        return original_send(client,request,*args,**kwargs)
    httpx.Client.send = send
    report = {'case':case,'network_isolated':True,'navidrome_configured':bool(settings.navidrome_url),'checks':{}}
    if case=='fresh':report['checks']['fresh_postgresql_migrations']=True
    def exercise(app, client):
        client.headers['Authorization'] = 'Bearer '+settings.admin_token
        def get(path, **kwargs):
            response = client.get(path,**kwargs)
            assert response.status_code == 200, (path.split('?')[0],response.status_code)
            return response.json()
        def post(path, body):
            response = client.post(path,json=body)
            assert response.status_code in (200,201), (path,response.status_code)
            return response.json()
        assert get('/health')['status']=='ok'
        if case == 'fresh':
            library = post('/api/libraries',{'name':'Fixture library','path':str(music)})['id']
            scan = post('/api/libraries/'+library+'/scan',{})
            assert scan['added']==6
            report['checks']['fresh_scan']=6
        rows = post('/api/catalog/query',{'limit':10,'include_unavailable':False})
        assert rows['total']>=6 and len(rows['items'])>=3
        assert get('/api/status')['file_count']==rows['total']
        report['checks']['catalog']=rows['total']
        albums = get('/api/browse/albums?limit=5&sort=title')
        artists = get('/api/browse/artists?limit=5')
        assert albums['total']>0 and artists['total']>0
        report['checks'].update(albums=albums['total'],artists=artists['total'])
        query = rows['items'][0]['metadata']['title']
        assert post('/api/catalog/query',{'query':query,'limit':10})['total']>0
        ids = [row['id'] for row in rows['items'][:3]]
        with app.state.factory() as db:
            asset = db.get(FileAsset,ids[0]); library = db.get(Library,asset.library_id)
            path = Path(library.root)/asset.relative_path
            with path.open('rb') as source:beginning = source.read(4096)
            report['checks']['imported_snapshots']=db.scalar(select(func.count()).select_from(ProviderUserState))
        response = client.get('/api/assets/'+ids[0]+'/stream',headers={'Range':'bytes=0-4095'})
        assert response.status_code==206 and response.content==beginning
        assert client.head('/api/assets/'+ids[0]+'/stream').status_code==200
        ticket = post('/api/assets/'+ids[0]+'/playback-ticket',{})
        response = client.get(ticket['url'],headers={'Range':'bytes=0-4095'})
        assert response.status_code==206 and response.content==beginning
        report['checks']['original_and_ticket_range_bytes_match']=True
        covers = 0
        for row in rows['items']:
            response=client.get('/api/assets/'+row['id']+'/artwork?size=384')
            assert response.status_code in (200,204)
            if response.status_code==200:
                Image.open(io.BytesIO(response.content)).verify(); covers+=1;break
        assert covers
        report['checks']['cold_cover_generated']=True
        lyric=get('/api/assets/'+ids[0]+'/lyrics')
        assert isinstance(lyric['text'],str)
        if case=='fresh':assert lyric['synced'] and len(lyric['lines'])==2
        report['checks']['lyrics']=True
        playlist=post('/api/playlists',{'name':'Independence fixture','kind':'STATIC','entries':[ids[0],ids[1],ids[0]]})
        assert [row['id'] for row in get('/api/playlists/'+playlist['id']+'/items')['items']]==[ids[0],ids[1],ids[0]]
        favorite = get('/api/assets/'+ids[0]+'/preferences')
        response=client.patch('/api/assets/'+ids[0]+'/preferences',json={'expected_version':favorite['version'],'favorite':True,'rating':4.5})
        assert response.status_code==200 and response.json()['rating']==4.5
        smart=post('/api/playlists',{'name':'Rated fixture','kind':'SMART','rule':{'kind':'condition','field':'rating','op':'gte','value':4}})
        assert ids[0] in [r['id'] for r in get('/api/playlists/'+smart['id']+'/items')['items']]
        recipe={'count':3,'exclude_recent':0,'sources':[{'name':'Library'}]}
        mix=post('/api/discovery/preview',{'recipe':recipe,'seed':str(uuid4())})
        assert mix['selected']==3 and not mix['warnings']
        report['checks']['playlists_preferences_smart_and_mix']=True
        session=client.put('/api/playback/current').json()
        def command(action, **values):
            nonlocal session
            session=post('/api/playback/sessions/'+session['id']+'/commands',{'command_id':str(uuid4()),'expected_version':session['version'],'action':action,**values})['session']
        command('replace',source={'asset_ids':ids})
        assert [e['asset_id'] for e in session['queue']]==ids
        claim=post('/api/playback/sessions/'+session['id']+'/output/claim',{'command_id':str(uuid4()),'expected_version':session['version'],'client_id':str(uuid4()),'label':'Isolated output'})
        session=claim['session']
        stream=post('/api/playback/sessions/'+session['id']+'/output/ticket',{'generation':session['output']['generation'],'lease_token':claim['lease_token']})
        response=client.get(stream['url'],headers={'Range':'bytes=0-4095'})
        assert response.status_code==206 and response.content==beginning
        command('pause');command('seek',position=1);command('next')
        assert next(e['asset_id'] for e in session['queue'] if e['id']==session['current_entry_id'])==ids[1]
        report['checks']['queue_output_ticket_pause_seek_next']=True
        post('/api/history',{'event_id':str(uuid4()),'asset_id':ids[0],
                             'source':'standalone-check','session_id':session['id'],
                             'played_at':datetime.now(timezone.utc).isoformat(),'listened_seconds':2})
        report['checks']['own_history_write']=True
        if case=='fresh':
            params={'apiKey':settings.admin_token,'id':ids[0],'f':'json','v':'1.16.1','c':'standalone-check','format':'mp3','maxBitRate':32}
            response=client.get('/rest/stream.view',params=params)
            assert response.status_code==200 and response.headers['content-type'].startswith('audio/mpeg') and len(response.content)>1000
            decoded=subprocess.run([settings.ffmpeg,'-v','error','-i','pipe:0','-f','null','-'],input=response.content,capture_output=True,timeout=20)
            assert decoded.returncode==0
            report['checks']['ffmpeg_mp3_conversion_and_decode']=True
        protocol=get('/rest/getAlbumList2.view',params={'apiKey':settings.admin_token,'f':'json','v':'1.16.1','c':'standalone-check','type':'alphabeticalByName','size':5})
        assert protocol['subsonic-response']['status']=='ok' and protocol['subsonic-response']['albumList2']['album']
        assert app.state.source_playlist_sync.run_due() is None
        assert not outgoing, 'Basic functionality unexpectedly called an external provider'
        report['basic_outgoing_provider_requests']=0
        if case=='clone':
            with app.state.factory() as db:
                mapping=db.scalar(select(ProviderMapping))
                seed=mapping.asset_id
            sonic=post('/api/discovery/preview',{'recipe':{'count':3,'exclude_recent':0,'sources':[{'name':'Sonic','kind':'sonic','seed_asset_id':seed}]},'seed':str(uuid4())})
            assert sonic['warnings'] and sonic['selected']==0
            assert outgoing
            report['checks']['unreachable_optional_sonic_is_only_a_warning']=True
            get('/api/status');post('/api/catalog/query',{'limit':1})
        return playlist['id'],ids[0]
    app=create_app(settings)
    try:
        with TestClient(app) as client:
            playlist_id,asset_id=exercise(app,client)
    finally:app.state.engine.dispose()
    before_restart=len(outgoing)
    app=create_app(settings)
    try:
        with TestClient(app) as client:
            client.headers['Authorization']='Bearer '+settings.admin_token
            assert client.get('/api/playlists/'+playlist_id).status_code==200
            assert client.get('/api/assets/'+asset_id+'/preferences').json()['rating']==4.5
            assert client.get('/health').status_code==200
            assert len(outgoing)==before_restart
            report['checks']['restart_preserves_playlist_and_preferences_without_provider']=True
    finally:app.state.engine.dispose()
    print(json.dumps(report))


if __name__=='__main__':main()
