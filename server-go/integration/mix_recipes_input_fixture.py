"""Golden inputs from core.discovery models, with no server/database writes."""
from copy import deepcopy
import json
from pathlib import Path
from pydantic import ValidationError
from core.discovery import RecipeSave

UUID = '12345678-1234-5678-abcd-1234567890ab'
leaf = {'kind': 'condition', 'field': 'title', 'op': 'contains', 'value': 'off vocal'}
base = {'name': ' 믹스 🎵 ', 'expected_version': 0, 'recipe': {'sources': [{'name': ' 라이브러리 '}]}}
inputs = []

def add(name, body):
    inputs.append((name, deepcopy(body)))

def field(name, key, value):
    body = deepcopy(base)
    body['recipe'][key] = value
    add(name, body)

add('defaults', base)
for value in (0, True, False, ' 1_0 ', '2.0', 2.0, '1e2', 1e2, -1, 1.2, None, [], {}, 10**100):
    body = deepcopy(base)
    body['expected_version'] = value
    add(f'version {value!r}', body)
for key, maximum, minimum in [('count', 500, 1), ('artist_gap', 100, 0), ('album_gap', 100, 0), ('exclude_recent', 1000, 0)]:
    for value in (minimum, maximum, minimum-1, maximum+1, True, False, ' 2_0 ', '2.0', 2.0, '1e2', 1e2, '２０', 1.2, None, [], {}):
        field(f'{key} {value!r}', key, value)
for value in ('', ' ', '\x1c\x1f 이름 \u3000', '한'*200, '한'*201, ' x'+' '*199, 123, None, False, [], {}):
    body = deepcopy(base)
    body['name'] = value
    add(f'name {value!r}'[:60], body)
for value in ('', ' ', '\x1c 소스 \u3000', '🎵'*100, '🎵'*101, 123, None):
    body = deepcopy(base)
    body['recipe']['sources'][0]['name'] = value
    add(f'source name {value!r}'[:60], body)
for size in (0, 1, 16, 17):
    field(f'source size {size}', 'sources', [{'name': f'소스 {i}'} for i in range(size)])
for value in (None, {}, 'bad', [None], [123], [{}]):
    field(f'sources malformed {value!r}', 'sources', value)
for value in (1, 1000, 0, 1001, True, False, '2.0', None):
    body = deepcopy(base)
    body['recipe']['sources'][0]['weight'] = value
    add(f'weight {value!r}', body)
for kind in ('library', 'playlist', 'sonic', 'invalid', None):
    for playlist, seed in ((None, None), (UUID, None), (None, UUID), (UUID, UUID)):
        body = deepcopy(base)
        body['recipe']['sources'][0].update(kind=kind, playlist_id=playlist, seed_asset_id=seed)
        add(f'references {kind} {bool(playlist)} {bool(seed)}', body)
for value in (UUID.upper(), '{'+UUID.upper()+'}', 'urn:uuid:'+UUID, UUID.replace('-', ''), 'bad', 123, False):
    body = deepcopy(base)
    body['recipe']['sources'][0].update(kind='sonic', seed_asset_id=value)
    add(f'UUID {value}', body)
for value in ([], [UUID, UUID], [UUID.upper()], [None], [1], ['bad'], None, {}, 'bad'):
    field(f'exclude ids {value!r}', 'exclude_asset_ids', value)
for size in (5000, 5001):
    field(f'excluded size {size}', 'exclude_asset_ids', [UUID]*size)
deep = deepcopy(leaf)
for i in range(9):
    deep = {'kind': 'not', 'children': [deep]}
    if i in (7, 8):
        field(f'rule depth {i+1}', 'rule', deepcopy(deep))
for size in (99, 100):
    field(f'rule total {size+1}', 'rule', {'kind': 'any', 'children': [leaf]*size})
rules = [None, leaf, {'kind': 'not', 'children': [{'kind': 'any', 'children': [leaf, {**leaf, 'value': 'instrument'}]}]},
         {'kind': 'condition', 'field': 'favorite', 'op': 'eq', 'value': True},
         {'kind': 'condition', 'field': 'year', 'op': 'gte', 'value': 1990.0},
         {'kind': 'condition', 'field': 'last_played', 'op': 'newer_than_days', 'value': 7},
         {'kind': 'condition', 'field': 'title', 'op': 'exists', 'value': {'nested': [True, 1, 1.5, None]}},
         {'kind': 'condition', 'field': 'title', 'op': 'exists'},
         {'kind': 'not', 'children': [leaf], 'field': None, 'op': None, 'value': None},
         {'kind': 'condition', 'field': 'year', 'op': 'gte', 'value': True},
         {'kind': 'condition', 'field': 'year', 'op': 'gte', 'value': '1'},
         {'kind': 'condition', 'field': 'last_played', 'op': 'newer_than_days', 'value': -1},
         {'kind': 'condition', 'field': 'user.기분', 'op': 'contains', 'value': '편안함'},
         {**leaf, 'children': None}, {**leaf, 'unexpected': 1}, {'kind': 'not', 'children': [leaf, leaf]}]
for i, rule in enumerate(rules):
    field(f'common rule {i}', 'rule', rule)
    body = deepcopy(base)
    body['recipe']['sources'][0]['rule'] = rule
    add(f'source rule {i}', body)
for level in ('save', 'recipe', 'source'):
    body = deepcopy(base)
    target = body if level == 'save' else body['recipe'] if level == 'recipe' else body['recipe']['sources'][0]
    target['extra'] = 1
    add(f'unknown {level}', body)
for key in ('name', 'recipe', 'expected_version'):
    body = deepcopy(base)
    del body[key]
    add(f'missing {key}', body)
for value in (None, {}, [], 'bad', False, 1):
    body = deepcopy(base)
    body['recipe'] = value
    add(f'recipe invalid {value!r}', body)

cases = []
for name, body in inputs:
    try:
        normalized = RecipeSave.model_validate(body).model_dump(mode='json')
        cases.append({'name': name, 'input': body, 'valid': True, 'normalized': normalized})
    except (ValidationError, ValueError):
        cases.append({'name': name, 'input': body, 'valid': False})
Path('server-go/mix_recipes_input_fixture.json').write_text(json.dumps(cases, ensure_ascii=False, separators=(',', ':'))+'\n', encoding='utf-8')
print(f'{len(cases)} Python RecipeSave cases ({sum(case["valid"] for case in cases)} valid)')
