"""Remove reviewed, reproducible development artifacts after a confirmed install.

Dry run by default. Never traverses the user profile, source tree, music folders,
or server backups. Reports and the installed executable remain available.
"""
import argparse
import hashlib
import json
import os
import re
import shutil
import stat
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
INSTALLED = ROOT / 'platforms/desktop/dist/MusicCore-win32-x64'
TEMP_DIRS = {
    'artist-example-music', 'artwork-layer-access-check', 'artwork-upstream-check',
    'discovery-example', 'electron-generic-qa', 'electron-player-profile',
    'frozen-source-check', 'local-core-qa', 'local-music-fixture', 'media3-api',
    'musicbee-analysis', 'now-playing-example', 'output-build', 'pyinstaller-work',
    'remote-controller-dist', 'remote-ui', 'retired-native-controller',
    'direct-live-profile', 'feishin-core-profile', 'memory-profile-old',
    'memory-profile-new', 'migration-live-profile', 'urgent-memory-fixture',
    'memory-retention-baseline', 'memory-retention-fixture',
    'memory-retention-profile-before', 'memory-retention-profile-after',
}
TEMP_PREFIXES = ('pytest-', 'desktop-before-', 'native-output-tests-',
                 'native-output-final-tests-', 'native-output-api-',
                 'artwork-remote-', 'discovery-preview-', 'import-ui-')
TEMP_FILES = {'measure-cover-retention.cjs', 'measure-server-retention.py',
              'write-memory-results.py', 'set-memory-release.py',
              'update-memory-manual.py'}
TEMP_FILES.update({'update-independent-release.py', 'prepare-independent-deploy.py',
                   'deploy-independent.py', 'deploy-independent-remote.py',
                   'build-independent-core.log'})


def version(value):
    if not re.fullmatch(r'\d+\.\d+\.\d+', value):
        raise ValueError('Invalid release version')
    return tuple(map(int, value.split('.')))


def checked(path):
    resolved = path.resolve()
    if not resolved.is_relative_to(ROOT) or resolved == ROOT:
        raise ValueError('Cleanup path is outside the project')
    for item in [path, *path.parents]:
        if item == ROOT.parent:
            break
        if item.is_symlink() or (hasattr(item, 'is_junction') and item.is_junction()):
            raise ValueError('Cleanup never follows links or junctions')
    return resolved


def size(path):
    if path.is_file():
        return path.stat().st_size
    total = 0
    for folder, dirs, files in os.walk(path, followlinks=False):
        # Pytest's "current" links may be present in temporary fixtures. Count
        # neither their targets nor traverse them; shutil.rmtree also removes
        # these links without following them (junction handling: Python 3.8+).
        dirs[:] = [name for name in dirs if not Path(folder,name).is_symlink()
                   and not (hasattr(Path(folder,name),'is_junction') and Path(folder,name).is_junction())]
        for name in files:
            file = Path(folder, name)
            total += file.lstat().st_size
    return total


def candidates(current):
    base = ROOT / 'platforms/desktop/dist'
    for path in base.iterdir():
        if path.name.startswith(('MusicCore.previous-', 'MusicCore.pending-')):
            yield path
        elif path.name == 'MusicCore-linux-x64':
            package = path / 'resources/app/package.json'
            if package.exists() and version(json.loads(package.read_text('utf-8'))['version']) < current:
                yield path
    for path in (ROOT / 'output').iterdir():
        # Earlier cleanups removed the checked binaries but left their tiny
        # reproducible publishing metadata/empty staging folders behind.
        if path.name == 'github-release' and release_metadata_only(path):
            manifest = path / 'manifest.json'
            if manifest.is_file() and version(json.loads(manifest.read_text('utf-8'))['version']) < current:
                yield path
        match = re.fullmatch(r'github-release-(\d+\.\d+\.\d+)', path.name)
        if match and path.is_dir() and version(match[1]) <= current and (published_download(path, match[1]) or release_metadata_only(path)):
            yield path
        match = re.fullmatch(r'linux-release-(\d+\.\d+\.\d+)', path.name)
        if match and path.is_dir() and version(match[1]) < current and not any(path.iterdir()):
            yield path
        match = re.fullmatch(r'release-(\d+\.\d+\.\d+)', path.name)
        if match and version(match[1]) < current:
            yield path
        match = re.fullmatch(r'MusicCore-(\d+\.\d+\.\d+)-(windows-x64\.zip|linux-x64\.tar\.gz)', path.name)
        if match and version(match[1]) < current:
            yield path
    for path in (ROOT / '.local').iterdir():
        if path.is_dir() and (path.name in TEMP_DIRS or path.name.startswith(TEMP_PREFIXES)):
            yield path
        elif path.is_file() and path.name in TEMP_FILES:
            yield path
        elif path.is_file() and path.name.endswith(('.tar.gz', '.zip')):
            yield path
        elif path.is_file() and path.suffix == '.db' and path.name.startswith(('dev-before-', 'schema-', 'artist-', 'migration', 'playback-migration-')):
                yield path


def release_metadata_only(path):
    if not path.is_dir() or path.is_symlink():
        return False
    return all(file.is_file() and not file.is_symlink()
               and file.name in {'manifest.json', 'SHA256SUMS', 'SHA256SUMS.txt'}
               and file.stat().st_size <= 1 << 20 for file in path.iterdir())


def published_download(path, release):
    report_path = ROOT / f'output/github-release-{release}-verified.json'
    if not report_path.is_file():
        return False
    report = json.loads(report_path.read_text('utf-8'))
    if report.get('url') != f'https://github.com/kimwoo666/Music-Core-Next/releases/tag/v{release}':
        return False
    if report.get('draft') or not (report.get('assets') or report.get('assetsVerified')):
        return False
    rows = report.get('assets', [])
    assets = {asset['name']: asset for asset in rows if isinstance(asset, dict) and isinstance(asset.get('name'), str)} if isinstance(rows, list) else {}
    files = list(path.iterdir())
    for file in files:
        checked(file)
        if not file.is_file():
            return False
        # Old reports did not retain asset digests. Only their small, known
        # publishing metadata is reproducible; never remove an unchecked binary.
        if file.name in assets:
            asset = assets[file.name]
            digest = asset.get('sha256')
            if not digest:
                return False
            with file.open('rb') as source:
                if hashlib.file_digest(source, 'sha256').hexdigest() != digest:
                    return False
        elif file.name not in {'manifest.json', 'SHA256SUMS', 'SHA256SUMS.txt', 'notes.ko.md', 'release-notes.md'} or file.stat().st_size > 1 << 20:
            return False
    return True


def identical_release(path):
    source = checked(path / 'MusicCore-win32-x64')
    def files(folder):
        result = {}
        for parent, dirs, names in os.walk(folder, followlinks=False):
            for name in dirs:
                checked(Path(parent,name))
            for name in names:
                file = checked(Path(parent,name))
                result[file.relative_to(folder)] = file
        return result
    left, right = files(source), files(INSTALLED)
    if left.keys() != right.keys():
        return False
    for key, original in left.items():
        installed = right[key]
        if original.stat().st_size != installed.stat().st_size:
            return False
        with original.open('rb') as first, installed.open('rb') as second:
            if hashlib.file_digest(first, 'sha256').digest() != hashlib.file_digest(second, 'sha256').digest():
                return False
    return True


def remove_readonly(function, name, error):
    path = Path(name)
    # A directory symlink in pytest fixtures must be removed as a link on
    # Windows, never chmod its target (which can already be gone).
    if path.is_symlink() or (hasattr(path, 'is_junction') and path.is_junction()):
        if stat.S_ISDIR(path.lstat().st_mode):
            path.rmdir()
        else:
            path.unlink()
    else:
        path.chmod(path.stat().st_mode | stat.S_IWRITE)
        function(name)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--apply', action='store_true')
    parser.add_argument('--confirmed-version', required=True)
    parser.add_argument('--prune-identical-current', action='store_true')
    args = parser.parse_args()
    current = version(args.confirmed_version)
    actual = json.loads((INSTALLED / 'resources/app/package.json').read_text('utf-8'))['version']
    if actual != args.confirmed_version:
        raise ValueError('Installed version differs from the confirmed release')
    report_path = ROOT / f'output/windows-release-{actual}-installed.json'
    confirmed = json.loads(report_path.read_text('utf-8'))
    if not (confirmed['installedVersion'] == actual and confirmed['phase'] == 'connected'
            and confirmed['connectionFileUnchanged']):
        raise ValueError('Installation verification is incomplete; preserve rollback')
    running = []
    if args.apply:
        import psutil
        for process in psutil.process_iter(['exe']):
            try:
                if process.info['exe']:
                    running.append(Path(process.info['exe']).resolve())
            except (psutil.Error, OSError):
                pass
    rows, errors = [], []
    paths = list(candidates(current))
    duplicate = ROOT / f'output/release-{actual}'
    identical = False
    if args.prune_identical_current and duplicate.exists():
        identical = identical_release(duplicate)
        if not identical:
            raise ValueError('Current release differs from installed files; preserve it')
        paths.append(duplicate)
    for path in paths:
        if not path.exists():
            continue
        target = checked(path)
        if target == INSTALLED.resolve():
            raise ValueError('Installed app must never be removed')
        if any(exe == target or exe.is_relative_to(target) for exe in running):
            errors.append({'path':path.relative_to(ROOT).as_posix(), 'reason':'running executable'})
            continue
        count = size(path)
        try:
            if args.apply:
                if path.is_dir():
                    shutil.rmtree(target, onexc=remove_readonly)
                else:
                    target.unlink()
            rows.append({'path':path.relative_to(ROOT).as_posix(), 'bytes':count})
        except OSError as error:
            errors.append({'path':path.relative_to(ROOT).as_posix(), 'reason':type(error).__name__})
    report = {'applied':args.apply, 'confirmedVersion':actual, 'currentDuplicateIdentical':identical,
              'removedBytes':sum(row['bytes'] for row in rows),
              'installedBytes':size(INSTALLED), 'items':rows, 'errors':errors}
    if args.apply:
        (ROOT / 'output/artifact-cleanup.json').write_text(json.dumps(report,indent=2), 'utf-8')
    print(json.dumps(report,ensure_ascii=False,indent=2))
    if args.apply and errors:
        raise SystemExit('Cleanup has pending paths; inspect the report and retry with the creating account.')


if __name__ == '__main__':
    main()
