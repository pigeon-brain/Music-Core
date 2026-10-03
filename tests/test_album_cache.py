from io import BytesIO
from PIL import Image
from sqlalchemy import event, select
from conftest import make_song
from core.models import FileAsset, Library


def test_album_cache_avoids_tags_and_invalidates_on_scan_artist_edit_and_availability(environment):
    client, root, library, app = environment
    make_song(root / 'one/a.wav', artist='A')
    client.post(f'/api/libraries/{library}/scan')
    first = client.get('/api/browse/albums').json()
    queries = []
    def record(conn, cursor, statement, *args): queries.append(statement)
    event.listen(app.state.engine, 'before_cursor_execute', record)
    try:
        assert client.get('/api/browse/albums').json() == first
        artist=client.get('/api/browse/artists').json()['items'][0]
        queries.clear()
        assert client.get('/api/browse/albums',params={'artist_id':artist['id']}).json()['total']==1
        assert not any('track_artists' in q.lower() for q in queries)
        # Per-user scalar favorite/rating extraction is allowed; full tag JSON
        # and raw-tag blobs must still never be hydrated for an album page.
        import re
        assert not any(re.search(r'(?:SELECT |, )file_assets\.(?:tags|raw_tags)(?: AS \w+)?(?:,|\s+FROM)',q) for q in queries)
    finally:
        event.remove(app.state.engine, 'before_cursor_execute', record)
    make_song(root / 'two/b.wav', artist='B', album='Second')
    client.post(f'/api/libraries/{library}/scan')
    assert client.get('/api/browse/albums').json()['total'] == 2
    asset = client.post('/api/catalog/query', json={'query':'a.wav'}).json()['items'][0]['id']
    url = f'/api/assets/{asset}/artists'
    current = client.get(url).json()
    changed = client.put(url, json={'expected_version':current['version'], 'credits':[
        {'name':'Corrected', 'role':'primary', 'musicbrainz_id':None}]} )
    assert changed.status_code == 200, changed.text
    assert client.get('/api/browse/albums?query=Corrected').json()['total'] == 1
    with app.state.factory() as db:
        db.get(FileAsset, asset).status = 'missing'; db.commit()
    assert client.get('/api/browse/albums').json()['total'] == 1
    with app.state.factory() as db:
        db.get(Library, library).status = 'unavailable'; db.commit()
    assert client.get('/api/browse/albums').json()['total'] == 0


def test_thumbnail_revalidation_source_change_sizes_and_access(environment):
    client, root, library, app = environment
    make_song(root / 'a.wav')
    cover = root / 'cover.png'
    Image.new('RGB', (1400, 1000), 'purple').save(cover)
    client.post(f'/api/libraries/{library}/scan')
    asset = client.post('/api/catalog/query',json={}).json()['items'][0]['id']
    url = f'/api/assets/{asset}/artwork'
    before = cover.read_bytes()
    first = client.get(url+'?size=384')
    assert first.status_code == 200, first.text[:100]
    assert first.headers['content-type'] == 'image/webp'
    image = Image.open(BytesIO(first.content)); assert image.width == 384 and image.height < 384
    large = client.get(url+'?size=960')
    assert Image.open(BytesIO(large.content)).width == 960
    assert large.headers['etag'] != first.headers['etag']
    conditional = {'If-None-Match':first.headers['etag']}
    again = client.get(url+'?size=384', headers=conditional)
    assert again.status_code == 304 and not again.content
    assert client.get(url+'?size=12').status_code == 422
    denied = client.post('/api/tokens',json={'user_id':'denied','library_ids':[]}).json()
    assert client.get(url+'?size=384', headers={**conditional,'Authorization':'Bearer '+denied['token']}).status_code == 404
    client.delete('/api/tokens/'+denied['id'])
    assert client.get(url+'?size=384', headers={**conditional,'Authorization':'Bearer '+denied['token']}).status_code == 401
    assert cover.read_bytes() == before
    Image.new('RGB', (1400,1000), 'red').save(cover)
    updated = client.get(url+'?size=384',headers=conditional)
    assert updated.status_code == 200 and updated.headers['etag'] != first.headers['etag']
    cover.unlink()
    assert client.get(url+'?size=384').status_code == 204
