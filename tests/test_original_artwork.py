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
