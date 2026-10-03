import re

from mutagen.id3 import APIC, TPOS, TRCK
from mutagen.wave import WAVE
from sqlalchemy import event, select

from conftest import make_song
from core.models import FileAsset


def tagged_song(path, album, disc, track=1, art=False):
    make_song(path, album=album, title=f'{disc}-{track}')
    audio = WAVE(path)
    if disc is not None: audio.tags.add(TPOS(encoding=3, text=str(disc)))
    audio.tags.add(TRCK(encoding=3, text=str(track)))
    if art: audio.tags.add(APIC(encoding=3, mime='image/png', type=3, data=b'cover'))
    audio.save()


def test_disc_summary_matches_available_collection_without_merging_editions(environment):
    client, root, library, app = environment
    tagged_song(root/'Multi'/'a.wav', 'Multi', 0)
    tagged_song(root/'Multi'/'b.wav', 'Multi', None, 2)
    tagged_song(root/'Multi'/'c.wav', 'Multi', 2, art=True)
    tagged_song(root/'Edition A'/'a.wav', 'Same title', 1)
    tagged_song(root/'Edition B'/'a.wav', 'Same title', 2)
    client.post(f'/api/libraries/{library}/scan')
    page = client.get('/api/browse/albums').json()
    assert page['total'] == 3
    editions = [a for a in page['items'] if a['title']=='Same title']
    assert len(editions)==2 and all('disc_count' not in a and 'discs' not in a for a in editions)
    album = next(a for a in page['items'] if a['title']=='Multi')
    assert album['disc_count']==2
    assert [(d['number'],d['label'],d['count']) for d in album['discs']]==[(1,'CD 1',2),(2,'CD 2',1)]
    collection = client.get(f"/api/browse/collections/album/{album['id']}", params={'offset':2,'limit':1}).json()
    assert collection['total']==sum(d['count'] for d in album['discs'])
    assert collection['items'][0]['metadata']['disc_number']==2
    assert collection['items'][0]['id']==album['discs'][1]['cover_id']
    with app.state.factory() as db:
        db.get(FileAsset, album['discs'][1]['cover_id']).status='missing'
        db.commit()
    refreshed = client.get('/api/browse/albums', params={'query':'Multi'}).json()['items'][0]
    assert 'discs' not in refreshed


def test_disc_summaries_batch_only_current_page_scalar_metadata(environment):
    client, root, library, app = environment
    for name in ['A', 'B']:
        tagged_song(root/name/'a.wav', name, 1)
        tagged_song(root/name/'b.wav', name, 2)
    client.post(f'/api/libraries/{library}/scan')
    client.get('/api/browse/albums')  # Warm the existing compact album projection.
    queries=[]
    def record(conn,cursor,statement,parameters,*args): queries.append((statement,parameters))
    event.listen(app.state.engine, 'before_cursor_execute', record)
    try:
        album=client.get('/api/browse/albums',params={'sort':'title','offset':1,'limit':1}).json()['items'][0]
    finally: event.remove(app.state.engine, 'before_cursor_execute', record)
    assert album['title']=='B' and album['disc_count']==2
    summary=[(sql,p) for sql,p in queries if ' AS disc' in sql]
    assert len(summary)==1 and album['id'] in summary[0][1]
    assert not any(re.search(r'(?:SELECT |, )file_assets\.(?:tags|raw_tags)(?: AS \w+)?(?:,|\s+FROM)',sql) for sql,_ in queries)
