"""Actual Pydantic output/quality models and PlaybackService receipt hashes.

Only synthetic strings are used for lease/prepared tokens. No database or
server is contacted; receipt lookup is replaced by an always-empty stub.
"""
import base64
import json
from pathlib import Path
from types import SimpleNamespace

from pydantic import ValidationError
from core.playback import Claim, Lease, Report, PrepareNext, StreamTicket, Transition, PlaybackService
from core.stream_quality import Context, Preferences

IDENT = '12345678-1234-5678-abcd-1234567890ab'
OTHER = 'aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee'
LEASE = {'generation': 1, 'lease_token': 'synthetic-lease-'+'x'*32}
IDENTITY = {'command_id': IDENT, 'expected_version': 1}
models = {'claim': Claim, 'lease': Lease, 'report': Report, 'prepare': PrepareNext,
          'ticket': StreamTicket, 'transition': Transition, 'context': Context, 'preferences': Preferences}
bases = {
    'claim': {**IDENTITY, 'client_id': OTHER, 'label': ' Synthetic output '},
    'lease': LEASE,
    'report': {**LEASE, 'sequence': 1, 'transport_revision': 1, 'state': 'playing', 'position': 0},
    'prepare': {**LEASE, 'expected_version': 1},
    'ticket': LEASE,
    'transition': {**LEASE, **IDENTITY, 'prepared_token': 'synthetic-prepared-'+'x'*64,
                   'sequence': 1, 'previous_position': 100, 'position': 0},
    'context': {'profile_id': IDENT},
    'preferences': {},
}
actions = {'claim': 'claim_output', 'transition': 'natural_transition'}
service = object.__new__(PlaybackService)
db = SimpleNamespace(get=lambda *args: None)
row = SimpleNamespace(id=IDENT)
cases = []


def add(kind, name, body=None, *, raw=None):
    raw = json.dumps(body, ensure_ascii=True, separators=(',', ':')) if raw is None else raw
    record = {'kind': kind, 'name': kind+' '+name}
    if isinstance(raw, bytes):
        record['raw_b64'] = base64.b64encode(raw).decode('ascii')
    else:
        record['raw'] = raw
    try:
        decoded = json.loads(raw)
        model = models[kind].model_validate(decoded)
        normalized = model.model_dump(mode='json')
        record['valid'] = True
        delegated = False
        try:
            text = raw.decode('utf-8') if isinstance(raw, bytes) else raw
            json.loads(text)
            json.dumps(decoded, allow_nan=False)
            json.dumps(normalized, ensure_ascii=False, allow_nan=False).encode('utf-8')
        except (UnicodeError, ValueError, OverflowError):
            delegated = True
        record['delegated'] = delegated
        if not delegated:
            record['normalized'] = normalized
            if kind in actions:
                record['action'] = actions[kind]
                _, record['hash'] = service.receipt(db, row, model, actions[kind])
    except (ValidationError, ValueError, UnicodeError, OverflowError):
        record['valid'] = False
    cases.append(record)


for kind, base in bases.items():
    add(kind, 'ordinary defaults', base)
    for key, field in models[kind].model_fields.items():
        add(kind, 'null '+key, {**base, key: None})
        if field.is_required():
            add(kind, 'missing '+key, {k: v for k, v in base.items() if k != key})
    for key in ('extra', 'unknown_field', 'generation_id', 'ExpectedVersion'):
        add(kind, 'unknown '+key, {**base, key: None})
    for index, body in enumerate((None, [], '', 'body', 1, True)):
        add(kind, f'wrong body {index}', body)

uuid_values = (IDENT, IDENT.upper(), IDENT.replace('-', ''), '{'+IDENT+'}', 'urn:uuid:'+IDENT,
    '{'+IDENT.replace('-', '')+'}', '{{'+IDENT+'}}', 'uuid:'+IDENT, 'urn:'+IDENT, 'URN:UUID:'+IDENT,
    'urn:uuid:'+IDENT.replace('-', ''), 'urn:uuid:{'+IDENT+'}', IDENT.replace('-', '--'),
    IDENT[:8]+IDENT[9:], ' '+IDENT, IDENT+'\n', '', 'bad', '00000000-0000-0000-0000-000000000000',
    'ffffffff-ffff-ffff-ffff-ffffffffffff', None, 1, False, [], {})
for kind, keys in (('claim', ('command_id', 'client_id')), ('transition', ('command_id',)),
                   ('report', ('entry_id',)), ('context', ('profile_id',))):
    for key in keys:
        for index, value in enumerate(uuid_values):
            add(kind, f'{key} UUID {index}', {**bases[kind], key: value})

integers = (0, 1, -1, 2, True, False, 1.0, 1.2, 1e2, 9007199254740993,
    9007199254740993.0, 2**63-1, 2**63, float(2**63), 10**100, '1', ' 2_0 ', '1.0', '1.00',
    '+1', '-0', '01', '1e2', '1.', '.0', '1__0', '1_', '_1', '1_.0', '1.0_0', '1\x1c',
    '\u00a01\u3000', '１', '1'*4300, '1'*4301, None, [], {})
for kind, keys in (('claim', ('expected_version',)), ('lease', ('generation',)),
                   ('prepare', ('expected_version',)), ('report', ('sequence', 'transport_revision')),
                   ('transition', ('expected_version', 'generation', 'sequence'))):
    for key in keys:
        for index, value in enumerate(integers):
            add(kind, f'{key} integer {index}', {**bases[kind], key: value})
        for raw_number in ('1.00000000000000001', '9007199254740993.0', '1e-324', '-0', '-0.0', '1e309'):
            body = {**bases[kind], key: '__NUMBER__'}
            raw = json.dumps(body).replace('"__NUMBER__"', raw_number)
            add(kind, f'{key} raw {raw_number}', raw=raw)
for digits in (4300, 4301):
    body = {**bases['claim'], 'expected_version': '__NUMBER__'}
    add('claim', f'raw integer digits {digits}', raw=json.dumps(body).replace('"__NUMBER__"', '1'*digits))

float_values = (0, -0.0, 1, True, False, 0.1, 15, 15.000001, 86400, 86400.000001, -0.1,
    5e-324, -5e-324, 1e-7, 1e-4, 1.2345678901234567, '0', '-0', '-0.0', '1e-324', '-1e-324',
    '1e309', '.5', '1.', '+1', '1_0.25', '1_.0', '1._0', '1e_1', '1_e1', '1e+_1', '+_1',
    '._5', '1_._0', '_1', '1_', '1__0', '0x1p0', 'NaN', 'Infinity', '\u00a01.2\u3000',
    '1\x1c', None, [], {}, '', '１', float('nan'), float('inf'))
for kind, keys in (('report', ('position',)), ('ticket', ('start',)),
                   ('transition', ('previous_position', 'position'))):
    for key in keys:
        for index, value in enumerate(float_values):
            add(kind, f'{key} float {index}', {**bases[kind], key: value})
        for raw_number in ('-0', '-0.0', '1e-324', '-1e-324', '1.00000000000000001', '15.00000000000000001'):
            body = {**bases[kind], key: '__NUMBER__'}
            add(kind, f'{key} raw {raw_number}', raw=json.dumps(body).replace('"__NUMBER__"', raw_number))

bool_values = (None, True, False, 0, 1, -0.0, 1.0, 1.2, 2, -1, 'true', 'FALSE', 'ON',
    'off', 'y', 'n', 'YES', 'No', 't', 'F', '0', '1', ' True ', ' 1', '', [], {}, '１')
for kind, key in (('claim', 'takeover'), ('context', 'route_verified')):
    for index, value in enumerate(bool_values):
        add(kind, f'{key} boolean {index}', {**bases[kind], key: value})
    for raw_number in ('1.00000000000000001', '1e-324', '-1e-324'):
        add(kind, key+' raw '+raw_number, raw=json.dumps({**bases[kind], key: '__NUMBER__'}).replace('"__NUMBER__"', raw_number))

text_fields = [('claim', 'label', 100), ('lease', 'lease_token', 128), ('transition', 'prepared_token', 2048),
    ('context', 'network_status', 240), ('context', 'device_name', 160), ('context', 'pcm_encoding', 32),
    ('context', 'route_status', 240), ('context', 'os_encoding', 64), ('context', 'os_format_source', 80),
    ('context', 'mix_encoding', 64), ('context', 'bluetooth_codec', 64), ('context', 'bluetooth_status', 240)]
for kind, key, maximum in text_fields:
    values = ('', ' ', '\x1c\x1f label \u3000', '\u00a0 label \u2003', '\u200b', '\x00',
        'x'*31, 'x'*32, 'x'*63, 'x'*64, 'x'*maximum, 'x'*(maximum+1),
        '한'*maximum, '한'*(maximum+1), '🎵'*maximum, '🎵'*(maximum+1),
        'e\u0301'*(maximum//2), ' x'+' '*(maximum-1), ' <>&/\\"\n\u2028\u2029 ',
        '\x1c'*maximum, None, False, 1, [], {})
    for index, value in enumerate(values):
        add(kind, f'{key} text {index}', {**bases[kind], key: value})

enums = [('report', 'state', ('loading', 'playing', 'paused', 'stopped', 'ended', 'blocked', 'error')),
    ('report', 'error', ('autoplay', 'media_unsupported', 'network', 'file_unavailable', 'decode', 'unknown')),
    ('context', 'network', ('metered', 'unmetered', 'unknown')),
    ('context', 'route', ('bluetooth', 'usb', 'wired', 'speaker', 'hdmi', 'unknown')),
    ('context', 'platform', ('android', 'windows', 'linux', 'browser')),
    ('preferences', 'mode', ('auto', 'original', 'custom')),
    ('preferences', 'network_mode', ('auto', 'metered', 'unmetered'))]
for kind, key, choices in enums:
    for index, value in enumerate((*choices, choices[0].upper(), ' '+choices[0], '', None, False, 0, [], {})):
        add(kind, f'{key} enum {index}', {**bases[kind], key: value})

bounded = [('max_sample_rate', 8000, 768000), ('pcm_sample_rate', 8000, 768000),
    ('os_sample_rate', 8000, 768000), ('mix_sample_rate', 8000, 768000), ('bluetooth_sample_rate', 8000, 768000),
    ('max_stream_kbps', 8, 100000), ('os_channels', 1, 64), ('bluetooth_bit_depth', 8, 64)]
for key, lower, upper in bounded:
    values = (lower-1, lower, upper, upper+1, 0, -1, True, False, float(lower), lower+.5,
        str(lower), ' '+str(lower)+' ', str(lower)+'.0', str(lower)+'e0', 10**100,
        None, '', [], {}, '１')
    for index, value in enumerate(values):
        add('context', f'{key} bounded {index}', {**bases['context'], key: value})

for key in ('metered_kbps', 'unmetered_kbps', 'bluetooth_kbps', 'custom_kbps'):
    values = (0, 64, 96, 128, 160, 192, 256, 320, 8, 63, 65, 321, -1, False, True,
        0.0, -0.0, 64.0, 192.0, 64.00000000000001, '0', '64', '192', ' 64 ',
        None, '', [], {}, float('nan'), float('inf'))
    for index, value in enumerate(values):
        add('preferences', f'{key} literal {index}', {key: value})
    for raw_number in ('6.4e1', '64.00000000000000001', '1e-324', '-0'):
        add('preferences', f'{key} raw {raw_number}', raw='{"'+key+'":'+raw_number+'}')

context = {'profile_id': IDENT.upper(), 'network': 'unmetered', 'network_status': '연결됨 🎵',
    'route': 'usb', 'device_name': ' DAC ', 'route_verified': 'yes', 'max_sample_rate': 192000,
    'pcm_sample_rate': 48000.0, 'pcm_encoding': 'PCM_FLOAT', 'max_stream_kbps': '320',
    'platform': 'windows', 'route_status': '연결 \u2028\u2029', 'os_sample_rate': 48000,
    'os_encoding': 'float32', 'os_channels': 2, 'os_format_source': 'WASAPI', 'mix_sample_rate': 48000,
    'mix_encoding': 'float32', 'bluetooth_codec': None, 'bluetooth_sample_rate': None,
    'bluetooth_bit_depth': None, 'bluetooth_status': ''}
add('context', 'all fields normalized', context)
for kind in ('report', 'ticket'):
    for index, nested in enumerate((None, context, bases['context'], {}, [], '', False,
        {**context, 'extra': 1}, {**context, 'profile_id': 'bad'}, {**context, 'route_verified': None},
        {**context, 'os_channels': 65}, {**context, 'bluetooth_status': 'x'*241})):
        add(kind, f'nested context {index}', {**bases[kind], 'context': nested})

for kind in models:
    for raw in ('', '{', '{} {}'):
        add(kind, 'malformed '+repr(raw), raw=raw)
    for encoding in ('utf-8-sig', 'utf-16', 'utf-16-le', 'utf-16-be', 'utf-32'):
        add(kind, 'encoding '+encoding, raw=json.dumps(bases[kind]).encode(encoding))
    bad = json.dumps({**bases[kind], 'extra': '__BAD__'}).encode().replace(b'__BAD__', b'\xff')
    add(kind, 'invalid UTF8', raw=bad)
for kind, key in (('claim', 'label'), ('lease', 'lease_token'), ('context', 'device_name')):
    value = '\ud800'*32 if kind == 'lease' else '\ud800'
    add(kind, 'unpaired surrogate', {**bases[kind], key: value})
    add(kind, 'valid escaped astral', {**bases[kind], key: '🎵'*32})
    add(kind, 'literal escaped surrogate text', {**bases[kind], key: '\\ud800'*32 if kind == 'lease' else '\\ud800'})
body = json.dumps(bases['claim'])
add('claim', 'duplicate label last wins', raw=body[:-1]+',"label":" Final output "}')
cases.append({'kind': 'unknown', 'name': 'unknown parser kind', 'raw': '{}', 'valid': False})

path = Path(__file__).resolve().parents[1] / 'playback_output_input_fixture.json'
path.write_text(json.dumps(cases, ensure_ascii=True, separators=(',', ':'), allow_nan=False)+'\n', encoding='utf-8')
print(json.dumps({'cases': len(cases), 'valid': sum(case['valid'] for case in cases),
    'delegated': sum(case.get('delegated', False) for case in cases),
    'receipt_hashes': sum('hash' in case for case in cases),
    'by_kind': {kind: sum(case['kind'] == kind for case in cases) for kind in models}}))
