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
