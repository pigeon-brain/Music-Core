"""Generate TokenInput contracts from FastAPI's JSON decoding and real model."""
import base64
import json
from pathlib import Path

from pydantic import ValidationError
from core.api import TokenInput

IDENT = '12345678-1234-5678-abcd-1234567890ab'
BASE = {'user_id': 'reader_1-A', 'library_ids': [IDENT]}
cases = []


def add(name, body=None, *, raw=None):
    raw = json.dumps(body, ensure_ascii=True, separators=(',', ':')) if raw is None else raw
    record = {'name': name}
    if isinstance(raw, bytes):
        record['raw_b64'] = base64.b64encode(raw).decode('ascii')
    else:
        record['raw'] = raw
    try:
        # Starlette first decodes JSON; Pydantic then validates the object.
        parsed = TokenInput.model_validate(json.loads(raw)).model_dump(mode='json')
        delegated = False
        try:
            text = raw.decode('utf-8') if isinstance(raw, bytes) else raw
            json.loads(text)
            json.dumps(parsed, ensure_ascii=False).encode('utf-8')
        except (UnicodeError, ValueError):
            delegated = True
        record.update(valid=True, delegated=delegated, normalized=parsed)
    except (ValidationError, ValueError, UnicodeError, OverflowError):
        record['valid'] = False
    cases.append(record)


add('ordinary', BASE)
add('empty libraries', {**BASE, 'library_ids': []})
add('owner is rejected later by authorization', {**BASE, 'user_id': 'owner'})
for i, value in enumerate(('', ' ', 'a ', ' a', '\ta', 'a\t', 'a\n', 'a\r', 'a\r\n',
                          'a\u2028', 'a\u2029', 'a\x00', 'a$', 'a.b', 'a/b', 'a:b',
                          '_', '-', '0', 'AZaz09_-', 'A'*100, 'A'*101, '한글', 'é',
                          'e\u0301', 'Ａ', '🎵', '\u00a0a', 'a\u200b', '\u0085a',
                          None, True, False, 0, 1.5, [], {}, ['reader'])):
    add(f'user case {i}', {**BASE, 'user_id': value})
for i, value in enumerate(([], [IDENT, IDENT], [IDENT.upper(), IDENT, IDENT.upper()],
                          ['', ' ', 'not-a-uuid', '曲🎵', '\x00', '\n', '\ufffd'],
                          ['x'*1000], [1], [None], [False], [{}], [[]],
                          None, {}, '', IDENT, 0, True, [IDENT]*100, [IDENT]*101)):
    add(f'libraries case {i}', {**BASE, 'library_ids': value})
for field in BASE:
    add('missing '+field, {key: value for key, value in BASE.items() if key != field})
for key in ('extra', 'user', 'User_id', 'Library_ids', 'admin', 'revoked', 'token'):
    add('unknown '+key, {**BASE, key: False})
for i, body in enumerate((None, [], '', 'reader', True, 1, {})):
    add(f'body case {i}', body)
for i, raw in enumerate(('', '{', '{} {}', 'null true',
                       '{"user_id":"bad!","user_id":"reader","library_ids":[]}',
                       '{"user_id":"reader","user_id":"bad!","library_ids":[]}',
                       '{"user_id":"reader","library_ids":null,"library_ids":[]}',
                       '{"user_id":"reader","library_ids":[],"library_ids":null}',
                       '{"user_id":"\\u0072eader","library_ids":["曲🎵"]}',
                       '{"user_id":"reader","library_ids":["\\ud83c\\udfb5"]}',
                       '{"user_id":"reader","library_ids":["\\ud800"]}',
                       '{"user_id":"reader","library_ids":["\\udc00"]}',
                       '{"user_id":"\\ud800","library_ids":[]}',
                       '{"user_id":"reader","library_ids":["\\\\ud800"]}',
                       '{"user_id":"reader","library_ids":[NaN]}',
                       '{"user_id":"reader","library_ids":[],}')):
    add(f'raw case {i}', raw=raw)
encoded = json.dumps(BASE, separators=(',', ':'))
for encoding in ('utf-8-sig', 'utf-16', 'utf-16-le', 'utf-16-be', 'utf-32'):
    add('encoded '+encoding, raw=encoded.encode(encoding))
add('invalid UTF-8', raw=b'{"user_id":"reader","library_ids":["\xff"]}')

path = Path(__file__).resolve().parents[1] / 'tokens_input_fixture.json'
path.write_text(json.dumps(cases, ensure_ascii=True, separators=(',', ':'))+'\n', encoding='utf-8')
print(f'{len(cases)} Python TokenInput cases ({sum(case["valid"] for case in cases)} valid)')
