import base64
import hashlib
from mutagen.id3 import APIC
from mutagen.wave import WAVE
from PIL import Image
from io import BytesIO
from test_state_imports import setup

def test_album_cover_removal_is_persistent_reversible_and_does_not_change_media(environment):
    client, music, library, app = environment
    client, library, app, assets = setup(environment)
    output = BytesIO(); Image.new('RGB', (32, 32), 'blue').save(output, 'PNG')
    audio = WAVE(music/'second.wav'); audio.tags.add(APIC(mime='image/png', type=3, data=output.getvalue())); audio.save()
    assert client.post(f'/api/libraries/{library}/scan').status_code == 200
    asset = assets['second.wav']; route = f'/api/assets/{asset}'
    original = hashlib.sha256((music/'second.wav').read_bytes()).hexdigest()
    assert client.get(route+'/artwork').status_code == 200
    assert client.get(route+'/artwork-state').json() == {'hidden': False, 'version': 0}
    assert client.patch(route+'/artwork-state', json={'hidden': True, 'expected_version': 0}).status_code == 200
    assert client.get(route+'/artwork').status_code == 204
    assert client.patch(route+'/artwork-state', json={'hidden': False, 'expected_version': 0}).status_code == 409
    assert client.get(route+'/artwork-state').json() == {'hidden': True, 'version': 1}
    assert client.patch(route+'/artwork-state', json={'hidden': False, 'expected_version': 1}).status_code == 200
    assert client.get(route+'/artwork').status_code == 200
    assert hashlib.sha256((music/'second.wav').read_bytes()).hexdigest() == original
    location = client.get(route+'/file-location').json()
    assert location['relative_path'] == 'second.wav' and location['library_id'] == library
    assert client.get('/api/assets/unknown/artwork-state').status_code == 404



def test_cover_override_keeps_original_and_renders_thumbnails(environment):
    client, _, _, assets = setup(environment)
    route = f"/api/assets/{assets['second.wav']}"
    output = BytesIO()
    Image.new('RGB', (3000, 3000), 'blue').save(output, 'JPEG')
    original = output.getvalue()

    saved = client.put(route+'/artwork-override', json={
        'expected_version': 0, 'content_base64': base64.b64encode(original).decode('ascii'),
    })
    assert saved.status_code == 200, saved.text
    assert saved.json() == {'hidden': False, 'version': 1, 'custom_artwork': True}

    response = client.get(route+'/artwork?size=0')
    assert response.status_code == 200
    assert response.headers['content-type'] == 'image/jpeg'
    assert response.headers['cache-control'] == 'private, no-store'
    assert response.content == original
    for size in (384, 960):
        thumbnail = client.get(route+f'/artwork?size={size}')
        assert thumbnail.status_code == 200
        assert thumbnail.headers['content-type'] == 'image/webp'
        with Image.open(BytesIO(thumbnail.content)) as image:
            assert image.size == (size, size)
