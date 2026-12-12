"""Compare public SQL results to the original rule evaluator, not a second SQL path."""
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
import json
import pytest
from sqlalchemy import select, event
from conftest import make_song
from core.catalog_sql import CatalogSQL
from core.models import FileAsset, ReleaseTrack, CoreUserState, UserTags, ProviderUserState, ListenEvent
from core.rules import Rule, evaluate, normalize


@pytest.fixture
def catalog(environment):
    client, root, library, app = environment
    for i, title in enumerate(['Straße', 'STRASSE', 'Ａlpha', 'Éclair', '가나다', 'untagged']):
        make_song(root / f'{i}.wav', title=title, artist='Ａdo' if i % 2 else 'B', genre='J-Pop')
    client.post(f'/api/libraries/{library}/scan')
    with app.state.factory() as db:
        for i, a in enumerate(db.scalars(select(FileAsset).order_by(FileAsset.relative_path))):
            a.tags = {**a.tags, 'year': None if i == 5 else 2000 + i, 'genre': [] if i == 5 else ['J-Pop', 'Ｃafé']}
            rec = db.get(ReleaseTrack, a.release_track_id).recording_id
            db.add(UserTags(user_id='owner', recording_id=rec, values={'mood': ['ＣＡＬＭ', 'Straße']} if i % 2 else {}))
            if i < 4:
                db.add(ProviderUserState(instance='musicbee:desktop', user_id='owner', asset_id=a.id,
                    values={'imported_play_count': i + 10, 'favorite': i == 0, 'rating': i / 2,
                            'imported_last_played': (datetime.now(timezone.utc) - timedelta(days=10 + i)).isoformat()}))
                db.add(ProviderUserState(instance='musicbee:alias', user_id='owner', asset_id=a.id,
                    values={'imported_play_count': i + 8}))
                db.add(ProviderUserState(instance='navidrome-primary', user_id='owner', asset_id=a.id,
                    values={'navidrome_play_count': i, 'favorite': i == 1, 'rating': 4.5}))
            if i == 0:
                db.add(CoreUserState(user_id='owner', recording_id=rec, values={'favorite': False, 'rating': None}))
            if i == 1:
                db.add(ListenEvent(event_id='test', user_id='owner', recording_id=rec, source='test', session_id='test',
                    played_at=(datetime.now(timezone.utc) - timedelta(days=2)).isoformat(), listened_seconds=100))
        db.commit()
    return client.post('/api/catalog/query', json={'limit': 100}).json()['items'], client


def c(field, op, value=None):
    return dict(kind='condition', field=field, op=op, value=value)


@pytest.mark.parametrize('field',['total_play_count','favorite','rating'])
def test_scoped_statistics_preserve_global_values_and_rules(catalog,field):
    items,client=catalog
    ids=[item['id'] for item in items[1:4]]
    rule=dict(kind='any',children=[c(field,'exists'),c('title','contains','alpha')])
    full=client.post('/api/catalog/query',json={'rule':rule,'sort_by':'total_play_count','limit':100}).json()['items']
    scoped=client.post('/api/catalog/query',json={'asset_ids':ids,'rule':rule,'sort_by':'total_play_count','limit':100}).json()['items']
    assert scoped==[item for item in full if item['id'] in ids]


@pytest.mark.parametrize('tree', [
    c('title', 'eq', 'strasse'), c('genre', 'contains', 'CAFÉ'), c('genre', 'not_contains', 'j-pop'),
    c('artist', 'eq', 'ado'), c('user.mood', 'eq', 'calm'), c('user.mood', 'ne', 'strasse'),
    c('year', 'gte', 2002), c('year', 'missing'), c('rating', 'exists'), c('rating', 'missing'),
    c('favorite', 'eq', True), c('favorite', 'eq', False), c('favorite', 'missing'),
    c('imported_play_count', 'gt', 12), c('musicbee_play_count', 'gte', 10), c('navidrome_play_count', 'eq', 0),
    c('play_count', 'eq', 1), c('total_play_count', 'gt', 12), c('last_played', 'newer_than_days', 3),
    c('total_last_played', 'older_than_days', 5), c('imported_last_played', 'missing'),
    dict(kind='not', children=[c('genre', 'contains', 'j-pop')]),
    dict(kind='any', children=[c('year', 'gte', 2004), c('user.mood', 'exists')]),
    dict(kind='all', children=[c('favorite', 'eq', False), dict(kind='not', children=[c('rating', 'lt', 3)])]),
])
def test_sql_preserves_multivalue_unicode_missing_not_and_source_merge(catalog, tree):
    items, client = catalog
    oracle = [t for t in items if evaluate(Rule.model_validate(tree), t['metadata']) is True]
    response = client.post('/api/catalog/query', json={'rule': tree, 'limit': 2, 'offset': 1})
    assert response.status_code == 200, response.text
    result = response.json()
    assert result['total'] == len(oracle)
    assert [t['id'] for t in result['items']] == [t['id'] for t in oracle[1:3]]


@pytest.mark.parametrize('sort', ['play_count', 'total_play_count', 'added_at', 'title', 'artist', 'album', 'year'])
@pytest.mark.parametrize('descending', [False, True])
def test_sort_and_ties_match_existing_result(catalog, sort, descending):
    items, client = catalog
    def key(t):
        value = t['metadata'].get(sort)
        return (value is None, value or 0, t['id']) if sort in ('year', 'play_count', 'total_play_count') else (value is None, normalize(value or ''), t['id'])
    oracle = sorted(items, key=key, reverse=descending)
    result = client.post('/api/catalog/query', json={'sort_by': sort, 'descending': descending, 'limit': 2, 'offset': 2}).json()
    assert [t['id'] for t in result['items']] == [t['id'] for t in oracle[2:4]]


def test_page_hydrates_only_page_json(catalog, environment):
    _, client = catalog
    app = environment[3]
    reads = []
    original = app.state.engine.dialect._json_deserializer or json.loads
    app.state.engine.dialect._json_deserializer = lambda value: (reads.append(len(value)), original(value))[1]
    # SQLAlchemy caches JSON result processors on dialect-local type descriptors.
    app.state.engine.dialect._type_memos.clear()
    response = client.post('/api/catalog/query', json={'sort_by': 'total_play_count', 'limit': 1})
    assert response.status_code == 200
    assert response.json()['total'] == 6
    assert len(reads) <= 6, f'Non-page JSON was hydrated: {len(reads)}'


def test_selection_storage_uses_capped_sorted_matches_independent_of_page(catalog, environment):
    _, client = catalog
    _, _, library, app = environment
    sizes = ['9007199254740993', '2', '', '0', 'not a size', '999']
    with app.state.factory() as db:
        for index, asset in enumerate(db.scalars(select(FileAsset).order_by(FileAsset.relative_path))):
            asset.size = sizes[index]
            asset.added_at = f'2026-01-01T00:00:{index:02}+00:00'
            if index == 5:
                asset.status = 'missing'
        db.commit()
    assert client.get('/api/status').json()['capabilities']['catalog_selection_storage'] is True
    query = {'sort_by': 'added_at', 'include_unavailable': False, 'limit': 1, 'offset': 3}
    result = client.post('/api/catalog/query', json={**query, 'selection_limit': 3}).json()
    assert result['total'] == 5 and len(result['items']) == 1
    assert result['selection_storage'] == {'selected_count': 3, 'known_bytes': '9007199254740995', 'unknown_count': 1}
    result = client.post('/api/catalog/query', json={**query, 'selection_limit': 5}).json()
    assert result['selection_storage'] == {'selected_count': 5, 'known_bytes': '9007199254740995', 'unknown_count': 3}
    result = client.post('/api/catalog/query', json={**query, 'descending': True, 'selection_limit': 2}).json()
    assert result['selection_storage'] == {'selected_count': 2, 'known_bytes': '0', 'unknown_count': 2}
    filtered = client.post('/api/catalog/query', json={**query, 'rule': c('year', 'gte', 2001), 'selection_limit': 2}).json()
    assert filtered['selection_storage'] == {'selected_count': 2, 'known_bytes': '2', 'unknown_count': 1}
    assert client.post('/api/catalog/query', json=query).json().keys() == {'total', 'items'}
    denied = client.post('/api/tokens', json={'user_id': 'limited', 'library_ids': []}).json()['token']
    headers = {'Authorization': 'Bearer ' + denied}
    empty = client.post('/api/catalog/query', headers=headers, json={**query, 'selection_limit': 4})
    assert empty.json()['selection_storage'] == {'selected_count': 0, 'known_bytes': '0', 'unknown_count': 0}
    response = client.post('/api/catalog/query', headers=headers, json={**query, 'library_ids': [library], 'selection_limit': 4})
    assert response.status_code == 403
    for invalid in (0, 5001, True, '1', 1.5):
        assert client.post('/api/catalog/query', json={**query, 'selection_limit': invalid}).status_code == 422


def test_sqlite_selection_storage_keeps_snapshot_across_concurrent_commit(catalog, environment, monkeypatch):
    _, client = catalog
    _, _, _, app = environment
    with app.state.engine.connect() as connection:
        assert connection.exec_driver_sql('PRAGMA journal_mode=WAL').scalar() == 'wal'
    with app.state.factory() as db:
        assets = list(db.scalars(select(FileAsset).order_by(FileAsset.relative_path)))
        first_id, second_id = assets[0].id, assets[1].id
        for index, asset in enumerate(assets):
            asset.added_at = f'2026-01-01T00:00:{index:02}+00:00'
            asset.size = str(100 + index)
        db.commit()

    def make_first_unavailable():
        with app.state.factory() as db:
            db.get(FileAsset, first_id).status = 'missing'
            db.commit()

    original = CatalogSQL.selection_storage
    with ThreadPoolExecutor(max_workers=1) as writer:
        def select_after_writer(planner, query):
            writer.submit(make_first_unavailable).result(timeout=5)
            return original(planner, query)

        payload = {'sort_by': 'added_at', 'include_unavailable': False, 'limit': 1, 'selection_limit': 1}
        with monkeypatch.context() as patch:
            patch.setattr(CatalogSQL, 'selection_storage', select_after_writer)
            response = client.post('/api/catalog/query', json=payload)

    assert response.status_code == 200
    result = response.json()
    assert result['total'] == 6
    assert [item['id'] for item in result['items']] == [first_id]
    assert result['items'][0]['available'] is True
    assert result['selection_storage'] == {'selected_count': 1, 'known_bytes': '100', 'unknown_count': 0}
    next_result = client.post('/api/catalog/query', json=payload).json()
    assert next_result['total'] == 5
    assert [item['id'] for item in next_result['items']] == [second_id]
    assert next_result['selection_storage'] == {'selected_count': 1, 'known_bytes': '101', 'unknown_count': 0}
