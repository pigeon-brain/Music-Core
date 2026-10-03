from concurrent.futures import ThreadPoolExecutor
from uuid import uuid4

from sqlalchemy import event
from test_offline import songs


def operation(client, entries, **kwargs):
    return {'user_id':client.get('/api/status').json()['user_id'], 'operation_id':str(uuid4()),
            'expected_version':0, 'name':'Offline list', 'entries':entries, **kwargs}


def test_create_edit_retries_preserve_duplicates_and_do_not_resurrect(environment):
    client, _, _, tracks = songs(environment)
    ids = [t['id'] for t in tracks]
    ident = str(uuid4()); path=f'/api/offline/playlists/{ident}/commit'
    first = operation(client, [ids[0], ids[1], ids[0]])
    result = client.post(path,json=first).json()
    assert result['version']==1 and result['entries']==first['entries']
    assert client.post(path,json=first).json()==result
    newer = operation(client, [ids[1]], expected_version=1, name='edited')
    assert client.post(path,json=newer).json()['version']==2
    assert client.post(path,json=first).json()==result
    assert client.get(f'/api/playlists/{ident}').json()['entries']==[ids[1]]
    assert client.post(path,json={**first,'name':'changed same operation'}).status_code==409
    assert client.delete(f'/api/playlists/{ident}?expected_version=2').status_code==200
    assert client.post(path,json=newer).status_code==200
    assert client.get(f'/api/playlists/{ident}').status_code==404
    assert client.post(path,json=operation(client,ids,expected_version=2)).status_code==409


def test_simultaneous_retry_applies_once_and_distinct_writes_conflict(environment):
    client, _, _, tracks = songs(environment)
    ident=str(uuid4());path=f'/api/offline/playlists/{ident}/commit';body=operation(client,[tracks[0]['id']])
    with ThreadPoolExecutor(2) as executor:
        results=list(executor.map(lambda _:client.post(path,json=body),range(2)))
    assert [r.status_code for r in results]==[200,200]
    assert results[0].json()==results[1].json()
    a=operation(client,[],expected_version=1);b=operation(client,body['entries']*2,expected_version=1)
    with ThreadPoolExecutor(2) as executor:
        results=list(executor.map(lambda value:client.post(path,json=value),[a,b]))
    assert sorted(r.status_code for r in results)==[200,409]


def test_missing_originals_stay_in_manifest_edit_order(environment):
    client, root, library, tracks = songs(environment)
    body=operation(client,[t['id'] for t in tracks]*2);ident=str(uuid4())
    assert client.post(f'/api/offline/playlists/{ident}/commit',json=body).status_code==200
    (root/'a.wav').unlink();client.post(f'/api/libraries/{library}/scan')
    manifest=client.post('/api/offline/manifest',json={'playlist_id':ident}).json()
    assert manifest['source']['entries']==body['entries']
    assert len(manifest['order'])==2 and len(manifest['unavailable'])==1
    assert client.post(f'/api/offline/playlists/{ident}/commit',json=operation(client,body['entries'],expected_version=1,name='renamed')).status_code==200


def test_scope_kind_versions_and_empty_lists(environment):
    client, _, library, tracks = songs(environment)
    ident=str(uuid4());path=f'/api/offline/playlists/{ident}/commit';body=operation(client,[tracks[0]['id']])
    assert client.post(path,json={**body,'user_id':'wrong'}).status_code==403
    assert client.post(path,json=body).status_code==200
    other=client.post('/api/tokens',json={'user_id':'other-list','library_ids':[library]}).json()['token']
    assert client.post(path,json={**body,'user_id':'other-list'},headers={'Authorization':'Bearer '+other}).status_code==404
    other_path='/api/offline/playlists/'+str(uuid4())+'/commit'
    other_body={**body,'user_id':'other-list'}
    assert client.post(other_path,json=other_body,headers={'Authorization':'Bearer '+other}).status_code==200
    limited=client.post('/api/tokens',json={'user_id':'other-list','library_ids':[]}).json()['token']
    assert client.post(other_path,json=other_body,headers={'Authorization':'Bearer '+limited}).status_code==404
    smart=client.post('/api/playlists',json={'name':'smart','rule':{'kind':'condition','field':'genre','op':'eq','value':'Jazz'}}).json()
    assert client.post(f"/api/offline/playlists/{smart['id']}/commit",json=operation(client,[],expected_version=1)).status_code==409
    assert client.get(f"/api/playlists/{smart['id']}").json()['kind']=='SMART'
    empty=client.post('/api/offline/playlists/'+str(uuid4())+'/commit',json=operation(client,[]))
    assert empty.status_code==200 and empty.json()['entries']==[]
    assert client.post('/api/offline/playlists/'+str(uuid4())+'/commit',json=operation(client,[],name=' ')).status_code==422


def test_large_commit_permissions_are_batched(environment):
    client, _, _, tracks = songs(environment)
    statements=[]
    def count(conn,cursor,statement,params,context,many):statements.append(statement)
    event.listen(environment[3].state.engine,'before_cursor_execute',count)
    try:
        body=operation(client,[t['id'] for t in tracks]*2500)
        result=client.post('/api/offline/playlists/'+str(uuid4())+'/commit',json=body)
        assert result.status_code==200 and len(result.json()['entries'])==5000
        assert len(statements)<20
    finally:event.remove(environment[3].state.engine,'before_cursor_execute',count)
