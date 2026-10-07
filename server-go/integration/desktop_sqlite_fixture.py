"""Create only new synthetic legacy SQLite fixtures; never inspect user profiles."""
import argparse
import ast
from contextlib import closing
import hashlib
import json
from pathlib import Path
import sqlite3
import stat
from functools import lru_cache
import struct
import sys
sys.path.insert(0, str(Path(__file__).resolve().parents[2] / 'scripts'))
from export_desktop_sqlite import export_snapshot


def make_fixture(directory):
    directory = directory.resolve()
    directory.mkdir()
    legacy = directory / 'local-core'
    legacy.mkdir()
    database = legacy / 'library.db'
    key = legacy / 'core.key'
    key.write_text('synthetic-existing-desktop-key-123456789')
    music = directory / 'music'
    music.mkdir()
    # Execute only these existing reference functions, without importing its
    # Mutagen/SQLAlchemy runtime or constructing another identity algorithm.
    scanner = Path(__file__).resolve().parents[2] / 'core/scanner.py'
    tree = ast.parse(scanner.read_text(encoding='utf8'))
    functions = [node for node in tree.body if isinstance(node, ast.FunctionDef) and node.name in ('parsed_mounts', 'root_identity')]
    scope = dict(Path=Path, stat=stat, hashlib=hashlib, lru_cache=lru_cache)
    exec(compile(ast.Module(body=functions, type_ignores=[]), str(scanner), 'exec'), scope)
    identity = scope['root_identity'](music)
    pcm = bytes(44100 * 4)
    wav = b'RIFF' + struct.pack('<I', len(pcm) + 36) + b'WAVEfmt ' + struct.pack('<IHHIIHH',16,1,2,44100,176400,4,16) + b'data' + struct.pack('<I',len(pcm)) + pcm
    original = music / '합성.wav'
    original.write_bytes(wav)
    with closing(sqlite3.connect(database)) as db, db:
        db.executescript((Path(__file__).parent / 'fixtures/desktop_sqlite.sql').read_text())
        db.execute('PRAGMA foreign_keys=ON')
        def put(table, **values):
            db.execute('INSERT INTO "' + table + '"(' + ','.join('"' + c + '"' for c in values) + ') VALUES(' + ','.join('?' for _ in values) + ')', list(values.values()))
        put('libraries', id='lib', name='음악 🎵', root=str(music), root_identity=identity, status='ready', last_scan=None, scan_report='{}', catalog_revision=1)
        put('recordings', id='rec')
        put('releases', id='release', library_id='lib', grouping_key='g'*64, title='앨범')
        put('release_tracks', id='rt', release_id='release', recording_id='rec')
        put('file_assets', id='asset', library_id='lib', release_track_id='rt', relative_path='합성.wav', size=str(len(wav)), mtime_ns=str(original.stat().st_mtime_ns), content_hash=hashlib.sha256(wav).hexdigest(), status='available', catalog_duplicate=0, tags=json.dumps({'title':'눈 🎵','number':9007199254740993,'equivalent':1e3}, ensure_ascii=False), raw_tags='{}', search_text='눈', added_at='now')
        put('catalog_index', asset_id='asset', title='눈 🎵', artist='', album='', texts='{}')
        put('core_user_state', user_id='owner', recording_id='rec', values='{"favorite":true,"rating":4.5,"play_count":7}', version=1)
        put('user_tags', user_id='owner', recording_id='rec', values='{"별명":"눈","null":null}', version=1)
        put('artwork_overrides', user_id='owner', release_id='release', data=b'\x00\xff\x01', digest='b'*64)
        put('listen_events', event_id='event', user_id='owner', recording_id='rec', source='desktop', session_id='local', played_at='now', listened_seconds=31.25)
        put('subsonic_queues', user_id='owner', entries='["asset","asset"]', current='asset', position=1234, client='desktop', updated_at='now')
        put('playlists', id='playlist', owner_id='owner', name='보존 목록', kind='STATIC', rule=None, entries='["asset","asset"]', sort_by='title', limit=100, version=3)
        put('api_tokens', id='api', user_id='guest', digest='c'*64, library_ids='["lib"]', revoked=0)
        put('libraries', id='remote-lib', name='disabled synthetic source', root='navidrome:remote-lib', root_identity='remote:remote-lib', status='not_scanned', last_scan=None, scan_report='{}', catalog_revision=1)
        put('remote_sources', library_id='remote-lib', kind='navidrome', url='http://127.0.0.1:1', username='fixture', credential='opaque-sealed-fixture-ciphertext', enabled=0, generation=4)
    result = export_snapshot(database, directory / 'snapshot', key)
    return result


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output-dir', type=Path, required=True)
    args = parser.parse_args()
    print(json.dumps(make_fixture(args.output_dir)))
