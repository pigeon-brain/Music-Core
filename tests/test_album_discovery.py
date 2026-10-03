from sqlalchemy import select
from sqlalchemy.orm import Session
from mutagen.wave import WAVE
from mutagen.id3 import TIT2
from conftest import make_song
from core.models import FileAsset,ReleaseTrack

def test_named_album_folder_groups_weeks_and_preserves_identity(environment):
    c,root,library,app=environment
    for course in ['머신러닝','데이터통신과네트워크']:
        for week in [2,3]:
            make_song(root/f'강의/{course}/{week:02d}주차/a.wav',title=f'{week:02d}주차',album=course)
    make_song(root/'별도 보관/머신러닝/02주차/a.wav',album='머신러닝')
    assert c.post(f'/api/libraries/{library}/scan').status_code==200
    albums=c.get('/api/browse/albums').json()['items']
    assert sorted(a['count'] for a in albums)==[1,2,2]
    with Session(app.state.engine) as db:
        before=set(db.execute(select(FileAsset.id,FileAsset.release_track_id,ReleaseTrack.recording_id).join(ReleaseTrack)).all())
    audio=WAVE(root/'강의/머신러닝/02주차/a.wav');audio.tags.add(TIT2(encoding=3,text='02주차 수정'));audio.save()
    make_song(root/'강의/머신러닝/04주차/a.wav',title='04주차',album='머신러닝')
    assert c.post(f'/api/libraries/{library}/scan').status_code==200
    assert sorted(a['count'] for a in c.get('/api/browse/albums').json()['items'])==[1,2,3]
    with Session(app.state.engine) as db:
        assert before<=set(db.execute(select(FileAsset.id,FileAsset.release_track_id,ReleaseTrack.recording_id).join(ReleaseTrack)).all())

def test_random_album_pages_filters_and_facets_are_scoped(environment):
    c,root,library,app=environment
    for i in range(30):make_song(root/f'album{i}/a.wav',album=f'Album {i}',artist='A' if i%2 else 'B',genre='Rock' if i%2 else 'Jazz')
    c.post(f'/api/libraries/{library}/scan')
    def page(seed,offset=0,**filters):return c.get('/api/browse/albums',params={'sort':'random','seed':seed,'limit':7,'offset':offset,**filters}).json()
    one=page('a');assert one==page('a')
    assert [a['id'] for a in one['items']]!=[a['id'] for a in page('b')['items']]
    ids=[a['id'] for offset in range(0,30,7) for a in page('a',offset)['items']]
    assert len(set(ids))==len(ids)==30
    facets=c.get('/api/browse/album-facets').json();assert facets['genres']==['Jazz','Rock']
    artist=next(a['id'] for a in facets['artists'] if a['name']=='A')
    filtered=page('a',artist_id=artist,genre='Rock',library_id=library,format='WAV')
    assert filtered['total']==15 and all(a['artists']==['A'] for a in filtered['items'])
    denied=c.post('/api/tokens',json={'user_id':'limited','library_ids':[]}).json()['token']
    headers={'Authorization':'Bearer '+denied}
    assert c.get('/api/browse/album-facets',headers=headers).json()=={'artists':[],'genres':[],'years':[],'formats':[],'libraries':[]}
    assert c.get('/api/browse/albums?sort=random&seed=a',headers=headers).json()['total']==0

def test_album_preference_filters_obey_core_override(environment):
    c,root,library,app=environment
    make_song(root/'one/a.wav',album='One');make_song(root/'two/a.wav',album='Two')
    c.post(f'/api/libraries/{library}/scan')
    asset=c.post('/api/catalog/query',json={}).json()['items'][0]['id']
    p=c.get(f'/api/assets/{asset}/preferences').json()
    r=c.patch(f'/api/assets/{asset}/preferences',json={'expected_version':p['version'],'operation_id':'96ae1e07-a471-46ae-b3db-ff77473ba1da','favorite':True,'rating':4.5})
    assert r.status_code==200,r.text
    assert c.get('/api/browse/albums?favorite=true&min_rating=4.5').json()['total']==1
    assert c.get('/api/browse/albums?favorite=false').json()['total']==1
