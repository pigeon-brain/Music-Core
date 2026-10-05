from uuid import uuid4

from conftest import make_song
from core.models import ProviderMapping
from core.rules import Rule


def test_multiple_title_exclusions_across_smart_mix_saved_recipe_and_radio(environment):
    client, root, library, app = environment
    titles = ['Seed vocal', 'Song (off vocal)', 'Song instrumental', 'Song (ＯＦＦ ＶＯＣＡＬ)', 'Other vocal', 'Song 100%']
    for index, title in enumerate(titles):
        make_song(root / f'{index}.wav', title=title, artist=f'Artist {index}', album=f'Album {index}')
    assert client.post(f'/api/libraries/{library}/scan').status_code == 200
    rule = {'kind': 'not', 'children': [{'kind': 'any', 'children': [
        {'kind': 'condition', 'field': 'title', 'op': 'contains', 'value': 'off vocal'},
        {'kind': 'condition', 'field': 'title', 'op': 'contains', 'value': 'instrument'},
    ]}]}
    expected = {'Seed vocal', 'Other vocal', 'Song 100%'}
    result = client.post('/api/catalog/query', json={'rule': rule})
    assert result.status_code == 200, result.text
    assert {row['metadata']['title'] for row in result.json()['items']} == expected
    recipe = {'sources': [{'name': 'Library'}], 'count': 10, 'exclude_recent': 0, 'rule': rule}
    result = client.post('/api/discovery/preview', json={'recipe': recipe})
    assert result.status_code == 200, result.text
    assert {row['track']['metadata']['title'] for row in result.json()['items']} == expected
    assert result.json()['shortfall'] == 7
    saved = client.put('/api/mix/recipes/' + str(uuid4()), json={'name': 'Vocal mix', 'recipe': recipe, 'expected_version': 0})
    assert saved.status_code == 200, saved.text
    normalized_rule = Rule.model_validate(rule).model_dump(mode='json')
    assert saved.json()['recipe']['rule'] == normalized_rule
    loaded = client.get('/api/mix/recipes').json()[0]['recipe']
    assert loaded['rule'] == normalized_rule
    result = client.post('/api/discovery/preview', json={'recipe': loaded})
    assert result.status_code == 200, result.text
    assert {row['track']['metadata']['title'] for row in result.json()['items']} == expected

    tracks = client.post('/api/catalog/query', json={}).json()['items']
    seed = next(t for t in tracks if t['metadata']['title'] == 'Seed vocal')
    with app.state.factory() as db:
        for i, track in enumerate(tracks):
            db.add(ProviderMapping(instance='navidrome-primary', external_id=str(i), asset_id=track['id']))
        db.commit()
    class Provider:
        def sonic_candidates(self, seed, limit, **kwargs):
            return [{'external_id': str(i), 'similarity': .9} for i in range(len(tracks))]
    app.state.discovery.provider = lambda: Provider()
    radio = {**recipe, 'sources': [{'name': 'Radio', 'kind': 'sonic', 'seed_asset_id': seed['id']}]}
    result = client.post('/api/discovery/preview', json={'recipe': radio})
    assert result.status_code == 200, result.text
    assert {row['track']['metadata']['title'] for row in result.json()['items']} == expected - {'Seed vocal'}
