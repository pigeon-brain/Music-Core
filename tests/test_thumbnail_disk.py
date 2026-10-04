from concurrent.futures import ThreadPoolExecutor
from io import BytesIO
from threading import Barrier, Lock
from PIL import Image
from core import thumbnail_cache as module
from core.thumbnail_cache import ThumbnailCache
from core.artwork import resize_artwork
from conftest import make_song


def picture(color):
    output = BytesIO()
    Image.new('RGB', (600, 500), color).save(output, format='PNG')
    return output.getvalue(), 'image/png'


def test_disk_survives_restart_and_source_replacement_invalidates(tmp_path, monkeypatch):
    audio = tmp_path / 'a.wav';make_song(audio)
    calls = []
    monkeypatch.setattr(module, 'embedded_art', lambda *args: calls.append(args) or picture('red'))
    first = ThumbnailCache(tmp_path / 'cache').get(audio, 384, embedded=True, revision='first')
    monkeypatch.setattr(module, 'embedded_art', lambda *args: (_ for _ in ()).throw(AssertionError('Disk hit must not parse the audio.')))
    assert ThumbnailCache(tmp_path / 'cache').get(audio, 384, embedded=True, revision='first') == first
    assert len(calls) == 1
    audio.write_bytes(audio.read_bytes() + b'changed')
    monkeypatch.setattr(module, 'embedded_art', lambda *args: picture('blue'))
    changed = ThumbnailCache(tmp_path / 'cache').get(audio, 384, embedded=True, revision='second')
    assert changed != first


def test_different_images_render_concurrently_and_duplicate_requests_share_one_job(tmp_path, monkeypatch):
    files = [tmp_path / (str(i) + '.wav') for i in range(2)]
    for path in files:make_song(path)
    barrier = Barrier(2);calls=[];lock=Lock()
    def read(path, *args):
        with lock:calls.append(path)
        barrier.wait(timeout=5)
        return picture('purple')
    monkeypatch.setattr(module, 'embedded_art', read)
    cache = ThumbnailCache(tmp_path / 'cache', jobs=2)
    with ThreadPoolExecutor(max_workers=6) as pool:
        tasks = [pool.submit(cache.get, files[i % 2], 384, embedded=True) for i in range(6)]
        results = [task.result(timeout=10) for task in tasks]
    assert len(calls) == 2 and all(result == results[0] for result in results)


def test_embedded_hits_do_not_scan_directories_and_stale_hint_can_use_changed_folder_art(tmp_path, monkeypatch):
    audio=tmp_path/'a.wav';make_song(audio)
    monkeypatch.setattr(module,'embedded_art',lambda *args:picture('purple'))
    monkeypatch.setattr(module,'folder_candidates',lambda *args:(_ for _ in ()).throw(AssertionError('Embedded artwork should not enumerate the folder.')))
    cache=ThumbnailCache(tmp_path/'cache',jobs=1)
    first=cache.get(audio,384,embedded=True)
    assert cache.get(audio,384,embedded=True)==first
    monkeypatch.undo()
    Image.new('RGB',(800,700),'red').save(tmp_path/'cover.png')
    fallback=ThumbnailCache(tmp_path/'other-cache',jobs=1)
    first=fallback.get(audio,384,embedded=True)
    Image.new('RGB',(800,700),'blue').save(tmp_path/'cover.png')
    assert fallback.get(audio,384,embedded=True)!=first


def test_corrupt_disk_and_unwritable_cache_do_not_prevent_thumbnail(tmp_path, monkeypatch):
    audio=tmp_path/'a.wav';make_song(audio)
    monkeypatch.setattr(module,'embedded_art',lambda *args:picture('red'))
    cache=ThumbnailCache(tmp_path/'cache');first=cache.get(audio,384,embedded=True)
    next((tmp_path/'cache').glob('*.webp')).write_bytes(b'broken')
    assert ThumbnailCache(tmp_path/'cache').get(audio,384,embedded=True)==first
    blocked=tmp_path/'file-instead-of-folder';blocked.write_text('not a directory')
    assert ThumbnailCache(blocked).get(audio,384,embedded=True)==first


def test_disk_budget_evicts_only_cache_files(tmp_path, monkeypatch):
    folder=tmp_path/'cache';folder.mkdir();foreign=folder/'user-picture.webp';foreign.write_bytes(b'keep')
    art=picture('red');budget=len(resize_artwork(art,384)[0])+10
    monkeypatch.setattr(module,'embedded_art',lambda *args:art)
    cache=ThumbnailCache(folder,max_bytes=budget)
    for name in ('first.wav','second.wav'):
        audio=tmp_path/name;make_song(audio);assert cache.get(audio,384,embedded=True)
    generated=[p for p in folder.glob('*.webp') if p!=foreign]
    assert len(generated)==1 and sum(p.stat().st_size for p in generated)<=budget
    assert foreign.read_bytes()==b'keep'


def test_only_derivatives_persist_and_original_reads_are_transient(tmp_path, monkeypatch):
    audio=tmp_path/'a.wav';make_song(audio)
    original=picture('red');calls=[]
    monkeypatch.setattr(module,'embedded_art',lambda *args:calls.append(args) or original)
    folder=tmp_path/'cache';cache=ThumbnailCache(folder,jobs=1)
    assert cache.get(audio,384,embedded=True)
    restarted=ThumbnailCache(folder,jobs=1)
    assert restarted.get(audio,960,embedded=True)==resize_artwork(original,960)
    assert restarted.get(audio,0,embedded=True)==original
    assert restarted.get(audio,0,embedded=True)==original
    assert len(calls)==4
    assert {p.suffix for p in folder.iterdir()}=={'.webp'}
    assert not restarted.pending and all(key[3]!=0 for key in restarted.items)


def test_warming_does_not_retain_originals_or_thumbnails_and_disk_hits_do_not_read_body(tmp_path, monkeypatch):
    audio=tmp_path/'a.wav';make_song(audio)
    original=picture('red')
    monkeypatch.setattr(module,'embedded_art',lambda *args:original)
    cache=ThumbnailCache(tmp_path/'cache',jobs=1)
    cache.warm(audio,384,embedded=True)
    assert cache.bytes==0 and not cache.items
    monkeypatch.setattr(cache,'get',lambda *args,**kwargs:(_ for _ in ()).throw(AssertionError('SSD warm hit must not read body or render')))
    cache.warm(audio,384,embedded=True)
    reader=ThumbnailCache(tmp_path/'cache',jobs=1)
    thumbnail=reader.get(audio,384,embedded=True)
    assert reader.get(audio,0,embedded=True)==original
    assert reader.bytes==len(thumbnail[0]) and all(key[3]!=0 for key in reader.items)
