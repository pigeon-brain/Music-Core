"""Synthetic source registry contracts; never open settings or a database."""
import base64
import json
from pathlib import Path

from pydantic import ValidationError
from core.remote_sources import SourceInput, SourceUpdate, RemoteSources, source_url


def build():
    cases, urls, passwords = [], [], []
    create = dict(name=' Synthetic library ', url='https://MEDIA.example.test/music/',
                  username=' synthetic-reader ', password='public-fixture-password')
    change = dict(name=' Synthetic library ', enabled=True)

    def add(name, body=None, *, update=False, raw=None):
        raw = json.dumps(body, ensure_ascii=True, separators=(',', ':')) if raw is None else raw
        row = dict(name=name, update=update)
        row['raw_b64' if isinstance(raw, bytes) else 'raw'] = (
            base64.b64encode(raw).decode('ascii') if isinstance(raw, bytes) else raw)
        try:
            model = (SourceUpdate if update else SourceInput).model_validate(json.loads(raw))
            normalized = model.model_dump(mode='json')
            normalized['has_password'] = model.password is not None
            normalized['password'] = model.password.get_secret_value() if model.password is not None else ''
            unsupported = False
            try:
                text = raw.decode('utf-8') if isinstance(raw, bytes) else raw
                json.loads(text)
                json.dumps(normalized, ensure_ascii=False).encode('utf-8')
            except (UnicodeError, ValueError):
                unsupported = True
            row.update(valid=True, unsupported=unsupported, normalized=normalized)
        except (ValidationError, ValueError, UnicodeError, OverflowError):
            row['valid'] = False
        cases.append(row)

    add('create ordinary', create)
    add('update ordinary', change, update=True)
    for update, base in ((False, create), (True, change)):
        for field in base:
            add(f'{update} missing {field}', {k: v for k, v in base.items() if k != field}, update=update)
        for field, limit in [('name', 200)] + ([] if update else [('url', 2000), ('username', 200)]):
            for i, value in enumerate(('', ' ', '\u00a0\u001c', '曲🎵'* (limit//2), '🎵'*limit,
                                       '🎵'*(limit+1), 'e\u0301'*limit, None, True, 12, [], {})):
                add(f'{update} {field} {i}', {**base, field: value}, update=update)
        for i, value in enumerate(('', 'public-fixture-password', '🎵'*4096, 'x'*4097,
                                   None, False, 0, [], {})):
            add(f'{update} password {i}', {**base, 'password': value}, update=update)
        field = 'enabled' if update else 'allow_http'
        for i, value in enumerate((True, False, 0, 1, 0.0, 1.0, -0.0, 2, 0.5,
                                   'true', 'FALSE', 'Yes', 'OFF', 'T', 'n', '0', '1',
                                   ' true', 'true ', '', None, [], {}, 'sí')):
            add(f'{update} boolean {i}', {**base, field: value}, update=update)
        for field in ('extra', 'Name', 'enabled' if not update else 'url', 'username' if update else 'kind'):
            add(f'{update} extra {field}', {**base, field: 'synthetic'}, update=update)
        for i, body in enumerate((None, [], '', 1, True, {})):
            add(f'{update} body {i}', body, update=update)
        encoded = json.dumps(base, ensure_ascii=True)
        for encoding in ('utf-8-sig', 'utf-16', 'utf-16-le', 'utf-32'):
            add(f'{update} encoded {encoding}', raw=encoded.encode(encoding), update=update)
        for i, raw in enumerate(('', '{', '{} {}', encoded[:-1]+',}',
                                 encoded[:-1]+',"name":"last name"}',
                                 encoded[:-1]+',"name":"\\ud800"}',
                                 encoded[:-1]+',"password":"\\udc00"}')):
            add(f'{update} raw {i}', raw=raw, update=update)

    url_values = [
        'https://MEDIA.example.test/', 'HTTP://Media.example.test:80/music///',
        'https://media.example.test:443/music', 'http://media.example.test:0',
        'https://media.example.test:00444/path', ' https://media.example.test/music ',
        '\u00a0https://media.example.test/한글/\u00a0', 'https://media.example.test/path%2fcase/%2F/',
        'https://media.example.test/path with space', 'https://hello world/path',
        'https://[::1]:443/music/', 'https://[FE80::ABCD%25ETH0]:444/path',
        'https://İΣ.example.test/music', 'https://ΟΣ.example.test/music',
        'https://media.example.test?', 'https://media.example.test/#', 'https://media.example.test:',
        'https://media.example.test?secret=synthetic', 'https://media.example.test/#part',
        'https://synthetic@media.example.test', 'https://synthetic:public@media.example.test',
        'https://@media.example.test', 'https://media.example.test\\path',
        'https://media.example.test/\n', '\thttps://media.example.test',
        'https://media.example.test/\x00', 'ftp://media.example.test', '//media.example.test',
        'http:media.example.test', 'https://', 'https://[broken',
        'https://media.example.test:65536', 'https://media.example.test:-1',
        'https://media.example.test:abc', 'https://media.example.test:65535',
        'https://media.example.test/a/../b', 'https://media.example.test/%GG',
        'https://%65xample.test/path', 'https://media.example.test/\x7f',
        'https://[::1]foo', 'https://[::1]:', 'https://[v1.foo]/', 'https://[127.0.0.1]/',
        'https://a:b:c/path', 'https://[::1]junk:80/path', 'https://[::1%ETH0]/',
        'https://a%20B.test/p', 'https://foo：bar/path', 'https://foo./p',
        'https://[::1]:+1/', 'https://[::1]foo:80/', 'https://foo]/',
        'https://[::1]foo[::2]/', 'https://[vF.FOO]/', 'https://[vG.foo]/',
        'https://[fe80::1%]/', 'https://[fe80::1%a%b]/', 'https://[::ffff:127.0.0.1]/',
        'https://media.example.test:１２/', 'https://media.example.test:000000000000443/',
    ]
    for i, value in enumerate(url_values):
        row = dict(name=f'url {i}', value=value)
        try:
            row['expected'] = source_url(value)
            # The pinned Go remote transport rejects these Python-valid URL
            # spellings; preserve that explicit boundary rather than rewriting.
            if i in (9, 36, 37, 38, 45, 46):
                row['unsupported'] = True
        except ValueError:
            row['invalid'] = True
        urls.append(row)

    service = RemoteSources(None, 'public-fixture-core-secret')
    for name, password in [('empty', ''), ('ordinary', 'public-fixture-password'),
                           ('max Unicode', '🎵'*4096), ('over Unicode', '🎵'*4097),
                           ('control character', '\x00'), ('spaces', ' '), ('combining', 'e\u0301'*2048)]:
        row = dict(name=name, value=password)
        try:
            service.seal('synthetic-library', password)
            row['valid'] = True
        except ValueError:
            row['valid'] = False
        passwords.append(row)
    return dict(cases=cases, urls=urls, passwords=passwords)


if __name__ == '__main__':
    fixture = build()
    path = Path(__file__).resolve().parents[1] / 'source_registry_input_fixture.json'
    path.write_text(json.dumps(fixture, ensure_ascii=True, separators=(',', ':'))+'\n', encoding='utf-8')
    print(f'{len(fixture["cases"])} model, {len(fixture["urls"])} URL, {len(fixture["passwords"])} seal cases')
