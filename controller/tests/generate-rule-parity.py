"""Generate committed rule oracles with the authoritative Core evaluator."""
import hashlib
import json
from datetime import datetime, timezone
from pathlib import Path
import struct
import sys
import unicodedata

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT))
from core.rules import Rule, evaluate, normalize

assert unicodedata.unidata_version == '15.1.0', 'Update both Unicode contracts together'
AT = datetime(2026, 10, 4, tzinfo=timezone.utc)
cases = []
def leaf(field, op, value=None):
    return dict(kind='condition', field=field, op=op, value=value)
def add(name, rule, metadata=None, user_tags=None):
    metadata, user_tags = metadata or {}, user_tags or {}
    values = dict(metadata, **{'user.' + k: v for k, v in user_tags.items()})
    try:
        result = evaluate(Rule.model_validate(rule), values, AT)
        entry = dict(result=result, expected=result is True)
    except (TypeError, ValueError):
        entry = dict(error=True)
    cases.append(dict(name=name, rule=rule, metadata=metadata, user_tags=user_tags, **entry))

missing = leaf('genre', 'eq', 'Rock')
for name, raw in [('absent', None), ('empty-string', ''), ('empty-array', [])]:
    for depth in (0, 1, 2):
        r = missing
        for _ in range(depth):
            r = dict(kind='not', children=[r])
        add(f'{name}-not-{depth}', r, dict(genre=raw))
for left in (None, 'Rock', 'Pop'):
    for right in (None, 'Rock', 'Pop'):
        for group in ('all', 'any'):
            r = dict(kind=group, children=[missing, leaf('album', 'eq', 'Rock')])
            add(f'{group}-{left}-{right}', r, dict(genre=left, album=right))
            add(f'not-{group}-{left}-{right}', dict(kind='not', children=[r]), dict(genre=left, album=right))
for raw in (None, '', [], [None, ''], ['Rock', 'Pop'], ['Pop'], 0, False):
    for op in ('exists', 'missing', 'eq', 'ne', 'contains', 'not_contains'):
        add(f'multivalue-{raw}-{op}', leaf('genre', op, 'Rock'), dict(genre=raw))
add('array-null-text', leaf('genre', 'eq', 'None'), dict(genre=[None, '']))
add('custom-missing-negated', dict(kind='not', children=[leaf('user.mood', 'eq', 'calm')]))
add('custom-multivalue', leaf('user.mood', 'ne', 'calm'), user_tags=dict(mood=['calm', 'bright']))
for raw in (4, 4.5, 0, False, True, '4', None, [1, 4]):
    for op in ('eq', 'ne', 'gt', 'gte', 'lt', 'lte'):
        add(f'number-{raw}-{op}', leaf('rating', op, 4), dict(rating=raw))
for raw in (True, False, 1, 0, 'true', None):
    add(f'boolean-{raw}', leaf('favorite', 'eq', True), dict(favorite=raw))
for label, text, expected in [
    ('german', 'Straße', 'strasse'), ('german-capital', 'ẞ', 'ss'),
    ('greek-sigma', 'Σςσ', 'σσσ'), ('greek-iota', 'ᾈ', 'ἀι'),
    ('turkish-dot', 'İ', 'i\u0307'), ('turkish-dotless', 'Iı', 'iı'),
    ('fullwidth', 'ＡＩＭＥＲ', 'aimer'), ('ligature', 'ﬃ', 'ffi'),
    ('composed', 'CAFE\u0301', 'café'), ('cherokee', 'ꭰᎠ', 'ᎠᎠ'),
    ('supplementary', '\U00010400', '\U00010428'),
    ('new-unicode-16', '\U0001ccd6', '\U0001ccd6'),
]:
    add(label, leaf('title', 'eq', expected), dict(title=text))
for stamp in [
    '2026-09-04T00:00:00Z', '2026-09-04T00:00:00.000001+00:00',
    '2026-09-03T23:59:59.999999+00:00', '2026-09-04T09:00:00+09:00',
    '2026-09-04T00:00:00', '2026-09-04', '20260904',
    '2026-W36-5', '2026W365', '2026-W36',
    '20260904T000000Z', '2026-09-04 00:00:00',
    '2026-09-04🐈00:00:00', '2026-09-04T00:00:00,000001',
    '2026-09-04T00', '2026-09-04T00:00.000001',
    '2026-09-04T00:00:00+00:00:01.5',
    '2026-09-04T00:00:00+00:00:00.5',
    '2026-02-30T00:00:00Z', '2026-09-04T25:00:00Z',
    '2026-09-04T00:00:00+25:00', '2026-09-04junk',
    '2026-13-01', 'not-a-date', ['2026-09-04'], None, '',
]:
    for op in ('newer_than_days', 'older_than_days'):
        add(f'date-{stamp}-{op}', leaf('last_played', op, 30), dict(last_played=stamp))
add('group-errors-not-shortcircuited', dict(kind='any', children=[leaf('genre', 'eq', 'Rock'), leaf('last_played', 'newer_than_days', 30)]), dict(genre='Rock', last_played='bad'))
for name, r in [('no-rule', None)]:
    cases.append(dict(name=name, rule=r, metadata={}, user_tags={}, expected=True))

digest = hashlib.sha256()
for cp in range(0x110000):
    if 0xd800 <= cp <= 0xdfff:
        continue
    encoded = normalize(chr(cp)).encode('utf-8')
    digest.update(struct.pack('>II', cp, len(encoded)))
    digest.update(encoded)
result = dict(unicode=unicodedata.unidata_version, at=AT.isoformat(),
              scalar_normalization_sha256=digest.hexdigest(), cases=cases)
target = Path(__file__).parent / 'fixtures' / 'rule-parity.json'
target.parent.mkdir(exist_ok=True)
target.write_text(json.dumps(result, ensure_ascii=False, indent=2) + '\n', encoding='utf-8')
print(f'{len(cases)} cases, {target.stat().st_size} fixture bytes; scalar SHA {digest.hexdigest()}')
