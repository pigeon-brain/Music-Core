from conftest import make_song

def test_album_sort_is_global_and_preferences_are_isolated(environment):
    client,root,library,app=environment
    make_song(root/'alpha/a.wav',album='Alpha')
    make_song(root/'beta/b.wav',album='Beta')
    make_song(root/'beta/c.wav',title='Other',album='Beta')
    client.post(f'/api/libraries/{library}/scan')
    albums=client.get('/api/browse/albums?sort=title').json()['items']
    a,b=albums
    assert a['size_bytes']>0 and b['size_bytes']>a['size_bytes']
    assert client.get('/api/browse/albums?sort=title&descending=true&limit=1').json()['items'][0]['id']==b['id']
    assert client.get('/api/browse/albums?sort=count&descending=true&limit=1&offset=1').json()['items'][0]['id']==a['id']
    url=f"/api/browse/albums/{a['id']}/preferences"
    updated=client.patch(url,json={'expected_version':0,'rating':3.5,'favorite':True})
    assert updated.status_code==200,updated.text
    assert updated.json()=={'version':1,'rating':3.5,'favorite':True}
    assert client.patch(url,json={'expected_version':0,'rating':1.0}).status_code==409
    assert client.patch(url,json={'expected_version':1,'rating':3.2}).status_code==422
    ranked=client.get('/api/browse/albums?sort=rating&descending=true&limit=1').json()['items'][0]
    assert ranked['id']==a['id'] and ranked['rating']==3.5 and ranked['preference_version']==1
    assert client.get('/api/browse/albums?favorite=true').json()['total']==1
    # Album edits are separate from the representative song and other accounts.
    song=client.post('/api/catalog/query',json={'release_id':a['id']}).json()['items'][0]
    assert client.get(f"/api/assets/{song['id']}/preferences").json()['rating']==0
    other=client.post('/api/tokens',json={'user_id':'other','library_ids':[library]}).json()
    headers={'Authorization':'Bearer '+other['token']}
    assert client.get(url,headers=headers).json()['rating']==0
    denied=client.post('/api/tokens',json={'user_id':'denied','library_ids':[]}).json()
    headers={'Authorization':'Bearer '+denied['token']}
    assert client.patch(url,headers=headers,json={'expected_version':0,'rating':1.0}).status_code==404
    assert client.patch(url,json={'expected_version':1,'rating':0.0,'favorite':False}).status_code==200
    assert client.get('/api/browse/albums?favorite=true').json()['total']==0

def test_album_listening_counts_follow_song_history(environment):
    from core.models import ListenEvent,ReleaseTrack,FileAsset
    client,root,library,app=environment
    make_song(root/'a.wav')
    client.post(f'/api/libraries/{library}/scan')
    song=client.post('/api/catalog/query',json={}).json()['items'][0]
    user=client.get('/api/status').json()['user_id']
    with app.state.factory() as db:
        recording=db.get(ReleaseTrack,db.get(FileAsset,song['id']).release_track_id).recording_id
        db.add(ListenEvent(event_id='test-album-event',user_id=user,recording_id=recording,source='test',session_id='test',played_at='2026-10-03T00:00:00+00:00',listened_seconds=30))
        db.commit()
    assert client.get('/api/browse/albums?sort=play_count').json()['items'][0]['play_count']==1
