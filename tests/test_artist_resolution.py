from uuid import uuid4
import hashlib
from sqlalchemy import select
from mutagen.wave import WAVE
from mutagen.id3 import TXXX,TPE2
from conftest import make_song
from core.artists import identity,reconcile
from core.models import ArtistRedirect,FileAsset,ArtistIndex

def scan(client,library):
    response=client.post(f'/api/libraries/{library}/scan')
    assert response.status_code==200 and not response.json()['errors'],response.text

def tagged(root,name,artist,ident=None):
    path=root/(name+'.wav');make_song(path,artist=artist,title=name,album=name)
    if ident:
        audio=WAVE(path);audio.tags.add(TXXX(encoding=3,desc='MusicBrainz Artist Id',text=ident));audio.save()
    return path

def test_same_name_identity_and_confirmed_collaborations(environment):
    client,root,library,app=environment;ident=str(uuid4())
    for name,artist,mbid in [('tagged','A',ident),('untagged','A',None),('b','B',None),('c','C',None),
        ('duo','A & B',None),('with','A with C',None),('trio','A, B & C',None),
        ('literal','Earth, Wind & Fire',None),('unknown','A & Unknown',None)]:tagged(root,name,artist,mbid)
    hashes={p:hashlib.sha256(p.read_bytes()).hexdigest() for p in root.glob('*.wav')};scan(client,library)
    rows=client.get('/api/browse/artists').json()['items'];by_name={a['name']:a for a in rows}
    assert by_name['A']['id']==identity('A',ident) and by_name['A']['tracks']==5
    assert by_name['B']['tracks']==3 and by_name['C']['tracks']==3
    assert {'Earth, Wind & Fire','A & Unknown'}<=by_name.keys()
    assert not {'A & B','A with C','A, B & C'}&by_name.keys()
    old=identity('A')
    assert client.get('/api/browse/artists/'+old).json()['id']==identity('A',ident)
    assert client.post('/api/catalog/query',json={'artist_id':old}).json()['total']==5
    assert client.get('/api/browse/albums',params={'artist_id':old}).json()['total']==5
    scan(client,library)
    assert client.get('/api/browse/artists').json()['items']==rows
    with app.state.factory() as db:
        assert reconcile(db)==0
        assert db.get(ArtistRedirect,old).target_id==identity('A',ident)
    assert all(hashlib.sha256(p.read_bytes()).hexdigest()==v for p,v in hashes.items())

def test_homonyms_and_structured_group_names_are_protected(environment):
    client,root,library,app=environment
    tagged(root,'first','Same',str(uuid4()));tagged(root,'second','Same',str(uuid4()));tagged(root,'unknown','Same')
    tagged(root,'a','A');tagged(root,'b','B');path=tagged(root,'band','A & B')
    audio=WAVE(path);audio.tags.add(TXXX(encoding=3,desc='ARTISTS',text='A & B'));audio.save()
    scan(client,library)
    rows=client.get('/api/browse/artists').json()['items']
    assert sum(a['name']=='Same' for a in rows)==3
    assert any(a['name']=='A & B' for a in rows)

def test_later_homonym_removes_inferred_identity(environment):
    client,root,library,app=environment
    tagged(root,'first','Same',str(uuid4()));tagged(root,'unknown','Same');scan(client,library)
    assert sum(a['name']=='Same' for a in client.get('/api/browse/artists').json()['items'])==1
    tagged(root,'second','Same',str(uuid4()));scan(client,library)
    assert sum(a['name']=='Same' for a in client.get('/api/browse/artists').json()['items'])==3
    with app.state.factory() as db:
        assert db.get(ArtistRedirect,identity('Same')) is None

def test_manual_split_reuses_identified_member_and_cache_bound(environment):
    from core.artists import ArtistCatalog
    client,root,library,app=environment;ident=str(uuid4())
    tagged(root,'a','A',ident);tagged(root,'duo','A & Unknown');scan(client,library)
    path='/api/browse/artists/'+identity('A & Unknown')+'/split'
    preview=client.get(path).json()
    body={'names':['A','Unknown'],'expected_revision':preview['revision']}
    review=client.post(path+'-preview',json=body)
    assert review.status_code==200,review.text
    first=review.json()
    target=f"/api/assets/{first['items'][0]['id']}/artists"
    before=client.get(target).json()
    missing=client.post(path,json=body)
    assert missing.status_code==422
    assert missing.json()['detail']=='아티스트 분리 미리보기를 먼저 확인해 주세요.'
    assert client.get(target).json()==before

    # Another track supplies the MBID and is outside the split's targets.
    with app.state.factory() as db:
        support=db.scalar(select(FileAsset.id).where(FileAsset.relative_path=='a.wav'))
    assert support and support!=first['items'][0]['id']
    support_route=f'/api/assets/{support}/artists'
    latest_id=str(uuid4())
    update=client.put(support_route,json={
        'expected_version':client.get(support_route).json()['version'],
        'credits':[{'name':'A','role':'primary','musicbrainz_id':latest_id}],
    })
    assert update.status_code==200,update.text
    stale={**body,'preview_revision':first['preview_revision']}
    assert client.post(path,json=stale).status_code==409
    assert client.post(path+'-preview?offset=1',json=stale).status_code==409
    assert client.get(target).json()==before
    assert client.get(path).json()['revision']==preview['revision']

    refreshed=client.post(path+'-preview',json=body)
    assert refreshed.status_code==200,refreshed.text
    current=refreshed.json()
    assert current['preview_revision']!=first['preview_revision']
    result=client.post(path,json={**body,'preview_revision':current['preview_revision']})
    assert result.status_code==200,result.text
    assert result.json()['artists'][0]['id']==identity('A',latest_id)
    assert sum(a['name']=='A' for a in client.get('/api/browse/artists').json()['items'])==1
    with app.state.factory() as db:
        cache=ArtistCatalog(max_bytes=1)
        assert cache.browse(db,[library],'',0,1)['total']==2
        assert cache.bytes==0 and not cache.cache

def test_reset_manual_id_does_not_reuse_the_id_being_removed(environment):
    client,root,library,app=environment
    tagged(root,'a','A');scan(client,library)
    with app.state.factory() as db:asset=db.scalar(select(FileAsset.id))
    path='/api/assets/'+asset+'/artists';version=client.get(path).json()['version']
    manual=client.put(path,json={'expected_version':version,'credits':[{'name':'A','role':'primary','musicbrainz_id':str(uuid4())}]})
    assert manual.status_code==200,manual.text
    reset=client.put(path,json={'expected_version':manual.json()['version'],'credits':None})
    assert reset.status_code==200,reset.text
    assert reset.json()['artist_ids']==[identity('A')]

def test_artist_local_facts_permissions_and_no_implicit_network(environment,monkeypatch):
    import core.artist_details as details
    client,root,library,app=environment;ident=str(uuid4())
    tagged(root,'first','A',ident);tagged(root,'second','B');tagged(root,'duo','A & B');scan(client,library)
    def unexpected(*a,**kw):raise AssertionError('Implicit external request')
    monkeypatch.setattr(details,'_read_json',unexpected)
    result=client.get('/api/browse/artists/'+identity('A',ident));assert result.status_code==200,result.text
    value=result.json();assert value['tracks']==2 and value['albums']==2 and value['roles']['primary']==2
    assert value['collaborators'][0]['name']=='B' and value['collaborators'][0]['tracks']==1
    token=client.post('/api/tokens',json={'user_id':'no-library','library_ids':[]}).json()['token'];headers={'Authorization':'Bearer '+token}
    assert client.get('/api/browse/artists/'+identity('A',ident),headers=headers).status_code==404
    assert client.post('/api/browse/artists/'+identity('A',ident)+'/info',headers=headers).status_code==403

def test_explicit_profile_fetch_cache_and_failure_preserves_old(environment,monkeypatch):
    import core.artist_details as details
    from core.models import ArtistProfile
    client,root,library,app=environment;ident=str(uuid4());tagged(root,'one','A',ident);scan(client,library)
    calls=[]
    def fetch(i):calls.append(i);return {'biography':'Description','links':[]}
    monkeypatch.setattr(details,'fetch_info',fetch)
    url='/api/browse/artists/'+identity('A',ident)+'/info'
    assert client.post(url).json()['info']['biography']=='Description'
    assert client.post(url).status_code==200 and calls==[ident]
    with app.state.factory() as db:
        profile=db.get(ArtistProfile,identity('A',ident));profile.updated_at='2020-01-01T00:00:00+00:00';db.commit()
    import httpx
    monkeypatch.setattr(details,'fetch_info',lambda i:(_ for _ in ()).throw(httpx.ConnectError('unavailable')))
    assert client.post(url).status_code==502
    assert client.get(url[:-5]).json()['info']['biography']=='Description'

def test_public_metadata_fetch_does_not_follow_private_wikipedia_relation(monkeypatch):
    import core.artist_details as details
    ident=str(uuid4());requests=[]
    monkeypatch.setattr(details,'_musicbrainz',lambda i:{'id':ident,'relations':[{'type':'wikipedia','url':{'resource':'https://127.0.0.1/wiki/A'}}]})
    monkeypatch.setattr(details,'_read_json',lambda *a:requests.append(a))
    assert not details.fetch_info(ident)['biography'] and not requests
