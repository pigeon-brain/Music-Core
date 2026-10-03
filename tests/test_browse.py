import base64

from mutagen.id3 import APIC
from mutagen.wave import WAVE

from conftest import make_song

PNG = base64.b64decode('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jFz8AAAAASUVORK5CYII=')


def test_album_grouping_filter_and_library_scope(environment):
    client, root, library, app = environment
    make_song(root / 'album/a.wav', title='First')
    make_song(root / 'album/b.wav', title='Second')
    make_song(root / 'another/a.wav', album='Morning', artist='Other')
    client.post(f'/api/libraries/{library}/scan')
    albums = client.get('/api/browse/albums?sort=title').json()
    assert albums['total'] == 2
    assert [a['title'] for a in albums['items']] == ['Evening', 'Morning']
    evening = albums['items'][0]
    assert evening['count'] == 2 and evening['artists'] == ['Aimer']
    assert client.get('/api/browse/albums?query=ＡＩＭＥＲ').json()['total'] == 1
    assert len(client.get('/api/browse/albums?limit=1&offset=1').json()['items']) == 1
    items = client.post('/api/catalog/query', json={'release_id': evening['id']}).json()
    assert {t['metadata']['title'] for t in items['items']} == {'First', 'Second'}
    scoped = client.post('/api/tokens', json={'user_id': 'restricted', 'library_ids': []}).json()
    headers = {'Authorization': 'Bearer ' + scoped['token']}
    assert client.get('/api/browse/albums', headers=headers).json()['total'] == 0
    assert client.post('/api/catalog/query', json={'release_id': evening['id']}, headers=headers).json()['total'] == 0
    assert client.get('/api/browse/albums', headers={'Authorization': ''}).status_code == 401


def test_embedded_art_auth_revocation_missing_and_change(environment):
    client, root, library, app = environment
    path = root / 'one.wav'
    make_song(path)
    audio = WAVE(path)
    audio.tags.add(APIC(encoding=3, mime='image/png', type=3, data=PNG))
    audio.save()
    before = path.read_bytes()
    client.post(f'/api/libraries/{library}/scan')
    asset = client.post('/api/catalog/query', json={}).json()['items'][0]['id']
    url = f'/api/assets/{asset}/artwork'
    image = client.get(url)
    assert image.status_code == 200 and image.content == PNG
    assert image.headers['content-type'] == 'image/png'
    assert image.headers['cache-control'] == 'private, no-cache'
    assert path.read_bytes() == before
    scoped = client.post('/api/tokens', json={'user_id': 'listener', 'library_ids': [library]}).json()
    headers = {'Authorization': 'Bearer ' + scoped['token']}
    assert client.get(url, headers=headers).status_code == 200
    client.delete(f"/api/tokens/{scoped['id']}")
    assert client.get(url, headers=headers).status_code == 401
    denied = client.post('/api/tokens', json={'user_id': 'restricted', 'library_ids': []}).json()
    assert client.get(url, headers={'Authorization': 'Bearer ' + denied['token']}).status_code == 404
    audio.tags.delall('APIC')
    audio.save()
    assert client.get(url).status_code == 204
    audio.tags.add(APIC(encoding=3, mime='image/svg+xml', type=3, data=b'<svg><script>bad</script></svg>'))
    audio.save()
    assert client.get(url).status_code == 204
    root.rename(root.with_name('removed'))
    root.mkdir()
    assert client.get(url).status_code == 409


def test_folder_front_cover_fallback_stays_beside_track(environment):
    client, root, library, app = environment
    make_song(root / 'album/one.wav')
    (root / 'Front.png').write_bytes(PNG)
    client.post(f'/api/libraries/{library}/scan')
    asset = client.post('/api/catalog/query', json={}).json()['items'][0]['id']
    url = f'/api/assets/{asset}/artwork'
    assert client.get(url).status_code == 204  # Never use an ancestor's cover.
    (root / 'album/Front.PNG').write_bytes(PNG)
    response = client.get(url)
    assert response.status_code == 200 and response.content == PNG
    assert response.headers['content-type'] == 'image/png'
