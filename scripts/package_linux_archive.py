"""Create a Linux portable archive, preserving executable modes across hosts."""
from pathlib import Path
import argparse, json, tarfile, hashlib

def package(folder: Path) -> Path:
    folder = folder.resolve()
    if folder.name != 'MusicCore-linux-x64':
        raise ValueError('Expected MusicCore-linux-x64 package folder')
    with (folder / 'MusicCore').open('rb') as executable:
        header = executable.read(20)
    if header[:4] != b'\x7fELF' or header[18:20] != b'\x3e\x00':
        raise ValueError('A Linux ELF executable is required')
    version = json.loads((folder / 'resources/app/package.json').read_text(encoding='utf-8'))['version']
    archive = folder.parent / f'MusicCore-{version}-linux-x64.tar.gz'
    temporary = archive.with_suffix(archive.suffix + '.pending')
    executable = {'MusicCore', 'chrome-sandbox', 'chrome_crashpad_handler', 'install.sh'}
    def permissions(info):
        info.uid = info.gid = 0
        info.uname = info.gname = ''
        info.mode = 0o755 if info.isdir() or Path(info.name).name in executable else 0o644
        if info.name.endswith(('/native/core/MusicCoreLocal/MusicCoreLocal', '/native/core/MusicCoreGo/music-core-go')):
            info.mode = 0o755
        return info
    try:
        with tarfile.open(temporary, 'w:gz') as output:
            output.add(folder, arcname=folder.name, filter=permissions)
        temporary.replace(archive)
    finally:
        temporary.unlink(missing_ok=True)
    with archive.open('rb') as stream:
        checksum = hashlib.file_digest(stream, 'sha256').hexdigest()
    archive.with_suffix(archive.suffix + '.sha256').write_text(f'{checksum}  {archive.name}\n', encoding='utf-8')
    return archive

if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('folder', type=Path)
    print(package(parser.parse_args().folder))
