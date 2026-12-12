from io import BytesIO

import pytest
from mutagen.id3 import APIC
from mutagen.wave import WAVE
from PIL import Image

from core.artwork import OriginalArtworkError, original_artwork
from core.thumbnail_cache import ThumbnailCache, source_key
from core import thumbnail_cache as cache_module
from conftest import make_song
from test_remote_sources import connect


def raster(color='orange', size=(1800, 1400)):
    with Image.new('RGB', size, color) as image, BytesIO() as output:
        image.save(output, 'PNG')
        return output.getvalue()


@pytest.mark.parametrize('embedded', [False, True])
def test_original_response_preserves_bytes_without_rendering_or_revalidation(environment, monkeypatch, embedded):
    client, root, library, _ = environment
    path = root/'one.wav'
    make_song(path)
    before = raster()
    if embedded:
        audio = WAVE(path)
        audio.tags.add(APIC(encoding=3, mime='image/png', type=3, data=before))
        audio.save()
    else:
        (root/'cover.png').write_bytes(before)
    original_music = path.read_bytes()
    client.post(f'/api/libraries/{library}/scan')
    asset = client.post('/api/catalog/query', json={}).json()['items'][0]['id']
    endpoint = f'/api/assets/{asset}/artwork'
    thumbnail = client.get(endpoint+'?size=384')
    assert thumbnail.status_code == 200
    stored = {p.name: p.read_bytes() for p in (root.parent/'artwork').iterdir()}
    monkeypatch.setattr(Image.Image, 'load', lambda *args, **kwargs: pytest.fail('Original headers must not decode pixels'))
    full = client.get(endpoint+'?size=0', headers={'If-None-Match': '*'})
    assert full.status_code == 200 and full.content == before
    assert full.headers['content-type'] == 'image/png'
    assert full.headers['cache-control'] == 'private, no-store'
    assert full.headers['x-content-type-options'] == 'nosniff'
    assert 'etag' not in full.headers
    assert client.get(endpoint).content == before
    assert stored == {p.name: p.read_bytes() for p in (root.parent/'artwork').iterdir()}
    assert all(p.suffix == '.webp' for p in (root.parent/'artwork').iterdir())
    assert path.read_bytes() == original_music


def test_original_bypasses_legacy_disk_and_memory_entries(tmp_path, monkeypatch):
    audio = tmp_path/'one.wav'
    make_song(audio)
    cache = ThumbnailCache(tmp_path/'cache')
    key = source_key(audio, 0, True, '')
    old, current = raster('red'), raster('blue')
    cache.directory.mkdir()
    cache._disk_path(key).write_bytes(old)
    cache._remember(key, (old, 'image/png'))
    monkeypatch.setattr(cache_module, 'embedded_art', lambda *args: (current, 'image/png'))
    assert cache.get(audio, 0, embedded=True) == (current, 'image/png')
    assert cache.items[key][0][0] == old and not cache.pending


def test_album_folder_front_cover_drives_original_and_thumbnail(environment):
    client, root, library, _ = environment
    path = root/'one.wav'
    make_song(path)
    embedded = raster('blue', (192, 192))
    audio = WAVE(path)
    audio.tags.add(APIC(encoding=3, mime='image/png', type=3, data=embedded))
    audio.save()
    client.post(f'/api/libraries/{library}/scan')
    asset = client.post('/api/catalog/query', json={}).json()['items'][0]['id']
    endpoint = f'/api/assets/{asset}/artwork'
    previous = client.get(endpoint+'?size=384')
    assert previous.status_code == 200
    folder = raster('red', (3000, 3000))
    (root/'Front.PNG').write_bytes(folder)
    (root/'back.png').write_bytes(raster('green', (3500, 3500)))
    original = client.get(endpoint+'?size=0')
    assert original.status_code == 200 and original.content == folder
    thumbnail = client.get(endpoint+'?size=384', headers={'If-None-Match': previous.headers['etag']})
    assert thumbnail.status_code == 200
    with Image.open(BytesIO(thumbnail.content)) as image:
        assert image.size == (384, 384)
        red, green, blue = image.convert('RGB').getpixel((192, 192))
        assert red > 230 and green < 30 and blue < 30
    (root/'Front.PNG').write_bytes(raster('red', (128, 128)))
    assert client.get(endpoint+'?size=0').content == embedded


def test_original_disk_persistence_is_disabled(tmp_path):
    directory = tmp_path/'cache'
    directory.mkdir()
    cache = ThumbnailCache(directory)
    cache._write(('manual', '', '', 0), (raster(), 'image/png'))
    assert not list(directory.iterdir())


def test_original_header_limits_are_clear_and_do_not_decode_pixels(monkeypatch):
    # Pillow plugin initialization creates a tiny Palm prototype unrelated to
    # the supplied artwork; observe only subsequent artwork processing.
    Image.init()
    valid = raster(size=(4000, 5000))
    too_large = raster(size=(4001, 5000))
    monkeypatch.setattr(Image.Image, 'load', lambda *args, **kwargs: pytest.fail('Headers must not decode pixels'))
    assert original_artwork((valid, 'image/png'))[0] == valid
    with pytest.raises(OriginalArtworkError) as error:
        original_artwork((too_large, 'image/png'))
    assert error.value.status_code == 413
    with pytest.raises(OriginalArtworkError) as error:
        original_artwork((valid+b'\0'*(32*1024*1024), 'image/png'))
    assert error.value.status_code == 413
    with pytest.raises(OriginalArtworkError) as error:
        original_artwork((b'\x89PNG\r\n\x1a\ninvalid', 'image/png'))
    assert error.value.status_code == 422


def test_remote_original_omits_size_preserves_mime_and_refetches(environment):
    client, _, upstream, library, asset = connect(environment)
    upstream.cover = raster()
    endpoint = f'/api/assets/{asset}/artwork'
    thumbnail = client.get(endpoint+'?size=384')
    assert thumbnail.status_code == 200
    for _ in range(2):
        full = client.get(endpoint+'?size=0', headers={'If-None-Match': '*'})
        assert full.status_code == 200 and full.content == upstream.cover
        assert full.headers['content-type'] == 'image/png'
        assert full.headers['cache-control'] == 'private, no-store'
        assert 'etag' not in full.headers
    requests = [params for method, params, _ in upstream.requests if method == 'getCoverArt']
    assert len(requests) == 3 and requests[0]['size'] == '384'
    assert all('size' not in params for params in requests[1:])
    assert client.get(endpoint+'?size=384').content == thumbnail.content
    assert len([1 for method, _, _ in upstream.requests if method == 'getCoverArt']) == 3
    assert client.put('/api/sources/'+library, json={'name':'Remote', 'enabled':False}).status_code == 200
    assert client.get(endpoint+'?size=0').status_code == 409


def test_large_baseline_original_thumbnail_and_failed_upload(environment):
    import base64
    import shutil

    from core.artwork_large_jpeg import process_limit, supported

    if not process_limit() or not shutil.which('ffmpeg'):
        pytest.skip('requires Linux prlimit and FFmpeg with libwebp')

    client, root, library, _ = environment
    make_song(root/'large.wav')
    with Image.new('L', (10000, 12000), 160) as image, BytesIO() as output:
        image.save(output, 'JPEG')
        original = output.getvalue()
    truncated = original[:len(original)//2] + b'\xff\xd9'
    assert supported(original, 10000, 12000)
    assert supported(truncated, 10000, 12000)
    assert not supported(original[:-2], 10000, 12000)
    (root/'front.jpg').write_bytes(truncated)
    (root/'cover.jpg').write_bytes(original)
    client.post(f'/api/libraries/{library}/scan')
    asset = client.post('/api/catalog/query', json={}).json()['items'][0]['id']
    endpoint = f'/api/assets/{asset}/artwork'

    def expect_original():
        response = client.get(endpoint+'?size=0')
        assert response.status_code == 200
        assert response.headers['content-type'] == 'image/jpeg'
        assert response.content == original

    expect_original()
    for size in (384, 960):
        thumb = client.get(endpoint+f'?size={size}')
        assert thumb.status_code == 200
        with Image.open(BytesIO(thumb.content)) as image:
            assert image.size == ((size*5+3)//6, size)

    def upload(data):
        return client.put(endpoint+'-override', json={
            'expected_version': 0, 'content_base64': base64.b64encode(data).decode(),
        })

    assert upload(truncated).status_code == 422
    assert upload(original).status_code == 200
    expect_original()


@pytest.mark.parametrize(('width', 'height', 'accepted'), [
    (10000, 12000, True),
    (9000, 13000, True),
    (10001, 12000, False),
    (3000, 13001, False),
    (10000, 0, False),
])
def test_large_jpeg_profile_limits(width, height, accepted):
    from core.artwork_large_jpeg import supported

    jpeg = bytes.fromhex('ffd8 ffc0 000b 08') + height.to_bytes(2, 'big') + width.to_bytes(2, 'big')
    jpeg += bytes.fromhex('01011100 ffda 0008 010100003f00 1bff0037 ffd9')
    assert supported(jpeg, width, height) == accepted


def test_large_mp3_embedded_raster_is_preserved_and_over_limit_is_explicit(environment):
    import subprocess
    from mutagen.mp3 import MP3

    from core.artwork import resize_artwork
    from core.models import FileAsset

    client, root, library, app = environment
    with Image.new('L', (3000, 3000)) as image, BytesIO() as out:
        image.save(out, 'JPEG')
        small = out.getvalue()
    segment = b'\xff\xfe\xff\xff' + b'x' * 65533

    def with_padding(minimum):
        repeat = (minimum-len(small)+len(segment)-1)//len(segment)
        return small[:2] + segment*repeat + small[2:]

    accepted = with_padding(13*1024*1024)
    fixtures = {}
    for name, image in (('accepted', accepted), ('oversized', with_padding(32*1024*1024+1))):
        path = root/name/f'{name}.mp3'
        path.parent.mkdir()
        subprocess.run(['ffmpeg','-nostdin','-v','error','-f','lavfi','-i','anullsrc=r=44100:cl=mono',
                        '-t','0.25','-metadata',f'title={name}',str(path)], check=True, capture_output=True)
        audio = MP3(path)
        audio.tags.add(APIC(encoding=1, mime='image/jpeg', type=3, data=image))
        audio.save()
        fixtures[name] = path
    assert client.post(f'/api/libraries/{library}/scan').status_code == 200
    rows = client.post('/api/catalog/query', json={}).json()['items']
    assets = {row['metadata']['title']: row['id'] for row in rows}
    assert set(assets) == set(fixtures)
    endpoint = f"/api/assets/{assets['accepted']}/artwork"
    fallback = raster('red', (128, 128))
    path = fixtures['accepted']
    (path.parent/'cover.png').write_bytes(fallback)
    with app.state.factory() as db:
        revision = db.get(FileAsset, assets['accepted']).content_hash
    key = list(source_key(path, 384, True, revision))
    key[5] = 'webp-v5-folder-resolution'
    stale_cache = ThumbnailCache(root.parent/'artwork')
    old_thumbnail = resize_artwork((fallback, 'image/png'), 384)
    stale_cache._write(tuple(key), old_thumbnail)
    assert stale_cache._disk_path(tuple(key)).read_bytes() == old_thumbnail[0]
    original = client.get(endpoint+'?size=0')
    assert original.status_code == 200 and original.content == accepted
    thumbnail = client.get(endpoint+'?size=384')
    assert thumbnail.status_code == 200 and thumbnail.headers['content-type']=='image/webp'
    assert thumbnail.content != old_thumbnail[0]
    with Image.open(BytesIO(thumbnail.content)) as image:
        assert image.size == (384, 384)
        image.load()
    endpoint = f"/api/assets/{assets['oversized']}/artwork"
    for size in (0,384):
        assert client.get(endpoint+f'?size={size}').status_code == 413
