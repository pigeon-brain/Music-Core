"""Disposable disk spool for metadata until a complete directory walk succeeds.

The catalog transaction and move-detection rules stay atomic. A large first
scan no longer keeps every file's normalized and raw tags alive in Python.
"""
import json
from pathlib import Path
import sqlite3
from tempfile import TemporaryDirectory
from types import SimpleNamespace


class ScanStaging:
    def __enter__(self):
        self.directory = TemporaryDirectory(prefix='musiccore-scan-')
        self.db = sqlite3.connect(str(Path(self.directory.name)/'metadata.db'))
        self.db.execute('PRAGMA journal_mode=OFF')
        self.db.execute('PRAGMA synchronous=OFF')
        self.db.execute('PRAGMA cache_size=-2048')
        self.db.execute('CREATE TABLE staged (path TEXT PRIMARY KEY, size INTEGER, mtime INTEGER, tags TEXT, raw TEXT, digest TEXT)')
        self.count = 0
        return self

    def __setitem__(self, path, value):
        info, tags, raw, digest = value
        self.db.execute('INSERT INTO staged VALUES (?,?,?,?,?,?)',
            (path, info.st_size, info.st_mtime_ns, json.dumps(tags,ensure_ascii=False), json.dumps(raw,ensure_ascii=False),digest))
        self.count += 1

    def __len__(self):
        return self.count

    def items(self):
        for path, size, mtime, tags, raw, digest in self.db.execute('SELECT * FROM staged ORDER BY rowid'):
            yield path, (SimpleNamespace(st_size=size,st_mtime_ns=mtime),json.loads(tags),json.loads(raw),digest)

    def __exit__(self, *args):
        self.db.close()
        self.directory.cleanup()
