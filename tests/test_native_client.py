from conftest import make_song


def test_native_stream_checks_scope_on_every_request(environment):
    client, root, library, _ = environment
    make_song(root / 'native.wav')
    client.post(f'/api/libraries/{library}/scan')
    asset = client.post('/api/catalog/query', json={}).json()['items'][0]['id']
    scoped = client.post('/api/tokens', json={'user_id': 'phone', 'library_ids': [library]}).json()
    headers = {'Authorization': f"Bearer {scoped['token']}", 'Range': 'bytes=0-15'}
    url = f'/api/assets/{asset}/stream'
    result = client.get(url, headers=headers)
    assert result.status_code == 206
    assert result.content == (root / 'native.wav').read_bytes()[:16]
    assert client.head(url, headers=headers).status_code == 206
    assert client.get(url, headers={'Authorization': ''}).status_code == 401
    other = client.post('/api/tokens', json={'user_id': 'other', 'library_ids': []}).json()
    assert client.get(url, headers={'Authorization': f"Bearer {other['token']}"}).status_code == 404
    client.delete(f"/api/tokens/{scoped['id']}")
    assert client.get(url, headers=headers).status_code == 401


def test_playlist_detail_preserves_rule_and_does_not_cross_users(environment):
    client, _, library, _ = environment
    rule = {'kind': 'not', 'children': [{'kind': 'condition', 'field': 'genre', 'op': 'missing'}]}
    saved = client.post('/api/playlists', json={'name': 'Native smart', 'kind': 'SMART', 'rule': rule}).json()
    result = client.get(f"/api/playlists/{saved['id']}")
    assert result.status_code == 200
    assert result.json() == saved
    other = client.post('/api/tokens', json={'user_id': 'other', 'library_ids': [library]}).json()
    assert client.get(f"/api/playlists/{saved['id']}", headers={'Authorization': f"Bearer {other['token']}"}).status_code == 404
