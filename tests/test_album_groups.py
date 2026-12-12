import hashlib
import shutil
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from threading import Event

import pytest
from sqlalchemy import select
from mutagen.wave import WAVE
from mutagen.id3 import TPOS, TRCK, TPE2, TXXX
from conftest import make_song
from core.album_groups import album_folder, musicbrainz_release_id, reconcile
from core import album_groups, artwork_actions, scanner
from core.models import FileAsset, Release, ReleaseRedirect, ReleaseTrack, AlbumUserState, ArtworkOverride
from core.scanner import album_group_key


def song(path,title='One',disc=1,track=1,album='Example'):
    make_song(path,title=title,album=album)
    a=WAVE(path);a.tags.add(TPOS(encoding=3,text=str(disc)));a.tags.add(TRCK(encoding=3,text=str(track)))
    a.tags.add(TPE2(encoding=3,text='Artist'));a.save()


def albums(client):return client.get('/api/browse/albums').json()['items']


def test_disc_folders_merge_and_order_without_rewriting_files(environment):
    c,root,lid,app=environment
    for n in range(1,8):song(root/'[2026] Example [FLAC]'/'Disc 1'/f'{n}.wav',title=f'One {n}',track=n)
    song(root/'[2026] Example [FLAC]'/'Disc 2'/'1.wav',title='Two',disc=2)
    hashes={p:hashlib.sha256(p.read_bytes()).hexdigest() for p in root.rglob('*.wav')}
    report=c.post(f'/api/libraries/{lid}/scan').json()
    assert report['album_groups']['merged']==1
    view=albums(c);assert len(view)==1 and view[0]['count']==8
    collection=c.get(f"/api/browse/collections/album/{view[0]['id']}").json()
    assert [(t['metadata']['disc_number'],t['metadata']['track_number']) for t in collection['items']]==[(1,n) for n in range(1,8)]+[(2,1)]
    ids=[t['id'] for t in collection['items']]
    c.post(f'/api/libraries/{lid}/scan')
    assert albums(c)[0]['id']==view[0]['id']
    assert [t['id'] for t in c.get(f"/api/browse/collections/album/{view[0]['id']}").json()['items']]==ids
    assert hashes=={p:hashlib.sha256(p.read_bytes()).hexdigest() for p in hashes}


def test_identical_nested_copy_is_projected_once_and_promoted_on_missing(environment):
    c,root,lid,app=environment
    path=root/'[2026] Example [FLAC]'/'one.wav';song(path)
    nested=path.parent/path.parent.name/path.name;nested.parent.mkdir();shutil.copy2(path,nested)
    c.post(f'/api/libraries/{lid}/scan')
    view=albums(c);assert len(view)==1 and view[0]['count']==1
    with app.state.factory() as db:
        rows=list(db.scalars(select(FileAsset).order_by(FileAsset.relative_path)))
        assert len(rows)==2 and sum(x.catalog_duplicate for x in rows)==1
        primary=next(x for x in rows if not x.catalog_duplicate)
        duplicate=next(x for x in rows if x.catalog_duplicate)
        original_id,duplicate_id=primary.id,duplicate.id
    assert c.post('/api/catalog/query',json={}).json()['total']==1
    assert c.post('/api/catalog/query',json={'asset_ids':[duplicate_id]}).json()['items'][0]['id']==duplicate_id
    playlist=c.post('/api/playlists',json={'name':'keep ids','kind':'STATIC','entries':[duplicate_id,original_id]}).json()
    assert c.get('/api/playlists/'+playlist['id']).json()['entries']==[duplicate_id,original_id]
    path.unlink();c.post(f'/api/libraries/{lid}/scan')
    assert c.post('/api/catalog/query',json={'include_unavailable':False}).json()['items'][0]['id']==duplicate_id
    assert albums(c)[0]['count']==1 and albums(c)[0]['id']==view[0]['id']


def test_unrelated_editions_formats_and_wrong_disk_tags_stay_separate(environment):
    c,root,lid,app=environment
    song(root/'Edition A'/'Disc 1'/'1.wav')
    song(root/'Edition B'/'Disc 2'/'1.wav',disc=2)
    song(root/'Other'/'Disc 2'/'1.wav',disc=1)
    song(root/'Other'/'Disc 1'/'1.wav',disc=1,title='Different')
    c.post(f'/api/libraries/{lid}/scan')
    assert len(albums(c))==4
    assert album_folder('x/Disc 2/a.flac','Example',1)=='x/Disc 2'
    with app.state.factory() as db:
        assets=list(db.scalars(select(FileAsset)))
        for x in assets:
            x.tags={**x.tags,'codec':'MP3' if 'Edition B' in x.relative_path else 'FLAC'}
        db.flush();reconcile(db,lid);db.commit()
    assert len(albums(c))==4


def test_musicbrainz_editions_separate_new_tracks_without_reassigning_legacy_album(environment):
    client, root, library, app = environment
    first = '00000000-0000-4000-8000-0000000002a1'
    second = '00000000-0000-4000-8000-000000000202'

    def track(name, edition, title='Synthetic'):
        path = root / 'Example' / name
        song(path, title=title)
        audio = WAVE(path)
        audio.tags.add(TXXX(encoding=3, desc='MusicBrainz Album Id', text=edition))
        audio.save()

    for name, edition in (('first.wav', first), ('first-extra.wav', first.upper()), ('second.wav', second)):
        track(name, edition, name)
    route = f'/api/libraries/{library}/scan'
    assert client.post(route).json()['added'] == 3

    def placements(db):
        rows = db.execute(select(FileAsset.relative_path, FileAsset.id, ReleaseTrack.recording_id, ReleaseTrack.release_id)
                          .join(ReleaseTrack)).all()
        return {Path(name).name: (asset, recording, release) for name, asset, recording, release in rows}

    with app.state.factory() as db:
        before = placements(db)
        assert before['first.wav'][2] == before['first-extra.wav'][2] != before['second.wav'][2]
    assert client.post(route).json()['unchanged'] == 3
    with app.state.factory() as db:
        assert placements(db) == before
        legacy = Release(library_id=library, grouping_key='synthetic-legacy-mixed', title='Example')
        db.add(legacy)
        db.flush()
        legacy_id = legacy.id
        for item in db.scalars(select(ReleaseTrack)):
            item.release_id = legacy_id
        db.add(AlbumUserState(user_id='owner', release_id=legacy_id, values={'favorite': True}, version=4))
        db.add(ArtworkOverride(user_id='owner', release_id=legacy_id, data=b'original', digest='a'*64))
        db.commit()

    track('second.wav', second, 'Synthetic Retag')
    (root / 'Example' / 'first.wav').unlink()
    (root / 'Example' / 'first-extra.wav').unlink()
    track('second-extra.wav', second, 'Synthetic New')
    result = client.post(route).json()
    assert result['added'] == 1 and result['updated'] == 1 and result['missing'] == 2
    with app.state.factory() as db:
        after = placements(db)
        assert {name: after[name] for name in before} == {
            name: (asset, recording, legacy_id) for name, (asset, recording, _) in before.items()
        }
        assert after['second-extra.wav'][2] == before['second.wav'][2]
        assert db.get(AlbumUserState, ('owner', legacy_id)).values == {'favorite': True}
        assert db.get(ArtworkOverride, ('owner', legacy_id)).data == b'original'
        assert len(list(db.scalars(select(AlbumUserState)))) == len(list(db.scalars(select(ArtworkOverride)))) == 1


def test_musicbrainz_album_key_requires_canonical_unambiguous_evidence():
    first = '00000000-0000-4000-8000-0000000002a1'
    second = '00000000-0000-4000-8000-000000000202'
    legacy = album_group_key('Example/song.wav', {'album': 'Example'})
    def key(values):
        return album_group_key('Example/song.wav', {'album': 'Example', 'musicbrainz_release_id': values})
    assert musicbrainz_release_id([first, first.upper()]) == first
    assert key([first]) == key([first.upper(), first])
    assert key([first]) != legacy != key([second])
    assert key([first, second]) == key([first, 'invalid']) == key([first.replace('-', '')]) == legacy
    assert key(['00000000-0000-0000-0000-000000000000']) == legacy


@pytest.mark.parametrize('cover', [False, True], ids=['favorite', 'cover'])
def test_scan_sees_album_state_committed_while_waiting_for_library(environment, monkeypatch, cover):
    client, root, library, app = environment
    path = root / 'recording.wav'
    song(path, album='Original Album')
    assert client.post(f'/api/libraries/{library}/scan').json()['added'] == 1
    factory = app.state.factory
    with factory() as db:
        original = db.scalar(select(ReleaseTrack.release_id))
    path.unlink()
    song(path, album='Retagged Album')

    publish_started = Event()
    lock_album_library = scanner.lock_album_library

    def scanner_lock(db, library_id):
        publish_started.set()
        return lock_album_library(db, library_id)

    monkeypatch.setattr(scanner, 'lock_album_library', scanner_lock)
    with ThreadPoolExecutor(max_workers=1) as executor, factory() as writer:
        assert lock_album_library(writer, library)
        if cover:
            writer.add(ArtworkOverride(user_id='owner', release_id=original, data=b'original', digest='a'*64))
        else:
            writer.add(AlbumUserState(user_id='owner', release_id=original, values={'favorite': True}, version=1))
        writer.flush()
        future = executor.submit(scanner.scan, factory, library)
        assert publish_started.wait(timeout=4)
        writer.commit()
        assert future.result(timeout=5)['updated'] == 1
    with factory() as db:
        assert db.scalar(select(ReleaseTrack.release_id)) == original


@pytest.mark.parametrize('cover', [False, True], ids=['favorite', 'cover'])
def test_album_writers_recheck_after_catalog_publication(environment, monkeypatch, cover):
    client, root, library, app = environment
    song(root / 'recording.wav')
    assert client.post(f'/api/libraries/{library}/scan').json()['added'] == 1
    factory = app.state.factory
    queued = Event()
    touch = album_groups.lock_album_library

    def writer_lock(db, library_id):
        queued.set()
        return touch(db, library_id)

    monkeypatch.setattr(artwork_actions if cover else album_groups, 'lock_album_library', writer_lock)
    with ThreadPoolExecutor(max_workers=1) as executor, factory() as publication:
        assert touch(publication, library)
        asset = publication.scalar(select(FileAsset))
        track = publication.get(ReleaseTrack, asset.release_track_id)
        original = track.release_id
        target = Release(library_id=library, grouping_key='synthetic-move-target', title='Published Album')
        publication.add(target)
        publication.flush()
        target_id = target.id
        track.release_id = target_id
        publication.add(ReleaseRedirect(source_id=original, target_id=target_id))
        publication.flush()
        if cover:
            future = executor.submit(client.put, f'/api/assets/{asset.id}/artwork-override',
                                     json={'expected_version': 0, 'reset': True})
        else:
            future = executor.submit(client.patch, f'/api/browse/albums/{original}/preferences',
                                     json={'expected_version': 0, 'favorite': True})
        assert queued.wait(timeout=4)
        publication.commit()
        response = future.result(timeout=5)
        assert response.status_code == (409 if cover else 200)
    with factory() as db:
        if not cover:
            assert db.get(AlbumUserState, ('owner', original)) is None
            assert db.get(AlbumUserState, ('owner', target_id)).values['favorite'] is True


def test_existing_album_alias_preserves_ratings_cover_and_asset_records(environment):
    c,root,lid,app=environment
    song(root/'Named Album'/'Disc 1'/'1.wav');song(root/'Named Album'/'Disc 2'/'1.wav',disc=2,title='Two')
    c.post(f'/api/libraries/{lid}/scan')
    with app.state.factory() as db:
        assets=list(db.scalars(select(FileAsset).order_by(FileAsset.relative_path)))
        target=db.get(ReleaseTrack,assets[0].release_track_id).release_id
        old=Release(library_id=lid,grouping_key='old-disc-two',title='Example');db.add(old);db.flush()
        old_id=old.id;db.get(ReleaseTrack,assets[1].release_track_id).release_id=old.id
        db.add(AlbumUserState(user_id='owner',release_id=old.id,values={'rating':4.5,'favorite':True},version=3))
        db.add(ArtworkOverride(user_id='owner',release_id=old.id,data=b'kept',digest='a'*64));db.flush()
        before=[(a.id,a.content_hash,a.tags,a.raw_tags) for a in assets]
        assert reconcile(db,lid)['merged']==1;db.commit()
        assert before==[(a.id,a.content_hash,a.tags,a.raw_tags) for a in db.scalars(select(FileAsset).order_by(FileAsset.relative_path))]
        assert db.get(ArtworkOverride,('owner',target)).data==b'kept'
        assert db.get(ArtworkOverride,('owner',old_id)).data==b'kept'
    assert c.post('/api/catalog/query',json={'release_id':old_id}).json()['total']==2
    assert c.get(f'/api/browse/albums/{old_id}/preferences').json()['rating']==4.5
    assert c.get(f'/api/browse/collections/album/{old_id}').json()['total']==2
    assert c.get('/rest/getAlbum.view',params={'id':old_id,'u':'owner','p':'owner-secret-token-for-tests','v':'1.16.1','c':'test','f':'json'}).status_code==200


def test_mutating_file_is_deferred_and_conflicting_album_settings_are_kept(environment):
    c,root,lid,app=environment
    song(root/'Example'/'Disc 1'/'1.wav');song(root/'Example'/'Disc 2'/'1.wav',disc=2,title='Two')
    c.post(f'/api/libraries/{lid}/scan')
    with app.state.factory() as db:
        assets=list(db.scalars(select(FileAsset).order_by(FileAsset.relative_path)))
        old=Release(library_id=lid,grouping_key='manual-conflict',title='Example');db.add(old);db.flush()
        first=db.get(ReleaseTrack,assets[0].release_track_id).release_id
        db.get(ReleaseTrack,assets[1].release_track_id).release_id=old.id
        for rid,rating in ((first,1),(old.id,5)):db.add(AlbumUserState(user_id='owner',release_id=rid,values={'rating':rating}))
        db.flush();assert reconcile(db,lid)['conflicts']==1;db.commit()
    assert len(albums(c))==2
    path=root/'Example'/'Disc 1'/'1.wav';path.write_bytes(path.read_bytes()+b'editing')
    with app.state.factory() as db:
        assert reconcile(db,lid)['deferred']==1;db.rollback()


def test_mixed_tags_inside_one_existing_album_never_split_it(environment):
    c,root,lid,app=environment
    song(root/'Example'/'a.wav',title='One');song(root/'Example'/'b.wav',title='Two',track=2)
    c.post(f'/api/libraries/{lid}/scan');original=albums(c)[0]['id']
    with app.state.factory() as db:
        rows=list(db.scalars(select(FileAsset).order_by(FileAsset.relative_path)))
        rows[0].tags={**rows[0].tags,'year':2000,'codec':'FLAC'}
        rows[1].tags={**rows[1].tags,'year':2001,'codec':'MP3'}
        db.flush();reconcile(db,lid);db.commit()
    view=albums(c);assert len(view)==1 and view[0]['count']==2 and view[0]['id']==original
