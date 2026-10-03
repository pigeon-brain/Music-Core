from uuid import uuid4

from sqlalchemy import select
from conftest import make_song
from core.models import FileAsset, Playlist, PlaybackCommandReceipt
from core.playback import Command, _hash
from test_playback import changed, command, setup


def browse(client, kind, identifier, **params):
    response = client.get(f'/api/browse/collections/{kind}/{identifier}', params=params)
    assert response.status_code == 200, response.text
    return response.json()


def source(view):
    return {'collection': {'kind': view['kind'], 'id': view['id'], 'expected_revision': view['revision']}}


def test_collection_duplicate_position_and_paused_prepare(environment):
    client, ids, state, app = setup(environment)
    playlist = client.post('/api/playlists', json={'name': 'duplicates', 'kind': 'STATIC', 'entries': [ids[0], ids[1], ids[0]]}).json()
    view = browse(client, 'playlist', playlist['id'], offset=2, limit=1)
    assert view['total'] == 3 and view['offset'] == 2 and view['items'][0]['id'] == ids[0]
    state = changed(client, state, 'replace', source=source(view), start_index=2, play_when_ready=False)
    assert [x['asset_id'] for x in state['queue']] == [ids[0], ids[1], ids[0]]
    assert state['current_entry_id'] == state['queue'][2]['id'] and state['desired_state'] == 'paused'
    assert state['queue'][0]['origin']['collection_revision'] == view['revision']
    state = changed(client, state, 'select', entry_id=state['queue'][1]['id'], play_when_ready=False)
    assert state['desired_state'] == 'paused'
    state = changed(client, state, 'play')
    assert state['desired_state'] == 'playing'
    assert client.get('/api/playlists/'+playlist['id']).json()['entries'] == [ids[0], ids[1], ids[0]]


def test_changed_collection_rejects_cached_position_without_changing_queue(environment):
    client, ids, state, app = setup(environment)
    playlist = client.post('/api/playlists', json={'name': 'order', 'kind': 'STATIC', 'entries': [ids[0], ids[1]]}).json()
    view = browse(client, 'playlist', playlist['id'])
    assert client.put('/api/playlists/'+playlist['id'], json={'name': 'order', 'kind': 'STATIC', 'entries': ids[::-1], 'expected_version': 1}).status_code == 200
    path=f"/api/browse/collections/playlist/{playlist['id']}"
    assert client.get(path, params={'expected_revision': view['revision']}).status_code == 409
    assert command(client, state, 'replace', source=source(view), start_index=1).status_code == 409
    current = client.get('/api/playback/sessions/'+state['id']).json()
    assert current['version'] == state['version'] and current['queue'] == state['queue']


def test_availability_changes_invalidate_revision_and_missing_entries_are_counted(environment):
    client, ids, state, app = setup(environment)
    playlist = client.post('/api/playlists', json={'name': 'available', 'kind': 'STATIC', 'entries': [ids[0], ids[1], ids[0]]}).json()
    old = browse(client, 'playlist', playlist['id'])
    with app.state.factory() as db:
        db.get(FileAsset, ids[1]).status = 'missing'; db.commit()
    fresh = browse(client, 'playlist', playlist['id'])
    assert fresh['revision'] != old['revision'] and fresh['unavailable_count'] == 1
    assert [x['id'] for x in fresh['items']] == [ids[0], ids[0]]
    assert command(client, state, 'replace', source=source(old), start_index=1).status_code == 409
    state = changed(client, state, 'replace', source=source(fresh), start_index=1)
    assert state['current_entry_id'] == state['queue'][1]['id']


def test_smart_membership_changes_invalidate_revision_without_playlist_edit(environment):
    client, ids, state, app = setup(environment)
    playlist = client.post('/api/playlists', json={'name': 'smart', 'kind': 'SMART', 'rule': {'kind': 'condition', 'field': 'genre', 'op': 'eq', 'value': 'Jazz'}}).json()
    old = browse(client, 'playlist', playlist['id']); assert old['total'] == 1
    with app.state.factory() as db:
        asset=db.get(FileAsset, ids[1]); asset.tags={**asset.tags, 'genre': ['Jazz']}; db.commit()
    fresh=browse(client, 'playlist', playlist['id'])
    assert fresh['version'] == old['version'] and fresh['revision'] != old['revision'] and fresh['total'] == 2
    assert command(client, state, 'replace', source=source(old)).status_code == 409


def test_album_order_and_page_boundaries_use_same_source_as_queue(environment):
    client, root, library, app = environment
    for name in ('a', 'b', 'c'): make_song(root/(name+'.wav'), title=name, album='Discs')
    client.post(f'/api/libraries/{library}/scan')
    items=client.post('/api/catalog/query', json={}).json()['items']
    with app.state.factory() as db:
        for row,disc,track in zip(items,[2,1,1],[1,10,2]):
            asset=db.get(FileAsset,row['id']);asset.tags={**asset.tags,'disc_number':disc,'track_number':track}
        db.commit()
    view=browse(client,'album',items[0]['release_id'],offset=1,limit=1)
    expected=[items[2]['id'],items[1]['id'],items[0]['id']]
    assert view['total']==3 and view['items'][0]['id']==expected[1]
    state=client.put('/api/playback/current').json()
    state=changed(client,state,'replace',source=source(view),start_index=1,play_when_ready=False)
    assert [e['asset_id'] for e in state['queue']]==expected
    assert browse(client,'album',items[0]['release_id'],offset=100)['items']==[]
    assert client.get(f"/api/browse/collections/album/{items[0]['release_id']}",params={'limit':101}).status_code==422


def test_collection_scope_validation_empty_and_duplicate_receipt_compatibility(environment):
    client,ids,state,app=setup(environment)
    empty=client.post('/api/playlists',json={'name':'empty','kind':'STATIC','entries':[]}).json()
    view=browse(client,'playlist',empty['id']);assert view['total']==0
    assert command(client,state,'replace',source=source(view)).status_code==409
    assert command(client,state,'replace',source={**source(view),'asset_ids':ids}).status_code==422
    assert command(client,state,'pause',play_when_ready=False).status_code==422
    assert client.get('/api/browse/collections/unknown/'+empty['id']).status_code==422
    body={'command_id':str(uuid4()),'expected_version':state['version'],'action':'replace','source':{'asset_ids':ids}}
    path=f"/api/playback/sessions/{state['id']}/commands"
    applied=client.post(path,json=body);assert applied.status_code==200
    old=Command.model_validate(body).model_dump(mode='json');old.pop('play_when_ready');old['source'].pop('collection')
    old.pop('random_start');old['source'].pop('catalog')
    old.pop('start_asset_id');old['source'].pop('catalog_query')
    with app.state.factory() as db:
        receipt=db.get(PlaybackCommandReceipt,(state['id'],body['command_id']))
        assert receipt.request_hash==_hash({'action':'replace','body':old})
    assert client.post(path,json=body).json()['duplicate'] is True
    assert client.post(path,json={**body,'play_when_ready':False}).status_code==409


def test_other_users_cannot_browse_private_collection_or_ungranted_album(environment):
    client,ids,state,app=setup(environment)
    playlist=client.post('/api/playlists',json={'name':'private','kind':'STATIC','entries':ids}).json()
    release=client.post('/api/catalog/query',json={}).json()['items'][0]['release_id']
    token=client.post('/api/tokens',json={'user_id':'limited','library_ids':[]}).json()['token']
    headers={'Authorization':'Bearer '+token}
    assert client.get('/api/browse/collections/playlist/'+playlist['id'],headers=headers).status_code==404
    assert client.get('/api/browse/collections/album/'+release,headers=headers).status_code==404
