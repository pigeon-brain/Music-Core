"""Own and clean one disposable loopback PostgreSQL cluster for Windows tests."""
import argparse
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess
import sys
import tempfile


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--package-directory', type=Path)
    parser.add_argument('--desktop-package-directory', type=Path)
    parser.add_argument('--initialize-probe', action='store_true')
    args = parser.parse_args()
    assert os.name == 'nt', 'Native Windows gate required'
    binaries = Path(os.environ['PGBIN'])
    env = os.environ.copy()
    password = secrets.token_hex(24)
    print('::add-mask::' + password, flush=True)
    env['PGPASSWORD'] = password
    with tempfile.TemporaryDirectory(prefix='musiccore-ci-postgresql-') as temporary:
        work = Path(temporary)
        # Python's private temporary directory can be owned by Administrators.
        # PostgreSQL drops that group, so grant only the actual current user an
        # inheritable ACE on this test-owned directory before creating files.
        sid = subprocess.check_output(['pwsh', '-NoProfile', '-Command',
                                       '[System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value'],
                                      text=True, timeout=15).strip()
        assert sid.startswith('S-1-') and all(c.isdigit() or c == '-' for c in sid[2:])
        subprocess.run(['icacls', str(work), '/grant', '*' + sid + ':(OI)(CI)F'],
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=15, check=True)
        cluster = work / 'data'
        password_file = work / 'password'
        password_file.write_text(password)
        with socket.socket() as sock:
            sock.bind(('127.0.0.1', 0))
            port = sock.getsockname()[1]

        def pg(tool, arguments):
            # A daemon must not inherit an output pipe whose EOF the runner
            # waits for. Wait only for this command, with a finite deadline.
            command = [str(binaries / (tool + '.exe')), *arguments]
            if tool == 'initdb':
                result = subprocess.run(command, env=env, stdin=subprocess.DEVNULL,
                                        capture_output=True, text=True, timeout=45)
                if result.returncode:
                    print((result.stdout + result.stderr)[-12000:], flush=True)
                    result.check_returncode()
            else:
                subprocess.run(command, env=env, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                               stderr=subprocess.DEVNULL, timeout=45, check=True)

        try:
            pg('initdb', ['-D', str(cluster), '-U', 'musiccore_test', '--pwfile=' + str(password_file),
                          '-A', 'scram-sha-256', '--encoding=UTF8', '--locale=C'])
            print('PASS disposable PostgreSQL initialization', flush=True)
            if args.initialize_probe:
                return
            pg('pg_ctl', ['-D', str(cluster), '-l', str(work / 'postgres.log'), '-t', '30',
                          '-o', f'-p {port} -h 127.0.0.1', '-w', 'start'])
            print('PASS disposable PostgreSQL startup', flush=True)
            database = 'musiccore_go_probe_cache_native'
            pg('createdb', ['-h', '127.0.0.1', '-p', str(port), '-U', 'musiccore_test', database])
            env['MUSIC_GO_REMOTE_MEDIA_TEST_DSN'] = f'postgresql://musiccore_test:{password}@127.0.0.1:{port}/{database}'
            if args.desktop_package_directory:
                profile = work / 'electron-profile'
                root = Path(__file__).resolve().parents[2]
                desktop = root / 'platforms/desktop'
                package = args.desktop_package_directory.resolve(strict=True)
                subprocess.run([sys.executable, 'integration/desktop_sqlite_fixture.py', '--output-dir', str(profile)], env=env, timeout=45, check=True)
                env.update(MUSIC_GO_ELECTRON_TEST_PROFILE=str(profile), MUSIC_GO_ELECTRON_TEST_PACKAGE=str(package))
                # Electron 44 downloads lazily in its locked package's resolver.
                # Use that official resolver rather than assuming dist exists.
                resolved = subprocess.check_output(['node', '-e', 'console.log(require("electron"))'],
                                                   cwd=desktop, env=env, text=True, timeout=120)
                source_electron = Path(resolved.strip().splitlines()[-1]).resolve(strict=True)
                assert source_electron.is_relative_to(desktop / 'node_modules') and source_electron.name == 'electron.exe'
                helper = desktop / 'tests/prepare-electron-profile.check.cjs'
                arguments = [str(source_electron), str(helper), '--profile=' + str(profile), '--package=' + str(package)]
                def credential_probe(verify=False):
                    result = subprocess.run(arguments + (['--verify'] if verify else []), env=env, timeout=45)
                    receipt = json.loads((profile / ('native-credential-verify.json' if verify else 'native-credential-prepare.json')).read_text())
                    # GUI Electron's console is not guaranteed to reach CI stdout.
                    # Report only the fixture's sanitized completion, never a secret.
                    print(('PASS' if receipt['ok'] else 'FAIL') + ' synthetic Windows credential probe: ' + receipt['phase'], flush=True)
                    assert receipt['ok'], receipt.get('error', 'No completion')
                    result.check_returncode()
                credential_probe()
                subprocess.run(['node', str(desktop / 'tests/electron-go-package.check.cjs')], env=env, timeout=150, check=True)
                credential_probe(True)
                return
            assert args.package_directory is not None, 'Package directory required'
            env['MUSIC_GO_METADATA_WORKER_BINARY'] = str(args.package_directory.resolve() / 'bin/music-core-go.exe')
            subprocess.run(['go', 'test', '-run',
                            '^(TestStandaloneOwnerPostgres|TestSubsonicPostgresHTTP|TestLocalScanInterruptedPublicationAndRetryPostgres|'
                            'TestLocalScanArtistSplitSurvivesRetagging|TestLocalFolderScanPreservesOtherFolders)$',
                            '-timeout', '90s', '-count=1', '-v', '.'], env=env, timeout=120, check=True)
            subprocess.run([sys.executable, 'integration/standalone_windows_package.py',
                            '--package-directory', str(args.package_directory.resolve())], env=env, timeout=120, check=True)
            env['MUSIC_GO_DESKTOP_TEST_BINARY'] = str(args.package_directory.resolve() / 'bin/music-core-go.exe')
            env['MUSIC_GO_DESKTOP_TEST_CONTROLLER'] = str(args.package_directory.resolve() / 'controller')
            subprocess.run(['node', '../platforms/desktop/tests/local-core-integration.check.cjs'],
                           env=env, timeout=120, check=True)
            # Each migration requires a fresh, initialized target. Keep the
            # rollback tests and the actual packaged child on separate DBs.
            for suffix in ('unit', 'cli'):
                database = 'musiccore_go_probe_sqlite_' + suffix
                pg('createdb', ['-h', '127.0.0.1', '-p', str(port), '-U', 'musiccore_test', database])
                env['MUSIC_GO_REMOTE_MEDIA_TEST_DSN'] = f'postgresql://musiccore_test:{password}@127.0.0.1:{port}/{database}'
                profile = work / ('sqlite-' + suffix)
                subprocess.run([sys.executable, 'integration/desktop_sqlite_fixture.py', '--output-dir', str(profile)],
                               env=env, timeout=45, check=True)
                if suffix == 'unit':
                    env['MUSIC_GO_DESKTOP_IMPORT_FIXTURE'] = str(profile / 'snapshot/transfer.ndjson')
                    subprocess.run(['go', 'test', '-run', '^TestDesktopImport', '-timeout', '90s', '-count=1', '-v', '.'],
                                   env=env, timeout=120, check=True)
                else:
                    env['MUSIC_GO_SQLITE_TEST_PROFILE'] = str(profile)
                    subprocess.run(['node', '../platforms/desktop/tests/sqlite-migration.check.cjs'],
                                   env=env, timeout=120, check=True)
        finally:
            if (cluster / 'postmaster.pid').exists():
                pg('pg_ctl', ['-D', str(cluster), '-m', 'fast', '-t', '30', '-w', 'stop'])
            print('PASS disposable PostgreSQL shutdown', flush=True)


if __name__ == '__main__':
    main()
