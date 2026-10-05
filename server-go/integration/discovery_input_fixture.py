"""Actual core.discovery.Preview JSON input contracts; no server or DB access.

Generated UUIDs alone are replaced with a fixed synthetic UUID after validating
their actual version/variant. Validation metadata omits repeated input arrays.
"""
from copy import deepcopy
import json
from pathlib import Path
from uuid import UUID, RFC_4122

from pydantic import ValidationError
from core.discovery import Preview

ID = '12345678-1234-5678-abcd-1234567890ab'
GENERATED = '00000000-0000-4000-8000-000000000000'
BASE = {'recipe': {'sources': [{'name': ' 라이브러리 🎵 '} ]}, 'seed': ID}
LEAF = {'kind': 'condition', 'field': 'title', 'op': 'contains', 'value': '오프 보컬'}
inputs = []


def add(name, body, *, raw=None, delegate=False):
    inputs.append((name, deepcopy(body), raw, delegate))


def field(name, key, value):
    body = deepcopy(BASE)
    body[key] = deepcopy(value)
    add(name, body)


def recipe_field(name, key, value):
    body = deepcopy(BASE)
    body['recipe'][key] = deepcopy(value)
    add(name, body)


add('defaults with explicit seed', BASE)
body = deepcopy(BASE)
del body['seed']
add('generated seed defaults', body)
body['recent_asset_ids'] = [ID, ID.upper()]
add('generated seed with duplicate history', body)
for key in ['recipe', 'seed', 'recent_asset_ids']:
    for i, value in enumerate([None, {}, [], '', False, True, 1, 1.25, 10**100]):
        field(f'{key} wrong type {i}', key, value)

uuid_forms = [ID, ID.upper(), '{'+ID.upper()+'}', 'urn:uuid:'+ID, ID.replace('-', ''),
              '00000000-0000-0000-0000-000000000000',
              'ffffffff-ffff-ffff-ffff-ffffffffffff',
              'urn:UUID:'+ID, 'URN:UUID:'+ID, 'uuid:'+ID, 'urn:'+ID,
              '{{'+ID+'}}', '{'+ID.replace('-', '')+'}',
              ID.replace('-', '--'), ' '+ID, ID+' ', ID[:-1], 'bad', None, 12, False]
for i, value in enumerate(uuid_forms):
    field(f'seed UUID form {i}', 'seed', value)
    field(f'recent UUID form {i}', 'recent_asset_ids', [value])
    recipe_field(f'exclude UUID form {i}', 'exclude_asset_ids', [value])
    for kind, key in [('playlist', 'playlist_id'), ('sonic', 'seed_asset_id')]:
        recipe_field(f'{kind} UUID form {i}', 'sources', [{'name': ' 합성 ', 'kind': kind, key: value}])

for size in [0, 1, 999, 1000, 1001]:
    field(f'recent length {size}', 'recent_asset_ids', [ID]*size)
field('recent order and duplicate normalization', 'recent_asset_ids',
      [ID.upper(), '00000000-0000-0000-0000-000000000000', '{'+ID+'}', ID])
for key, lo, hi in [('count', 1, 500), ('artist_gap', 0, 100), ('album_gap', 0, 100), ('exclude_recent', 0, 1000)]:
    for i, value in enumerate([lo, hi, lo-1, hi+1, True, False, ' 2_0 ', '2.0', 2.0,
                               '1e2', 1e2, '２０', 1.25, 10**100, None, [], {}]):
        recipe_field(f'{key} coercion {i}', key, value)
for i, value in enumerate(['', ' ', '\x1c 名前 🎵 \u3000', '🎵'*100, '🎵'*101, 12, None, True]):
    recipe_field(f'source name {i}', 'sources', [{'name': value}])
for size in [0, 1, 16, 17]:
    recipe_field(f'sources length {size}', 'sources', [{'name': f'합성 {i}'} for i in range(size)])
for size in [5000, 5001]:
    recipe_field(f'exclude length {size}', 'exclude_asset_ids', [ID]*size)

rules = [None, LEAF,
         {'kind': 'not', 'children': [LEAF]},
         {'kind': 'condition', 'field': 'year', 'op': 'gte', 'value': 10**100},
         {'kind': 'condition', 'field': 'year', 'op': 'gte', 'value': 1e100},
         {'kind': 'condition', 'field': 'title', 'op': 'exists',
          'value': {'nested': [True, False, 1, 1.0, -0.0, None, 10**1000, '音楽 🎵']}},
         {'kind': 'condition', 'field': 'favorite', 'op': 'eq', 'value': True},
         {'kind': 'condition', 'field': 'last_played', 'op': 'newer_than_days', 'value': 0.5},
         {'kind': 'condition', 'field': 'user.기분', 'op': 'contains', 'value': '편안함'},
         {'kind': 'condition', 'field': 'year', 'op': 'gte', 'value': True},
         {'kind': 'condition', 'field': 'year', 'op': 'gte', 'value': '1'},
         {'kind': 'condition', 'field': 'last_played', 'op': 'newer_than_days', 'value': -1},
         {**LEAF, 'children': None}, {**LEAF, 'extra': 1},
         {'kind': 'not', 'children': [LEAF, LEAF]}]
for i, rule in enumerate(rules):
    recipe_field(f'recipe rule {i}', 'rule', rule)
    recipe_field(f'source rule {i}', 'sources', [{'name': '합성', 'rule': rule}])
deep = deepcopy(LEAF)
for depth in range(1, 10):
    deep = {'kind': 'not', 'children': [deep]}
    if depth in [8, 9]:
        recipe_field(f'rule depth {depth}', 'rule', deep)
for count in [99, 100]:
    recipe_field(f'rule nodes {count+1}', 'rule', {'kind': 'any', 'children': [LEAF]*count})

for level in ['preview', 'recipe', 'source', 'rule']:
    body = deepcopy(BASE)
    if level == 'rule':
        body['recipe']['rule'] = {**LEAF, 'unknown': 1}
    else:
        target = body if level == 'preview' else body['recipe'] if level == 'recipe' else body['recipe']['sources'][0]
        target['unknown'] = 1
    add(f'unknown {level}', body)
for key in ['recipe', 'seed', 'recent_asset_ids']:
    body = deepcopy(BASE)
    body.pop(key, None)
    add(f'missing {key}', body)
for body in [None, [], '', 1, False]:
    add(f'top level {type(body).__name__}', body)
add('duplicate top level last value', BASE,
    raw='{"recipe":{"sources":[{"name":"합성"}]},"seed":"bad","seed":"'+ID+'"}')
add('duplicate recipe last value', BASE,
    raw='{"recipe":{"sources":[{"name":"합성"}],"count":0,"count":2.0},"seed":"'+ID+'"}')
add('single JSON value only', BASE, raw=json.dumps(BASE)+' {}')
add('unpaired surrogate delegates without mutation', BASE,
    raw='{"recipe":{"sources":[{"name":"\\ud800"}]},"seed":"'+ID+'"}', delegate=True)
add('paired surrogate normalizes intact', BASE,
    raw='{"recipe":{"sources":[{"name":"\\ud83c\\udfb5"}]},"seed":"'+ID+'"}')

cases = []
for name, body, raw, delegate in inputs:
    raw = raw if raw is not None else json.dumps(body, ensure_ascii=True, separators=(',', ':'))
    item = {'name': name, 'raw': raw, 'delegate': delegate}
    try:
        decoded = json.loads(raw)
        model = Preview.model_validate(decoded)
        normalized = model.model_dump(mode='json')
        generated = isinstance(decoded, dict) and 'seed' not in decoded
        if generated:
            assert model.seed.version == 4 and model.seed.variant == RFC_4122
            normalized['seed'] = GENERATED
        item.update(valid=True, generated_seed=generated, normalized=normalized)
    except ValidationError as error:
        item.update(valid=False, validation_errors=[{'type': row['type'], 'loc': list(row['loc']), 'msg': row['msg']}
                                                    for row in error.errors(include_url=False)])
    except (ValueError, TypeError) as error:
        item.update(valid=False, error_type=type(error).__name__)
    cases.append(item)

path = Path(__file__).resolve().parents[1] / 'discovery_input_fixture.json'
path.write_text(json.dumps(cases, ensure_ascii=True, separators=(',', ':'))+'\n', encoding='utf-8')
print(json.dumps({'cases': len(cases), 'valid': sum(c['valid'] for c in cases),
                  'delegate': sum(c['delegate'] for c in cases)}))
