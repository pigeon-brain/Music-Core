"""Golden PlaylistInput contracts from the actual Python model, without writes."""
from copy import deepcopy
import json
from pathlib import Path

from pydantic import ValidationError
from core.api import PlaylistInput

UUID = '12345678-1234-5678-abcd-1234567890ab'
leaf = {'kind': 'condition', 'field': 'title', 'op': 'contains', 'value': 'off vocal'}
smart = {'name': ' 스마트 🎵 ', 'rule': leaf}
static = {'name': ' 일반 🎵 ', 'kind': 'STATIC'}
cases = []


def add(label, body, *, raw=None):
    raw = json.dumps(body, ensure_ascii=True, separators=(',', ':')) if raw is None else raw
    record = {'name': label, 'raw': raw}
    try:
        parsed = PlaylistInput.model_validate_json(raw)
        normalized = parsed.model_dump(mode='json')
        try:
            json.dumps(normalized, allow_nan=False)
            if parsed.rule is not None:
                json.dumps(parsed.rule.model_dump(), allow_nan=False)
        except ValueError:
            record.update(valid=True, delegated=True)
            cases.append(record)
            return
        # playlist_values additionally strips the name; authorization of entries
        # is performed against PostgreSQL separately, after model validation.
        values = {key: value for key, value in normalized.items() if key != 'expected_version'}
        values['name'] = values['name'].strip()
        record.update(valid=True, normalized=normalized, values=values)
    except (ValidationError, ValueError, OverflowError):
        record['valid'] = False
    cases.append(record)


add('smart defaults', smart)
add('static defaults', static)
for base in (smart, static):
    kind = 'smart' if base is smart else 'static'
    for value in ('', ' ', '\x1c\x1f 이름 \u3000', '\u0085\u00a0 이름 \u2003', '\u200bname\u200b',
                  '한'*200, '한'*201, '🎵'*200, '🎵'*201, 'e\u0301'*100, 'e\u0301'*101,
                  ' x'+' '*199, 123, None, False, [], {}):
        add(f'{kind} name {value!r}'[:90], {**base, 'name': value})
    for field, values in (
        ('kind', ('SMART', 'STATIC', 'smart', '', None, False, 1, [], {})),
        ('sort_by', ('title', 'artist', 'album', 'year', 'added_at', 'play_count', 'total_play_count',
                     'Title', '', None, False, 1, [], {})),
        ('entries', ([], [UUID, UUID], [UUID.upper(), '{'+UUID+'}', 'urn:uuid:'+UUID, UUID.replace('-', '')],
                     ['', ' ', 'not-a-uuid', '曲🎵', '\x00'], [1], [None], [False], [{}],
                     None, {}, '', False, 1)),
    ):
        for value in values:
            add(f'{kind} {field} {value!r}'[:100], {**base, field: value})
    integers = (1, 5000, 0, -1, 5001, True, False, 2.0, 1.2, 1e2, 1e100,
                9007199254740993.0, 1e18, float(2**63), 10**100, 10**400, '1', ' 2_0 ', '2.0', '2.00', '+2.0',
                '02.0', '2_0.0', '2.', '.0', '1e2', '2.00000000000000001', '2__0', '_2',
                '2_', '2\x1c', '\u00a02\u3000', '２', '1' * 4300, '1' * 4301, None, [], {})
    for field in ('limit', 'expected_version'):
        for index, value in enumerate(integers):
            add(f'{kind} {field} case {index}: {value!r}'[:100], {**base, field: value})
    for size in (5000, 5001):
        add(f'{kind} entries size {size}', {**base, 'entries': [UUID]*size})
    for field in ('name', 'kind', 'rule', 'entries', 'sort_by', 'limit', 'expected_version'):
        add(f'{kind} missing {field}', {key: value for key, value in base.items() if key != field})
    add(f'{kind} unknown asset_ids', {**base, 'asset_ids': []})
    add(f'{kind} unknown field', {**base, 'extra': 1})

rules = [None, leaf, {'kind': 'not', 'children': [{'kind': 'any', 'children': [leaf, {**leaf, 'value': 'instrument'}]}]},
         {'kind': 'condition', 'field': 'favorite', 'op': 'eq', 'value': True},
         {'kind': 'condition', 'field': 'year', 'op': 'gte', 'value': 1990.0},
         {'kind': 'condition', 'field': 'last_played', 'op': 'newer_than_days', 'value': 7},
         {'kind': 'condition', 'field': 'title', 'op': 'exists', 'value': {'nested': [True, 1, 1.5, None, '🎵']}},
         {'kind': 'condition', 'field': 'title', 'op': 'exists'},
         {'kind': 'not', 'children': [leaf], 'field': None, 'op': None, 'value': None},
         {'kind': 'condition', 'field': 'year', 'op': 'gte', 'value': True},
         {'kind': 'condition', 'field': 'year', 'op': 'gte', 'value': '1'},
         {'kind': 'condition', 'field': 'year', 'op': 'gte', 'value': 10**100},
         {'kind': 'condition', 'field': 'year', 'op': 'gte', 'value': 10**400},
         {'kind': 'condition', 'field': 'last_played', 'op': 'newer_than_days', 'value': -1},
         {'kind': 'condition', 'field': 'user.기분', 'op': 'contains', 'value': '편안함'},
         {'kind': 'condition', 'field': 'user.²½', 'op': 'contains', 'value': ''},
         {**leaf, 'value': '🎵'*500}, {**leaf, 'value': '🎵'*501},
         {**leaf, 'children': None}, {**leaf, 'unexpected': 1}, {'kind': 'not', 'children': [leaf, leaf]},
         {**leaf, 'field': ''}, {**leaf, 'op': ''}, {**leaf, 'op': 'gt'},
         {'kind': 'all', 'children': [leaf], 'field': ''}, {}, [], 'bad', False, 1]
for index, rule in enumerate(rules):
    for base in (smart, static):
        add(f'{base.get("kind", "SMART")} rule case {index}', {**base, 'rule': deepcopy(rule)})
deep = deepcopy(leaf)
for depth in range(1, 10):
    deep = {'kind': 'not', 'children': [deep]}
    add(f'smart rule depth {depth}', {**smart, 'rule': deepcopy(deep)})
for size in (99, 100):
    add(f'smart rule nodes {size+1}', {**smart, 'rule': {'kind': 'any', 'children': [leaf]*size}})
for body in (None, [], 'bad', True, 1):
    add(f'non-object {body!r}', body)
for raw in ('{', '{} {}', '{"name":"\\ud800","kind":"STATIC"}',
            '{"name":"\\udc00","kind":"STATIC"}', '{"name":"\\ud83c\\udfb5","kind":"STATIC"}',
            '{"name":"x","kind":"STATIC","expected_version":1.00000000000000001}',
            '{"name":"x","kind":"STATIC","expected_version":9007199254740993.0}',
            '{"name":"x","kind":"STATIC","expected_version":1e309}',
            '{"name":"x","rule":{"kind":"condition","field":"title","op":"exists","value":[1e309]}}',
            '{"name":"x","rule":{"kind":"condition","field":"title","op":"exists","value":[1e-324,9007199254740993.0,-0.0]}}'):
    add(f'raw {raw[:90]}', None, raw=raw)

path = Path(__file__).resolve().parents[1] / 'playlists_input_fixture.json'
path.write_text(json.dumps(cases, ensure_ascii=True, separators=(',', ':'))+'\n', encoding='utf-8')
print(f'{len(cases)} Python PlaylistInput cases ({sum(case["valid"] for case in cases)} valid)')
