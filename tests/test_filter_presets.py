from concurrent.futures import ThreadPoolExecutor
from copy import deepcopy
from uuid import uuid4

import pytest
from sqlalchemy import func, select
from core.models import FilterPreset, FilterPresetReceipt
from conftest import make_song


def test_deployment_verifier_exercises_real_api_and_cleans_its_owner(environment, monkeypatch, tmp_path):
    import importlib.util
    import sys
    from pathlib import Path
    from core.settings import Settings
    from core.models import ApiToken
    client, root, _, app = environment
    spec = importlib.util.spec_from_file_location('verify_filter_presets', Path(__file__).parents[1] / 'deploy/verify-filter-presets.py')
    module = importlib.util.module_from_spec(spec); spec.loader.exec_module(module)
    settings = Settings(str(app.state.engine.url), 'owner-secret-token-for-tests', [root])
    monkeypatch.setattr(module.Settings, 'from_env', lambda: settings)
    monkeypatch.setattr(sys, 'argv', ['verify', '--in-process', '--report', str(tmp_path / 'report.json')])
    module.main()
    with app.state.factory() as db:
        assert not list(db.scalars(select(FilterPreset)))
        assert not list(db.scalars(select(FilterPresetReceipt)))
        assert not list(db.scalars(select(ApiToken)))


def condition(field='genre', value='Jazz', op='eq'):
    return dict(kind='condition', field=field, op=op, value=value)


def request(client, version=0, rule=None, **changes):
    return dict(user_id=client.get('/api/status').json()['user_id'], operation_id=str(uuid4()),
                expected_version=version, name='Jazz', rule=rule or condition(), **changes)


def test_saved_tree_reused_in_catalog_playlist_and_mix_is_independent(environment):
    client, root, library, _ = environment
    for i in range(4): make_song(root/f'{i}.wav', title=f'Track {i}', genre='Jazz' if i < 2 else 'Rock')
    client.post(f'/api/libraries/{library}/scan')
    rule = dict(kind='all', children=[dict(kind='any', children=[condition(), condition(value='Fusion')]),
                                    dict(kind='not', children=[condition('title', 'skip', 'contains')])])
    path = '/api/filter-presets/' + str(uuid4())
    saved = client.put(path, json=request(client, rule=rule)).json()
    assert saved['version'] == 1
    snapshot = deepcopy(saved['rule'])
    found = client.post('/api/catalog/query', json={'rule': snapshot}).json()['items']
    assert len(found) == 2 and all(t['metadata']['genre'] == ['Jazz'] for t in found)
    playlist = client.post('/api/playlists', json=dict(name='Kept', kind='SMART', rule=snapshot)).json()
    mix_path = '/api/mix/recipes/' + str(uuid4())
    mix = client.put(mix_path, json=dict(name='Mix', expected_version=0,
                      recipe=dict(count=2, exclude_recent=0, sources=[dict(name='Saved filter', rule=snapshot)]))).json()
    assert client.put(path, json=request(client, 1, condition(value='Rock'))).status_code == 200
    assert client.get('/api/playlists/' + playlist['id']).json()['rule'] == snapshot
    assert client.get('/api/mix/recipes').json()[0]['recipe'] == mix['recipe']
    result = client.post('/api/discovery/preview', json={'recipe': mix['recipe']}).json()
    assert result['selected'] == 2 and all(i['track']['metadata']['genre'] == ['Jazz'] for i in result['items'])


def test_retry_after_later_update_or_delete_never_rewrites_document(environment):
    client, _, _, app = environment; path = '/api/filter-presets/' + str(uuid4())
    first = request(client); original = client.put(path, json=first).json()
    second = request(client, 1, condition(value='Rock')); updated = client.put(path, json=second).json()
    assert updated['version'] == 2
    assert client.put(path, json=first).json() == original
    assert client.get(path).json() == updated
    assert client.put(path, json={**first, 'name': 'changed retry'}).status_code == 409
    deletion = {k:v for k,v in request(client, 2).items() if k not in ('name','rule')}
    result = client.request('DELETE', path, json=deletion).json()
    assert result['deleted'] and client.request('DELETE', path, json=deletion).json() == result
    assert client.put(path, json=second).json() == updated
    assert client.get(path).status_code == 404
    assert client.put(path, json=request(client, 2)).status_code == 409
    with app.state.factory() as db:
        assert db.scalar(select(func.count()).select_from(FilterPreset)) == 0
        assert db.scalar(select(func.count()).select_from(FilterPresetReceipt)) == 3


def test_simultaneous_same_operation_has_single_effect(environment):
    client, _, _, app = environment; path = '/api/filter-presets/' + str(uuid4())
    body = request(client)
    with ThreadPoolExecutor(4) as workers:
        replies = list(workers.map(lambda _: client.put(path, json=body), range(4)))
    assert all(r.status_code == 200 for r in replies)
    assert all(r.json() == replies[0].json() for r in replies)
    with app.state.factory() as db:
        assert db.scalar(select(func.count()).select_from(FilterPreset)) == 1
        assert db.scalar(select(func.count()).select_from(FilterPresetReceipt)) == 1


def test_owner_and_body_identity_and_conflicts_are_enforced(environment):
    client, _, _, _ = environment; path = '/api/filter-presets/' + str(uuid4())
    body = request(client); client.put(path, json=body)
    token = client.post('/api/tokens', json=dict(user_id='other', library_ids=[])).json()['token']
    auth = {'Authorization':'Bearer '+token}
    assert client.get('/api/filter-presets', headers=auth).json()['items'] == []
    assert client.get(path, headers=auth).status_code == 404
    assert client.put(path, json=body, headers=auth).status_code == 403
    assert client.put(path, json={**body, 'user_id':'other'}, headers=auth).status_code == 404
    assert client.request('DELETE', path, json=dict(operation_id=str(uuid4()), user_id='other', expected_version=1), headers=auth).status_code == 404
    assert client.put(path, json=request(client, 0)).status_code == 409
    assert client.request('DELETE', path, json=dict(operation_id=str(uuid4()), user_id=body['user_id'], expected_version=2)).status_code == 409


@pytest.mark.parametrize('rule', [condition('unknown'), condition('favorite','true'),
    dict(kind='not', children=[condition(),condition()]), dict(kind='all', children=[condition()]*100),
    dict(kind='condition', field='genre', op='eq', value='x'*501), dict(kind='any',children=[])])
def test_invalid_rules_cannot_be_saved(environment, rule):
    client, _, _, _ = environment
    assert client.put('/api/filter-presets/'+str(uuid4()), json=request(client, rule=rule)).status_code == 422


def test_list_is_bounded_search_is_literal_and_full_rules_are_loaded_separately(environment):
    client, _, _, app = environment; user = request(client)['user_id']
    with app.state.factory() as db:
        for i in range(107): db.add(FilterPreset(id=str(uuid4()), owner_id=user, name=f'Filter {i:03d}', rule=condition()))
        db.add(FilterPreset(id=str(uuid4()), owner_id=user, name='Jazz 100%_한글', rule=condition())); db.commit()
    first = client.get('/api/filter-presets?limit=100').json()
    second = client.get('/api/filter-presets?offset=100&limit=100').json()
    assert first['total'] == 108 and len(first['items']) == 100 and len(second['items']) == 8
    assert len({r['id'] for r in first['items']+second['items']}) == 108
    assert all('rule' not in item for item in first['items'])
    assert client.get('/api/filter-presets', params={'q':'%_'}).json()['total'] == 1
    assert client.get('/api/filter-presets?limit=101').status_code == 422
    assert 'rule' in client.get('/api/filter-presets/'+first['items'][0]['id']).json()
