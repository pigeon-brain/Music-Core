from collections import Counter
from uuid import uuid4
import copy
import pytest
from sqlalchemy import select, insert
from conftest import make_song
from core.models import FileAsset
from test_playback import command, changed


def library(environment):
    client, root, library_id, app = environment
    for i, artist in enumerate(['Alpha', 'Alpha', 'Beta']):
        make_song(root / f'{i}.wav', title=f'Track {i}', artist=artist, album=f'Album {artist}')
    assert client.post(f'/api/libraries/{library_id}/scan').status_code == 200
    tracks = client.post('/api/catalog/query', json={}).json()['items']
    return client, tracks, client.put('/api/playback/current').json(), app


def test_every_scope_and_random_first_song_roundtrip(environment, monkeypatch):
    client, tracks, state, app = library(environment)
    monkeypatch.setattr('random.SystemRandom.sample', lambda _, values, count: list(reversed(values)))
    album = client.get('/api/browse/albums?artist=Alpha').json()['items'][0]
    for scope, expected in [({'kind':'library'}, 3), ({'kind':'album','album_id':album['id']}, 2), ({'kind':'artist','artist':'ＡＬＰＨＡ'}, 2)]:
        state = changed(client, state, 'replace', source={'catalog':scope}, random_start=True)
        assert state['shuffled'] and state['queue_count'] == expected
        ordered = sorted(entry['asset_id'] for entry in state['queue'])
        assert state['current']['asset_id'] == ordered[-1]
        state = changed(client, state, 'shuffle', shuffled=False)
        assert [entry['asset_id'] for entry in state['queue']] == ordered


def test_random_playlist_keeps_duplicate_occurrences_and_retry_order(environment):
    client, tracks, state, app = library(environment)
    ids = [tracks[0]['id'], tracks[1]['id'], tracks[0]['id']]
    playlist = client.post('/api/playlists', json={'name':'Repeat','kind':'STATIC','entries':ids}).json()
    body = {'command_id':str(uuid4()),'expected_version':state['version'],'action':'replace',
        'source':{'playlist_id':playlist['id'],'expected_playlist_version':playlist['version']},'random_start':True}
    path = f"/api/playback/sessions/{state['id']}/commands"
    first = client.post(path,json=body); assert first.status_code == 200, first.text
    second = client.post(path,json=body).json()
    queue = first.json()['session']['queue']
    assert Counter(entry['asset_id'] for entry in queue) == Counter(ids)
    assert len({entry['id'] for entry in queue}) == 3
    assert second['duplicate'] and second['session']['queue'] == queue
    assert second['session']['current_entry_id'] == first.json()['session']['current_entry_id']


def test_shuffle_from_last_song_reorders_whole_queue_and_preserves_playback(environment, monkeypatch):
    client, tracks, state, app = library(environment)
    ids=[t['id'] for t in tracks]
    state=changed(client,state,'replace',source={'asset_ids':ids},start_index=2)
    before=copy.deepcopy(state)
    monkeypatch.setattr('random.SystemRandom.shuffle',lambda _,values:values.reverse())
    response=client.post(f"/api/playback/sessions/{state['id']}/commands?known_queue_version={state['queue_version']}",json={
        'command_id':str(uuid4()),'expected_version':state['version'],'action':'shuffle','shuffled':True})
    assert response.status_code==200,response.text
    state=response.json()['session']
    assert [e['asset_id'] for e in state['queue']]==[ids[2],ids[1],ids[0]]
    assert state['queue_version']==before['queue_version']+1
    assert state['current_entry_id']==before['current_entry_id']
    assert state['playback_id']==before['playback_id']
    assert state['transport_revision']==before['transport_revision']
    state=changed(client,state,'shuffle',shuffled=False)
    assert [e['asset_id'] for e in state['queue']]==ids


def test_random_validates_scope_and_limit_without_replacing_queue(environment, monkeypatch):
    client, tracks, state, app = library(environment)
    for source in [{'catalog':{'kind':'artist','artist':' '}}, {'catalog':{'kind':'library','artist':'Alpha'}}]:
        assert command(client,state,'replace',source=source,random_start=True).status_code == 422
    monkeypatch.setattr('core.playback.MAX_QUEUE',2)
    assert command(client,state,'replace',source={'catalog':{'kind':'library'}},random_start=True).status_code == 422
    now=client.get(f"/api/playback/sessions/{state['id']}").json()
    assert now['version']==state['version'] and now['queue']==state['queue']


def test_library_shuffle_is_not_truncated_at_old_queue_or_browser_page_limit(environment):
    client, tracks, state, app = library(environment)
    with app.state.factory() as db:
        template = db.get(FileAsset, tracks[0]['id'])
        values={column.name:getattr(template,column.name) for column in FileAsset.__table__.columns}
        rows=[{**values,'id':str(uuid4()),'relative_path':f'bulk/{i}.wav'} for i in range(5500)]
        db.execute(insert(FileAsset),rows);db.commit()
    state=changed(client,state,'replace',source={'catalog':{'kind':'library'}},random_start=True)
    assert state['queue_count']==5503 and len({e['asset_id'] for e in state['queue']})==5503
    delta=client.get(f"/api/playback/sessions/{state['id']}?known_version={state['version']}").json()
    assert delta['queue'] is None and delta['queue_count']==5503


def test_random_omits_missing_files_but_never_bypasses_library_or_playlist_permissions(environment):
    client, tracks, state, app = library(environment)
    playlist=client.post('/api/playlists',json={'name':'Missing','kind':'STATIC','entries':[t['id'] for t in tracks]}).json()
    with app.state.factory() as db:
        db.get(FileAsset,tracks[0]['id']).status='missing';db.commit()
    state=changed(client,state,'replace',source={'playlist_id':playlist['id']},random_start=True)
    assert state['queue_count']==2 and state['queue'][0]['origin']['skipped_unavailable']==1
    token=client.post('/api/tokens',json={'user_id':'unprivileged','library_ids':[]}).json()['token']
    client.headers['Authorization']='Bearer '+token
    other=client.put('/api/playback/current').json()
    assert command(client,other,'replace',source={'catalog':{'kind':'library'}},random_start=True).status_code==409
    assert command(client,other,'replace',source={'playlist_id':playlist['id']},random_start=True).status_code==404
    assert command(client,other,'replace',source={'asset_ids':[tracks[1]['id']]},random_start=True).status_code==403


def test_deployment_verifier_contract_and_scoped_cleanup(environment, monkeypatch, tmp_path):
    import importlib.util
    import json
    import sys
    from pathlib import Path
    from core.settings import Settings
    from core.models import ApiToken, PlaybackSession
    client, tracks, state, app = library(environment)
    path=Path(__file__).resolve().parents[1]/'deploy/verify-random-playback.py'
    spec=importlib.util.spec_from_file_location('verify_random',path);module=importlib.util.module_from_spec(spec);spec.loader.exec_module(module)
    monkeypatch.setattr(module.Settings,'from_env',lambda:Settings(str(app.state.engine.url),'owner-secret-token-for-tests',[environment[1]]))
    report=tmp_path/'random.json';monkeypatch.setattr(sys,'argv',[str(path),'--in-process','--report',str(report)])
    module.main()
    result=json.loads(report.read_text())
    assert result['queue_counts'][0]==3 and result['duplicates_preserved'] and not result['audio_played']
    with app.state.factory() as db:
        assert not db.scalars(select(ApiToken).where(ApiToken.user_id.like('verify_random_%'))).all()
        assert db.get(PlaybackSession,state['id']).owner_id=='owner'
