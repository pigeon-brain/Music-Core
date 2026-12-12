from uuid import uuid4
from pathlib import Path
import hashlib

from mutagen.wave import WAVE
from mutagen.id3 import TXXX, TPE1, TPE2, TCOM
from sqlalchemy import select, func
from conftest import make_song
from core.artists import parse, index_asset, backfill
from core.models import Artist, ArtistIndex, TrackArtist, FileAsset
from core.discovery import artist_keys
from test_playback import changed


def scan(client, library):
    r = client.post(f'/api/libraries/{library}/scan')
    assert r.status_code == 200 and not r.json()['errors'], r.text


def test_artist_entities_many_to_many_and_full_scope(environment):
    client, root, library, app = environment
    for i, names in enumerate([['A'], ['A', 'B'], ['A', 'C'], ['A', 'B', 'C']]):
        path = root / f'{i}.wav'
        make_song(path, title=f'곡 {i}', artist=' & '.join(names))
        audio = WAVE(path)
        audio.tags.add(TXXX(encoding=3, desc='ARTISTS', text=names))
        audio.save()
    original = {p: hashlib.sha256(p.read_bytes()).hexdigest() for p in root.glob('*.wav')}
    scan(client, library)
    artists = client.get('/api/browse/artists').json()['items']
    assert {a['name']:a['tracks'] for a in artists} == {'A':4, 'B':2, 'C':2}
    artist = next(a for a in artists if a['name'] == 'A')
    tracks = client.post('/api/catalog/query', json={'artist_id':artist['id'],'limit':1}).json()
    assert tracks['total'] == 4 and len(tracks['items']) == 1
    assert client.get('/api/browse/albums', params={'artist_id':artist['id']}).json()['total'] == 1
    smart = client.post('/api/catalog/query', json={'rule':{'kind':'condition','field':'artist','op':'eq','value':'A'}}).json()
    assert smart['total'] == 4
    state = client.put('/api/playback/current').json()
    state = changed(client, state, 'replace', source={'catalog':{'kind':'artist','artist_id':artist['id']}},random_start=True)
    assert state['queue_count'] == 4
    assert all(artist['id'] in e['track']['metadata']['artist_ids'] for e in state['queue'])
    with app.state.factory() as db:
        assert db.scalar(select(func.count()).select_from(Artist)) == 3
        assert db.scalar(select(func.count()).select_from(TrackArtist)) == 8
    assert all(hashlib.sha256(p.read_bytes()).hexdigest() == digest for p, digest in original.items())
    scan(client, library)
    assert client.get('/api/browse/artists').json()['items'] == artists


def test_mbid_identity_aliases_homonyms_and_role_order(environment):
    client, root, library, app = environment
    shared, other = str(uuid4()), str(uuid4())
    for i, (name, ident) in enumerate([('A',shared),('Alias',shared),('A',other)]):
        path = root / f'{i}.wav';make_song(path, title=f'Track {i}', artist=name)
        audio = WAVE(path)
        audio.tags.add(TXXX(encoding=3, desc='MusicBrainz Artist Id', text=[ident]))
        audio.tags.add(TPE2(encoding=3, text=name))
        audio.save()
    scan(client, library)
    rows = client.get('/api/browse/artists').json()['items']
    assert len(rows) == 2
    for offset, expected in enumerate(rows):
        page = client.get('/api/browse/artists', params={'limit': 1, 'offset': offset}).json()
        assert page['total'] == 2
        assert page['items'][0]['id'] == expected['id']
        assert page['items'][0]['homonym'] is True
    same = next(a for a in rows if a['musicbrainz_id'] == shared)
    assert same['tracks'] == 2
    assert client.get('/api/browse/artists',params={'query':'Alias'}).json()['items'][0]['id'] == same['id']
    assert client.get('/api/browse/artists',params={'query':'Alias'}).json()['items'][0]['tracks'] == 2
    assert client.get('/api/browse/artists',params={'query':'Alias'}).json()['items'][0]['homonym'] is False
    tracks = client.post('/api/catalog/query',json={'artist_id':same['id']}).json()['items']
    assert len(tracks) == 2 and len({tuple(artist_keys(t)) for t in tracks}) == 1
    with app.state.factory() as db:
        assert len(set(db.scalars(select(TrackArtist.artist_id)))) == 2


def test_punctuation_and_bad_id_alignment_are_not_guessed():
    ids = [str(uuid4()), str(uuid4())]
    names = ['Earth, Wind & Fire', 'AC/DC', 'STEINS;GATE']
    credits, issues = parse({'artist':names}, {})
    assert [c['name'] for c in credits] == names and not issues
    credits, issues = parse({'artist':['A & B']}, {'TXXX:MusicBrainz Artist Id':ids})
    assert [c['name'] for c in credits] == ['A & B']
    assert credits[0]['musicbrainz_id'] is None and issues == ['primary:mbid_mismatch']
    credits, issues = parse({'artist':['A','B']},{'MUSICBRAINZ_ARTISTID':[ids[0],'bad']})
    assert all(c['musicbrainz_id'] is None for c in credits)


def test_safe_separators_preserve_structured_names_and_mbid():
    credits,issues=parse({'artist':['A; B feat. C']}, {})
    assert [c['name'] for c in credits]==['A','B','C'] and not issues
    credits,_=parse({}, {'ARTISTS':['Literal; Name','A feat. B']})
    assert [c['name'] for c in credits]==['Literal; Name','A feat. B']
    ident=str(uuid4())
    credits,_=parse({'artist':['Literal; Name']},{'MUSICBRAINZ_ARTISTID':[ident]})
    assert len(credits)==1 and credits[0]['musicbrainz_id']==ident


def test_blank_artist_tag_slots_do_not_attach_ids():
    first, second = str(uuid4()), str(uuid4())
    credits, issues = parse({}, {
        'ARTISTS': ['First', '\u3000', 'Second'],
        'MUSICBRAINZ_ARTISTID': [first, second],
        'ALBUMARTISTS': ['First', 'Second'],
        'MUSICBRAINZ_ALBUMARTISTID': [first, None, second],
    })
    assert issues == ['primary:mbid_mismatch', 'album:mbid_mismatch']
    assert [(c['name'], c['musicbrainz_id']) for c in credits] == [('First', None), ('Second', None)] * 2


def test_artist_split_rechecks_changed_evidence(environment):
    client, root, library, app = environment
    compound = root / 'compound.wav'
    support = root / 'support.wav'
    make_song(compound, artist='Alpha & Beta')
    original = compound.read_bytes()

    def update_evidence(names):
        make_song(support, artist=' / '.join(names))
        audio = WAVE(support)
        audio.tags.add(TXXX(encoding=3, desc='ARTISTS', text=names))
        audio.save()
        scan(client, library)

    def credits():
        with app.state.factory() as db:
            asset = db.scalar(select(FileAsset).where(FileAsset.relative_path == compound.name))
            row = db.get(ArtistIndex, asset.id)
            return row.values['artist'], asset.id, row.version

    update_evidence(['Alpha', 'Beta'])
    names, asset_id, _ = credits()
    assert names == ['Alpha', 'Beta']
    for support_names, expected in [
        (['Alpha', 'Beta', 'Alpha & Beta'], ['Alpha & Beta']),
        (['Alpha', 'Beta'], ['Alpha', 'Beta']),
        (['Unrelated'], ['Alpha & Beta']),
    ]:
        update_evidence(support_names)
        names, current_id, version = credits()
        assert (names, current_id) == (expected, asset_id)
        scan(client, library)
        assert credits() == (expected, asset_id, version)
    assert compound.read_bytes() == original


def test_bulk_split_scope_roles_cas_cache_and_read_only_files(environment):
    client,root,library,app=environment
    for i in range(2):
        make_song(root/f'{i}.wav',artist='A & B',album=f'Album {i}')
        audio=WAVE(root/f'{i}.wav');audio.tags.add(TPE2(encoding=3,text='A & B'));audio.save()
    hashes={p:hashlib.sha256(p.read_bytes()).hexdigest() for p in root.glob('*.wav')}
    scan(client,library)
    combined=client.get('/api/browse/artists').json()['items'][0]
    url=f"/api/browse/artists/{combined['id']}/split"
    assert client.get('/api/browse/albums',params={'artist_id':combined['id']}).json()['total']==2
    preview=client.get(url).json();assert preview['tracks']==2
    forbidden=client.post('/api/tokens',json={'user_id':'reader','library_ids':[library]}).json()['token']
    body={'names':['A','B'],'expected_revision':preview['revision']}
    assert client.post(url,json=body,headers={'Authorization':'Bearer '+forbidden}).status_code==403
    assert client.post(url,json={**body,'names':['A',' a ']}).status_code==422
    review=client.post(url+'-preview',json=body)
    assert review.status_code==200,review.text
    assert review.json()['total']==2
    body['preview_revision']=review.json()['preview_revision']
    result=client.post(url,json=body);assert result.status_code==200,result.text
    assert client.post(url,json=body).status_code==409
    for artist in result.json()['artists']:
        assert client.get('/api/browse/albums',params={'artist_id':artist['id']}).json()['total']==2
        tracks=client.post('/api/catalog/query',json={'artist_id':artist['id']}).json()['items']
        assert len(tracks)==2 and all(t['metadata']['album_artist']==['A','B'] for t in tracks)
    scan(client,library)
    assert {a['name'] for a in client.get('/api/browse/artists').json()['items']}=={'A','B'}
    assert all(hashlib.sha256(p.read_bytes()).hexdigest()==h for p,h in hashes.items())


def test_mp4_freeform_bytes_and_vorbis_arrays():
    from core.scanner import text_values
    ident = str(uuid4())
    raw = {k:text_values(v) for k,v in {'©ART':['A & B'], '----:com.apple.iTunes:ARTISTS':[b'A',b'B'],
        '----:com.apple.iTunes:MusicBrainz Artist Id':[ident.encode(),str(uuid4()).encode()]}.items()}
    credits, issues = parse({},raw)
    assert [c['name'] for c in credits] == ['A','B'] and credits[0]['musicbrainz_id'] == ident and not issues
    credits, _ = parse({}, {'ARTIST':['A','B'],'COMPOSER':['C']})
    assert [(c['name'],c['role'],c['position']) for c in credits] == [('A','primary',0),('B','primary',1),('C','composer',0)]


def test_manual_credit_cas_retry_restore_rescan_and_permissions(environment):
    client, root, library, app = environment
    path=root/'one.wav';make_song(path,artist='A; B')
    scan(client,library)
    track=client.post('/api/catalog/query',json={}).json()['items'][0]
    url=f"/api/assets/{track['id']}/artists"
    before=client.get(url).json()
    credits=[{'name':'A','role':'primary','musicbrainz_id':None}, {'name':'B','role':'featured','musicbrainz_id':None},
             {'name':'C','role':'composer','musicbrainz_id':None}]
    body={'expected_version':before['version'],'credits':credits}
    first=client.put(url,json=body);assert first.status_code==200,first.text
    assert client.put(url,json=body).json() == first.json()
    assert client.put(url,json={**body,'credits':credits[:1]}).status_code==409
    assert [(c['name'],c['role']) for c in first.json()['artist_credits']] == [(c['name'],c['role']) for c in credits]
    assert client.post('/api/catalog/query',json={'query':'B'}).json()['items'][0]['metadata']['artist'] == ['A','B']
    make_song(path,artist='New source')
    scan(client,library)
    current=client.get(url).json()
    assert current['manual'] and current['artist']==['A','B']
    restored=client.put(url,json={'expected_version':current['version'],'credits':None}).json()
    assert not restored['manual'] and restored['artist']==['New source']
    token=client.post('/api/tokens',json={'user_id':'scoped','library_ids':[]}).json()['token']
    headers={'Authorization':'Bearer '+token}
    assert client.get(url,headers=headers).status_code==404
    assert client.put(url,json=body,headers=headers).status_code==403
    assert client.get('/api/browse/artists',headers=headers).json()['total']==0
    artist_id=restored['artist_credits'][0]['id']
    assert client.post('/api/catalog/query',json={'artist_id':artist_id},headers=headers).json()['total']==0


def test_backfill_preserves_original_tables_and_is_repeatable(environment):
    from sqlalchemy import delete
    client,root,library,app=environment
    make_song(root/'one.wav',artist=['A','B']);scan(client,library)
    with app.state.factory() as db:
        asset=db.scalar(select(FileAsset))
        before={c.name:getattr(asset,c.name) for c in FileAsset.__table__.columns}
        db.execute(delete(TrackArtist));db.execute(delete(ArtistIndex));db.execute(delete(Artist));db.commit()
    assert backfill(app.state.factory)==1 and backfill(app.state.factory)==0
    with app.state.factory() as db:
        asset=db.scalar(select(FileAsset))
        assert before=={c.name:getattr(asset,c.name) for c in FileAsset.__table__.columns}
    assert client.get('/api/browse/artists').json()['total']==2


def test_restoring_manual_credits_retains_recovered_mp4_tag_data(environment):
    client,root,library,app=environment
    make_song(root/'one.wav',artist='A & B');scan(client,library)
    with app.state.factory() as db:
        asset=db.scalar(select(FileAsset))
        ident=asset.id
        index_asset(db,asset,raw_override={'----:com.apple.iTunes:ARTISTS':['A','B']});db.commit()
    url=f'/api/assets/{ident}/artists';old=client.get(url).json()
    changed=client.put(url,json={'expected_version':old['version'],'credits':[{'name':'Manual','role':'primary'}]}).json()
    result=client.put(url,json={'expected_version':changed['version'],'credits':None}).json()
    assert result['artist']==['A','B']


def test_scoped_artist_aliases_do_not_expose_other_libraries(environment):
    client,root,library,app=environment
    ident=str(uuid4());make_song(root/'one.wav',artist='Visible Alias')
    audio=WAVE(root/'one.wav');audio.tags.add(TXXX(encoding=3,desc='MusicBrainz Artist Id',text=ident));audio.save()
    scan(client,library)
    with app.state.factory() as db:
        artist=db.scalar(select(Artist));artist.name='Hidden Canonical Name';artist.name_key='hidden canonical name';db.commit()
    token=client.post('/api/tokens',json={'user_id':'one_library','library_ids':[library]}).json()['token']
    headers={'Authorization':'Bearer '+token}
    result=client.get('/api/browse/artists',headers=headers).json()
    assert result['items'][0]['name']=='Visible Alias'
    assert client.get('/api/browse/artists?query=Hidden',headers=headers).json()['total']==0


def test_homonyms_in_one_credit_preserve_name_id_alignment():
    from core.artists import project, identity
    identifiers=[str(uuid4()),str(uuid4())]
    credits,_=parse({'artist':['Same','Same']},{'musicbrainz_artistid':identifiers})
    credits=[{**c,'id':identity(c['name'],c['musicbrainz_id'])} for c in credits]
    value=project(credits,{},[])
    assert value['artist']==['Same','Same'] and len(set(value['artist_ids']))==2
