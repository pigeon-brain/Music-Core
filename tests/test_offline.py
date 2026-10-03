import hashlib
from uuid import uuid4

from conftest import make_song


def songs(environment):
    client, root, library, app = environment
    make_song(root / 'a.wav', title='A', genre='Jazz')
    make_song(root / 'b.wav', title='B', genre='Rock')
    client.post(f'/api/libraries/{library}/scan')
    return client, root, library, client.post('/api/catalog/query', json={}).json()['items']


def test_optional_metadata_is_versioned_private_and_cover_head_is_deduplicable(environment):
    client, root, library, tracks = songs(environment)
    image = b'\x89PNG\r\n\x1a\n' + b'fixture'
    (root / 'cover.png').write_bytes(image)
    (root / 'a.lrc').write_text('[00:01.00]first\n[00:03.50]second', encoding='utf-8')
    items = client.post('/api/offline/manifest', json={'asset_ids':[t['id'] for t in tracks]}).json()['items']
    limited = client.post('/api/tokens', json={'user_id':'limited-extras','library_ids':[]}).json()['token']
    for track in items:
        base = f"/api/offline/assets/{track['id']}"
        query = '?revision='+track['sha256']
        for kind in ['artwork', 'lyrics']:
            response = client.get(base+'/'+kind+query)
            assert response.status_code == 200
            assert hashlib.sha256(response.content).hexdigest() == response.headers['x-content-sha256']
            assert response.headers['cache-control'] == 'private, no-store'
            assert client.get(base+'/'+kind+'?revision='+'0'*64).status_code == 409
            assert client.get(base+'/'+kind+query, headers={'Authorization':'Bearer '+limited}).status_code == 404
        head = client.head(base+'/artwork'+query)
        assert head.content == b'' and int(head.headers['content-length']) == len(image)
        assert head.headers['x-content-sha256'] == hashlib.sha256(image).hexdigest()
        assert client.head(base+'/artwork'+query, headers={'Authorization':'Bearer '+limited}).status_code == 404
        if track['metadata']['title'] == 'A':
            lyrics = client.get(base+'/lyrics'+query).json()
            assert lyrics['synced'] and lyrics['lines'][1] == {'time':3.5, 'text':'second'}
            (root / 'a.lrc').write_text('[00:02.00]updated sidecar', encoding='utf-8')
            assert client.get(base+'/lyrics'+query).json()['lines'][0]['text'] == 'updated sidecar'
        else:
            assert client.get(base+'/lyrics'+query).json()['text'] == ''
        # Metadata reads never alter source bytes or the original download endpoint.
        source = client.get(track['content_url']).content
        assert hashlib.sha256(source).hexdigest() == track['sha256']
    (root / 'cover.png').unlink()
    for track in items:
        url = f"/api/offline/assets/{track['id']}/artwork?revision={track['sha256']}"
        assert client.get(url).status_code == 204 and client.head(url).status_code == 204


def test_manifest_deduplicates_storage_preserves_order_and_validates_original(environment):
    client, root, library, tracks = songs(environment)
    ids = [t['id'] for t in tracks]
    value = client.post('/api/offline/manifest', json={'asset_ids': [ids[1], ids[0], ids[1]]}).json()
    assert value['order'] == [ids[1], ids[0], ids[1]] and len(value['items']) == 2
    assert value['total_bytes'] == sum(p.stat().st_size for p in root.glob('*.wav'))
    assert all('path' not in item for item in value['items'])
    for item in value['items']:
        response = client.get(item['content_url'])
        assert response.status_code == 200
        assert len(response.content) == item['bytes']
        assert hashlib.sha256(response.content).hexdigest() == item['sha256']
        assert response.headers['etag'] == '"'+item['sha256']+'"'
        assert client.get(item['content_url'], headers={'Range': 'bytes=100-199'}).content == response.content[100:200]
    manifest2 = client.post('/api/offline/manifest', json={'asset_ids': [ids[1], ids[0], ids[1]]}).json()
    assert manifest2['revision'] == value['revision']
    target = next(item for item in value['items'] if item['id'] == ids[0])
    (root / 'a.wav').write_bytes((root / 'a.wav').read_bytes() + b'changed')
    assert client.get(target['content_url']).status_code == 409
    assert client.post('/api/offline/manifest', json={'asset_ids': [ids[0]]}).status_code == 409
    client.post(f'/api/libraries/{library}/scan')
    assert client.get(target['content_url']).status_code == 409


def test_smart_manifest_re_evaluates_and_enforces_ownership(environment):
    client, root, library, tracks = songs(environment)
    rule = {'kind':'condition','field':'genre','op':'eq','value':'Jazz'}
    playlist = client.post('/api/playlists', json={'name':'Offline Jazz','rule':rule}).json()
    body = {'playlist_id':playlist['id']}
    first = client.post('/api/offline/manifest', json=body).json()
    assert len(first['items']) == 1
    make_song(root / 'c.wav', title='C', genre='Jazz')
    client.post(f'/api/libraries/{library}/scan')
    second = client.post('/api/offline/manifest', json=body).json()
    assert len(second['items']) == 2 and second['revision'] != first['revision']
    assert first['source']['version'] == second['source']['version']
    token = client.post('/api/tokens', json={'user_id':'other','library_ids':[library]}).json()['token']
    assert client.post('/api/offline/manifest', json=body, headers={'Authorization':'Bearer '+token}).status_code == 404
    limited = client.post('/api/tokens', json={'user_id':'limited','library_ids':[]}).json()['token']
    assert client.get(second['items'][0]['content_url'], headers={'Authorization':'Bearer '+limited}).status_code == 404
    assert client.post('/api/offline/manifest', json={'asset_ids':[tracks[0]['id']]}, headers={'Authorization':'Bearer '+limited}).status_code == 404
    assert client.post('/api/offline/manifest', json={}).status_code == 422
    assert client.post('/api/offline/manifest', json={**body,'asset_ids':[tracks[0]['id']]}).status_code == 422


def test_offline_preferences_retry_is_idempotent_and_conflicts_are_explicit(environment):
    client, _, _, tracks = songs(environment)
    path = '/api/assets/'+tracks[0]['id']+'/preferences'
    operation = {'operation_id':str(uuid4()),'expected_version':0,'favorite':True,'rating':4}
    first = client.patch(path,json=operation)
    assert first.status_code == 200 and first.json()['version'] == 1
    assert client.patch(path,json=operation).json() == first.json()
    assert client.patch(path,json={**operation,'rating':5}).status_code == 409
    newer = client.patch(path,json={'expected_version':1,'rating':2}).json()
    assert newer['version'] == 2
    assert client.patch(path,json=operation).json() == first.json()  # Receipt acknowledges the original operation.
    assert client.get(path).json()['rating'] == 2  # It never reapplies an old operation.
    assert client.patch(path,json={**operation,'operation_id':str(uuid4())}).status_code == 409


def test_large_manifest_batches_database_reads_and_keeps_effective_preferences(environment):
    from sqlalchemy import event
    client, root, library, app = environment
    for i in range(24):
        make_song(root / f'{i}.wav', title=f'Song {i}', genre='Jazz')
    client.post(f'/api/libraries/{library}/scan')
    tracks = client.post('/api/catalog/query', json={}).json()['items']
    first = tracks[0]['id']
    client.patch(f'/api/assets/{first}/preferences', json={'expected_version':0, 'favorite':True, 'rating':5})
    reads = []
    def observe(connection, cursor, statement, parameters, context, executemany):
        if statement.lstrip().upper().startswith('SELECT'):
            reads.append(statement)
    event.listen(app.state.engine, 'before_cursor_execute', observe)
    try:
        response = client.post('/api/offline/manifest', json={'asset_ids':[t['id'] for t in tracks]})
    finally:
        event.remove(app.state.engine, 'before_cursor_execute', observe)
    assert response.status_code == 200
    assert len(response.json()['items']) == 24
    assert len(reads) <= 12, len(reads)
    stored = next(t for t in response.json()['items'] if t['id'] == first)
    assert stored['preferences'] == client.get(f'/api/assets/{first}/preferences').json()
