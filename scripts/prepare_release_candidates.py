"""Resolve exact GitHub CI candidates and optionally stage verified signing inputs."""
import argparse
import hashlib
import json
import os
from pathlib import Path, PurePosixPath
import re
import subprocess
import tempfile
import zipfile

import finalize_github_release as release


def source_identity(ref):
    git_env = dict(os.environ, GIT_NO_REPLACE_OBJECTS='1', GIT_NO_LAZY_FETCH='1')

    def git(*args):
        return subprocess.check_output(['git', *args], env=git_env, text=True).strip()

    commit = git('rev-parse', '--verify', '--end-of-options', ref + '^{commit}')
    tree = git('rev-parse', commit + '^{tree}')
    version = git('show', f'{commit}:VERSION')
    release.require(re.fullmatch(release.VERSION_PATTERN, version), 'Invalid candidate version')
    remote = release.api(f'/repos/{release.REPOSITORY}/git/commits/{commit}')
    release.require(remote['sha'] == commit and remote['tree']['sha'] == tree,
                    'Local candidate differs from the GitHub commit')
    return {'version': version, 'source_commit': commit, 'source_tree': tree}


def build_specs(identity, windows_run, player_run):
    builds = {}
    for run_id, platforms in ((windows_run, ('windows',)), (player_run, ('linux', 'android'))):
        endpoint = f'/repos/{release.REPOSITORY}/actions/runs/{run_id}'
        run = release.api(endpoint)
        workflow = release.BUILD_ORIGINS[platforms[0]][0]
        release.require(run['head_sha'] == identity['source_commit'] and run['path'].split('@', 1)[0] == workflow,
                        f'Unexpected source commit or workflow for run {run_id}')
        release.require(run['status'] == 'completed' and run['conclusion'] == 'success',
                        f'Run {run_id} must finish successfully')
        inventory = release.api(endpoint + '/artifacts?per_page=100')
        rows = inventory['artifacts']
        release.require(inventory['total_count'] == len(rows), f'Incomplete artifact inventory for run {run_id}')
        for platform in platforms:
            expected_name = release.BUILD_ORIGINS[platform][1]
            matches = [row for row in rows if row['name'] == expected_name and row['expired'] is False]
            release.require(len(matches) == 1, f'Expected one available {platform} candidate in run {run_id}')
            artifact = matches[0]
            digest = artifact.get('digest') or ''
            release.require(type(artifact['id']) is int and artifact['id'] > 0, f'Invalid {platform} artifact ID')
            release.require(isinstance(digest, str) and re.fullmatch(r'sha256:[0-9a-f]{64}', digest),
                            f'Missing {platform} artifact digest')
            builds[platform] = {'run': run_id, 'id': artifact['id'], 'sha256': digest.removeprefix('sha256:')}
    return builds


def controller_inventory(apk):
    prefix = 'assets/controller/'
    with zipfile.ZipFile(apk) as archive:
        files = []
        for entry in archive.infolist():
            if entry.is_dir() or not entry.filename.startswith(prefix):
                continue
            path = entry.filename.removeprefix(prefix)
            relative = PurePosixPath(path)
            release.require(not relative.is_absolute() and '..' not in relative.parts and relative.as_posix() == path,
                            'Invalid Controller member path')
            with archive.open(entry) as stream:
                digest = hashlib.file_digest(stream, 'sha256').hexdigest()
            files.append({'path': path, 'bytes': entry.file_size, 'sha256': digest})
    return sorted(files, key=lambda entry: entry['path'])


def stage(request, destination):
    release.require(not destination.exists() and not destination.is_symlink(), 'Output directory already exists')
    version = request['version']
    tree = request['source_tree'][:12]
    names = release.installer_names(version)

    with tempfile.TemporaryDirectory(prefix='.musiccore-prepare-', dir=destination.parent) as temporary:
        root = Path(temporary)
        for platform in release.BUILD_ORIGINS:
            release.artifact(request, request[platform], root/platform)
            (root/(platform + '.zip')).unlink()

        windows, linux, android = (root/platform for platform in ('windows', 'linux', 'android'))
        windows_build = json.loads((windows/'BUILD.json').read_bytes())
        linux_build = json.loads((linux/'PLAYER-BUILD.json').read_bytes())
        android_build = json.loads((android/'BUILD.json').read_bytes())
        release.require(windows_build['source_tree'] == request['source_tree']
                        and linux_build['source_commit'] == request['source_commit']
                        and android_build['source_commit'] == request['source_commit']
                        and android_build['signed'] is False, 'Artifact build records differ from the candidate')
        windows_archive = f'music-core-desktop-go-{tree}-windows-x64.zip'
        release.require(windows_build['archive'] == windows_archive, 'Unexpected Windows archive name')
        windows_install = json.loads((windows/'INSTALLER-TEST.json').read_bytes())
        release.require(all(windows_install.get(check) is True for check in (
            'first_install', 'updated_install', 'settings_preserved', 'saved_music_preserved', 'packaged_files_restored',
        )), 'Windows CI install and upgrade evidence is incomplete')

        setup = windows/names['windows']
        appimage = linux/names['linux']
        apk = android/f'MusicCore-{version}-unsigned.apk'
        core = linux/f'music-core-go-{tree}-linux-amd64.tar.gz'
        for platform, file in (('windows', setup), ('linux', appimage)):
            row = json.loads((file.parent/(platform + '-installer.json')).read_bytes())
            release.require(row == release.installer_descriptor(file), f'Invalid {platform} CI installer descriptor')

        request = {**request, 'controller_files': controller_inventory(apk)}
        release.verify_controllers(request, windows/windows_archive, linux/f'MusicCore-{version}-linux-x64.tar.gz', apk, core)
        evidence = root/'candidate-inputs.json'
        evidence.write_text(json.dumps(request, indent=2) + '\n', encoding='ascii')

        files = (setup, appimage, apk, core, evidence)
        release.require(all(file.is_file() for file in files), 'Missing candidate input')
        appimage.chmod(0o700)
        sums = root/'SHA256SUMS'
        sums.write_text(''.join(f'{release.digest(file)}  {file.name}\n' for file in files), encoding='ascii')
        destination.mkdir(mode=0o700)
        moved = []
        try:
            for file in (*files, sums):
                target = destination/file.name
                file.rename(target)
                moved.append(target)
        except (OSError, KeyboardInterrupt):
            for target in moved:
                target.unlink()
            destination.rmdir()
            raise
    return request


def main():
    if not __debug__:
        raise SystemExit('Candidate verification requires Python assertions to be enabled.')
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--source', required=True)
    parser.add_argument('--windows-run', type=int, required=True)
    parser.add_argument('--player-run', type=int, required=True)
    parser.add_argument('--stage', type=Path, metavar='NEW_DIRECTORY')
    args = parser.parse_args()

    release.require(args.windows_run > 0 and args.player_run > 0, 'Run IDs must be positive')
    identity = source_identity(args.source)
    request = {**identity, **build_specs(identity, args.windows_run, args.player_run)}
    if args.stage:
        request = stage(request, args.stage)
    print(json.dumps(request, indent=2))


if __name__ == '__main__':
    main()
