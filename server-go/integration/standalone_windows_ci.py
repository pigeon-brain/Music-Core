"""Own and clean one disposable loopback PostgreSQL cluster for Windows tests."""
import argparse
import os
from pathlib import Path
import secrets
import socket
import subprocess
import sys
import tempfile


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--package-directory', type=Path, required=True)
    args = parser.parse_args()
    assert os.name == 'nt', 'Native Windows gate required'
    binaries = Path(os.environ['PGBIN'])
    env = os.environ.copy()
    password = secrets.token_hex(24)
    print('::add-mask::' + password, flush=True)
    env['PGPASSWORD'] = password
    with tempfile.TemporaryDirectory(prefix='musiccore-ci-postgresql-') as temporary:
        work = Path(temporary)
        cluster = work / 'data'
        password_file = work / 'password'
        password_file.write_text(password)
        with socket.socket() as sock:
            sock.bind(('127.0.0.1', 0))
            port = sock.getsockname()[1]

        def pg(tool, arguments):
            # A daemon must not inherit an output pipe whose EOF the runner
            # waits for. Wait only for this command, with a finite deadline.
            subprocess.run([str(binaries / (tool + '.exe')), *arguments], env=env,
                           stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                           stderr=subprocess.DEVNULL, timeout=45, check=True)

        try:
            pg('initdb', ['-D', str(cluster), '-U', 'musiccore_test', '--pwfile=' + str(password_file),
                          '-A', 'scram-sha-256', '--encoding=UTF8', '--locale=C'])
            print('PASS disposable PostgreSQL initialization', flush=True)
            pg('pg_ctl', ['-D', str(cluster), '-l', str(work / 'postgres.log'), '-t', '30',
                          '-o', f'-p {port} -h 127.0.0.1', '-w', 'start'])
            print('PASS disposable PostgreSQL startup', flush=True)
            database = 'musiccore_go_probe_cache_native'
            pg('createdb', ['-h', '127.0.0.1', '-p', str(port), '-U', 'musiccore_test', database])
            env['MUSIC_GO_REMOTE_MEDIA_TEST_DSN'] = f'postgresql://musiccore_test:{password}@127.0.0.1:{port}/{database}'
            subprocess.run(['go', 'test', '-run', '^(TestStandaloneOwnerPostgres|TestSubsonicPostgresHTTP)$',
                            '-timeout', '90s', '-count=1', '-v', '.'], env=env, timeout=120, check=True)
            subprocess.run([sys.executable, 'integration/standalone_windows_package.py',
                            '--package-directory', str(args.package_directory.resolve())], env=env, timeout=120, check=True)
        finally:
            if (cluster / 'postmaster.pid').exists():
                pg('pg_ctl', ['-D', str(cluster), '-m', 'fast', '-t', '30', '-w', 'stop'])
            print('PASS disposable PostgreSQL shutdown', flush=True)


if __name__ == '__main__':
    main()
