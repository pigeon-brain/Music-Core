"""Export a CLOSED legacy desktop SQLite DB; never alter source DB or core.key.

The new private output contains user data and sealed credentials. Never publish it.
This one-time migration tool is not a Python Core runtime fallback.
"""
import argparse
import base64
import csv
from contextlib import closing
import hashlib
import json
import math
import os
from pathlib import Path
import re
import shutil
import sqlite3
import subprocess
import time

SCHEMA = Path(__file__).resolve().parents[1] / 'server-go/schema/bootstrap_c81925a30f62.sql'
if (Path(__file__).parent / 'bootstrap_c81925a30f62.sql').is_file():
    SCHEMA = Path(__file__).parent / 'bootstrap_c81925a30f62.sql'
DEFAULTS = {('libraries', 'catalog_revision'): 1, ('file_assets', 'catalog_duplicate'): 0,
            ('playback_sessions', 'queue_version'): 1}


def schema_contract():
    sql = SCHEMA.read_text()
    tables = {}
    for name, body in re.findall(r'CREATE TABLE public\.([a-z_]+) \((.*?)\n\);', sql, re.S):
        if name == 'alembic_version':
            continue
        columns = re.findall(r'^    ("[a-z_0-9]+"|[a-z_0-9]+) (character varying\(\d+\)|double precision|text|jsonb?|integer|bigint|boolean|bytea)(?= |,|$)', body, re.M)
        tables[name] = [(column.strip('"'), kind) for column, kind in columns]
    dependencies = {name: set() for name in tables}
    for child, parent in re.findall(r'ALTER TABLE ONLY public\.([a-z_]+)\s+ADD CONSTRAINT [^;]+?FOREIGN KEY [^;]+?REFERENCES public\.([a-z_]+)', sql):
        dependencies[child].add(parent)
    primary = {name: [column.strip().strip('"') for column in keys.split(',')]
               for name, keys in re.findall(r'ALTER TABLE ONLY public\.([a-z_]+)\s+ADD CONSTRAINT [^;]+?PRIMARY KEY \(([^)]+)\);', sql)
               if name != 'alembic_version'}
    ordered = []
    while len(ordered) != len(tables):
        candidates = sorted(name for name in tables if name not in ordered and dependencies[name] <= set(ordered))
        if not candidates:
            raise ValueError('unsupported schema dependency cycle')
        ordered.extend(candidates)
    assert len(tables) == 41 and set(primary) == set(tables)
    return tables, primary, ordered


def file_sha(path):
    with path.open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()


def private_directory(path):
    path.mkdir(mode=0o700)  # An existing output directory is never overwritten.
    try:
        if os.name == 'nt':
            row = next(csv.reader(subprocess.check_output(['whoami', '/user', '/fo', 'csv', '/nh'], text=True, timeout=15).splitlines()))
            sid = row[-1]
            if not re.fullmatch(r'S-1-[0-9-]+', sid):
                raise ValueError('current user SID unavailable')
            subprocess.run(['icacls', str(path), '/inheritance:r', '/grant:r', '*' + sid + ':(OI)(CI)F', '*S-1-5-18:(OI)(CI)F'],
                           stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=15, check=True)
    except Exception:
        path.rmdir()  # Only the empty directory created above, before any data.
        raise


def export_snapshot(database, output, key_file):
    database, output, key_file = Path(database).resolve(strict=True), Path(output).absolute(), Path(key_file).resolve(strict=True)
    if not database.is_file() or database == key_file:
        raise ValueError('select a legacy SQLite database and its existing key')
    for suffix in ('-wal', '-journal'):
        sidecar = Path(str(database) + suffix)
        if sidecar.exists() and sidecar.stat().st_size:
            raise ValueError('close the legacy Core and checkpoint its SQLite WAL before export; source unchanged')
    key = key_file.read_text(encoding='utf8').strip()
    if len(key) < 24:
        raise ValueError('existing desktop key unavailable')
    before = database.stat()
    source_sha = file_sha(database)
    tables, primary, order = schema_contract()
    created = False
    try:
        private_directory(output)
        created = True
        backup = output / 'source.snapshot.sqlite'
        # immutable prevents even a read-only SQLite connection from creating SHM
        # beside the original. Nonempty WAL/journal is deliberately rejected.
        with closing(sqlite3.connect(database.as_uri() + '?mode=ro&immutable=1', uri=True)) as source:
            with closing(sqlite3.connect(backup)) as copy:
                deadline = time.monotonic() + 30
                def progress(_status, _remaining, _total):
                    if time.monotonic() > deadline:
                        raise ValueError('snapshot backup deadline exceeded')
                source.backup(copy, pages=256, progress=progress)
        backup.chmod(0o600)
        with closing(sqlite3.connect(backup.as_uri() + '?mode=ro&immutable=1', uri=True)) as copy:
            if copy.execute('PRAGMA integrity_check').fetchone() != ('ok',) or copy.execute('PRAGMA foreign_key_check').fetchone():
                raise ValueError('SQLite integrity or foreign key check failed')
            names = {row[0] for row in copy.execute("SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'")}
            if names != set(tables):
                raise ValueError('unsupported legacy SQLite tables; update the legacy Core on a separate copy first')
            descriptions = []
            for name in order:
                columns = [column for column, _kind in tables[name]]
                actual = {row[1] for row in copy.execute('PRAGMA table_info("' + name + '")')}
                missing = set(columns) - actual
                if actual - set(columns) or any((name, column) not in DEFAULTS for column in missing):
                    raise ValueError('unsupported legacy SQLite columns: ' + name)
                count = copy.execute('SELECT count(*) FROM "' + name + '"').fetchone()[0]
                descriptions.append({'name': name, 'columns': columns, 'rows': count})
            header = {'format': 'musiccore-desktop-sqlite-v1', 'schema': 'c81925a30f62',
                      'schema_sha256': hashlib.sha256(SCHEMA.read_bytes()).hexdigest(), 'source_sha256': source_sha,
                      'core_key_sha256': hashlib.sha256(key.encode()).hexdigest(), 'tables': descriptions}
            transfer = output / 'transfer.ndjson'
            with transfer.open('x', encoding='utf8', newline='\n') as stream:
                transfer.chmod(0o600)
                def write(value):
                    stream.write(json.dumps(value, ensure_ascii=False, separators=(',', ':'), allow_nan=False) + '\n')
                write(header)
                for desc in descriptions:
                    name = desc['name']
                    actual = {row[1] for row in copy.execute('PRAGMA table_info("' + name + '")')}
                    expressions = [('"' + column + '"') if column in actual else str(DEFAULTS[name, column]) for column in desc['columns']]
                    sorting = ','.join('"' + column + '" COLLATE BINARY' for column in primary[name])
                    cursor = copy.execute('SELECT ' + ','.join(expressions) + ' FROM "' + name + '" ORDER BY ' + sorting)
                    for row in cursor:
                        values = []
                        for value, (_column, kind) in zip(row, tables[name]):
                            if value is None:
                                values.append(None)
                            elif kind == 'bytea':
                                if not isinstance(value, bytes):
                                    raise ValueError('invalid SQLite binary value')
                                values.append(base64.b64encode(value).decode())
                            elif isinstance(value, bytes) or isinstance(value, float) and not math.isfinite(value):
                                raise ValueError('unsupported SQLite value')
                            else:
                                values.append(str(value))
                        write({'table': name, 'values': values})
                stream.flush()
                os.fsync(stream.fileno())
        for suffix in ('-wal', '-journal'):
            sidecar = Path(str(database) + suffix)
            if sidecar.exists() and sidecar.stat().st_size:
                raise ValueError('SQLite WAL/journal appeared during export; source unchanged')
        after = database.stat()
        if (before.st_dev, before.st_ino, before.st_size, before.st_mtime_ns) != (after.st_dev, after.st_ino, after.st_size, after.st_mtime_ns) or file_sha(database) != source_sha:
            raise ValueError('legacy SQLite changed during export; no transfer published')
        result = {'format': header['format'], 'snapshot_sha256': file_sha(transfer), 'source_sha256': source_sha,
                  'table_count': len(descriptions), 'rows': sum(d['rows'] for d in descriptions), 'source_changed': False}
        (output / 'manifest.json').write_text(json.dumps(result, indent=2) + '\n')
        (output / 'manifest.json').chmod(0o600)
        return result
    except Exception:
        if created:
            shutil.rmtree(output)  # This call created the new private directory.
        raise


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--database', type=Path, required=True)
    parser.add_argument('--key-file', type=Path, required=True)
    parser.add_argument('--output-dir', type=Path, required=True)
    args = parser.parse_args()
    try:
        result = export_snapshot(args.database, args.output_dir, args.key_file)
    except Exception as error:
        # Exceptions from SQLite/file APIs can contain paths or data. No values.
        raise SystemExit('Desktop export refused: ' + type(error).__name__) from None
    print(json.dumps(result))


if __name__ == '__main__':
    main()
