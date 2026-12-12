"""Build a Linux/Windows Go candidate and source archive from an explicit Git tree.

Never reads local settings, credentials, DB, music, site WIP or untracked files.
No installation, service setup, network access or automatic release publication.
"""
import argparse
import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parents[1]
BRIDGE = '1975cb12f59d86048b8d07d04f9d6b4c80623c31'
TAGLIB = '1b94b93762636ebe5733180c3e825be4621e4c7f'
UTFCPP = '63d64de49fd6b829f7c8694df5ab2ee625cb7134'
BRIDGE_ARCHIVE_SHA = 'faaa6a493e236d72f41193b239b66bcb37b01d726b6a93eb1c4c9f7d028301cd'
TAGLIB_ARCHIVE_SHA = '79526c37fe06775daf454d071ca39fefe96f6d8e65fad5a376444fb62cc5b14d'
UTFCPP_ARCHIVE_SHA = 'f11186e50579ba4404ad531be74f30b31fa8986abe54f4742cfef52009a4f614'
WASM_SHA = '62f8e3c89867931c89a9d4733ab6ef4db558a8b0d3ad82d5b3348083da4a1023'

def digest(path):
    with path.open('rb') as f: return hashlib.file_digest(f, 'sha256').hexdigest()

def unpack_archive(archive, destination, prefix=None):
    with tarfile.open(fileobj=io.BytesIO(archive), mode='r:*') as tar:
        members = tar.getmembers()
        for member in members:
            p = Path(member.name)
            if p.is_absolute() or '..' in p.parts or not (member.isdir() or member.isfile()):
                raise ValueError('Unsafe source archive entry')
            if prefix and p.parts[0] != prefix: raise ValueError('Wrong pinned source archive')
        tar.extractall(destination, members=members, filter='data')

def archive_tree(folder, target):
    with target.open('xb') as raw, gzip.GzipFile(filename='', fileobj=raw, mode='wb', mtime=0) as compressed:
        with tarfile.open(fileobj=compressed, mode='w') as tar:
            for p in sorted(folder.rglob('*')):
                if p.is_symlink() or not (p.is_file() or p.is_dir()): raise ValueError('Unsupported package entry')
                info = tar.gettarinfo(str(p), arcname=p.relative_to(folder).as_posix())
                info.uid = info.gid = 0; info.uname = info.gname = ''; info.mtime = 0
                info.mode = 0o755 if p.is_dir() or os.access(p, os.X_OK) else 0o644
                if p.is_file():
                    with p.open('rb') as data: tar.addfile(info, data)
                else: tar.addfile(info)

def archive_zip(folder, target):
    with zipfile.ZipFile(target, 'x', compression=zipfile.ZIP_DEFLATED, compresslevel=9) as archive:
        for p in sorted(folder.rglob('*')):
            if p.is_symlink() or not (p.is_file() or p.is_dir()): raise ValueError('Unsupported package entry')
            if not p.is_file(): continue
            info = zipfile.ZipInfo(p.relative_to(folder).as_posix(), date_time=(1980,1,1,0,0,0))
            info.create_system = 3; info.external_attr = 0o100644 << 16
            info.compress_type = zipfile.ZIP_DEFLATED
            archive.writestr(info, p.read_bytes(), compresslevel=9)

def copy_notice(source, target):
    target.mkdir(parents=True, exist_ok=True)
    files = [p for p in source.iterdir() if p.is_file() and p.name.upper().startswith(('LICENSE','LICENCE','COPYING','NOTICE','PATENTS','COPYRIGHT'))]
    if not files: raise ValueError('Missing dependency license: '+source.name)
    for p in files: shutil.copy2(p, target/p.name)

def source_identity(ref, root):
    env = dict(os.environ, GIT_NO_REPLACE_OBJECTS='1')
    def git(*args):
        return subprocess.check_output(['git', *args], cwd=root, env=env, text=True).strip()

    object_id = git('rev-parse', '--verify', '--end-of-options', ref+'^{}')
    kind = git('cat-file', '-t', object_id)
    if kind not in ('commit', 'tree'):
        raise ValueError('Source must resolve to a Git commit or tree')
    tree = git('rev-parse', '--verify', object_id+'^{tree}')
    return {
        'source_commit': object_id if kind == 'commit' else None,
        'source_tree': tree,
        'version': git('show', tree+':VERSION'),
    }

def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ('go', 'bridge-source', 'taglib-source', 'utfcpp-source', 'output-dir'): parser.add_argument('--'+name, type=Path, required=True)
    parser.add_argument('--target', choices=('linux','windows'), default='linux')
    parser.add_argument('--ref', default='HEAD'); args = parser.parse_args()
    identity = source_identity(args.ref, ROOT)
    tree = identity['source_tree']
    subprocess.run([sys.executable, str(ROOT/'scripts/check-publication.py'), '--ref', tree], cwd=ROOT, check=True)
    go = args.go.resolve(); output = args.output_dir.resolve()
    if digest(args.bridge_source) != BRIDGE_ARCHIVE_SHA or digest(args.taglib_source) != TAGLIB_ARCHIVE_SHA or digest(args.utfcpp_source) != UTFCPP_ARCHIVE_SHA:
        raise ValueError('Pinned metadata source checksum mismatch')
    env = {k:v for k,v in os.environ.items() if not k.startswith(('MUSIC_', 'NAVIDROME_', 'VITE_', 'PG')) and k not in ('GOFLAGS', 'GOWORK', 'GOTOOLCHAIN')}
    env.update(GOTOOLCHAIN='local', GOWORK='off', GOPROXY='off', CGO_ENABLED='0', GOOS=args.target, GOARCH='amd64')
    version = subprocess.check_output([str(go), 'version'], env=env, text=True).strip()
    if 'go1.27.1 ' not in version: raise ValueError('Expected Go 1.27.1')
    # Only product source, build recipes and notices; no repository-wide archive.
    selectors = ['server-go', 'controller', 'platforms/desktop', 'platforms/android', 'platforms/musicbee', 'deploy/go-'+args.target, 'deploy/audiomuse-revisions', 'docs/analysis-status.ko.md', 'scripts/package_go_linux.py', 'scripts/check-publication.py', 'scripts/package_desktop_go_candidate.py', 'scripts/export_desktop_sqlite.py', 'scripts/test_export_desktop_sqlite.py', 'core/scanner.py', 'docs/desktop-sqlite-transfer.ko.md', 'docs/desktop-go-package.ko.md', '.github/workflows/desktop-go-windows.yml', '.github/workflows/player-release-build.yml', 'LICENSE', 'THIRD_PARTY.md', 'VERSION']
    snapshot = subprocess.check_output(['git', 'archive', '--format=tar', tree, '--', *selectors], cwd=ROOT,
                                       env=dict(os.environ, GIT_NO_REPLACE_OBJECTS='1'))
    output.mkdir(parents=True, exist_ok=False)
    with tempfile.TemporaryDirectory(prefix='.build-', dir=output) as tmp:
        work = Path(tmp); sources = work/'source'; source = sources/'MusicCore'
        source.mkdir(parents=True); unpack_archive(snapshot, source)
        if digest(source/'server-go/internal/metadatalib/taglib.wasm') != WASM_SHA: raise ValueError('Wrong embedded metadata WASM')
        if digest(source/'controller/package-lock.json') != digest(ROOT/'controller/package-lock.json'):
            raise ValueError('Controller installed dependencies do not match source lock')
        bridge_parent = sources/'third-party'; bridge_parent.mkdir()
        unpack_archive(args.bridge_source.read_bytes(), bridge_parent, 'go-taglib-'+BRIDGE)
        bridge = bridge_parent/('go-taglib-'+BRIDGE)
        unpack_archive(args.taglib_source.read_bytes(), bridge_parent, 'taglib-'+TAGLIB)
        tag = bridge_parent/('taglib-'+TAGLIB)
        # GitHub emits an empty gitlink directory; replace only that empty directory.
        if (bridge/'taglib').exists(): (bridge/'taglib').rmdir()
        tag.rename(bridge/'taglib')
        unpack_archive(args.utfcpp_source.read_bytes(), bridge_parent, 'utfcpp-'+UTFCPP)
        if (bridge/'taglib/3rdparty/utfcpp').exists(): (bridge/'taglib/3rdparty/utfcpp').rmdir()
        (bridge_parent/('utfcpp-'+UTFCPP)).rename(bridge/'taglib/3rdparty/utfcpp')
        if digest(bridge/'taglib.wasm') != WASM_SHA: raise ValueError('Bridge source/WASM mismatch')
        goroot = Path(subprocess.check_output([str(go), 'env', 'GOROOT'], env=env, text=True).strip())
        toolsource = sources/'go-toolchain-source'; toolsource.mkdir()
        for name in ('LICENSE','PATENTS','VERSION','README.md'): shutil.copy2(goroot/name, toolsource/name)
        shutil.copytree(goroot/'src', toolsource/'src')
        module = source/'server-go'
        subprocess.run([str(go), 'mod', 'vendor'], cwd=module, env=env, check=True)
        runtime = work/'runtime'; (runtime/'bin').mkdir(parents=True)
        executable = runtime/('bin/music-core-go.exe' if args.target=='windows' else 'bin/music-core-go')
        subprocess.run([str(go), 'build', '-mod=vendor', '-trimpath', '-buildvcs=false', '-o', str(executable), '.'], cwd=module, env=env, check=True)
        with executable.open('rb') as binary:
            header = binary.read(64)
            if args.target=='windows':
                if header[:2]!=b'MZ': raise ValueError('Expected Windows PE')
                binary.seek(int.from_bytes(header[60:64], 'little')); pe=binary.read(6)
                if pe!=b'PE\0\0\x64\x86': raise ValueError('Expected amd64 PE')
            elif header[:4] != b'\x7fELF' or header[18:20] != b'\x3e\x00': raise ValueError('Expected amd64 ELF')
        controller = source/'controller'; link = controller/'node_modules'
        link.symlink_to(ROOT/'controller/node_modules', target_is_directory=True)
        npm = shutil.which('npm') or 'npm'
        try: subprocess.run([npm, 'run', 'build'], cwd=controller, env=env, check=True)
        finally: link.unlink()
        shutil.copytree(controller/'dist', runtime/'controller')
        shutil.rmtree(controller/'dist')
        (runtime/'tools').mkdir()
        shutil.copy2(source/'scripts/export_desktop_sqlite.py', runtime/'tools/export_desktop_sqlite.py')
        shutil.copy2(source/'server-go/schema/bootstrap_c81925a30f62.sql', runtime/'tools/bootstrap_c81925a30f62.sql')
        shutil.copy2(source/'docs/desktop-sqlite-transfer.ko.md', runtime/'tools/README.ko.md')
        shutil.copytree(source/'server-go/licenses', runtime/'licenses/go')
        shutil.copytree(source/'server-go/internal/metadatalib', runtime/'licenses/metadata', ignore=shutil.ignore_patterns('*.go','taglib.wasm'))
        copy_notice(bridge/'taglib', runtime/'licenses/taglib')
        copy_notice(bridge/'taglib/3rdparty/utfcpp', runtime/'licenses/utfcpp')
        # Retain all production dependency notices, including transitive packages.
        deps = json.loads(subprocess.check_output([npm, 'ls', '--omit=dev', '--all', '--long', '--json'], cwd=ROOT/'controller', env=env))
        seen = set()
        def notices(node):
            for name, child in node.get('dependencies', {}).items():
                identity = name+'@'+child['version']
                if identity not in seen:
                    seen.add(identity); copy_notice(Path(child['path']), runtime/'licenses/controller'/identity.replace('/', '__'))
                notices(child)
        notices(deps)
        for name in ('LICENSE','THIRD_PARTY.md'): shutil.copy2(source/name, runtime/name)
        launcher = 'run-core.ps1' if args.target=='windows' else 'run-core.sh'
        for name in (launcher,'config.env.example','README.ko.md'): shutil.copy2(source/('deploy/go-'+args.target)/name, runtime/name)
        if args.target=='linux': (runtime/launcher).chmod(0o755)
        source_name = 'music-core-go-'+tree[:12]+'-source.tar.gz'
        runtime_name = 'music-core-go-'+tree[:12]+'-'+args.target+'-amd64'+('.zip' if args.target=='windows' else '.tar.gz')
        build = dict(**identity, go=version, target=args.target+'/amd64', controller_lock_sha256=digest(source/'controller/package-lock.json'),
                     embedded_wasm_sha256=WASM_SHA, bridge_commit=BRIDGE, taglib_commit=TAGLIB, utfcpp_commit=UTFCPP,
                     source_archive=source_name, external_tools=['PostgreSQL','FFmpeg'], operating_replaced=False, release=False)
        (sources/'BUILD.json').write_text(json.dumps(build, indent=2)+'\n')
        (runtime/'BUILD.json').write_text(json.dumps(build, indent=2)+'\n')
        files = [dict(path=p.relative_to(runtime).as_posix(), bytes=p.stat().st_size, sha256=digest(p)) for p in sorted(runtime.rglob('*')) if p.is_file()]
        (runtime/'MANIFEST.json').write_text(json.dumps(files, indent=2)+'\n')
        archive_tree(sources, output/source_name)
        (archive_zip if args.target=='windows' else archive_tree)(runtime, output/runtime_name)
        sums = ''.join(digest(p)+'  '+p.name+'\n' for p in (output/runtime_name, output/source_name))
        (output/'SHA256SUMS').write_text(sums)
        print(json.dumps(dict(source_tree=tree, runtime_bytes=(output/runtime_name).stat().st_size, source_bytes=(output/source_name).stat().st_size,
                              runtime_files=len(files), controller_notices=len(seen), release=False)))

if __name__ == '__main__': main()
