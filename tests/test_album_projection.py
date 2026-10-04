from sqlalchemy import select
from conftest import make_song
from core.models import AlbumProjectionItem, AlbumProjectionScope, FileAsset
from core.album_projection import scope_id


def test_projection_preserves_payload_and_rebuilds_only_on_catalog_change(environment):
    client, root, library, app = environment
    make_song(root/'a.wav', album='Ａlbum Straße')
    client.post(f'/api/libraries/{library}/scan')
    expected = client.get('/api/browse/albums').json()['items'][0]
    first = client.post('/api/browse/album-projection').json()
    assert first['rebuilt'] and first['scope_id'] == scope_id([library])
    with app.state.factory() as db:
        row = db.scalar(select(AlbumProjectionItem))
        assert row.title_key == 'album strasse'
        assert row.payload == {k:v for k,v in expected.items() if k not in {'play_count','favorite','rating','preference_version'}}
        source = db.get(FileAsset, expected['cover_id'])
        original = dict(source.tags)
    assert client.post('/api/browse/album-projection').json()['rebuilt'] is False
    with app.state.factory() as db:
        source = db.get(FileAsset, expected['cover_id'])
        assert source.tags == original
        source.status = 'missing'
        db.commit()
    assert client.post('/api/browse/album-projection').json()['count'] == 0
    with app.state.factory() as db:
        assert db.scalar(select(AlbumProjectionItem)) is None


def test_projection_rejects_unauthorized_and_bounds_permission_variants(environment):
    client, root, library, app = environment
    make_song(root/'a.wav')
    client.post(f'/api/libraries/{library}/scan')
    assert client.post('/api/browse/album-projection', headers={'Authorization':'Bearer invalid'}).status_code == 401
    # The caller cannot choose another user's library scope through the endpoint.
    token = client.post('/api/tokens',json={'user_id':'reader','library_ids':[]}).json()
    assert 'token' in token
    result = client.post('/api/browse/album-projection',headers={'Authorization':'Bearer '+token['token']}).json()
    assert result['count'] == 0 and result['scope_id'] == scope_id([])
    client.post('/api/browse/album-projection')
    with app.state.factory() as db:
        assert len(list(db.scalars(select(AlbumProjectionScope)))) == 2
