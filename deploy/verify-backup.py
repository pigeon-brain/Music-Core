"""Run as postgres: restore a consistent populated snapshot into a separate DB."""
import json
import os
import subprocess
from datetime import datetime, timezone
from pathlib import Path

import psycopg
from psycopg import sql


def fingerprints(connection):
    names = [row[0] for row in connection.execute(
        "SELECT tablename FROM pg_tables WHERE schemaname='public' ORDER BY tablename")]
    result = {}
    for name in names:
        # Preserve JSON text: raw ID3 tag names may contain escaped NUL, which
        # PostgreSQL JSON supports but conversion into JSONB rejects.
        query = sql.SQL("SELECT count(*), md5(COALESCE(string_agg(md5(row_to_json(t)::text), '' "
                        "ORDER BY md5(row_to_json(t)::text)), '')) FROM public.{} t").format(sql.Identifier(name))
        result[name] = list(connection.execute(query).fetchone())
    return result


def main():
    os.umask(0o077)
    stamp = datetime.now(timezone.utc).strftime('%Y%m%dT%H%M%SZ')
    target = 'musiccore_restore_check_' + stamp.lower()
    directory = Path('/var/lib/postgresql/music-core-restore-validation')
    directory.mkdir(exist_ok=True)
    dump = directory / (stamp + '.dump')
    with psycopg.connect('dbname=musiccore') as original:
        original.execute('SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY')
        snapshot = original.execute('SELECT pg_export_snapshot()').fetchone()[0]
        before = fingerprints(original)
        assert before['file_assets'][0] > 0
        subprocess.run(['pg_dump', '--format=custom', '--snapshot=' + snapshot,
                        '--file=' + str(dump), 'musiccore'], check=True)
    subprocess.run(['createdb', '--owner=musiccore', target], check=True)
    subprocess.run(['pg_restore', '--exit-on-error', '--dbname=' + target, str(dump)], check=True)
    with psycopg.connect('dbname=' + target) as restored:
        after = fingerprints(restored)
    assert before == after, f'Restored data differs; retain {target} for inspection'
    assert target.startswith('musiccore_restore_check_')
    subprocess.run(['dropdb', target], check=True)
    report = {'verified_at': datetime.now(timezone.utc).isoformat(), 'dump': str(dump),
              'restored_tables': after, 'all_rows_match_snapshot': True,
              'verification_database_removed': target, 'production_database_replaced': False}
    (directory / 'latest.json').write_text(json.dumps(report, indent=2) + '\n')
    print(json.dumps(report))


if __name__ == '__main__':
    main()
