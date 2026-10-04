from uuid import uuid4
import hashlib
from sqlalchemy import select
from conftest import make_song
from core import artists
from core.models import Artist,ArtistIndex,ArtistProfile,FileAsset,TrackArtist


PARTICIPANTS=['タイキシャトル(CV.大坪由佳)','グラスワンダー（CV.前田玲奈）','スペシャルウィーク（CV.和氣（注記、別名）あず未）']


def test_outside_separators_and_literal_protection():
    joined='、'.join(PARTICIPANTS)
    assert artists.split_name(joined)==PARTICIPANTS
    assert artists.split_name('A（CV.X; Y feat. Z）、B（CV.Q）')==['A（CV.X; Y feat. Z）','B（CV.Q）']
    assert artists.split_name('A(CV.X),B(CV.Y)')==['A(CV.X),B(CV.Y)']
    assert artists.split_name('A（CV.X），B（CV.Y）')==['A（CV.X），B（CV.Y）']
    assert artists.split_name('A（CV.X、B')==['A（CV.X、B']
    for name in ['AC/DC','Earth, Wind & Fire','STEINS;GATE','A (feat. B; C)']:
        assert artists.split_name(name)==[name]
        assert artists.collaboration_parts(name,set())==[name]
    credits,_=artists.parse({'artist':[joined]},{'ARTISTS':[joined]})
    assert [c['name'] for c in credits]==[joined]
    ident=str(uuid4())
    credits,_=artists.parse({'artist':[joined]},{'musicbrainz_artistid':[ident]})
    assert [c['name'] for c in credits]==[joined] and credits[0]['musicbrainz_id']==ident


def test_existing_japanese_index_upgrade_without_rescan(environment,monkeypatch):
    client,root,library,app=environment;joined='、'.join(PARTICIPANTS)
    path=root/'participants.wav';make_song(path,artist=joined)
    original=hashlib.sha256(path.read_bytes()).hexdigest()
    assert client.post(f'/api/libraries/{library}/scan').status_code==200
    current=artists.split_name
    # Simulate the previous parser's persisted aggregate, with the same files.
    with monkeypatch.context() as legacy:
        legacy.setattr(artists,'VERSION',3)
        legacy.setattr(artists,'split_name',lambda name:[name])
        with app.state.factory() as db:
            asset=db.scalar(select(FileAsset));aid=asset.id
            before=(asset.tags,asset.raw_tags,asset.release_track_id)
            artists.index_asset(db,asset,force=True);db.commit()
    assert artists.split_name is current
    assert artists.refresh_split_candidates(app.state.factory)==1
    assert artists.refresh_split_candidates(app.state.factory)==0
    rows=client.get('/api/browse/artists').json()['items']
    assert {a['name'] for a in rows}==set(PARTICIPANTS)
    for row in rows:
        detail=client.get('/api/browse/artists/'+row['id']).json()
        assert detail['tracks']==1 and detail['albums']==1 and detail['musicbrainz_id'] is None
    with app.state.factory() as db:
        asset=db.get(FileAsset,aid)
        assert (asset.tags,asset.raw_tags,asset.release_track_id)==before
        assert db.get(ArtistIndex,aid).values['artist_display']==[joined]
    assert hashlib.sha256(path.read_bytes()).hexdigest()==original


def test_manual_japanese_credit_survives_upgrade(environment):
    client,root,library,app=environment;joined='、'.join(PARTICIPANTS)
    make_song(root/'one.wav',artist='Original')
    client.post(f'/api/libraries/{library}/scan')
    with app.state.factory() as db:aid=db.scalar(select(FileAsset.id))
    url='/api/assets/'+aid+'/artists';version=client.get(url).json()['version']
    assert client.put(url,json={'expected_version':version,'credits':[{'name':joined,'role':'primary'}]}).status_code==200
    artists.refresh_split_candidates(app.state.factory)
    value=client.get(url).json()
    assert value['manual'] and value['artist']==[joined]


def test_search_and_separate_profile_selection(environment,monkeypatch):
    import core.artist_details as details
    client,root,library,app=environment
    make_song(root/'one.wav',artist=PARTICIPANTS[0]);client.post(f'/api/libraries/{library}/scan')
    aid=artists.identity(PARTICIPANTS[0]);url='/api/browse/artists/'+aid
    ident=str(uuid4());other=str(uuid4());calls=[]
    details._search_cache.clear()
    monkeypatch.setattr(details,'_search_candidates',lambda query:calls.append(query) or [dict(id=ident,name='Character',disambiguation='fictional character',type='Character',country='JP')])
    assert client.get(url).json()['info'] is None and not calls
    assert client.post(url+'/info').status_code==422
    result=client.post(url+'/info/search',json={'query':PARTICIPANTS[0]})
    assert result.status_code==200 and result.json()['candidates'][0]['id']==ident
    assert client.post(url+'/info/search',json={'query':PARTICIPANTS[0]}).status_code==200
    assert calls==[PARTICIPANTS[0]] and client.get(url).json()['info'] is None
    fetched=[]
    monkeypatch.setattr(details,'fetch_info',lambda selected:fetched.append(selected) or {'biography':'Selected description','links':[]})
    result=client.post(url+'/info',json={'musicbrainz_id':ident})
    assert result.status_code==200 and result.json()['info']['musicbrainz_id']==ident
    assert result.json()['musicbrainz_id'] is None
    assert client.post(url+'/info').status_code==200 and fetched==[ident]
    assert client.post(url+'/info',json={'musicbrainz_id':other}).status_code==200 and fetched==[ident,other]
    import httpx
    monkeypatch.setattr(details,'fetch_info',lambda selected:(_ for _ in ()).throw(httpx.ConnectError('unavailable')))
    assert client.post(url+'/info',json={'musicbrainz_id':str(uuid4())}).status_code==502
    assert client.get(url).json()['info']['musicbrainz_id']==other
    with app.state.factory() as db:
        assert db.get(Artist,aid).musicbrainz_id is None
        assert db.scalar(select(TrackArtist.artist_id))==aid
        assert db.get(ArtistProfile,aid).values['musicbrainz_id']==other
    assert client.post(url+'/info/search',json={'query':'   '}).status_code==422
    assert client.post(url+'/info',json={'musicbrainz_id':'not-a-uuid'}).status_code==422
    token=client.post('/api/tokens',json={'user_id':'restricted','library_ids':[]}).json()['token']
    assert client.post(url+'/info/search',json={'query':'Character'},headers={'Authorization':'Bearer '+token}).status_code==403
    assert client.post('/api/browse/artists/'+str(uuid4())+'/info/search',json={'query':'Character'}).status_code==404
    # Bound cached searches; saturation rejects new external work.
    for number in range(65):client.post(url+'/info/search',json={'query':'Query '+str(number)})
    assert len(details._search_cache)==64
    details._slots.acquire();details._slots.acquire()
    try:assert client.post(url+'/info/search',json={'query':'Uncached'}).status_code==429
    finally:details._slots.release();details._slots.release()
    details._search_cache.clear()


def test_musicbrainz_search_literal_query_and_response_bounds(monkeypatch):
    import core.artist_details as details
    ident=str(uuid4());calls=[]
    def read(path,params):
        calls.append((path,params))
        return {'artists':[{'id':ident,'name':'AC/DC','type':'Group','country':'AU'},
                           {'id':ident,'name':'Duplicate'},{'id':'invalid','name':'Unknown'}]}
    monkeypatch.setattr(details,'_musicbrainz_read',read)
    assert details._search_candidates('AC/DC OR artist:*')==[dict(id=ident,name='AC/DC',disambiguation='',type='Group',country='AU')]
    assert calls==[('',{'fmt':'json','query':'artist:"AC\\/DC OR artist\\:\\*"','limit':20})]
