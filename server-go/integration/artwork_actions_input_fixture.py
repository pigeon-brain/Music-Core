"""Artwork input contracts from the real models and FastAPI JSON decoding."""
import argparse
import base64
import json
from pathlib import Path

from pydantic import ValidationError
from core.artwork_actions import ArtworkInput, CoverInput

cases = []


def add(name, cover, body=None, *, raw=None):
    raw = json.dumps(body, ensure_ascii=True, separators=(',', ':')) if raw is None else raw
    record = {'name': name, 'cover': cover}
    if isinstance(raw, bytes):
        record['raw_b64'] = base64.b64encode(raw).decode('ascii')
    else:
        record['raw'] = raw
    try:
        model = CoverInput if cover else ArtworkInput
        parsed = model.model_validate(json.loads(raw)).model_dump(mode='json')
        # Unsupported encodings, lone surrogates and overflowing database
        # versions preserve their existing response through Python fallback.
        delegated = parsed['expected_version'] >= 2**31 - 1
        try:
            text = raw.decode('utf-8') if isinstance(raw, bytes) else raw
            json.loads(text)
            json.dumps(parsed, ensure_ascii=False).encode('utf-8')
        except (UnicodeError, ValueError):
            delegated = True
        record.update(valid=True, delegated=delegated)
        if not delegated:
            record['normalized'] = parsed
    except (ValidationError, ValueError, UnicodeError, OverflowError):
        record['valid'] = False
    cases.append(record)


for cover in (False, True):
    prefix = 'cover' if cover else 'state'
    base = {'expected_version': 0} if cover else {'expected_version': 0, 'hidden': False}
    add(prefix+' ordinary', cover, base)
    integers = (0, 1, -1, 2**31-2, 2**31-1, 2**31, 2**63, 10**100,
                True, False, 0.0, -0.0, 1.0, 0.5, -0.5, 1e2, 1e100,
                '', '0', ' 1 ', '+1', '-0', '-1', '1_0', '1.0', '1.00',
                '01.0', '1_0.0', '0.5', '1e2', '1.', '.0', '+.0', '1__0',
                '_1', '1_', '１', '\u00a01\u3000', '1\x1c', None, [], {})
    for index, value in enumerate(integers):
        add(f'{prefix} version {index}', cover, {**base, 'expected_version': value})
    boolean_field = 'reset' if cover else 'hidden'
    for index, value in enumerate((True, False, 0, 1, 0.0, 1.0, -0.0, 2, -1, 0.5,
                                  '0', '1', 'off', 'ON', 'f', 'T', 'false', 'TRUE',
                                  'n', 'Y', 'no', 'YES', ' true ', '', '0.0', None,
                                  [], {}, ['true'])):
        add(f'{prefix} boolean {index}', cover, {**base, boolean_field: value})
    for field in ('expected_version', boolean_field):
        add(prefix+' missing '+field, cover, {key: value for key, value in base.items() if key != field})
    for key in ('extra', 'Expected_version', 'Hidden', 'content', 'version', 'hidden' if cover else 'reset'):
        add(prefix+' unknown '+key, cover, {**base, key: False})
    for index, body in enumerate((None, [], '', 'body', True, 1, {})):
        add(f'{prefix} body {index}', cover, body)
    for index, value in enumerate(('1.0000000000000001', '0.00000000000000000001', '1e-400',
                                   '2147483646.00000001', 'NaN', 'Infinity', '-Infinity')):
        boolean = ',"hidden":false' if not cover else ''
        add(f'{prefix} raw version {index}', cover, raw='{"expected_version":'+value+boolean+'}')
    add(prefix+' duplicate version accepted last', cover,
        raw='{"expected_version":-1,"expected_version":0'+(',"hidden":false' if not cover else '')+'}')
    add(prefix+' duplicate version rejected last', cover,
        raw='{"expected_version":0,"expected_version":-1'+(',"hidden":false' if not cover else '')+'}')
    encoded = json.dumps(base, separators=(',', ':'))
    for encoding in ('utf-8-sig', 'utf-16', 'utf-16-le', 'utf-16-be', 'utf-32'):
        add(prefix+' encoded '+encoding, cover, raw=encoded.encode(encoding))
    for index, raw in enumerate(('', '{', '{} {}', 'null true', '{"expected_version":0,}')):
        add(f'{prefix} malformed {index}', cover, raw=raw)

for field in ('filename', 'content_base64'):
    for index, value in enumerate((None, '', ' ', '曲🎵', '\x00', '\n', '\ufffd',
                                  0, 1.5, True, False, [], {})):
        add(f'cover {field} value {index}', True, {'expected_version': 0, field: value})
for index, value in enumerate(('A'*500, 'A'*501, '한'*500, '한'*501,
                              '🎵'*500, '🎵'*501, 'e\u0301'*250, 'e\u0301'*251)):
    add(f'cover filename length {index}', True, {'expected_version': 0, 'filename': value})
# Exactly one mode is business validation after version lookup, not model validation.
for index, values in enumerate(({}, {'reset': False}, {'reset': True}, {'filename': ''},
                               {'content_base64': ''}, {'reset': True, 'filename': 'cover.jpg'},
                               {'filename': 'cover.jpg', 'content_base64': 'AAAA'},
                               {'reset': True, 'filename': '', 'content_base64': ''},
                               {'filename': None, 'content_base64': None})):
    add(f'cover mode combination {index}', True, {'expected_version': 0, **values})
for index, raw in enumerate(('{"expected_version":0,"filename":"\\ud83c\\udfb5"}',
                           '{"expected_version":0,"filename":"\\ud800"}',
                           '{"expected_version":0,"content_base64":"\\udc00"}',
                           '{"expected_version":0,"filename":"\\\\ud800"}',
                           '{"expected_version":0,"filename":"a","filename":null}',
                           '{"expected_version":0,"filename":null,"filename":"a"}')):
    add(f'cover raw string {index}', True, raw=raw)
add('cover invalid UTF-8', True, raw=b'{"expected_version":0,"filename":"\xff"}')


def check_content_limits():
    maximum = 44_739_244
    for name, length, suffix, valid in (
        ('maximum ASCII', maximum, '', True),
        ('maximum Python codepoints', maximum-1, '🎵', True),
        ('too many Python codepoints', maximum, '🎵', False),
    ):
        body = {'expected_version': 0, 'content_base64': 'A'*length+suffix}
        try:
            parsed = CoverInput.model_validate(json.loads(json.dumps(body, ensure_ascii=False)))
            actual = True
            assert parsed.content_base64 == body['content_base64']
        except ValidationError:
            actual = False
        assert actual == valid, name
    print('3 Python CoverInput content length boundaries passed (no large fixture written)')


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('--check-content-limits', action='store_true')
    arguments = parser.parse_args()
    path = Path(__file__).resolve().parents[1] / 'artwork_actions_input_fixture.json'
    path.write_text(json.dumps(cases, ensure_ascii=True, separators=(',', ':'))+'\n', encoding='utf-8')
    valid = sum(case['valid'] for case in cases)
    delegated = sum(case.get('delegated', False) for case in cases)
    print(f'{len(cases)} Python artwork input cases ({valid} valid, {delegated} delegated)')
    if arguments.check_content_limits:
        check_content_limits()
