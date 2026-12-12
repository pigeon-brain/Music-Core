"""Verify CI candidates and locally signed installers before stable publication.

The default invocation only verifies. Publishing requires explicit --publish
and a signed qualification report for the exact source and installer bytes.
"""
import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import re
import runpy
import shutil
import subprocess
import sys
import tarfile
import tempfile
import zipfile

REPOSITORY = 'pigeon-brain/Music-Core'
UPDATE_KEY = 'platforms/desktop/player-update-ed25519.pub'
UPDATE_KEY_SHA256 = '941a215c9a0814e91f2ac1eb439a342df53a0ea363e7fdf37685746bf5899bfa'
VERSION_PATTERN = r'(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)'
COMMON_CHECKS = {'fresh_install', 'in_app_update', 'settings_preserved',
                 'saved_music_preserved', 'offline_playback', 'output_recovery'}
DEVICE_CHECKS = {
    'windows': COMMON_CHECKS | {'windows_signature_trusted'},
    'linux': COMMON_CHECKS | {'failed_update_rollback'},
    'android': COMMON_CHECKS | {'lock_screen_controls', 'bluetooth_recovery'},
}
CORE_CHECKS = {'disk_replacement', 'network_mount_recovery',
               'postgres_restore', 'network_playback_resume'}
BUILD_ORIGINS = {
    'windows': ('.github/workflows/desktop-go-windows.yml', 'musiccore-desktop-go-candidate'),
    'linux': ('.github/workflows/player-release-build.yml', 'musiccore-linux-core-player-candidate'),
    'android': ('.github/workflows/player-release-build.yml', 'musiccore-android-unsigned-candidate'),
}


def api(endpoint, payload=None, output=None, allow_missing=False, binary=False, method='POST'):
    cmd=['gh','api',endpoint]
    if binary:cmd+=['-H','Accept: application/octet-stream']
    if payload is not None:cmd+=['--method',method,'--input','-']
    data=None if payload is None else json.dumps(payload).encode()
    if output:
        with output.open('xb') as stream:
            result=subprocess.run(cmd,input=data,stdout=stream,stderr=subprocess.PIPE)
    else:result=subprocess.run(cmd,input=data,capture_output=True)
    if result.returncode:
        if allow_missing:
            try:
                error=json.loads(result.stdout)
                if str(error.get('status'))=='404':return None
            except (ValueError,AttributeError):pass
        raise RuntimeError('GitHub API failed: '+endpoint)
    return None if output else json.loads(result.stdout)


def digest(path):
    with path.open('rb') as stream:return hashlib.file_digest(stream,'sha256').hexdigest()


def artifact(request, spec, folder):
    workflow, name = BUILD_ORIGINS[folder.name]
    run=api(f"/repos/{REPOSITORY}/actions/runs/{spec['run']}")
    assert run['head_sha']==request['source_commit'] and run['conclusion']=='success'
    assert run['path'].split('@', 1)[0] == workflow, 'Unexpected build workflow'
    meta=api(f"/repos/{REPOSITORY}/actions/artifacts/{spec['id']}")
    assert meta['name'] == name, 'Unexpected build artifact'
    assert not meta['expired'] and meta['workflow_run']['id']==spec['run']
    assert meta['workflow_run']['head_sha']==request['source_commit']
    assert meta['digest']=='sha256:'+spec['sha256']
    archive=folder.with_suffix('.zip')
    api(f"/repos/{REPOSITORY}/actions/artifacts/{spec['id']}/zip",output=archive)
    assert digest(archive)==spec['sha256']
    folder.mkdir()
    with zipfile.ZipFile(archive) as incoming:
        for entry in incoming.infolist():
            assert Path(entry.filename).name==entry.filename and entry.filename not in {'.', '..'}, 'Unexpected artifact entry'
            assert entry.file_size<1_000_000_000
            with incoming.open(entry) as source, (folder/entry.filename).open('xb') as target:
                shutil.copyfileobj(source, target)
    verify_artifact_checksums(folder)
    return folder


def require(condition, message):
    if not condition:
        raise ValueError(message)


def verify_artifact_checksums(folder):
    manifest = folder/'SHA256SUMS'
    require(manifest.is_file(), 'Build artifact is missing SHA256SUMS')
    expected = {file.name for file in folder.iterdir() if file != manifest}
    listed = set()
    for line in manifest.read_text().splitlines():
        value, separator, name = line.partition('  ')
        require(separator and name in expected and name not in listed and re.fullmatch(r'[0-9a-f]{64}', value),
                'Invalid build artifact checksum entry')
        require(digest(folder/name) == value, 'Build artifact file checksum mismatch')
        listed.add(name)
    require(listed == expected, 'Build artifact checksum list is incomplete')


def find_release(tag):
    matches = []
    page = 1
    while True:
        releases = api(f'/repos/{REPOSITORY}/releases?per_page=100&page={page}')
        matches.extend(release for release in releases if release['tag_name'] == tag)
        if len(releases) < 100:
            break
        page += 1
    require(len(matches) <= 1, 'Multiple releases use the candidate tag')
    return next(iter(matches), None)


def verify_release_metadata(release, expected):
    require(release.get('draft') is expected['draft'],
            'Published release preserved' if expected['draft'] else 'Release was not published')
    require(all(release.get(key) == value for key, value in expected.items()),
            'Release metadata differs from the verified candidate')


def verify_release_assets(assets, expected, *, complete):
    names = {asset['name'] for asset in assets}
    require(len(names) == len(assets) and names <= expected.keys(),
            'Release contains unexpected assets')
    require(not complete or names == expected.keys(), 'Release is missing expected assets')
    for asset in assets:
        require(asset['state'] == 'uploaded' and not asset.get('label')
                and asset['digest'] == 'sha256:'+expected[asset['name']],
                'Release asset metadata or digest differs from the verified file')


def check_release_publication(scanner, packages, source_checksums, metadata, source_tree):
    subprocess.run([sys.executable, str(scanner), '--artifacts', *map(str, packages)], check=True)
    subprocess.run([sys.executable, str(scanner), '--source-tree', source_tree,
                    '--source-sha256', *source_checksums.values(),
                    '--source-artifacts', *map(str, source_checksums)], check=True)
    subprocess.run([sys.executable, str(scanner), '--files', *map(str, metadata)], check=True)


def installer_names(version):
    return {
        'windows': f'MusicCore-{version}-Setup-x64.exe',
        'linux': f'MusicCore-{version}-x64.AppImage',
        'android': f'MusicCore-{version}-dev.apk',
    }


def baseline_names(version):
    """Published preview filenames never change the signed candidate contract."""
    names = installer_names(version)
    if version == '0.7.8':
        names['windows'] = 'MusicCore-0.7.8-Setup-x64-unsigned.exe'
    return names


def public_files(folder, version):
    expected = set(installer_names(version).values()) | {
        'manifest.json', 'player-update.json', 'player-update.sig',
        *(f'MusicCore-{version}-{suffix}' for suffix in (
            'Core-windows-amd64.zip', 'Core-linux-amd64.tar.gz',
            'Windows-source.tar.gz', 'Linux-source.tar.gz',
            'Windows-x64.zip', 'Linux-x64.tar.gz')),
    }
    files = sorted(folder.iterdir())
    require(all(path.is_file() and not path.is_symlink() for path in files)
            and {path.name for path in files} == expected,
            'Release directory must contain exactly the approved public files')
    return files


def verify_ed25519(message, encoded_signature, public_key, description):
    try:
        signature = base64.b64decode(encoded_signature, validate=True)
    except (TypeError, ValueError):
        raise ValueError(f'Invalid {description} signature encoding') from None
    require(len(signature) == 64, f'Invalid {description} signature length')
    with tempfile.TemporaryDirectory(prefix='musiccore-signature-') as directory:
        root = Path(directory)
        (root/'message').write_bytes(message)
        (root/'signature').write_bytes(signature)
        (root/'public-key').write_bytes(public_key)
        result = subprocess.run(
            ['openssl', 'pkeyutl', '-verify', '-pubin', '-inkey', 'public-key',
             '-rawin', '-in', 'message', '-sigfile', 'signature'],
            cwd=root, capture_output=True,
        )
    require(result.returncode == 0, f'Invalid {description} signature')


def qualification_bytes(report):
    return (json.dumps(report, sort_keys=True, separators=(',', ':')) + '\n').encode('ascii')


def check_sha256(value):
    require(isinstance(value, str) and re.fullmatch(r'[a-f0-9]{64}', value),
            'Qualification requires lowercase SHA-256 values')


def verify_checks(checks, expected, name, completed):
    require(isinstance(checks, dict) and checks.keys() == expected
            and all(type(value) is bool for value in checks.values())
            and (not completed or all(checks.values())),
            f'Incomplete {name} release qualification')


def verify_upgrade_versions(version, previous):
    require(isinstance(version, str) and re.fullmatch(VERSION_PATTERN, version),
            'Invalid qualification candidate version')
    require(isinstance(previous, str) and re.fullmatch(VERSION_PATTERN, previous)
            and tuple(map(int, previous.split('.'))) < tuple(map(int, version.split('.'))),
            'Qualification must cover an upgrade from an earlier release')


def verify_qualification_report(report, *, completed=True):
    require(isinstance(report, dict) and report.keys() == {
        'version', 'source_commit', 'source_tree', 'previous_version',
        'devices', 'core', 'windows_signer_sha256',
    }, 'Missing or invalid release qualification')
    verify_upgrade_versions(report['version'], report['previous_version'])
    for key in ('source_commit', 'source_tree'):
        require(isinstance(report[key], str) and re.fullmatch(r'[a-f0-9]{40}', report[key]),
                f'Invalid qualification {key}')
    devices = report['devices']
    require(isinstance(devices, dict) and devices.keys() == DEVICE_CHECKS.keys(),
            'Qualification must include all three physical devices')
    for platform, checks in DEVICE_CHECKS.items():
        result = devices[platform]
        require(isinstance(result, dict) and result.keys() == {'sha256', 'previous_sha256', 'checks'},
                f'Invalid {platform} release qualification')
        check_sha256(result['sha256'])
        check_sha256(result['previous_sha256'])
        verify_checks(result['checks'], checks, platform, completed)
    core = report['core']
    require(isinstance(core, dict) and core.keys() == {'sha256', 'checks'},
            'Missing Core recovery qualification')
    check_sha256(core['sha256'])
    verify_checks(core['checks'], CORE_CHECKS, 'Core', completed)
    check_sha256(report['windows_signer_sha256'])


def verify_qualification(request, public_key):
    report = request.get('qualification')
    verify_qualification_report(report)
    for key in ('version', 'source_commit', 'source_tree'):
        require(report[key] == request[key], f'Qualification {key} does not match the candidate')
    verify_ed25519(qualification_bytes(report), request.get('qualification_signature'),
                   public_key, 'release qualification')
    return report


def qualification_template(source, previous_version, candidate_dir, previous_dir, windows_signer):
    git_env = dict(os.environ, GIT_NO_REPLACE_OBJECTS='1')

    def git(*args):
        return subprocess.check_output(['git', *args], env=git_env, text=True).strip()

    commit = git('rev-parse', '--verify', '--end-of-options', source+'^{commit}')
    tree = git('rev-parse', commit+'^{tree}')
    version = git('show', f'{commit}:VERSION')
    verify_upgrade_versions(version, previous_version)
    check_sha256(windows_signer)

    candidates = installer_names(version)
    baseline = baseline_names(previous_version)
    report = {
        'version': version, 'source_commit': commit, 'source_tree': tree,
        'previous_version': previous_version, 'windows_signer_sha256': windows_signer,
        'devices': {
            platform: {'sha256': digest(candidate_dir/candidates[platform]),
                       'previous_sha256': digest(previous_dir/baseline[platform]),
                       'checks': dict.fromkeys(sorted(checks), False)}
            for platform, checks in DEVICE_CHECKS.items()
        },
        'core': {'sha256': digest(candidate_dir/f'music-core-go-{tree[:12]}-linux-amd64.tar.gz'),
                 'checks': dict.fromkeys(sorted(CORE_CHECKS), False)},
    }
    previous_android_asset(report)
    return report


def verify_staged_installers(report, inputs, candidate_dir, previous_dir):
    verify_artifact_checksums(inputs)
    staged = json.loads((inputs/'candidate-inputs.json').read_bytes())
    require(all(staged.get(key) == report[key] for key in ('version', 'source_commit', 'source_tree')),
            'Signing inputs belong to a different candidate')
    version = report['version']
    names = installer_names(version)
    core = f"music-core-go-{report['source_tree'][:12]}-linux-amd64.tar.gz"
    require(digest(inputs/names['linux']) == report['devices']['linux']['sha256'],
            'Linux AppImage differs from the CI signing inputs')
    require(digest(inputs/core) == report['core']['sha256'],
            'Core package differs from the CI signing inputs')
    verify_windows_setup(inputs/names['windows'], candidate_dir/names['windows'], report['windows_signer_sha256'])
    baseline_apk = previous_dir/baseline_names(report['previous_version'])['android']
    verify_android_apk(candidate_dir/names['android'], inputs/f'MusicCore-{version}-unsigned.apk', baseline_apk, version)


def qualification_command(command, argv):
    parser = argparse.ArgumentParser(prog=f'{Path(sys.argv[0]).name} {command}')
    parser.add_argument('--output', type=Path, required=True)
    if command == 'prepare-qualification':
        parser.add_argument('--source', default='HEAD')
        parser.add_argument('--previous-version', required=True)
        parser.add_argument('--candidate-dir', type=Path, required=True)
        parser.add_argument('--previous-dir', type=Path, required=True)
        parser.add_argument('--signing-inputs', type=Path, help='Verify platform signatures and payloads against the staged CI files')
        parser.add_argument('--windows-signer-sha256', required=True)
        args = parser.parse_args(argv)
        report = qualification_template(args.source, args.previous_version, args.candidate_dir,
                                        args.previous_dir, args.windows_signer_sha256)
        if args.signing_inputs is not None:
            verify_staged_installers(report, args.signing_inputs, args.candidate_dir, args.previous_dir)
        output = (json.dumps(report, indent=2)+'\n').encode('ascii')
    elif command == 'prepare-update-feed':
        parser.add_argument('report', type=Path)
        parser.add_argument('--candidate-dir', type=Path, required=True)
        args = parser.parse_args(argv)
        report = json.loads(args.report.read_bytes())
        output = prepare_update_feed(report, args.candidate_dir)
    else:
        parser.add_argument('report', type=Path)
        args = parser.parse_args(argv)
        report = json.loads(args.report.read_bytes())
        verify_qualification_report(report)
        output = qualification_bytes(report)
    with args.output.open('xb') as target:
        target.write(output)


def previous_android_asset(report):
    version = report['previous_version']
    release = api(f'/repos/{REPOSITORY}/releases/tags/v{version}')
    require(release['draft'] is False and release['tag_name'] == 'v'+version,
            'The qualified previous release must be published')
    assets = {asset['name']: asset for asset in release['assets']}
    require(len(assets) == len(release['assets']), 'Duplicate previous release asset')
    for platform, name in baseline_names(version).items():
        asset = assets.get(name)
        expected = report['devices'][platform]['previous_sha256']
        require(asset and asset['state'] == 'uploaded' and asset['digest'] == 'sha256:'+expected,
                f'Qualification {platform} upgrade baseline differs from the published installer')
    return assets[baseline_names(version)['android']]['id']


def android_build_tool(name):
    sdk = os.environ.get('ANDROID_HOME')
    require(sdk, 'Set ANDROID_HOME to the Android SDK')
    tools = sorted((Path(sdk)/'build-tools').glob(f'*/{name}'))
    require(tools, f'Android SDK Build Tools must include {name}')
    return tools[-1]


def certificate(apk):
    tool=android_build_tool('apksigner')
    result=subprocess.run([str(tool),'verify','--verbose','--print-certs',str(apk)],capture_output=True,text=True)
    require(result.returncode == 0, 'Signed APK verification failed')
    return sorted(set(c.replace(':','').lower() for c in re.findall(
        r'certificate SHA-256 digest:\s*([0-9a-fA-F:]+)',result.stdout+result.stderr)))


def apk_payload(apk):
    with zipfile.ZipFile(apk) as archive:
        names = archive.namelist()
        require(len(names) == len(set(names)), 'Duplicate Android package entry')
        files = {}
        for entry in archive.infolist():
            name = entry.filename
            # APK v1 signs through JAR metadata. APK v2 and v3 signing blocks
            # sit outside the ZIP entries and are verified by apksigner.
            if entry.is_dir() or re.fullmatch(r'META-INF/(MANIFEST\.MF|[^/]+\.(SF|RSA|DSA|EC))', name, re.I):
                continue
            with archive.open(entry) as stream:
                files[name] = hashlib.file_digest(stream, 'sha256').hexdigest()
        return files


def android_package(apk):
    tool = android_build_tool('aapt2')
    result = subprocess.run([str(tool), 'dump', 'badging', str(apk)], capture_output=True, text=True)
    require(result.returncode == 0, 'Could not read the Android package metadata')
    package = re.search(r"^package: name='org\.musiccore\.android' versionCode='([0-9]+)' versionName='([^']*)'(?: |$)",
                        result.stdout, re.MULTILINE)
    require(package, 'Unexpected Android application ID or version metadata')
    return int(package[1]), package[2]


def verify_android_apk(target, unsigned, previous, version, *, expected_signer=None, expected_code=None):
    require(apk_payload(target) == apk_payload(unsigned), 'Signed APK differs from the CI APK payload')
    signers = certificate(target)
    require(len(signers) == 1 and signers == certificate(previous),
            'Android installer signer differs from the published baseline')
    require(expected_signer is None or signers == [expected_signer],
            'Android installer signer differs from the release request')
    code, name = android_package(target)
    previous_code, _ = android_package(previous)
    require(code > previous_code and name == version+'-dev',
            'Android candidate must have a higher version code and the expected version name')
    require(expected_code is None or (type(expected_code) is int and code == expected_code),
            'Android version code differs from the release request')
    with zipfile.ZipFile(target) as archive:
        for name in archive.namelist():
            assert Path(name).suffix.lower() not in {'.keystore','.jks','.pem','.key','.p12','.pfx'}
            assert 'windows-development-signing' not in name


def signed_apk(request, target, unsigned, previous_id):
    spec = request['android']
    previous = target.parent.parent/'previous.apk'
    api(f"/repos/{REPOSITORY}/releases/assets/{previous_id}", output=previous, binary=True)
    require(digest(previous) == request['qualification']['devices']['android']['previous_sha256'],
            'Downloaded Android baseline differs from the qualified installer')
    require(type(spec['version_code']) is int and spec['version_code'] > 0, 'Invalid Android version code')
    check_sha256(spec['certificate_sha256'])
    verify_android_apk(target, unsigned, previous, request['version'],
                       expected_signer=spec['certificate_sha256'], expected_code=spec['version_code'])


def verify_windows_setup(unsigned, signed, signer_sha256):
    signature = subprocess.run(
        ['osslsigncode', 'verify', '-require-leaf-hash', 'sha256:'+signer_sha256, '-in', str(signed)],
        capture_output=True,
    )
    require(signature.returncode == 0, 'Windows installer Authenticode verification failed')
    with tempfile.TemporaryDirectory(prefix='musiccore-authenticode-') as directory:
        expected = Path(directory)/'unsigned.dat'
        actual = Path(directory)/'signed.dat'
        for source, target in ((unsigned, expected), (signed, actual)):
            result = subprocess.run(
                ['osslsigncode', 'extract-data', '-h', 'sha256', '-in', str(source), '-out', str(target)],
                capture_output=True,
            )
            require(result.returncode == 0, 'Could not read Windows installer signed payload')
        require(expected.read_bytes() == actual.read_bytes(),
                'Signed Windows installer differs from the CI installer payload')


def installer_descriptor(path):
    with path.open('rb') as stream:
        sha512 = hashlib.file_digest(stream, 'sha512').digest()
    return dict(name=path.name, bytes=path.stat().st_size, sha256=digest(path),
                sha512=base64.b64encode(sha512).decode('ascii'))


def release_notes(commit, version):
    path = f'.github/releases/{version}-notes.ko.md'
    return subprocess.check_output(['git', 'show', f'{commit}:{path}'],
                                   env=dict(os.environ, GIT_NO_REPLACE_OBJECTS='1'))


def release_note_bullets(notes):
    return [line[2:] for line in notes.splitlines() if line.startswith('- ')]


def update_feed(version, notes, installers):
    require(isinstance(notes, list) and len(notes) <= 20
            and all(isinstance(note, str) and len(note.encode('utf-16-le')) <= 1000 for note in notes),
            'Update notes exceed the player limits')
    scanner = Path(__file__).with_name('check-publication.py')
    check = runpy.run_path(str(scanner))['file_problems']
    require(not any(check('update-notes.md', '\n'.join(notes).encode('utf-8'))),
            'Publication check rejected the update notes')
    require(all(0 < row['bytes'] <= 1_000_000_000 for row in installers.values()),
            'Update installer size exceeds the player limits')
    return {'version': version, 'published': True, 'platforms': ['windows', 'linux', 'android', 'web'],
            'notes': notes, 'installers': installers}


def update_feed_bytes(feed):
    raw = (json.dumps(feed, ensure_ascii=False, indent=2)+'\n').encode('utf-8')
    require(len(raw) <= 16384, 'Update feed exceeds the player size limit')
    return raw


def prepare_update_feed(report, candidate_dir):
    verify_qualification_report(report, completed=False)
    version = report['version']
    notes = release_notes(report['source_commit'], version).decode('utf-8')
    installers = {}
    for platform, name in installer_names(version).items():
        row = installer_descriptor(candidate_dir/name)
        require(row['sha256'] == report['devices'][platform]['sha256'],
                f'{platform} installer differs from the qualification record')
        installers[platform] = row
    return update_feed_bytes(update_feed(version, release_note_bullets(notes), installers))


def windows_core(desktop, source, output):
    """Repackage the very same verified Go binary with its original Controller."""
    folder=output.parent.parent/'windows-core';folder.mkdir()
    with zipfile.ZipFile(desktop) as archive:
        manifest=json.loads(archive.read('MANIFEST.json'))
        lookup={row['path']:row for row in manifest}
        for name in archive.namelist():
            prefixes={'resources/app/native/core/MusicCoreGo/':'','resources/app/controller/':'controller/'}
            for prefix,replacement in prefixes.items():
                if name.startswith(prefix) and not name.endswith('/'):
                    data=archive.read(name)
                    assert hashlib.sha256(data).hexdigest()==lookup[name]['sha256']
                    relative=replacement+name[len(prefix):]
                    assert not Path(relative).is_absolute() and '..' not in Path(relative).parts
                    target=folder/relative;target.parent.mkdir(parents=True,exist_ok=True);target.write_bytes(data)
                    break
    with tarfile.open(source,'r:gz') as archive:
        for name in ['run-core.ps1','config.env.example','README.ko.md']:
            matches=[m for m in archive.getmembers() if m.name.endswith('deploy/go-windows/'+name)]
            assert len(matches)==1 and matches[0].isfile()
            (folder/name).write_bytes(archive.extractfile(matches[0]).read())
    assert (folder/'music-core-go.exe').is_file() and (folder/'controller/index.html').is_file()
    rows=[dict(path=p.relative_to(folder).as_posix(),bytes=p.stat().st_size,sha256=digest(p))
          for p in sorted(folder.rglob('*')) if p.is_file() and p.name!='MANIFEST.json']
    (folder/'MANIFEST.json').write_text(json.dumps(rows,indent=2)+'\n')
    # Stable ZIP metadata lets a retry match assets already uploaded to a draft.
    with zipfile.ZipFile(output,'x') as archive:
        for p in sorted(folder.rglob('*')):
            if p.is_file():
                entry = zipfile.ZipInfo(p.relative_to(folder).as_posix())
                entry.create_system = 3
                entry.external_attr = 0o100644 << 16
                entry.compress_type = zipfile.ZIP_DEFLATED
                with p.open('rb') as source_stream, archive.open(entry, 'w') as target:
                    shutil.copyfileobj(source_stream, target)


def verify_controllers(request, windows, linux, android, core):
    """All players and standalone Core must contain the identical Controller."""
    expected=request['controller_files']
    paths={entry['path'] for entry in expected}
    assert len(paths)==len(expected) and 'index.html' in paths
    assert all(not Path(p).is_absolute() and '..' not in Path(p).parts for p in paths)
    for path, prefix in ((windows, 'resources/app/controller/'), (android, 'assets/controller/')):
        with zipfile.ZipFile(path) as archive:
            actual=[entry.filename.removeprefix(prefix) for entry in archive.infolist()
                    if not entry.is_dir() and entry.filename.startswith(prefix)]
            assert len(actual)==len(paths) and set(actual)==paths, 'Controller file inventory differs'
            for entry in expected:
                data=archive.read(prefix+entry['path'])
                assert len(data)==entry['bytes'] and hashlib.sha256(data).hexdigest()==entry['sha256']
    for path, prefix in ((linux, 'MusicCore-linux-x64/resources/app/controller/'), (core, 'controller/')):
        with tarfile.open(path,'r:gz') as archive:
            if path == core:
                record=archive.getmember('BUILD.json')
                assert record.isfile() and record.size < 65536, 'Invalid Core build record'
                build=json.load(archive.extractfile(record))
                assert build['source_tree']==request['source_tree'] and build['target']=='linux/amd64', 'Core build origin differs'
                if 'source_commit' in build or 'version' in build:
                    require(all(build.get(key) == request[key] for key in ('source_commit', 'version')),
                            'Core build commit or version differs')
            actual=[member.name.removeprefix(prefix) for member in archive.getmembers()
                    if not member.isdir() and member.name.startswith(prefix)]
            assert len(actual)==len(paths) and set(actual)==paths, 'Linux Controller file inventory differs'
            for entry in expected:
                member=archive.getmember(prefix+entry['path'])
                assert member.isfile() and member.size==entry['bytes']
                assert hashlib.sha256(archive.extractfile(member).read()).hexdigest()==entry['sha256']


def verify_appimage_controller(appimage, expected):
    scanner = Path(__file__).with_name('check-publication.py')
    extract_appimage = runpy.run_path(str(scanner))['extract_appimage']
    with tempfile.TemporaryDirectory(prefix='musiccore-appimage-controller-') as temporary:
        extracted = Path(temporary)/'image'
        extract_appimage(appimage, extracted)
        controller = extracted
        for component in ('resources', 'app', 'controller'):
            controller /= component
            require(controller.is_dir() and not controller.is_symlink(), 'AppImage Controller path is missing or invalid')
        files = []
        for path in controller.rglob('*'):
            require(not path.is_symlink() and (path.is_dir() or path.is_file()),
                    'AppImage Controller contains a special file')
            if path.is_file():
                files.append({'path': path.relative_to(controller).as_posix(), 'bytes': path.stat().st_size,
                              'sha256': digest(path)})
        require(sorted(files, key=lambda row: row['path']) == sorted(expected, key=lambda row: row['path']),
                'AppImage Controller inventory or contents differ')


def main():
    if not __debug__:
        raise SystemExit('Release verification requires Python assertions to be enabled.')
    if len(sys.argv) > 1 and sys.argv[1] in ('prepare-qualification', 'prepare-update-feed', 'qualification-signing-input'):
        qualification_command(sys.argv[1], sys.argv[2:])
        return
    parser = argparse.ArgumentParser(description=__doc__, epilog=(
        'See prepare-qualification, prepare-update-feed, and qualification-signing-input.'))
    parser.add_argument('request', type=Path)
    parser.add_argument('--windows-setup', type=Path, required=True)
    parser.add_argument('--android-apk', type=Path, required=True)
    parser.add_argument('--publish', action='store_true')
    args = parser.parse_args()
    request_path=args.request
    request_bytes=request_path.read_bytes()
    request=json.loads(request_bytes)
    require(os.environ.get('GITHUB_REPOSITORY') == REPOSITORY, 'Unexpected release repository')
    version=request['version']
    assert re.fullmatch(VERSION_PATTERN,version)
    assert request_path.name==version+'.json'
    assert re.fullmatch(r'[0-9a-f]{40}',request['source_commit'])
    git_env = dict(os.environ, GIT_NO_REPLACE_OBJECTS='1')
    notes_bytes = release_notes(request['source_commit'], version)
    notes = notes_bytes.decode('utf-8')
    update_notes = release_note_bullets(notes)
    scanner = Path(__file__).resolve().with_name('check-publication.py')
    check=runpy.run_path(str(scanner))['file_problems']
    if any(check(request_path.name,request_bytes)) or any(check('release-notes.md',notes_bytes)):
        raise SystemExit('Publication check rejected the release metadata.')
    subprocess.run([sys.executable,str(scanner),'--incremental',request['source_commit']],check=True)
    subprocess.run([sys.executable,str(scanner),'--ref',request['source_commit']],check=True)
    require(request.get('update_notes') == update_notes,
            'Update notes differ from the candidate release notes')
    public_key = subprocess.check_output(
        ['git', 'show', f"{request['source_commit']}:{UPDATE_KEY}"],
        env=git_env,
    )
    require(hashlib.sha256(public_key).hexdigest() == UPDATE_KEY_SHA256,
            'The candidate does not include the trusted publisher key')
    report = verify_qualification(request, public_key)
    for platform, source in (('windows', args.windows_setup), ('android', args.android_apk)):
        require(source.is_file() and digest(source) == report['devices'][platform]['sha256'],
                f'Local {platform} installer differs from the qualified installer')
    version_blob=api(f"/repos/{REPOSITORY}/contents/VERSION?ref={request['source_commit']}")
    assert base64.b64decode(version_blob['content']).decode().strip()==version
    source=api(f"/repos/{REPOSITORY}/git/commits/{request['source_commit']}")
    assert source['tree']['sha']==request['source_tree']
    tag = 'v'+version
    draft = {'tag_name': tag, 'target_commitish': request['source_commit'],
             'name': 'Music Core '+version, 'body': notes,
             'draft': True, 'prerelease': False}
    existing = find_release(tag)
    if existing is not None:
        verify_release_metadata(existing, draft)
    tag_endpoint = f'/repos/{REPOSITORY}/git/ref/tags/{tag}'
    ref = api(tag_endpoint, allow_missing=True)
    assert ref is None or ref['object']['sha']==request['source_commit'], 'Existing tag preserved'
    previous_id = previous_android_asset(report)
    with tempfile.TemporaryDirectory(prefix='musiccore-final-release-') as directory:
        root=Path(directory);out=root/'release';out.mkdir()
        windows=artifact(request,request['windows'],root/'windows')
        linux=artifact(request,request['linux'],root/'linux')
        android=artifact(request,request['android'],root/'android')
        build=json.loads((windows/'BUILD.json').read_text())
        assert build['source_tree']==request['source_tree']
        assert json.loads((linux/'PLAYER-BUILD.json').read_text())['source_commit']==request['source_commit']
        android_build=json.loads((android/'BUILD.json').read_text())
        assert android_build['source_commit']==request['source_commit'] and android_build['signed'] is False
        source_name='music-core-go-'+request['source_tree'][:12]+'-source.tar.gz'
        source_packages = {
            windows/source_name: out/f'MusicCore-{version}-Windows-source.tar.gz',
            linux/source_name: out/f'MusicCore-{version}-Linux-source.tar.gz',
        }
        source_checksums = {target: digest(original) for original, target in source_packages.items()}
        mappings=[(windows/build['archive'],f'MusicCore-{version}-Windows-x64.zip'),
                  (linux/f'MusicCore-{version}-linux-x64.tar.gz',f'MusicCore-{version}-Linux-x64.tar.gz'),
                  (linux/('music-core-go-'+request['source_tree'][:12]+'-linux-amd64.tar.gz'),
                   f'MusicCore-{version}-Core-linux-amd64.tar.gz')]
        for original,name in mappings:shutil.copyfile(original,out/name)
        for original, target in source_packages.items():
            shutil.copyfile(original, target)
        windows_core(windows/build['archive'],windows/source_name,out/f'MusicCore-{version}-Core-windows-amd64.zip')
        names = installer_names(version)
        for platform, folder in (('windows', windows), ('linux', linux)):
            candidate = folder/names[platform]
            row = json.loads((folder/(platform+'-installer.json')).read_text())
            require(row == installer_descriptor(candidate), f'Invalid {platform} CI installer descriptor')
        proof=json.loads((windows/'INSTALLER-TEST.json').read_text())
        assert all(proof[key] is True for key in ['first_install','updated_install','settings_preserved','saved_music_preserved','packaged_files_restored'])
        shutil.copyfile(args.windows_setup, out/names['windows'])
        shutil.copyfile(linux/names['linux'], out/names['linux'])
        shutil.copyfile(args.android_apk, out/names['android'])
        installers = {platform: installer_descriptor(out/name) for platform, name in names.items()}
        for platform, row in installers.items():
            require(row['sha256'] == report['devices'][platform]['sha256'],
                    f'Qualified {platform} installer digest does not match release bytes')
        require(digest(out/f'MusicCore-{version}-Core-linux-amd64.tar.gz') == report['core']['sha256'],
                'Qualified Core digest does not match release bytes')
        verify_windows_setup(windows/names['windows'], out/names['windows'], report['windows_signer_sha256'])
        signed_apk(request, out/names['android'], android/f'MusicCore-{version}-unsigned.apk', previous_id)
        verify_controllers(request,windows/build['archive'],linux/f'MusicCore-{version}-linux-x64.tar.gz',
                           out/names['android'],out/f'MusicCore-{version}-Core-linux-amd64.tar.gz')
        verify_appimage_controller(out/names['linux'], request['controller_files'])
        feed = update_feed(version, update_notes, installers)
        require(request['update_feed']==feed, 'Signed update feed differs from verified release files')
        raw = update_feed_bytes(feed)
        verify_ed25519(raw, request['update_signature'], public_key, 'update feed')
        packages = set(out.iterdir())
        (out/'player-update.sig').write_text(request['update_signature']+'\n', encoding='ascii')
        (out/'player-update.json').write_bytes(raw)
        assert all(p.is_file() for p in out.iterdir()), 'Only deliverable files may become release assets'
        rows=[dict(name=p.name,bytes=p.stat().st_size,sha256=digest(p)) for p in sorted(out.iterdir())]
        manifest={'version':version,'source_commit':request['source_commit'],'source_tree':request['source_tree'],
                  'files':rows,'android_certificate_sha256':request['android']['certificate_sha256'],
                  'android_version_code':request['android']['version_code'],'android_version_name':version+'-dev',
                  'same_android_signer_as_previous_release':True,
                  'windows_authenticode_verified':True, 'qualification':report,
                  'qualification_signature':request['qualification_signature'],
                  'windows_core_same_binary_as_verified_desktop':True}
        (out/'manifest.json').write_text(json.dumps(manifest,ensure_ascii=False,indent=2)+'\n')
        files = public_files(out, version)
        check_release_publication(scanner, sorted(packages - source_checksums.keys()), source_checksums,
                                  sorted(set(files) - packages), request['source_tree'])
        expected = {p.name: digest(p) for p in files}
        if not args.publish:
            print('MUSICCORE_RELEASE_RESULT '+json.dumps({
                'source_commit':request['source_commit'], 'tag':tag, 'published':False,
                'qualification_verified':True, 'assets':expected,
            }))
            return
        if existing is None:
            existing = api(f'/repos/{REPOSITORY}/releases', draft)
        verify_release_metadata(existing, draft)
        release_endpoint = f"/repos/{REPOSITORY}/releases/{existing['id']}"
        assets_endpoint = release_endpoint+'/assets?per_page=100'
        current = api(assets_endpoint)
        verify_release_assets(current, expected, complete=False)
        names={a['name'] for a in current};remaining=[str(p) for p in files if p.name not in names]
        if remaining:subprocess.run(['gh','release','upload',tag,*remaining,'--repo',REPOSITORY],check=True)
        assets = api(assets_endpoint)
        verify_release_assets(assets, expected, complete=True)
        verify_release_metadata(api(release_endpoint), draft)
        ref = api(tag_endpoint, allow_missing=True)
        assert ref is None or ref['object']['sha']==request['source_commit'], 'Existing tag preserved'
        publication = dict(draft, draft=False)
        published = api(release_endpoint, dict(publication, make_latest='true'), method='PATCH')
        verify_release_metadata(published, publication)
        final_ref=api(tag_endpoint)
        assert final_ref['object']['sha']==request['source_commit']
        print('MUSICCORE_RELEASE_RESULT '+json.dumps({'release_id':existing['id'],'tag':tag,
              'source_commit':request['source_commit'],'published':True,'all_asset_digests_verified':True,
              'assets':[dict(id=a['id'],name=a['name'],bytes=a['size'],sha256=expected[a['name']]) for a in assets]}))


if __name__=='__main__':main()
