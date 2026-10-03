from concurrent.futures import ThreadPoolExecutor
from io import BytesIO
from threading import Barrier, Lock
import json
import pytest
from PIL import Image, ImageOps
from core.artwork import DecodeBudget, resize_artwork
from core.albums import AlbumCatalog
from core.models import Library
from conftest import make_song


@pytest.mark.parametrize('orientation', range(1,9))
def test_thumbnail_rotates_small_result_without_copying_full_original(orientation, monkeypatch):
    with Image.new('RGB',(120,80),'red') as image:
        image.paste('blue',(0,0,60,40))
        exif=image.getexif();exif[274]=orientation
        with BytesIO() as source:
            image.save(source,'JPEG',exif=exif)
            art=source.getvalue()
    transpose=ImageOps.exif_transpose
    sizes=[]
    def observed(image, **kwargs):
        sizes.append(image.size)
        assert kwargs.get('in_place')
        return transpose(image,**kwargs)
    monkeypatch.setattr(ImageOps,'exif_transpose',observed)
    result=resize_artwork((art,'image/jpeg'),48)
    assert result and max(sizes[0])<=48
    with Image.open(BytesIO(art)) as original:
        expected=transpose(original)
        expected.thumbnail((48,48),Image.Resampling.LANCZOS)
        with Image.open(BytesIO(result[0])) as actual:
            assert actual.size==expected.size
            for x,y in [(2,2),(actual.width-3,actual.height-3)]:
                assert max(abs(a-b) for a,b in zip(actual.getpixel((x,y)),expected.getpixel((x,y))))<20
        expected.close()


def test_decode_budget_bounds_overlapping_jobs_and_releases_after_failure():
    budget=DecodeBudget(1024);barrier=Barrier(2);lock=Lock();active=peak=0
    def work():
        nonlocal active,peak
        with budget.reserve(512):
            with lock:active+=1;peak=max(active,peak)
            barrier.wait(timeout=3)
            with lock:active-=1
    with ThreadPoolExecutor(4) as pool:
        list(pool.map(lambda _:work(),range(4)))
    assert peak==2 and budget.used==0
    with pytest.raises(ValueError):
        with budget.reserve(2048):
            raise ValueError('failed decode')
    assert budget.used==0
    with budget.reserve(512):
        pass


def test_album_cache_uses_object_budget_and_replaces_old_revision(environment):
    client,root,library,app=environment
    make_song(root/'one.wav');client.post(f'/api/libraries/{library}/scan')
    albums=AlbumCatalog()
    with app.state.factory() as db:
        first=albums.browse(db,[library],'',0,10,'title')
        assert albums.bytes>len(json.dumps(first['items']).encode())
        db.get(Library,library).catalog_revision+=1;db.commit()
        assert albums.browse(db,[library],'',0,10,'title')==first
        assert len(albums.cache)==1
        tiny=AlbumCatalog(max_bytes=128)
        assert tiny.browse(db,[library],'',0,10,'title')==first
        assert not tiny.cache and tiny.bytes==0
