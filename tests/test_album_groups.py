import hashlib
import shutil
from pathlib import Path
from sqlalchemy import select
from mutagen.wave import WAVE
from mutagen.id3 import TPOS, TRCK, TPE2
from conftest import make_song
from core.album_groups import album_folder, reconcile
from core.models import FileAsset, Release, ReleaseTrack, AlbumUserState, ArtworkOverride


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
