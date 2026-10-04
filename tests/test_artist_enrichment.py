import copy
import hashlib
from uuid import uuid4

import httpx
from mutagen.wave import WAVE
from mutagen.id3 import TCOM
from sqlalchemy import select

from conftest import make_song
from core.models import FileAsset,ArtistIndex,PlaybackSession
from core.artists import index_asset
from core import artist_enrichment as enrichment


def setup(environment,monkeypatch):
    client,root,library,app=environment
    for i in range(3):
        path=root/f'{i}.wav';make_song(path,title=f'Song {i}',artist='Soundtrack',album='Compilation')
        audio=WAVE(path);audio.tags.add(TCOM(encoding=3,text='Composer & Composer/Guest & Guest'));audio.save()
    assert client.post(f'/api/libraries/{library}/scan').status_code==200
    artist=client.get('/api/browse/artists').json()['items'][0]
    assert artist['name']=='Soundtrack'
    release_id=str(uuid4());performer_ids=[str(uuid4()) for _ in range(3)]
    def credit(name,ident):return {'name':name,'artist':{'id':ident,'name':name},'joinphrase':''}
    release={'id':release_id,'title':'Compilation','artist-credit':[credit('Various Artists',str(uuid4()))],
             'media':[{'position':1,'track-count':3,'tracks':[{'id':str(uuid4()),'position':i+1,'title':f'Song {i}','length':100,
                 'artist-credit':[credit(f'Performer {i}',performer_ids[i])],
                 'recording':{'id':str(uuid4()),'title':f'Song {i}','length':100,'artist-credit':[credit(f'Performer {i}',performer_ids[i])]}}
                 for i in range(3)]}]}
    recordings={t['recording']['id']:t['recording'] for t in release['media'][0]['tracks']}
    calls=[]
    def fetch(entity,ident=None,query=None):
        calls.append((entity,ident,query))
        if entity=='release' and query:return {'count':1,'releases':[{'id':release_id,'title':'Compilation'}]}
        if entity=='release':return copy.deepcopy(release)
        if entity=='recording' and ident:return copy.deepcopy(recordings[ident])
        return {'count':0,'recordings':[]}
    monkeypatch.setattr(enrichment,'read_musicbrainz',fetch)
    with app.state.factory() as db:
        files=list(db.execute(select(FileAsset.__table__).order_by(FileAsset.id)).all())
    hashes={p.name:hashlib.sha256(p.read_bytes()).hexdigest() for p in root.glob('*.wav')}
    return client,root,library,app,artist,calls,files,hashes


def test_explicit_resolution_roles_originals_queue_rescan_and_reset(environment,monkeypatch):
    client,root,library,app,artist,calls,files,hashes=setup(environment,monkeypatch)
    queue=client.put('/api/playback/current').json()
    client.get('/api/browse/artists');client.get('/api/browse/artists/'+artist['id'])
    assert not calls,'Read-only browse must never invoke external metadata'
    path='/api/browse/artists/'+artist['id']+'/resolve'
    preview=client.post(path,json={});assert preview.status_code==200,preview.text
    result=preview.json();assert len(result['proposals'])==3 and result['unresolved']==0
    assert client.get('/api/browse/artists').json()['items'][0]['name']=='Soundtrack'
    applied=client.post(path+'/apply',json={'token':result['token']})
    assert applied.status_code==200 and applied.json()['changed']==3,applied.text
    names={a['name'] for a in client.get('/api/browse/artists').json()['items']}
    assert names=={'Performer 0','Performer 1','Performer 2'},names
    assert client.get('/api/playback/sessions/'+queue['id']).json()['queue']==queue['queue']
    assert client.post(f'/api/libraries/{library}/scan').status_code==200
    assert {a['name'] for a in client.get('/api/browse/artists').json()['items']}==names
    with app.state.factory() as db:
        assert list(db.execute(select(FileAsset.__table__).order_by(FileAsset.id)).all())==files
        asset=db.scalar(select(FileAsset));index=db.get(ArtistIndex,asset.id);version=index.version
        assert not index.override and index.values['artist_evidence']['source_urls']
        assert index_asset(db,asset).version==version
    response=client.request('DELETE',f'/api/assets/{asset.id}/artist-evidence',json={'expected_version':version})
    assert response.status_code==200 and 'artist_evidence' not in response.json()
    assert response.json()['artist']==['Soundtrack']
    assert all(hashlib.sha256(p.read_bytes()).hexdigest()==hashes[p.name] for p in root.glob('*.wav'))


def test_stale_apply_is_atomic_manual_override_has_priority(environment,monkeypatch):
    client,root,library,app,artist,calls,files,hashes=setup(environment,monkeypatch)
    path='/api/browse/artists/'+artist['id']+'/resolve';preview=client.post(path,json={}).json()
    row=preview['proposals'][1];url='/api/assets/'+row['asset_id']+'/artists'
    result=client.put(url,json={'expected_version':row['expected_version'],'credits':[{'name':'Manual','role':'primary'}]})
    assert result.status_code==200
    assert client.post(path+'/apply',json={'token':preview['token']}).status_code==409
    with app.state.factory() as db:
        for p in preview['proposals']:
            index=db.get(ArtistIndex,p['asset_id'])
            assert not index.file_credits.get('evidence')
    preview=client.post(path,json={}).json();assert len(preview['proposals'])==2
    assert client.post(path+'/apply',json={'token':preview['token']}).json()['changed']==2
    assert client.get(url).json()['manual'] and client.get(url).json()['artist']==['Manual']


def test_public_failure_permissions_and_expired_token_do_not_mutate(environment,monkeypatch):
    client,root,library,app,artist,calls,files,hashes=setup(environment,monkeypatch)
    path='/api/browse/artists/'+artist['id']+'/resolve'
    token=client.post('/api/tokens',json={'user_id':'scoped','library_ids':[library]}).json()['token']
    assert client.post(path,json={},headers={'Authorization':'Bearer '+token}).status_code==403
    def unavailable(*args,**kwargs):raise httpx.ConnectError('offline')
    monkeypatch.setattr(enrichment,'read_musicbrainz',unavailable)
    result=client.post(path,json={});assert result.status_code==200
    assert result.json()['proposals']==[] and result.json()['unresolved']==3
    assert client.post(path+'/apply',json={'token':'expired-token-xxxxxxxxxxxxxx'}).status_code==409
    assert client.get('/api/browse/artists').json()['items'][0]['name']=='Soundtrack'


def test_source_revision_invalidates_saved_evidence(environment,monkeypatch):
    client,root,library,app,artist,calls,files,hashes=setup(environment,monkeypatch)
    path='/api/browse/artists/'+artist['id']+'/resolve';preview=client.post(path,json={}).json()
    assert client.post(path+'/apply',json={'token':preview['token']}).status_code==200
    make_song(root/'0.wav',title='Changed song',artist='New source',album='Compilation')
    assert client.post(f'/api/libraries/{library}/scan').status_code==200
    with app.state.factory() as db:
        asset=db.scalar(select(FileAsset).where(FileAsset.tags['title'].as_string()=='Changed song'))
        index=db.get(ArtistIndex,asset.id)
        assert 'evidence' not in index.file_credits and 'artist_evidence' not in index.values
        assert index.values['artist']==['New source']


def test_selected_release_is_explicit_review_with_originals_preserved(environment,monkeypatch):
    from mutagen.id3 import TRCK,TPOS
    client,root,library,app,artist,calls,files,hashes=setup(environment,monkeypatch)
    for i in range(3):
        audio=WAVE(root/f'{i}.wav');audio.tags.add(TRCK(encoding=3,text=str(i+1)));audio.tags.add(TPOS(encoding=3,text='1'));audio.save()
    assert client.post(f'/api/libraries/{library}/scan').status_code==200
    rid=str(uuid4());people=[str(uuid4()) for _ in range(3)]
    def fetch(entity,ident=None,query=None):
        calls.append((entity,ident,query))
        if entity=='release' and ident:
            assert ident==rid
            return {'id':rid,'title':'Original release','artist-credit':[{'name':'Various Artists','artist':{'id':str(uuid4()),'name':'Various Artists'},'joinphrase':''}],'media':[{'position':1,'track-count':3,'tracks':[
                {'id':str(uuid4()),'position':i+1,'title':f'Original title {i}','length':100,
                 'recording':{'id':str(uuid4()),'title':f'Original title {i}','length':100,
                              'artist-credit':[{'name':f'Person {i}','artist':{'id':people[i],'name':f'Person {i}'},'joinphrase':''}]}}
                for i in range(3)]}]}
        return {'count':0,entity+'s':[]}
    monkeypatch.setattr(enrichment,'read_musicbrainz',fetch)
    path='/api/browse/artists/'+artist['id']+'/resolve'
    assert client.post(path,json={}).json()['proposals']==[]
    result=client.post(path,json={'release_id':rid});assert result.status_code==200,result.text
    rows=result.json()['proposals'];assert len(rows)==3
    assert all(not p['evidence']['title_matches'] and not p['evidence']['album_matches'] for p in rows)
    assert client.get('/api/browse/artists').json()['items'][0]['name']=='Soundtrack'
    with app.state.factory() as db:before=list(db.execute(select(FileAsset.__table__).order_by(FileAsset.id)).all())
    assert client.post(path+'/apply',json={'token':result.json()['token']}).json()['changed']==3
    with app.state.factory() as db:assert list(db.execute(select(FileAsset.__table__).order_by(FileAsset.id)).all())==before
