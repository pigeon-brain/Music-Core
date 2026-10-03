import hashlib
import json
from concurrent.futures import ThreadPoolExecutor
from uuid import uuid4

import pytest

from core.models import PlaylistReceipt
from test_offline import songs
from test_offline_playlists import operation


def smart(client, **changes):
    return operation(client, [], kind='SMART', rule={'kind': 'all', 'children': [
        {'kind': 'any', 'children': [{'kind': 'condition', 'field': 'genre', 'op': 'eq', 'value': 'Jazz'},
                                    {'kind': 'condition', 'field': 'favorite', 'op': 'eq', 'value': True}]},
        {'kind': 'not', 'children': [{'kind': 'condition', 'field': 'title', 'op': 'contains', 'value': 'skip'}]}]},
        sort_by='year', limit=25) | changes


def test_smart_definition_manifest_and_re_evaluation(environment):
    client, _, _, tracks = songs(environment)
    ident = str(uuid4()); path = f'/api/offline/playlists/{ident}/commit'
    body = smart(client)
    result = client.post(path, json=body)
    assert result.status_code == 200, result.text
    saved = result.json()
    assert saved['kind'] == 'SMART' and saved['sort_by'] == 'year' and saved['limit'] == 25 and saved['entries'] == []
    manifest = client.post('/api/offline/manifest', json={'playlist_id': ident}).json()
    for key in ('rule', 'sort_by', 'limit', 'kind', 'version', 'entries'):
        assert manifest['source'][key] == saved[key]
    expected = client.get(f'/api/playlists/{ident}/items').json()['items']
    assert manifest['order'] == [t['id'] for t in expected] and len(expected) == 1
    edited = smart(client, operation_id=str(uuid4()), expected_version=1, sort_by='title', limit=1,
        rule={'kind': 'condition', 'field': 'title', 'op': 'exists'})
    assert client.post(path, json=edited).status_code == 200
    after = client.post('/api/offline/manifest', json={'playlist_id': ident}).json()
    assert after['source']['version'] == 2 and after['revision'] != manifest['revision']
    assert after['order'] == [t['id'] for t in client.get(f'/api/playlists/{ident}/items').json()['items']]
    assert client.post(path, json=body).json() == saved
    assert client.get(f'/api/playlists/{ident}').json()['version'] == 2


def test_smart_concurrent_retries_conflicts_deletion_and_kind_fence(environment):
    client, _, _, _ = songs(environment)
    ident = str(uuid4()); path = f'/api/offline/playlists/{ident}/commit'; body = smart(client)
    with ThreadPoolExecutor(2) as executor:
        results = list(executor.map(lambda _: client.post(path, json=body), range(2)))
    assert [r.status_code for r in results] == [200, 200] and results[0].json() == results[1].json()
    assert client.post(path, json=operation(client, [], expected_version=1)).status_code == 409
    a = smart(client, expected_version=1, limit=40); b = smart(client, expected_version=1, limit=50)
    with ThreadPoolExecutor(2) as executor:
        results = list(executor.map(lambda value: client.post(path, json=value), [a, b]))
    assert sorted(r.status_code for r in results) == [200, 409]
    assert client.delete(f'/api/playlists/{ident}?expected_version=2').status_code == 200
    assert client.post(path, json=body).status_code == 200
    assert client.get(f'/api/playlists/{ident}').status_code == 404


@pytest.mark.parametrize('change', [
    {'rule': None}, {'entries': [str(uuid4())]}, {'limit': 5001}, {'limit': 0}, {'sort_by': 'random'},
    {'rule': {'kind': 'condition', 'field': 'year', 'op': 'gte', 'value': True}},
    {'rule': {'kind': 'all', 'children': [{'kind': 'condition', 'field': 'title', 'op': 'exists'}] * 100}},
])
def test_invalid_smart_document_does_not_create_or_receipt(environment, change):
    client = environment[0]
    ident = str(uuid4()); body = smart(client, **change)
    assert client.post(f'/api/offline/playlists/{ident}/commit', json=body).status_code == 422
    assert client.get(f'/api/playlists/{ident}').status_code == 404
    with environment[3].state.factory() as db:
        assert db.get(PlaylistReceipt, ('owner', body['operation_id'])) is None


def test_legacy_receipt_hash_and_account_isolation(environment):
    client, _, library, tracks = songs(environment)
    ident = str(uuid4()); body = operation(client, [tracks[0]['id']])
    digest = hashlib.sha256(json.dumps({'playlist_id': ident, **body}, sort_keys=True, separators=(',', ':')).encode()).hexdigest()
    old_result = {'id': ident, 'version': 1, 'kind': 'STATIC', 'entries': body['entries'], 'name': body['name']}
    with environment[3].state.factory() as db:
        db.add(PlaylistReceipt(user_id='owner', operation_id=body['operation_id'], request_hash=digest, result=old_result)); db.commit()
    assert client.post(f'/api/offline/playlists/{ident}/commit', json=body).json() == old_result
    smart_id = str(uuid4()); path = f'/api/offline/playlists/{smart_id}/commit'
    first = smart(client); assert client.post(path, json=first).status_code == 200
    token = client.post('/api/tokens', json={'user_id': 'other', 'library_ids': [library]}).json()['token']
    assert client.post(path, json=first, headers={'Authorization': 'Bearer '+token}).status_code == 403
    assert client.post(path, json={**first, 'user_id': 'other'}, headers={'Authorization': 'Bearer '+token}).status_code == 404
