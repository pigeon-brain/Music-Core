from pathlib import Path
from uuid import uuid4
import re
import shutil

from sqlalchemy import event, insert, select

from conftest import make_song
from core.models import CatalogIndex, FileAsset, Library


def browse(client, library=None, path='', **paging):
    return client.get('/api/browse/folders',params={**({'library_id':library} if library else {}), 'path':path, **paging})


def test_folder_mixed_children_breadcrumb_and_physical_duplicates(environment, monkeypatch):
    client,root,library,app=environment
    make_song(root/'top.wav',title='Top')
    make_song(root/'Artist'/'direct.wav',title='Direct')
    make_song(root/'Artist'/'Album'/'one.wav',title='One')
    make_song(root/'Artist'/'Collection'/'Nested'/'two.wav',title='Two')
    copy=root/'Artist'/'Album'/'Album'/'one.wav';copy.parent.mkdir()
    shutil.copy2(root/'Artist'/'Album'/'one.wav',copy)
    client.post(f'/api/libraries/{library}/scan')
    def no_filesystem(*args,**kwargs): raise AssertionError('Folder browse must use indexed paths')
    monkeypatch.setattr(Path,'iterdir',no_filesystem)
    monkeypatch.setattr(Path,'rglob',no_filesystem)
    roots=browse(client).json()
    assert roots['library_id'] is None and roots['items']==[] and roots['folder_total']==1
    assert roots['folders'][0]['name']=='NAS' and roots['folders'][0]['path']==''
    assert str(root) not in str(roots)
    top=browse(client,library).json()
    assert top['name']=='NAS' and top['parent_path'] is None
    assert top['total']==1 and top['items'][0]['path']=='top.wav'
    assert top['folders'][0]['path']=='Artist' and top['folders'][0]['has_children']
    artist=browse(client,library,'Artist').json()
    assert artist['name']=='Artist' and artist['parent_path']=='' and artist['total']==1
    assert [f['name'] for f in artist['folders']]==['Album','Collection']
    assert all(f['has_children'] for f in artist['folders'])
    nested=browse(client,library,'Artist/Collection').json()
    assert nested['parent_path']=='Artist' and nested['folders'][0]['has_children'] is False
    first=browse(client,library,'Artist/Album').json()
    second=browse(client,library,'Artist/Album/Album').json()
    assert first['total']==second['total']==1
    assert first['items'][0]['id']!=second['items'][0]['id']
    assert browse(client,library,'Artist').json()['folders'][0]['id']==artist['folders'][0]['id']


def test_folder_authorization_status_and_unsupported_remote_library(environment):
    client,root,library,app=environment
    assert browse(client,library).status_code==409  # Not scanned yet.
    make_song(root/'one.wav');client.post(f'/api/libraries/{library}/scan')
    restricted=client.post('/api/tokens',json={'user_id':'restricted','library_ids':[]}).json()
    headers={'Authorization':'Bearer '+restricted['token']}
    assert client.get('/api/browse/folders',headers=headers).json()['folder_total']==0
    assert client.get('/api/browse/folders',params={'library_id':library},headers=headers).status_code==404
    assert browse(client,str(uuid4())).status_code==404
    with app.state.factory() as db:
        remote=Library(name='Remote',root='navidrome:server',root_identity='remote',status='complete')
        db.add(remote);db.flush();remote_id=remote.id
        db.get(Library,library).status='unavailable';db.commit()
    assert browse(client,library).status_code==409
    assert browse(client,remote_id).status_code==501
    assert browse(client).json()['folders']==[]
    client.delete('/api/tokens/'+restricted['id'])
    assert client.get('/api/browse/folders',headers=headers).status_code==401


def test_folder_posix_paths_unicode_and_literal_wildcards(environment):
    client,root,library,app=environment
    for folder in ['한글 %_','한글 XX','한글 %_/아래','a_b','acb']:
        make_song(root/folder/'one.wav',title=folder)
    client.post(f'/api/libraries/{library}/scan')
    literal=browse(client,library,'한글 %_').json()
    assert literal['total']==1 and literal['folder_total']==1
    assert literal['folders'][0]['path']=='한글 %_/아래'
    assert literal['items'][0]['metadata']['title']=='한글 %_'
    assert browse(client,library,'a_b').json()['items'][0]['metadata']['title']=='a_b'
    assert browse(client,library,'missing').status_code==404
    with app.state.factory() as db:
        asset=db.scalar(select(FileAsset).where(FileAsset.relative_path=='a_b/one.wav'))
        asset.status='missing';db.commit()
    assert browse(client,library,'a_b').status_code==404
    assert 'a_b' not in [f['name'] for f in browse(client,library).json()['folders']]
    for path in ['..','a/../b','/absolute','a//b','a/','./a','a\\b','C:/outside','\x00']:
        assert browse(client,library,path).status_code==400, path
    assert browse(client,path='some-folder').status_code==400
    assert browse(client,library,limit=101).status_code==422
    assert browse(client,library,folder_limit=-1).status_code==422


def test_folder_pagination_hydrates_only_requested_track_ids_and_tree_hydrates_none(environment):
    client,root,library,app=environment
    make_song(root/'seed.wav');client.post(f'/api/libraries/{library}/scan')
    with app.state.factory() as db:
        seed=db.scalar(select(FileAsset))
        values={column.name:getattr(seed,column.name) for column in FileAsset.__table__.columns}
        rows=[{**values,'id':str(uuid4()),'relative_path':f'wide/{n:04}.wav','catalog_duplicate':True} for n in range(305)]
        rows += [{**values,'id':str(uuid4()),'relative_path':f'wide/folder{n:03}/one.wav'} for n in range(107)]
        db.execute(insert(FileAsset),rows)
        index=db.get(CatalogIndex,seed.id)
        index_values={column.name:getattr(index,column.name) for column in CatalogIndex.__table__.columns}
        db.execute(insert(CatalogIndex),[{**index_values,'asset_id':row['id']} for row in rows])
        db.commit()
        plan=db.connection().exec_driver_sql('EXPLAIN QUERY PLAN SELECT id FROM file_assets WHERE library_id=? AND relative_path>=? AND relative_path<?',
            (library,'wide/','wide0')).all()
        assert any('INDEX' in row[-1] and 'relative_path>?' in row[-1] for row in plan)
    queries=[]
    def record(conn,cursor,statement,parameters,*args):queries.append((statement,parameters))
    event.listen(app.state.engine,'before_cursor_execute',record)
    try:
        page=browse(client,library,'wide',offset=100,limit=3,folder_offset=100,folder_limit=2).json()
        assert page['total']==305 and page['folder_total']==107
        assert [t['path'] for t in page['items']]==['wide/0100.wav','wide/0101.wav','wide/0102.wav']
        assert [f['name'] for f in page['folders']]==['folder100','folder101']
        hydrated=[(sql,p) for sql,p in queries if re.search(r'file_assets\.tags(?: AS \w+)?,',sql)]
        assert len(hydrated)==1
        assert all(t['id'] in hydrated[0][1] for t in page['items'])
        queries.clear()
        tree=browse(client,library,'wide',limit=0,folder_limit=2).json()
        assert tree['items']==[] and tree['total']==305
        assert not any(re.search(r'file_assets\.(?:tags|raw_tags)(?: AS \w+)?,',sql) for sql,_ in queries)
        late=browse(client,library,'wide',offset=1000,folder_offset=1000).json()
        assert late['items']==late['folders']==[] and late['total']==305
    finally: event.remove(app.state.engine,'before_cursor_execute',record)
    # Request state is isolated. A tree-only/read request leaves no background
    # work or retained full folder data that can affect a later normal request.
    assert len(browse(client,library,'wide',limit=1,folder_limit=0).json()['items'])==1
