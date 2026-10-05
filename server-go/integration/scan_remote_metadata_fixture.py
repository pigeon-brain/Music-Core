"""Actual remote_scan pure functions on synthetic inputs; no DB/media/network."""
import hashlib
import json
import sys
import unicodedata
from pathlib import Path

from core.remote_scan import metadata, normalize, number, text


LIBRARY = '00000000-0000-4000-8000-000000000001'


def build():
    cases, texts, numbers = [], [], []

    def safe(value):
        try:
            json.dumps(value, allow_nan=False, ensure_ascii=False).encode('utf-8')
            return True
        except (ValueError, UnicodeError):
            return False

    def add(name, song=None, *, raw=None, library=LIBRARY):
        raw = json.dumps(song, ensure_ascii=True) if raw is None else raw
        row = dict(name=name, input=raw, library=library)
        try:
            song = json.loads(raw)
            row['wire_unsupported'] = not safe(song)
            value = metadata(song)
            row.update(valid=True, skip=value is None)
            if value is not None:
                tags, public = value
                row.update(tags=tags if safe(tags) else None, tags_unsupported=not safe(tags),
                           raw=public if safe(public) else None, raw_unsupported=not safe(public),
                           external=song['id'], search_text=normalize(' '.join(str(v) for v in tags.values())))
                # Evaluate the exact current production revision expression.
                try:
                    serialized = json.dumps([library, song['id'], public], sort_keys=True, ensure_ascii=False)
                    row.update(revision=hashlib.sha256(serialized.encode()).hexdigest(),
                               revision_json=serialized)
                except (UnicodeError, ValueError):
                    row['revision_unsupported'] = True
                try:
                    row['song_bytes'] = len(json.dumps(song, ensure_ascii=False).encode())
                except UnicodeError:
                    row['song_bytes_unsupported'] = True
        except (ValueError, OverflowError, TypeError) as error:
            row.update(valid=False, error=type(error).__name__)
        # Store all expectations using standard JSON, including unsupported inputs
        # as strings. Never let Infinity leak into the fixture document itself.
        if row.get('raw_unsupported'):
            row.pop('revision_json', None)
        cases.append(row)

    base = dict(id='synthetic-曲🎵', title='Title, colon: "quote" \\slash\nline', album='Álbum 한글',
                artist='Singular artist', albumArtist='Singular album artist', genre='Singular genre',
                suffix='flac', duration=180.25, samplingRate=96000, channelCount=2, bitDepth=24,
                bitRate=1234, year=2026, track=3, discNumber=1, size=9007199254740993,
                coverArt='synthetic-cover', albumId='synthetic-album', created='2026-01-01T00:00:00Z',
                starred='2026-01-02', userRating=5, averageRating=4.5, playCount=3,
                played='2026-01-03', bookmarkPosition=12, unknown={'nested': [True, None, '遠隔']})
    add('defaults', {'id': 'synthetic'})
    add('ordinary', base)
    for i, value in enumerate((None, False, 123, [], {}, '', 'a'*500, 'a'*501, '🎵'*500, '🎵'*501,
                               '\x00', 'e\u0301'*250)):
        add(f'id {i}', {**base, 'id': value})
    for i, value in enumerate((None, [], True, 1, 'song')):
        add(f'non object {i}', value)
    for field in ('isDir', 'isVideo', 'coverArt'):
        for i, value in enumerate((None, False, True, 0, -0.0, 1, '', 'false', [], [False], {}, {'x': 0})):
            add(f'truth {field} {i}', {**base, field: value})
    add('invalid ID before skip', {'id': '', 'isDir': True})
    values = (None, False, True, 0, -1, 1, -0.0, 0.0, 1.0, 0.0001, 1e-7, 1e16,
              1.2345678901234567, 5e-324, 9007199254740993, 10**100, 10**308, 10**309,
              -10**309, '1', '0.5', [], {}, float('nan'), float('inf'), float('-inf'))
    for field in ('duration', 'samplingRate', 'channelCount', 'bitDepth', 'bitRate', 'year', 'track', 'discNumber'):
        for i, value in enumerate(values):
            add(f'number {field} {i}', {**base, field: value})
    for i, raw_number in enumerate(('1.00000000000000001', '-0', '1e309', '-1e309', '1e-999')):
        add(f'raw numeric {i}', raw='{"id":"synthetic","duration":'+raw_number+',"bitRate":'+raw_number+'}')
    add('bitrate float overflow', {**base, 'bitRate': 1.7976931348623157e308})
    for field in ('title', 'album', 'suffix', 'artist', 'albumArtist', 'genre'):
        for i, value in enumerate((None, False, 123, [], {}, '', '  ', '🎵'*8192+'end',
                                   'e\u0301'*4097, 'ßıﬃΐσς', '\x00\x1f\u2028\u2029\x7f<>&/')):
            add(f'text {field} {i}', {**base, field: value})
    for plural, singular in (('artists', 'artist'), ('albumArtists', 'albumArtist'), ('genres', 'genre')):
        lists = (None, {}, 'name', [], [None, True, 1, 'name', []], [{'name': ''}, {'name': 12}],
                 [{'name': 'First'}, {'name': 'Second'}, {'name': 'First'}],
                 [None, {'name': '  '}, {'name': '🎵'*8193}],
                 [{'name': f'Name {i}', 'musicBrainzId': f'public-mbid-{i}'} for i in range(101)],
                 [{'name': '', 'musicBrainzId': 'public-id'}, {'name': 'Name', 'musicBrainzId': 'public-id-2'}],
                 [{'name': 'Name', 'musicBrainzId': '🎵'*8193}],
                 [{'name': 'Name', 'musicBrainzId': 'public-id'}, {'name': 'Other'}],
                 [{'name': 'Name', 'musicBrainzId': ''}], [{'name': 'Name', 'musicBrainzId': 12}],
                 [{'musicBrainzId': 'public-id'}])
        for i, items in enumerate(lists):
            add(f'names {plural} {i}', {**base, plural: items, singular: 'Fallback'})
    for field in ('starred', 'userRating', 'averageRating', 'playCount', 'played', 'bookmarkPosition'):
        add(f'API state revision {field}', {**base, field: {'changed': 'public synthetic'}})
    for field in ('created', 'title', 'unknown', 'coverArt', 'albumId'):
        add(f'metadata revision {field}', {**base, field: 'changed synthetic'})
    add('library revision', base, library='00000000-0000-4000-8000-000000000002')
    add('external revision', {**base, 'id': 'other-external'})
    add('nested numeric Unicode revision', {**base, 'unknown': {'🎵': 1.0, '\ue000': -0.0, '𐀀': 1e-7,
                                                             '<>&': [1e16, 10**100, '\u2028\u2029']}})
    for i, raw in enumerate(('', '{', '{} {}', '{"id":"synthetic",}',
                              '{"id":"first","id":"last"}', '{"id":"\\ud800"}',
                              '{"id":"synthetic","unknown":"\\udc00"}')):
        add(f'malformed Unicode JSON {i}', raw=raw)
    for i, value in enumerate((None, False, 12, [], {}, '', '🎵'*8193, 'e\u0301'*4097, '\x00')):
        texts.append(dict(name=f'text helper {i}', input=json.dumps(value), fallback='Fallback', expected=text(value, 'Fallback')))
    for i, value in enumerate(values):
        row = dict(name=f'number helper {i}', input=json.dumps(value), wire_unsupported=not safe(value))
        try:
            row.update(valid=True, expected=number(value))
        except (OverflowError, ValueError) as error:
            row.update(valid=False, error=type(error).__name__)
        numbers.append(row)
    source = Path(__file__).resolve().parents[2] / 'core' / 'remote_scan.py'
    return dict(source='core/remote_scan.py', source_sha256=hashlib.sha256(source.read_bytes()).hexdigest(),
                python_version=sys.version.split()[0], unicode_version=unicodedata.unidata_version,
                cases=cases, texts=texts, numbers=numbers)


if __name__ == '__main__':
    fixture = build()
    path = Path(__file__).resolve().parents[1] / 'scan_remote_metadata_fixture.json'
    path.write_text(json.dumps(fixture, ensure_ascii=True, allow_nan=False, separators=(',', ':'))+'\n', encoding='utf-8')
    print(f'{len(fixture["cases"])} metadata, {len(fixture["texts"])} text, {len(fixture["numbers"])} numeric cases')
