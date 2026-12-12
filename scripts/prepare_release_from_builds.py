"""Stage reproducible signing inputs from the three local build directories."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile

import finalize_github_release as release
from prepare_release_candidates import controller_inventory


def member_bytes(archive, name):
    entry = archive.getmember(name)
    release.require(entry.isfile() and entry.size <= 128 << 20, f'Invalid Core member: {name}')
    with archive.extractfile(entry) as stream:
        return stream.read()


def core_inventory(core, identity):
    with tarfile.open(core, 'r:gz') as archive:
        build = json.loads(member_bytes(archive, 'BUILD.json'))
        release.require(all(build.get(key) == value for key, value in identity.items())
                        and build.get('target') == 'linux/amd64', 'Core build identity differs')
        paths = [entry.name for entry in archive if entry.isfile() and entry.name.startswith('controller/')]
        release.require(len(paths) == len(set(paths)) and 'controller/index.html' in paths,
                        'Core Controller inventory is invalid')
        return [dict(path=path.removeprefix('controller/'), bytes=len(data), sha256=hashlib.sha256(data).hexdigest())
                for path in sorted(paths) for data in (member_bytes(archive, path),)]


def windows_contents(setup, expected, identity, expected_setup_digest):
    seven = shutil.which('7zz') or shutil.which('7z')
    release.require(seven is not None, '7zz or 7z is required to read the Windows installer')
    release.require(release.digest(setup) == expected_setup_digest, 'Windows installer audit digest differs')
    with tempfile.TemporaryDirectory(prefix='musiccore-local-windows-') as directory:
        payload = Path(directory)/'app.7z'
        with payload.open('xb') as stream:
            subprocess.run([seven, 'x', '-so', str(setup), '$PLUGINSDIR/app-64.7z'],
                           stdout=stream, stderr=subprocess.PIPE, check=True)
        paths = ['resources/app/controller/'+row['path'] for row in expected]
        build_path = 'resources/app/native/core/MusicCoreGo/BUILD.json'
        listing = subprocess.check_output([seven, 'l', '-ba', '-slt', str(payload)], text=True)
        candidates = []
        for block in listing.split('\n\n'):
            fields = dict(line.split(' = ', 1) for line in block.splitlines() if ' = ' in line)
            path = fields.get('Path', '').replace('\\', '/')
            if path != build_path and not path.startswith('resources/app/controller/'):
                continue
            attributes = fields.get('Attributes', '').split()
            if attributes and attributes[0].startswith('D'):
                continue
            release.require(not any(field.startswith('l') for field in attributes)
                            and not fields.get('Symbolic Link') and not fields.get('Hard Link'),
                            'Windows payload contains an unsafe link')
            candidates.append(path)
        release.require(sorted(candidates) == sorted([*paths, build_path]),
                        'Windows Controller or build record inventory differs')
        output = Path(directory)/'files'
        subprocess.run([seven, 'x', '-spd', '-y', '-o'+str(output), str(payload), *candidates],
                       capture_output=True, check=True)
        build = json.loads((output/build_path).read_bytes())
        release.require(all(build.get(key) == value for key, value in identity.items())
                        and build.get('target') == 'windows/amd64', 'Windows build identity differs')
        for path, row in zip(paths, expected, strict=True):
            file = output/path
            release.require(file.is_file() and not file.is_symlink() and file.stat().st_size == row['bytes']
                            and release.digest(file) == row['sha256'], 'Windows Controller bytes differ')


def stage_local(ref, windows, linux, android, destination):
    root = Path(__file__).resolve().parents[1]
    env = dict(os.environ, GIT_NO_REPLACE_OBJECTS='1', GIT_NO_LAZY_FETCH='1')
    def git(*args):
        return subprocess.check_output(['git', *args], cwd=root, env=env, text=True).strip()
    commit = git('rev-parse', '--verify', '--end-of-options', ref+'^{commit}')
    tree = git('rev-parse', commit+'^{tree}')
    version = git('show', f'{commit}:VERSION')
    release.require(not destination.exists() and not destination.is_symlink(), 'Output directory already exists')
    release.require(re.fullmatch(release.VERSION_PATTERN, version), 'Invalid candidate version')
    identity = {'version': version, 'source_commit': commit, 'source_tree': tree}
    names = release.installer_names(version)
    core_stem = 'music-core-go-'+tree[:12]
    windows_core = windows/'core'/f'{core_stem}-windows-amd64.zip'
    core = linux/'packaged'/f'{core_stem}-linux-amd64.tar.gz'
    setup = windows/'installer'/names['windows']
    appimage = linux/'linux'/names['linux']
    unsigned = android/'android'/f'MusicCore-{version}-unsigned.apk'
    signing_inputs = (setup, appimage, unsigned, core)
    input_hashes = {path.name: release.digest(path) for path in signing_inputs}
    report = json.loads((windows/'inspection'/'WINDOWS-CROSS-BUILD.json').read_bytes())
    release.require(all(report.get(key) == identity[key] for key in ('source_commit', 'source_tree'))
                    and report.get('authenticode_signed') is False, 'Windows signing input audit differs')
    controller = core_inventory(core, identity)
    release.require(controller_inventory(unsigned) == controller, 'Android Controller differs from Core')
    windows_contents(setup, controller, identity, report['installer']['sha256'])
    release.verify_appimage_controller(appimage, controller)
    scanner = Path(__file__).with_name('check-publication.py')
    subprocess.run([sys.executable, str(scanner), '--ref', commit], cwd=root, check=True)
    subprocess.run([sys.executable, str(scanner), '--artifacts', *map(str, (setup, appimage, unsigned, core, windows_core))],
                   cwd=root, check=True)
    with tempfile.TemporaryDirectory(prefix='.musiccore-local-stage-', dir=destination.parent) as temporary:
        output = Path(temporary)/'inputs'
        output.mkdir(mode=0o700)
        for path in signing_inputs:
            shutil.copyfile(path, output/path.name)
            release.require(release.digest(output/path.name) == input_hashes[path.name],
                            'A local signing input changed during verification')
        evidence = {**identity, 'origin': 'local', 'controller_files': controller}
        (output/'candidate-inputs.json').write_text(json.dumps(evidence, indent=2)+'\n', encoding='ascii')
        (output/'SHA256SUMS').write_text(''.join(
            release.digest(path)+'  '+path.name+'\n' for path in sorted(output.iterdir())), encoding='ascii')
        release.verify_artifact_checksums(output)
        output.rename(destination)
    return evidence


def main():
    if not __debug__:
        raise SystemExit('Release verification requires Python assertions to be enabled.')
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--source', required=True)
    for platform in ('windows', 'linux', 'android'):
        parser.add_argument('--'+platform, type=Path, required=True)
    parser.add_argument('--stage', type=Path, required=True)
    args = parser.parse_args()
    print(json.dumps(stage_local(args.source, args.windows.resolve(), args.linux.resolve(),
                                 args.android.resolve(), args.stage.absolute()), indent=2))


if __name__ == '__main__':
    main()
