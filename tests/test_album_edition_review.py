import hashlib

from mutagen.id3 import TXXX
from mutagen.wave import WAVE
from sqlalchemy import select

from conftest import make_song
from core.album_groups import manual_album_edition_anchor
from core.models import (AlbumUserState, ArtworkOverride, ArtworkState, CoreUserState, FileAsset,
                         Library, PlaybackSession, Playlist, Recording, Release, ReleaseRedirect, ReleaseTrack,
                         RemoteSource)
from core.scanner import album_scope_key


FIRST = '00000000-0000-4000-8000-000000000a01'
SECOND = '00000000-0000-4000-8000-000000000a02'


def write_track(path, edition):
    make_song(path, title=path.stem, artist='Synthetic', album='Synthetic Album')
    audio = WAVE(path)
    audio.tags.add(TXXX(encoding=3, desc='MusicBrainz Album Id', text=edition))
    audio.save()


def mixed_album(environment):
    client, root, library, app = environment
    for file, edition in (('first.wav', FIRST), ('second.wav', SECOND)):
        write_track(root / 'Synthetic Album' / file, edition)
    assert client.post(f'/api/libraries/{library}/scan').json()['added'] == 2
    with app.state.factory() as db:
        assets = list(db.scalars(select(FileAsset).order_by(FileAsset.relative_path)))
        tracks = [db.get(ReleaseTrack, asset.release_track_id) for asset in assets]
        assert tracks[0].release_id != tracks[1].release_id
        original = tracks[0].release_id
        tracks[1].release_id = original
        identities = [(asset.id, track.id, track.recording_id) for asset, track in zip(assets, tracks, strict=True)]
        db.commit()
    return original, identities


def routes(asset):
    prefix = f'/api/assets/{asset}/album-edition-'
    return prefix + 'preview', prefix + 'apply'


def request_body(revision, edition=FIRST, acknowledge=True):
    return dict(preview_revision=revision, keep_musicbrainz_release_id=edition,
                acknowledge_shared_state=acknowledge)


def test_explicit_edition_correction_preserves_state_and_track_identities(environment):
    client, root, library, app = environment
    original, identities = mixed_album(environment)
    asset, track, recording = identities[0]
    other_asset, other_track, other_recording = identities[1]
    preview, apply = routes(asset)
    factory = app.state.factory
    digest = hashlib.sha256(b'synthetic cover').hexdigest()
    queue = [{'id': 'first', 'asset_id': other_asset}, {'id': 'second', 'asset_id': other_asset}]
    with factory() as db:
        db.add_all([
            AlbumUserState(user_id='owner', release_id=original, values={'favorite': True}, version=3),
            AlbumUserState(user_id='listener', release_id=original, values={'rating': 4}, version=5),
            ArtworkState(user_id='listener', release_id=original, hidden=True, version=4),
            ArtworkOverride(user_id='listener', release_id=original, data=b'synthetic cover', digest=digest),
            CoreUserState(user_id='listener', recording_id=other_recording, values={'favorite': True}, version=2),
            Playlist(id='synthetic-playlist', owner_id='owner', name='Synthetic', kind='static', entries=[other_asset]),
            PlaybackSession(id='synthetic-queue', owner_id='owner', name='Synthetic', queue=queue,
                            current_entry_id='second', version=6, queue_version=8),
        ])
        previous_revision = db.get(Library, library).catalog_revision
        db.commit()
    reader = client.post('/api/tokens', json={'user_id': 'reader', 'library_ids': [library]}).json()['token']
    reader_headers = {'Authorization': 'Bearer ' + reader}
    assert client.get('/api/status').json()['capabilities']['album_edition_review'] is True
    assert client.get('/api/status', headers=reader_headers).json()['admin'] is False
    assert client.get(preview, headers=reader_headers).status_code == 403
    response = client.get(preview)
    assert response.status_code == 200 and response.headers['cache-control'] == 'no-store'
    data = response.json()
    assert data['status'] == 'ready' and data['total'] == 2
    assert [row['musicbrainz_release_id'] for row in data['groups']] == [FIRST, SECOND]
    assert data['impact'] == {'album_preference_rows': 2, 'artwork_state_rows': 1, 'artwork_override_rows': 1}
    stale = data['preview_revision']
    assert client.post(apply, json=request_body(stale, acknowledge=False)).status_code == 422
    with factory() as db:
        db.get(AlbumUserState, ('listener', original)).version += 1
        db.commit()
    assert client.get(preview, params={'offset': 1, 'preview_revision': stale}).status_code == 409
    assert client.post(apply, json=request_body(stale)).status_code == 409
    fresh = client.get(preview).json()['preview_revision']
    assert client.post(apply, json=request_body(fresh, edition='00000000-0000-4000-8000-000000000a03')).status_code == 422
    result = client.post(apply, json=request_body(fresh, edition=SECOND))
    assert result.status_code == 200 and result.headers['cache-control'] == 'no-store'
    moved, kept = result.json()['groups']
    assert kept['release_id'] == original and moved['release_id'] != original
    with factory() as db:
        assert db.get(FileAsset, asset).release_track_id == track
        assert db.get(ReleaseTrack, track).recording_id == recording
        assert db.get(ReleaseTrack, track).release_id == moved['release_id']
        assert db.get(FileAsset, other_asset).release_track_id == other_track
        assert db.get(ReleaseTrack, other_track).recording_id == other_recording
        assert db.get(ReleaseTrack, other_track).release_id == original
        assert db.get(AlbumUserState, ('listener', original)).values == {'rating': 4}
        assert db.get(AlbumUserState, ('listener', original)).version == 6
        assert db.get(AlbumUserState, ('owner', original)).values == {'favorite': True}
        assert db.get(ArtworkState, ('listener', original)).hidden is True
        assert db.get(ArtworkOverride, ('listener', original)).data == b'synthetic cover'
        assert db.get(ArtworkOverride, ('listener', moved['release_id'])) is None
        assert db.get(CoreUserState, ('listener', other_recording)).values == {'favorite': True}
        assert db.get(Playlist, 'synthetic-playlist').entries == [other_asset]
        playback = db.get(PlaybackSession, 'synthetic-queue')
        assert (playback.queue, playback.current_entry_id, playback.version, playback.queue_version) == (queue, 'second', 7, 9)
        assert db.get(Library, library).catalog_revision == previous_revision + 1
        scope = album_scope_key('Synthetic Album/first.wav', 'Synthetic Album')
        assert db.get(Release, moved['release_id']).grouping_key.startswith(manual_album_edition_anchor(scope, FIRST))
    assert client.post(apply, json=request_body(fresh)).status_code == 409
    assert client.get(preview).json()['status'] == 'not_mixed'
    write_track(root / 'Synthetic Album' / 'added.wav', FIRST)
    assert client.post(f'/api/libraries/{library}/scan').json()['added'] == 1
    with factory() as db:
        new = db.scalar(select(FileAsset).where(FileAsset.relative_path == 'Synthetic Album/added.wav'))
        assert db.get(ReleaseTrack, new.release_track_id).release_id == moved['release_id']


def test_blocked_evidence_and_fixed_pagination(environment):
    client, _, library, app = environment
    original, identities = mixed_album(environment)
    preview, apply = routes(identities[0][0])
    factory = app.state.factory
    with factory() as db:
        exemplar = db.get(FileAsset, identities[0][0])
        for index in range(21):
            tags = {**exemplar.tags, 'musicbrainz_release_id': [FIRST, SECOND] if index == 0 else [FIRST]}
            db.add(FileAsset(library_id=library, release_track_id=exemplar.release_track_id,
                             relative_path=f'synthetic-{index}.wav', size='1', mtime_ns='1',
                             content_hash='a'*64, status='missing', tags=tags, raw_tags={}, search_text=''))
        recording = Recording()
        db.add(recording)
        db.flush()
        db.add(ReleaseTrack(release_id=original, recording_id=recording.id))
        db.commit()
    first = client.get(preview).json()
    assert first['status'] == 'blocked'
    assert first['block_reasons'] == ['conflicting_track_release_ids', 'unindexed_track', 'unresolved_release_id']
    assert first['page_size'] == 20 and first['total'] == 23 and first['track_count'] == 3
    second = client.get(preview, params={'offset': 20, 'preview_revision': first['preview_revision']}).json()
    assert len(first['items']) == 20 and len(second['items']) == 3
    assert not ({row['asset_id'] for row in first['items']} & {row['asset_id'] for row in second['items']})
    assert client.get(preview + '?offset=0&offset=20').status_code == 422
    assert client.post(apply, json=request_body(first['preview_revision'])).status_code == 409
    with factory() as db:
        other = Release(library_id=library, grouping_key='synthetic-redirect', title='Synthetic')
        db.add(other)
        db.flush()
        db.add(ReleaseRedirect(source_id=original, target_id=other.id))
        db.commit()
    redirected = client.get(preview).json()
    assert redirected['block_reasons'] == ['redirected_release']
    assert redirected['preview_revision'] is None and redirected['items'] == []


def test_release_blocks_cross_library_data_before_exposing_any_evidence(environment):
    client, _, library, app = environment
    original, identities = mixed_album(environment)
    preview, apply = routes(identities[0][0])
    with app.state.factory() as db:
        other = Library(name='Synthetic Other', root='synthetic:other', root_identity='synthetic', status='complete')
        db.add(other)
        db.flush()
        db.get(FileAsset, identities[1][0]).library_id = other.id
        db.add(AlbumUserState(user_id='listener', release_id=original, values={'rating': 5}, version=3))
        db.commit()
    blocked = client.get(preview).json()
    assert blocked['status'] == 'blocked' and blocked['block_reasons'] == ['cross_library_membership']
    assert not blocked['groups'] and not blocked['items'] and not any(blocked['impact'].values())
    assert client.post(apply, json=request_body('a'*64)).status_code == 409
    with app.state.factory() as db:
        db.get(FileAsset, identities[1][0]).library_id = library
        db.get(Library, library).status = 'unavailable'
        db.add(RemoteSource(library_id=library, kind='subsonic', url='https://synthetic.invalid',
                            username='synthetic', credential='synthetic'))
        db.commit()
    assert client.get(preview).json()['block_reasons'] == ['remote_release', 'library_unavailable']
