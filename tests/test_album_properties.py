import base64, hashlib
from io import BytesIO
from PIL import Image
from conftest import make_song


def test_manual_album_cover_is_shared_by_tracks_user_scoped_and_resettable(environment):
    client,root,library,app=environment
    make_song(root/'a.wav');make_song(root/'b.wav')
    client.post(f'/api/libraries/{library}/scan')
    tracks=sorted(client.post('/api/catalog/query',json={}).json()['items'],key=lambda t:t['path'])
    a,b=[t['id'] for t in tracks]
    before={p.name:hashlib.sha256(p.read_bytes()).hexdigest() for p in root.glob('*.wav')}
    Image.new('RGB',(200,160),'orange').save(root/'booklet-01.JPG')
    props=client.get(f'/api/assets/{a}/properties?album=true').json()
    assert props['total_tracks']==2 and len(props['tracks'])==2
    assert props['size_bytes']==(root/'a.wav').stat().st_size
    assert props['album_size_bytes']==sum(p.stat().st_size for p in root.glob('*.wav'))
    assert props['metadata']['channels']==1 and props['metadata']['sample_rate']==8000
    assert props['path']==str(root/'a.wav') and props['file_tags']['TALB']==['Evening']
    assert props['artwork_candidates'][0]['filename']=='booklet-01.JPG'
    route=f'/api/assets/{a}/artwork-override'
    assert client.put(route,json={'expected_version':0,'filename':'../secret.jpg'}).status_code==404
    assert client.put(route,json={'expected_version':0,'content_base64':'!!!'}).status_code==422
    assert client.put(route,json={'expected_version':0,'filename':'booklet-01.JPG'}).status_code==200
    first=client.get(f'/api/assets/{a}/artwork?size=384')
    assert first.status_code==200
    assert client.get(f'/api/assets/{b}/artwork?size=384').content==first.content
    assert client.get(f'/api/assets/{a}/artwork?size=384',headers={'If-None-Match':first.headers['etag']}).status_code==304
    assert client.put(route,json={'expected_version':0,'reset':True}).status_code==409
    other=client.post('/api/tokens',json={'user_id':'other','library_ids':[library]}).json()
    assert client.get(f'/api/assets/{a}/artwork?size=384',headers={'Authorization':'Bearer '+other['token']}).status_code==204
    forbidden=client.post('/api/tokens',json={'user_id':'forbidden','library_ids':[]}).json()
    assert client.get(f'/api/assets/{a}/properties',headers={'Authorization':'Bearer '+forbidden['token']}).status_code==404
    assert client.put(route,json={'expected_version':1,'reset':True},headers={'Authorization':'Bearer '+forbidden['token']}).status_code==404
    assert client.put(route,json={'expected_version':1,'reset':True}).status_code==200
    assert client.get(f'/api/assets/{b}/artwork?size=384').status_code==204
    assert before=={p.name:hashlib.sha256(p.read_bytes()).hexdigest() for p in root.glob('*.wav')}


def test_uploaded_cover_validates_image_and_survives_a_rescan(environment):
    client,root,library,_=environment
    make_song(root/'a.wav');client.post(f'/api/libraries/{library}/scan')
    asset=client.post('/api/catalog/query',json={}).json()['items'][0]['id']
    data=BytesIO();Image.new('RGB',(40,40),'blue').save(data,'PNG')
    route=f'/api/assets/{asset}/artwork-override'
    assert client.put(route,json={'expected_version':0,'content_base64':base64.b64encode(b'bad').decode()}).status_code==422
    assert client.put(route,json={'expected_version':0,'content_base64':base64.b64encode(data.getvalue()).decode()}).status_code==200
    saved=client.get(f'/api/assets/{asset}/artwork?size=384').content
    client.post(f'/api/libraries/{library}/scan')
    assert client.get(f'/api/assets/{asset}/artwork?size=384').content==saved
    assert client.get(f'/api/assets/{asset}/properties').json()['custom_artwork']


def test_large_jpeg_scans_use_decoder_draft_and_reject_oversized_original(environment):
    client,root,library,_=environment
    make_song(root/'a.wav')
    image=Image.new('RGB',(4500,5000),'green');image.save(root/'cover.jpg','JPEG');image.close()
    client.post(f'/api/libraries/{library}/scan')
    asset=client.post('/api/catalog/query',json={}).json()['items'][0]['id']
    for requested in (384,960):
        response=client.get(f'/api/assets/{asset}/artwork?size={requested}')
        assert response.status_code==200
        with Image.open(BytesIO(response.content)) as image:
            assert max(image.size)<=requested
    original=client.get(f'/api/assets/{asset}/artwork?size=0')
    assert original.status_code==413 and '2천만' in original.json()['detail']
    # Old compressed-size cap also rejected a valid small JPEG with trailing data.
    data=BytesIO();Image.new('RGB',(40,40),'red').save(data,'JPEG')
    (root/'cover.jpg').write_bytes(data.getvalue()+b'\0'*(8*1024*1024))
    assert client.get(f'/api/assets/{asset}/artwork?size=384').status_code==200


def test_symlink_cover_candidates_are_not_read(environment):
    import pytest
    client,root,library,_=environment
    make_song(root/'a.wav');client.post(f'/api/libraries/{library}/scan')
    outside=root.parent/'outside.jpg';Image.new('RGB',(20,20),'red').save(outside)
    try:(root/'cover.jpg').symlink_to(outside)
    except OSError:pytest.skip('Symlinks need Windows privileges')
    asset=client.post('/api/catalog/query',json={}).json()['items'][0]['id']
    assert client.get(f'/api/assets/{asset}/properties').json()['artwork_candidates']==[]
    assert client.put(f'/api/assets/{asset}/artwork-override',json={'expected_version':0,'filename':'cover.jpg'}).status_code==404
