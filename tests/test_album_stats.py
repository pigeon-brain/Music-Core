from sqlalchemy import select
from conftest import make_song
from core.albums import AlbumCatalog
from core.models import FileAsset, ReleaseTrack, ProviderUserState, CoreUserState, AlbumUserState, ListenEvent


def test_album_stats_aliases_recordings_permissions_and_fresh_preferences(environment):
    client, root, library, app = environment
    make_song(root / 'one/a.wav', title='First', album='One')
    make_song(root / 'one/b.wav', title='Second', album='One')
    assert client.post(f'/api/libraries/{library}/scan').status_code == 200
    with app.state.factory() as db:
        rows = db.execute(select(FileAsset, ReleaseTrack).join(ReleaseTrack)).all()
        first, second = rows
        release = first[1].release_id
        # Two encodings of one recording must not double the listening history.
        second[1].recording_id = first[1].recording_id
        for instance, count in [('nav-a', 7), ('nav-alias', 9), ('musicbee:a', 4)]:
            db.add(ProviderUserState(instance=instance, user_id='owner', asset_id=first[0].id,
                values={'imported_play_count':count, 'favorite':True, 'rating':4.5}))
        db.add(ProviderUserState(instance='nav-a', user_id='other', asset_id=first[0].id,
            values={'imported_play_count':99, 'favorite':False, 'rating':1.5}))
        for index in range(2):
            db.add(ListenEvent(event_id=f'test-{index}', user_id='owner', recording_id=first[1].recording_id,
                source='test', session_id='test', played_at='2026-01-01T00:00:00Z', listened_seconds=30))
        db.commit()
        read = lambda user='owner', scope=None: AlbumCatalog.user_stats(db, [library] if scope is None else scope, user, [release])
        assert read()[release] == {'play_count':15, 'favorite':True, 'rating':4.5, 'preference_version':0}
        assert read('other')[release]['play_count'] == 99
        assert read('other')[release]['rating'] == 1.5
        assert read(scope=[]) == {}
        # Reusing SQL expressions must never retain the previous request's user.
        assert read()[release]['play_count'] == 15
        db.add(CoreUserState(user_id='owner', recording_id=first[1].recording_id,
            values={'favorite':False, 'rating':0}))
        db.commit()
        assert read()[release]['favorite'] is False
        assert read()[release]['rating'] == 0
        assert read('other')[release]['rating'] == 1.5
        db.add(AlbumUserState(user_id='owner', release_id=release, values={'rating':2.5}, version=3))
        db.commit()
        assert read()[release]['rating'] == 2.5
        assert read()[release]['preference_version'] == 3
        first[0].status = second[0].status = 'missing'
        db.commit()
        # The public browse rejects unavailable albums even with a saved rating.
        assert client.get('/api/browse/albums?sort=rating').json()['total'] == 0
