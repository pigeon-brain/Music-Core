import hashlib
import importlib.util
from contextlib import closing
from pathlib import Path
import sqlite3
import tempfile
import unittest
from export_desktop_sqlite import export_snapshot, file_sha

spec = importlib.util.spec_from_file_location('fixture', Path(__file__).resolve().parents[1] / 'server-go/integration/desktop_sqlite_fixture.py')
fixture = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fixture)


class ExportTests(unittest.TestCase):
    def test_source_key_schema_backup_and_existing_output_preserved(self):
        with tempfile.TemporaryDirectory(prefix='musiccore-sqlite-export-test-') as temporary:
            root = Path(temporary) / 'fixture'
            result = fixture.make_fixture(root)
            database = root / 'local-core/library.db'
            key = root / 'local-core/core.key'
            before = file_sha(database), key.read_bytes()
            self.assertEqual(result['table_count'], 41)
            self.assertEqual(result['rows'], 15)
            with closing(sqlite3.connect(root / 'snapshot/source.snapshot.sqlite')) as copy:
                self.assertEqual(copy.execute('PRAGMA integrity_check').fetchone(), ('ok',))
                self.assertEqual(copy.execute('SELECT data FROM artwork_overrides').fetchone()[0], b'\0\xff\1')
            with self.assertRaises(FileExistsError):
                export_snapshot(database, root / 'snapshot', key)
            self.assertEqual((file_sha(database), key.read_bytes()), before)
            if __import__('os').name != 'nt':
                self.assertEqual((root / 'snapshot/transfer.ndjson').stat().st_mode & 0o777, 0o600)
                self.assertEqual((root / 'snapshot').stat().st_mode & 0o777, 0o700)

    def test_wal_unknown_columns_and_missing_known_additive_columns(self):
        with tempfile.TemporaryDirectory(prefix='musiccore-sqlite-export-test-') as temporary:
            root = Path(temporary) / 'fixture'
            fixture.make_fixture(root)
            database = root / 'local-core/library.db'
            key = root / 'local-core/core.key'
            before = file_sha(database)
            wal = Path(str(database) + '-wal')
            wal.write_bytes(b'synthetic pending WAL')
            with self.assertRaises(ValueError):
                export_snapshot(database, root / 'wal-refused', key)
            self.assertFalse((root / 'wal-refused').exists())
            self.assertEqual(file_sha(database), before)
            wal.unlink()
            with closing(sqlite3.connect(database)) as db, db:
                for table, column in [('libraries', 'catalog_revision'), ('file_assets', 'catalog_duplicate'), ('playback_sessions', 'queue_version')]:
                    db.execute('ALTER TABLE "' + table + '" DROP COLUMN "' + column + '"')
            before = file_sha(database)
            self.assertEqual(export_snapshot(database, root / 'additive', key)['rows'], 15)
            self.assertEqual(file_sha(database), before)
            with closing(sqlite3.connect(database)) as db, db:
                db.execute('ALTER TABLE libraries ADD COLUMN unfamiliar TEXT')
            before = file_sha(database)
            with self.assertRaises(ValueError):
                export_snapshot(database, root / 'unknown-refused', key)
            self.assertFalse((root / 'unknown-refused').exists())
            self.assertEqual(file_sha(database), before)


if __name__ == '__main__':
    unittest.main()
