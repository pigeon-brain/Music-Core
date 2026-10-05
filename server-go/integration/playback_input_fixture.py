"""Golden playback models and receipt hashes from the actual Python service.

No server or database is opened. A stub supplies the empty receipt lookup; the
real PlaybackService.receipt performs all receipt normalization and hashing.
"""
import base64
import json
import math
from pathlib import Path
import random
import struct
from types import SimpleNamespace

from pydantic import ValidationError
from core.playback import Command, NewSession, PlaybackService

IDENT = '12345678-1234-5678-abcd-1234567890ab'
OTHER = 'aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee'
BASE = {'command_id': IDENT, 'expected_version': 1, 'action': 'play'}
SOURCE = {'asset_ids': [IDENT, OTHER, IDENT]}
REPLACE = {**BASE, 'action': 'replace', 'source': SOURCE}
cases = []
service = object.__new__(PlaybackService)
db = SimpleNamespace(get=lambda *args: None)
row = SimpleNamespace(id=IDENT)


def add(name, body=None, *, kind='command', raw=None, repeat_assets=0):
    raw = json.dumps(body, ensure_ascii=True, separators=(',', ':')) if raw is None else raw
    record = {'name': name, 'kind': kind}
    if isinstance(raw, bytes):
        record['raw_b64'] = base64.b64encode(raw).decode('ascii')
    else:
        record['raw'] = raw
    try:
        decoded = json.loads(raw)
        model = (Command if kind == 'command' else NewSession).model_validate(decoded)
        normalized = model.model_dump(mode='json')
        record['valid'] = True
        delegated = False
        try:
            text = raw.decode('utf-8') if isinstance(raw, bytes) else raw
            json.loads(text)
            # Non-finite inputs use fallback even when model_dump(mode='json')
            # converts values inside an arbitrary catalog_query to null.
            json.dumps(decoded, allow_nan=False)
            json.dumps(normalized, ensure_ascii=False, allow_nan=False).encode('utf-8')
            if kind == 'command' and model.expected_version > 2**63-1:
                delegated = True
        except (UnicodeError, ValueError, OverflowError):
            delegated = True
        if not delegated:
            record['normalized'] = normalized
            if kind == 'command':
                _, record['hash'] = service.receipt(db, row, model, model.action)
        record['delegated'] = delegated
    except (ValidationError, ValueError, UnicodeError, OverflowError):
        record['valid'] = False
    if repeat_assets:
        # Expand in the Go test, avoiding megabytes of identical UUID strings in
        # source control. Validation and the stored hash used the complete list.
        compact = json.loads(raw)
        compact['source']['asset_ids'] = [IDENT]
        record['raw'] = json.dumps(compact, separators=(',', ':'))
        record['repeat_assets'] = repeat_assets
        if 'normalized' in record:
            record['normalized']['source']['asset_ids'] = [IDENT]
    cases.append(record)


valid_actions = {
    'replace': {'source': SOURCE}, 'append': {'source': SOURCE}, 'insert_next': {'source': SOURCE},
    'move': {'entry_id': IDENT}, 'remove': {'entry_id': IDENT}, 'select': {'entry_id': IDENT},
    'seek': {'position': 0}, 'repeat': {'repeat_mode': 'off'}, 'shuffle': {'shuffled': False},
    'clear': {}, 'play': {}, 'pause': {}, 'stop': {}, 'next': {}, 'previous': {}, 'release_output': {},
}
optional = ('source', 'entry_id', 'before_entry_id', 'position', 'start_index', 'start_asset_id',
            'repeat_mode', 'shuffled', 'play_when_ready', 'random_start')
samples = {'source': SOURCE, 'entry_id': IDENT, 'before_entry_id': OTHER, 'position': 1,
           'start_index': 0, 'start_asset_id': OTHER, 'repeat_mode': 'all', 'shuffled': False,
           'play_when_ready': False, 'random_start': False}
for action, fields in valid_actions.items():
    body = {**BASE, 'action': action, **fields}
    add('action '+action, body)
    add('action null defaults '+action, {**{key: None for key in optional}, **body})
    add('action missing required '+action, {**BASE, 'action': action})
    for key in optional:
        add(action+' supplied '+key, {**body, key: samples[key]})
for field in BASE:
    add('missing '+field, {key: value for key, value in BASE.items() if key != field})
for action in ('', 'PLAY', 'claim_output', None, 1, True, [], {}):
    add('invalid action '+repr(action), {**BASE, 'action': action})
for key in ('extra', 'lease_token', 'Action', 'expectedVersion'):
    add('unknown command '+key, {**BASE, key: None})

uuid_values = (IDENT, IDENT.upper(), IDENT.replace('-', ''), '{'+IDENT+'}', 'urn:uuid:'+IDENT,
    '{'+IDENT.replace('-', '')+'}', '{{'+IDENT+'}}', 'uuid:'+IDENT, 'urn:'+IDENT, 'URN:UUID:'+IDENT,
    'urn:uuid:'+IDENT.replace('-', ''), 'urn:uuid:{'+IDENT+'}', IDENT.replace('-', '--'),
    IDENT[:8]+IDENT[9:], ' '+IDENT, IDENT+'\n', '', 'bad', '00000000-0000-0000-0000-000000000000',
    'ffffffff-ffff-ffff-ffff-ffffffffffff', '１'*32, None, 1, False, [], {})
for index, value in enumerate(uuid_values):
    add(f'command UUID {index}', {**BASE, 'command_id': value})
    add(f'entry UUID {index}', {**BASE, 'action': 'select', 'entry_id': value})
    add(f'before UUID {index}', {**BASE, 'action': 'move', 'entry_id': IDENT, 'before_entry_id': value})
    add(f'start UUID {index}', {**REPLACE, 'start_asset_id': value})
    add(f'asset UUID {index}', {**REPLACE, 'source': {'asset_ids': [value]}})
    add(f'playlist UUID {index}', {**REPLACE, 'source': {'playlist_id': value}})
    add(f'session UUID {index}', {'id': value, 'name': 'session'}, kind='session')

integers = (0, 1, -1, 19999, 20000, True, False, 1.0, 1.2, 1e2, 9007199254740993,
    9007199254740993.0, 2**63-1, 2**63, float(2**63), 10**100, '1', ' 2_0 ', '1.0', '1.00',
    '+1', '-0', '01', '1e2', '1.', '.0', '1__0', '1_', '_1', '1_.0', '1.0_0', '1\x1c',
    '\u00a01\u3000', '１', '1'*4300, '1'*4301, None, [], {})
for index, value in enumerate(integers):
    add(f'version integer {index}', {**BASE, 'expected_version': value})
    add(f'start integer {index}', {**REPLACE, 'start_index': value})
    add(f'playlist version integer {index}', {**REPLACE, 'source': {'playlist_id': IDENT, 'expected_playlist_version': value}})
for raw in ('1.00000000000000001', '9007199254740993.0', '1e-324', '-0', '-0.0'):
    add('raw version '+raw, raw='{"command_id":"'+IDENT+'","expected_version":'+raw+',"action":"play"}')
for digits in (4300, 4301):
    add(f'raw playlist version digits {digits}', raw='{"command_id":"'+IDENT+'","expected_version":1,"action":"replace","source":{"playlist_id":"'+IDENT+'","expected_playlist_version":'+'1'*digits+'}}')

float_values = (0, -0.0, 1, True, False, 0.1, 86400, 86400.000001, -0.1, 5e-324, -5e-324,
    1e-7, 1e-4, 1.2345678901234567, '0', '-0', '-0.0', '1e-324', '-1e-324', '1e309',
    '.5', '1.', '+1', '1_0.25', '1_.0', '1._0', '1e_1', '1_e1', '1e+_1', '+_1', '._5',
    '1_._0', '_1', '1_', '1__0', '0x1p0', 'NaN', 'Infinity', '\u00a01.2\u3000', '1\x1c',
    None, [], {}, '', '１', float('nan'), float('inf'))
for index, value in enumerate(float_values):
    add(f'position float {index}', {**BASE, 'action': 'seek', 'position': value})
for raw in ('-0', '-0.0', '1e-324', '-1e-324', '1.00000000000000001'):
    add('raw position '+raw, raw='{"command_id":"'+IDENT+'","expected_version":1,"action":"seek","position":'+raw+'}')
bool_values = (None, True, False, 0, 1, -0.0, 1.0, 1.2, 2, -1, 1e-324, 'true', 'FALSE',
    'ON', 'off', 'y', 'n', 'YES', 'No', 't', 'F', '0', '1', ' True ', ' 1', '', [], {}, '１')
for index, value in enumerate(bool_values):
    for key in ('shuffled', 'play_when_ready', 'random_start'):
        body = {**BASE, 'action': 'shuffle'} if key == 'shuffled' else REPLACE
        add(f'{key} boolean {index}', {**body, key: value})
for value in ('off', 'all', 'one', 'OFF', '', 0, False, None, [], {}):
    add('repeat '+repr(value), {**BASE, 'action': 'repeat', 'repeat_mode': value})
for fields in ({'start_index': 0, 'start_asset_id': IDENT}, {'start_index': 0, 'random_start': True},
               {'start_asset_id': IDENT, 'random_start': True}, {'start_index': 0, 'random_start': False}):
    add('conflicting start '+str(len(cases)), {**REPLACE, **fields})

source_values = (None, {}, [], '', True, {'asset_ids': []}, {'asset_ids': None},
    {'asset_ids': IDENT}, {'asset_ids': [IDENT, OTHER, IDENT]}, {'playlist_id': IDENT},
    {'playlist_id': IDENT, 'expected_playlist_version': 1}, {'expected_playlist_version': 1},
    {'asset_ids': [IDENT], 'expected_playlist_version': 1}, {'asset_ids': [IDENT], 'playlist_id': IDENT},
    {'asset_ids': [IDENT], 'catalog_query': {}}, {'asset_ids': [IDENT], 'extra': None},
    {'catalog_query': {}}, {'catalog_query': []}, {'catalog_query': ''}, {'catalog_query': False},
    {'catalog_query': {'query': '曲 🎵\u2028\u2029', 'unknown': True}},
    {'catalog_query': {'nested': [None, True, False, 0, 1.0, -0.0, {'🦉': '한글'}]}},
    {'catalog_query': {'number': float('nan')}}, {'catalog_query': {'number': float('inf')}})
for index, source in enumerate(source_values):
    add(f'source case {index}', {**REPLACE, 'source': source})
for count in (19999, 20000, 20001):
    add(f'asset list limit {count}', {**REPLACE, 'source': {'asset_ids': [IDENT]*count}}, repeat_assets=count)
for source in ({'catalog': {'kind': 'library'}}, {'catalog': {'kind': 'album', 'album_id': IDENT}},
               {'catalog': {'kind': 'artist', 'artist': ' artist '}}, {'catalog': {'kind': 'artist', 'artist_id': IDENT}}):
    add('catalog ordinary '+str(len(cases)), {**REPLACE, 'source': source})
for kind in ('library', 'album', 'artist', 'playlist', '', None, 1):
    for fields in ({}, {'album_id': IDENT}, {'artist': 'artist'}, {'artist_id': IDENT},
                   {'artist': 'artist', 'artist_id': IDENT}, {'artist': 'artist', 'album_id': IDENT},
                   {'album_id': None, 'artist': None, 'artist_id': None}, {'extra': None}):
        add('catalog fields '+str(len(cases)), {**REPLACE, 'source': {'catalog': {'kind': kind, **fields}}})
for index, artist in enumerate(('', ' ', '\x1c\x1f', '\u00a0\u3000', '\u200b', '한'*500, '한'*501,
                                '🎵'*500, '🎵'*501, 'e\u0301'*250, '\x00', ' <>&/\\"\n ', 1, False, [], {})):
    add(f'catalog artist {index}', {**REPLACE, 'source': {'catalog': {'kind': 'artist', 'artist': artist}}})
for field in ('album_id', 'artist_id'):
    for index, value in enumerate(uuid_values):
        add(f'catalog {field} UUID {index}', {**REPLACE, 'source': {'catalog': {'kind': 'album' if field == 'album_id' else 'artist', field: value}}})
collection = {'kind': 'album', 'id': IDENT, 'expected_revision': 'a'*64}
for index, fields in enumerate((collection, {**collection, 'kind': 'playlist'}, {**collection, 'kind': 'artist'},
    {**collection, 'extra': None}, {'kind': 'album', 'id': IDENT}, None, [], {},
    *({**collection, 'expected_revision': revision} for revision in ('a'*63, 'a'*65, 'A'*64, 'g'*64, 'a'*64+'\n', None, 1)))):
    add(f'collection case {index}', {**REPLACE, 'source': {'collection': fields}})
for index, value in enumerate(uuid_values):
    add(f'collection UUID {index}', {**REPLACE, 'source': {'collection': {**collection, 'id': value}}})

for index, name in enumerate(('', ' ', '\x1c\x1f name \u3000', '\u00a0 name \u2003', '\u200b', '\x00',
    '한'*200, '한'*201, '🎵'*200, '🎵'*201, 'e\u0301'*100, 'e\u0301'*101, None, True, 1, [], {})):
    add(f'session name {index}', {'id': IDENT, 'name': name}, kind='session')
for body in ({'id': IDENT}, {'name': 'session'}, {'id': IDENT, 'name': 'session', 'extra': None}, None, [], {}, ''):
    add('session body '+str(len(cases)), body, kind='session')
for body in (None, [], {}, '', 0, False):
    add('command body '+str(len(cases)), body)

# Unicode sorting uses code points, not UTF-16 code units; these keys cross the
# BMP boundary and exercise literal JSON controls, combining text and HTML.
unicode_query = {'\U00010000': 'astral', '\ue000': 'BMP', '🎵': 'music', 'é': 'composed',
    'e\u0301': 'combining', 'ß': 'Straße', '\x00': '\x00\b\f\n\r\t\x1f\x7f\u0085',
    '\u2028\u2029': '\u2028\u2029', '<>&/\\"': '<>&/\\"', '\ufffd': '\ufffd'}
add('Unicode receipt ordering', {**REPLACE, 'source': {'catalog_query': unicode_query}})
numeric_values = [0.0, -0.0, 1.0, 1e-4, 1e-5, 1e15, 1e16, 1e20, 1e23,
    5e-324, -5e-324, 2.2250738585072014e-308, 1.7976931348623157e308, 1.2345678901234567]
rng = random.Random(730914)
while len(numeric_values) < 526:
    value = struct.unpack('>d', rng.getrandbits(64).to_bytes(8, 'big'))[0]
    if math.isfinite(value):
        numeric_values.append(value)
for offset in range(0, len(numeric_values), 32):
    add(f'float receipt group {offset//32}', {**REPLACE, 'source': {'catalog_query': {'floats': numeric_values[offset:offset+32]}}})
for value in (10**100, -(10**100), 9007199254740993, 0):
    add('large JSON integer '+str(len(cases)), {**REPLACE, 'source': {'catalog_query': {'integer': value}}})
for text in ('1e-324', '-1e-324', '9007199254740993.0', '1.00000000000000001', '-0', '1e309'):
    add('raw catalog number '+text, raw='{"command_id":"'+IDENT+'","expected_version":1,"action":"replace","source":{"catalog_query":{"number":'+text+'}}}')
for raw in ('{', '{} {}', '{"id":"'+IDENT+'","name":"\\ud800"}',
            '{"id":"'+IDENT+'","name":"\\ud83c\\udfb5"}'):
    add('raw session '+str(len(cases)), raw=raw, kind='session')
add('duplicate action last wins', raw='{"command_id":"'+IDENT+'","expected_version":1,"action":"bad","action":"play"}')
add('unpaired catalog Unicode', raw='{"command_id":"'+IDENT+'","expected_version":1,"action":"replace","source":{"catalog_query":{"\\ud800":"value"}}}')
for encoding in ('utf-8-sig', 'utf-16', 'utf-16-le', 'utf-16-be', 'utf-32'):
    add('encoded command '+encoding, raw=json.dumps(BASE).encode(encoding))
    add('encoded session '+encoding, raw=json.dumps({'id': IDENT, 'name': 'session'}).encode(encoding), kind='session')
add('invalid UTF8 command', raw=b'{"command_id":"'+IDENT.encode()+b'","expected_version":1,"action":"play","extra":"\xff"}')

path = Path(__file__).resolve().parents[1] / 'playback_input_fixture.json'
path.write_text(json.dumps(cases, ensure_ascii=True, separators=(',', ':'), allow_nan=False)+'\n', encoding='utf-8')
print(json.dumps({'cases': len(cases), 'valid': sum(case['valid'] for case in cases),
    'delegated': sum(case.get('delegated', False) for case in cases),
    'receipt_hashes': sum('hash' in case for case in cases), 'finite_float_values': len(numeric_values)}))
