"""Package only a tested Electron+Go candidate; user data is never an input."""
import argparse
import hashlib
import json
from pathlib import Path
import shutil
import zipfile


def digest(path):
    with path.open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--package-directory', type=Path, required=True)
    parser.add_argument('--go-source-archive', type=Path, required=True)
    parser.add_argument('--report', type=Path, required=True)
    parser.add_argument('--output-dir', type=Path, required=True)
    args = parser.parse_args()
    package = args.package_directory.resolve(strict=True)
    source = args.go_source_archive.resolve(strict=True)
    report = json.loads(args.report.read_text(encoding='utf8'))
    assert report['packaged'] and report['go_bundled'] and report['normal_shutdown_restart_verified']
    assert report['configuration_bytes_preserved'] and report['sqlite_bytes_preserved'] and report['core_key_preserved']
    assert report['user_installation_updated'] is False
    app = package / 'resources/app'
    core = app / 'native/core/MusicCoreGo'
    build = json.loads((core / 'BUILD.json').read_text(encoding='utf8'))
    tree = build['source_tree']
    assert len(tree) == 40 and all(c in '0123456789abcdef' for c in tree) and build['target'] == 'windows/amd64'
    assert source.name == 'music-core-go-' + tree[:12] + '-source.tar.gz'
    assert json.loads((app / 'core-runtime.json').read_text())['runtime'] == 'go'
    assert not (app / 'native/core/MusicCoreLocal').exists() and not (core / 'controller').exists()
    for required in ['MusicCore.exe', 'resources/app/main.cjs', 'resources/app/native/taskbar-preview.node', 'resources/app/native/OutputProbe.exe', 'resources/app/controller/index.html', 'resources/app/controller/connect.html', 'resources/app/native/core/MusicCoreGo/music-core-go.exe']:
        assert (package / required).is_file()
    forbidden = {'core.key', 'connections.json', 'connections.json.backup', 'library.db', 'postgres-import.json', '.env', 'session.json'}
    files = []
    for path in sorted(package.rglob('*')):
        assert not path.is_symlink()
        if not path.is_file():
            continue
        assert path.name not in forbidden and path.suffix.lower() not in {'.db', '.sqlite', '.sqlite3', '.pem', '.pfx', '.p12', '.key'}
        files.append(path)
    assert not (package / 'MANIFEST.json').exists()
    manifest = [dict(path=p.relative_to(package).as_posix(), bytes=p.stat().st_size, sha256=digest(p)) for p in files]
    output = args.output_dir.absolute()
    output.mkdir(parents=True, exist_ok=False)
    name = 'music-core-desktop-go-' + tree[:12] + '-windows-x64.zip'
    archive = output / name
    try:
        with zipfile.ZipFile(archive, 'x', zipfile.ZIP_DEFLATED, compresslevel=6) as zip:
            for path in files:
                zip.write(path, path.relative_to(package).as_posix())
            zip.writestr('MANIFEST.json', json.dumps(manifest, ensure_ascii=False, indent=2) + '\n')
        with zipfile.ZipFile(archive) as zip:
            for entry in manifest:
                raw = zip.read(entry['path'])
                assert len(raw) == entry['bytes'] and hashlib.sha256(raw).hexdigest() == entry['sha256']
        shutil.copy2(source, output / source.name)
        shutil.copy2(args.report, output / 'native-verification.json')
        sums = '\n'.join(digest(p) + '  ' + p.name for p in [archive, output / source.name, output / 'native-verification.json']) + '\n'
        (output / 'SHA256SUMS').write_text(sums, encoding='utf8')
        proof = dict(source_tree=tree, runtime_files=len(manifest), archive=name, archive_sha256=digest(archive), archive_bytes=archive.stat().st_size,
                     installed_bytes=sum(p.stat().st_size for p in files), source_archive=source.name, source_sha256=digest(output / source.name), user_installation_updated=False, release=False)
        (output / 'BUILD.json').write_text(json.dumps(proof, indent=2) + '\n', encoding='utf8')
        print(json.dumps(proof))
    except Exception:
        shutil.rmtree(output)  # This invocation created this new output folder.
        raise


if __name__ == '__main__':
    main()
