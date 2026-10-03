import hashlib
import xml.etree.ElementTree as ET
from sqlalchemy import select
from conftest import make_song
from core.models import FileAsset, ApiToken, ListenEvent


def test_standard_saved_queue_is_persistent_account_scoped_and_does_not_touch_live_session(environment):
    client,root,library,app=environment
    make_song(root/'one.wav',title='One');make_song(root/'two.wav',title='Two')
    client.post(f'/api/libraries/{library}/scan')
    params=dict(u='owner',p='owner-secret-token-for-tests',c='other-player',f='json')
    songs=client.get('/rest/search3.view',params=params).json()['subsonic-response']['searchResult3']['song']
    ids=[s['id'] for s in songs]
    # Form transport with repeated IDs is the actual standard client contract.
    from urllib.parse import urlencode
    response=client.post('/rest/savePlayQueue.view',content=urlencode([('id',ids[0]),('id',ids[1]),('id',ids[0]),('current',ids[1]),('position','41250')]),headers={'Content-Type':'application/x-www-form-urlencoded'},params=params)
    assert response.json()['subsonic-response']['status']=='ok'
    restored=client.get('/rest/getPlayQueue.view',params=params).json()['subsonic-response']['playQueue']
    assert [t['id'] for t in restored['entry']]==[ids[0],ids[1],ids[0]]
    assert restored['current']==ids[1] and restored['position']==41250
    assert restored['changedBy']=='other-player'
    from core.models import PlaybackSession
    with app.state.factory() as db: assert list(db.scalars(select(PlaybackSession)))==[]
    invalid=client.get('/rest/savePlayQueue.view',params={**params,'id':ids[0],'current':'missing'}).json()['subsonic-response']
    assert invalid['status']=='failed'
    assert client.get('/rest/getPlayQueue.view',params=params).json()['subsonic-response']['playQueue']['current']==ids[1]
    assert client.get('/rest/savePlayQueue.view',params=params).json()['subsonic-response']['status']=='ok'
    assert client.get('/rest/getPlayQueue.view',params=params).json()['subsonic-response']['playQueue']['entry']==[]


def test_independent_client_catalog_stream_preferences_and_idempotent_scrobble(environment):
    client, root, library, app = environment
    make_song(root/'one.wav',title='One');make_song(root/'two.wav',title='Two')
    (root/'one.lrc').write_text('[00:01]first\n[00:02]second',encoding='utf-8')
    client.post(f'/api/libraries/{library}/scan')
    client.headers.pop('Authorization')
    params=dict(u='owner',p='owner-secret-token-for-tests',v='1.16.1',c='external-test',f='json')
    def api(endpoint,**values):
        response=client.get('/rest/'+endpoint+'.view',params={**params,**values})
        assert response.status_code==200,response.text
        data=response.json()['subsonic-response']; assert data['status']=='ok',data
        return data
    assert api('ping')['openSubsonic']
    assert api('getMusicFolders')['musicFolders']['musicFolder'][0]['id']==library
    artist=api('getArtists')['artists']['index'][0]['artist'][0]
    album=api('getArtist',id=artist['id'])['artist']['album'][0]
    songs=api('getAlbum',id=album['id'])['album']['song']
    assert [s['title'] for s in songs]==['One','Two']
    first=songs[0]['id']
    assert api('search3',query='One',artistCount=0,albumCount=0)['searchResult3']['song'][0]['id']==first
    assert api('getAlbumList2',type='alphabeticalByName')['albumList2']['album'][0]['id']==album['id']
    api('star',id=first);api('setRating',id=first,rating=4)
    assert api('getSong',id=first)['song']['userRating']==4
    assert api('getStarred2')['starred2']['song'][0]['id']==first
    stamp='1700000000000'
    api('scrobble',id=first,time=stamp);api('scrobble',id=first,time=stamp)
    with app.state.factory() as db:
        assert len(list(db.scalars(select(ListenEvent))))==1
    assert api('getSong',id=first)['song']['playCount']==1
    assert api('getAlbumList2',type='frequent')['albumList2']['album'][0]['id']==album['id']
    assert api('getAlbumList2',type='highest')['albumList2']['album'][0]['id']==album['id']
    assert api('getAlbumList2',type='recent')['albumList2']['album'][0]['id']==album['id']
    created=api('createPlaylist',name='External list',songId=[first,songs[1]['id']])['playlist']
    assert created['songCount']==2
    api('updatePlaylist',playlistId=created['id'],songIndexToRemove=[0],name='Changed')
    assert api('getPlaylists')['playlists']['playlist'][0]['songCount']==1
    assert api('getPlaylist',id=created['id'])['playlist']['entry'][0]['id']==songs[1]['id']
    api('deletePlaylist',id=created['id'])
    assert not api('getPlaylists')['playlists']['playlist']
    assert api('getLyricsBySongId',id=first)['lyricsList']['structuredLyrics'][0]['line'][0]=={'value':'first','start':1000}
    response=client.get('/rest/stream.view',params={**params,'id':first},headers={'Range':'bytes=0-99'})
    assert response.status_code==206 and response.content==(root/'one.wav').read_bytes()[:100]
    response=client.post('/rest/ping.view',data=params)
    assert response.json()['subsonic-response']['status']=='ok'
    response=client.get('/rest/ping.view',params={**params,'f':'xml'})
    assert ET.fromstring(response.content).get('status')=='ok'


def test_standard_api_never_uses_browser_trust_and_enforces_revocation_and_scope(environment):
    client,root,library,app=environment
    make_song(root/'one.wav');client.post(f'/api/libraries/{library}/scan')
    with app.state.factory() as db:
        aid=db.scalar(select(FileAsset.id)); token=ApiToken(user_id='visitor',digest=hashlib.sha256(b'visitor-key').hexdigest(),library_ids=[])
        db.add(token);db.commit();tid=token.id
    assert client.get('/rest/ping.view',params={'f':'json'}).json()['subsonic-response']['status']=='failed'
    response=client.get('/rest/getSong.view',params={'f':'json','apiKey':'visitor-key','id':aid})
    assert response.json()['subsonic-response']['status']=='failed'
    assert client.get('/rest/ping.view',params={'f':'json','apiKey':'visitor-key'}).json()['subsonic-response']['status']=='ok'
    assert client.get('/rest/ping.view',params={'f':'json','apiKey':'visitor-key','u':'visitor'}).json()['subsonic-response']['error']['code']==43
    with app.state.factory() as db:
        db.get(ApiToken,tid).revoked=True;db.commit()
    assert client.get('/rest/ping.view',params={'f':'json','apiKey':'visitor-key'}).json()['subsonic-response']['error']['code']==44
    salt='test-salt';t=hashlib.md5(('owner-secret-token-for-tests'+salt).encode()).hexdigest()
    assert client.get('/rest/ping.view',params={'f':'json','u':'owner','t':t,'s':salt}).json()['subsonic-response']['status']=='ok'
    assert client.get('/rest/getOpenSubsonicExtensions.view',params={'f':'json'}).json()['subsonic-response']['status']=='ok'
