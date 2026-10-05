"""Generate normalized input/receipt fixtures from the actual Python models."""
import hashlib
import json
from pathlib import Path
from uuid import uuid4

from pydantic import ValidationError
from core.filter_presets import SavePreset, DeletePreset

ident = 'dd886812-4a08-4cb1-8250-67ef23e01c00'
operation = '45b4665c-a24a-4d66-ac6d-86cbe0ff68b9'
leaf = {'kind': 'condition', 'field': 'title', 'op': 'contains', 'value': 'off vocal'}
base = {'operation_id': operation, 'user_id': 'synthetic-フィルター🎵', 'expected_version': 0, 'name': '  Saved 初音<&>🎵  ', 'rule': leaf}
cases = []

def add(label, value, deleting=False):
    raw = json.dumps(value, ensure_ascii=False)
    record = dict(label=label, raw=raw, deleting=deleting, preset_id=ident)
    try:
        parsed = (DeletePreset if deleting else SavePreset).model_validate_json(raw)
        fields = parsed.model_dump(mode='json')
        digest = hashlib.sha256(json.dumps(dict(preset_id=ident, deleting=deleting, **fields), sort_keys=True, separators=(',', ':')).encode()).hexdigest()
        record.update(valid=True, normalized=fields, digest=digest)
    except (ValidationError, ValueError):
        record['valid'] = False
    cases.append(record)

add('minimal', base)
for value in [False, True, 1.0, '2', '2.0', ' 2 ', '2_000', -1, 1.5, None, '1e2']:
    add('version-' + repr(value), {**base, 'expected_version': value})
for name in ['', ' ', '\x1c Saved \x1f', 'x' * 200, 'x' * 201, None, 42]:
    add('name-' + repr(name)[:20], {**base, 'name': name})
for user in ['', 'u' * 100, 'u' * 101, None, 42]:
    add('user-' + repr(user)[:20], {**base, 'user_id': user})
for ident_form in [operation.upper(), operation.replace('-', ''), 'urn:uuid:' + operation, '{' + operation + '}', '', None]:
    add('uuid-' + str(ident_form), {**base, 'operation_id': ident_form})
for value in [4, 4.5, 1e-7, 1e-4, 1e15, 1e16, -0.0, 9223372036854775808, True, '4']:
    add('number-' + repr(value), {**base, 'rule': {'kind': 'condition', 'field': 'rating', 'op': 'gte', 'value': value}})
for value in [None, {'曲🎵': ['初音', 1e-7, True, None]}, [], False, -0.0]:
    add('exists-' + repr(value), {**base, 'rule': {'kind': 'condition', 'field': 'title', 'op': 'exists', 'value': value}})
add('multi-exclusion', {**base, 'rule': {'kind': 'not', 'children': [{'kind': 'any', 'children': [leaf, {**leaf, 'value': 'instrument'}]}]}})
add('hundred-nodes', {**base, 'rule': {'kind': 'any', 'children': [leaf] * 99}})
add('too-many-nodes', {**base, 'rule': {'kind': 'any', 'children': [leaf] * 100}})
deep = leaf
for depth in range(10):
    deep = {'kind': 'not', 'children': [deep]}
    add('depth-' + str(depth + 1), {**base, 'rule': deep})
for key in ['name', 'rule', 'user_id', 'operation_id', 'expected_version']:
    add('missing-' + key, {k: v for k, v in base.items() if k != key})
add('unknown', {**base, 'unexpected': True})
delete = {k: base[k] for k in ['operation_id', 'user_id', 'expected_version']}
for value in [0, 1, '1', True, -1, 1.5, None]:
    add('delete-version-' + repr(value), {**delete, 'expected_version': value}, True)
add('delete-extra', {**delete, 'expected_version': 1, 'name': 'unknown'}, True)

path = Path(__file__).resolve().parents[1] / 'filter_presets_input_fixture.json'
path.write_text(json.dumps(cases, ensure_ascii=False, indent=2), encoding='utf-8')
print(f'{len(cases)} Python input/receipt fixtures generated')
