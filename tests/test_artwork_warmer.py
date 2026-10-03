from sqlalchemy import select, func
from core.artwork_warmer import ArtworkWarmer
from core.models import FileAsset, Library, RemoteSource
from conftest import make_song


def test_precache_uses_one_grid_cover_per_album_skips_remote_and_stops(environment):
    client, root, library, app=environment
    make_song(root/'a.wav');make_song(root/'b.wav')
    client.post(f'/api/libraries/{library}/scan').raise_for_status()
    album=client.get('/api/browse/albums').json()['items'][0]
    with app.state.factory() as db:
        remote=Library(name='remote',root='subsonic://test',root_identity='test',status='complete')
        db.add(remote);db.flush()
        db.add(RemoteSource(library_id=remote.id,url='https://example.invalid',username='test',credential='test'))
        db.commit()
    calls=[]
    class Cache:
        def warm(self,path,size,**kwargs):calls.append((path.name,size))
    warmer=ArtworkWarmer(app.state.factory,Cache())
    warmer.warm_library()
    with app.state.factory() as db:
        expected=db.get(FileAsset,album['cover_id']).relative_path
    assert calls==[(expected,384)]
    assert warmer.status()['completed']==1 and warmer.status()['failed']==0
    warmer.stop();warmer.warm_library();assert len(calls)==1


def test_successful_scan_enqueues_only_the_committed_library(environment, monkeypatch):
    client,root,library,app=environment;make_song(root/'a.wav')
    queued=[]
    def enqueue(library_id):
        with app.state.factory() as db:
            assert db.scalar(select(func.count()).select_from(FileAsset))==1
            assert db.get(Library,library_id).status=='complete'
        queued.append(library_id)
    monkeypatch.setattr(app.state.artwork_warmer,'submit',enqueue)
    assert client.post(f'/api/libraries/{library}/scan').json()['status']=='complete'
    assert queued==[library]
    root.rename(root.with_name('disconnected'))
    assert client.post(f'/api/libraries/{library}/scan').json()['status']=='unavailable'
    assert queued==[library]


def test_foreground_browse_pauses_background_reads_and_shutdown_interrupts_wait(environment):
    from threading import Thread, Event
    client, root, library, app = environment
    make_song(root/'pause.wav')
    client.post(f'/api/libraries/{library}/scan').raise_for_status()
    called = Event()
    class Cache:
        def warm(self, *args, **kwargs):
            called.set()
    warmer = ArtworkWarmer(app.state.factory, Cache())
    warmer.foreground()
    worker = Thread(target=warmer.warm_library)
    worker.start()
    assert not called.wait(.1)
    warmer.stop()
    worker.join(timeout=1)
    assert not worker.is_alive() and not called.is_set()
