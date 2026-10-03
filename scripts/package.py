"""Package only deployable code and built Controller assets, never local state."""
import hashlib
import subprocess
import tarfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
OUTPUT = ROOT / '.local/music-core-update.tar.gz'


def main():
    assert (ROOT / 'controller/dist/index.html').is_file(), 'Build the Controller first'
    tracked = subprocess.check_output(['git', 'ls-files', '-z'], cwd=ROOT).decode('utf-8').split('\0')
    files = {'VERSION', 'alembic.ini', 'requirements.lock', 'pyproject.toml', 'LICENSE', 'README.md', 'THIRD_PARTY.md'}
    paths = [ROOT / name for name in tracked
             if name in files or name.startswith(('core/', 'migrations/', 'deploy/'))]
    paths.extend(path for path in (ROOT / 'controller/dist').rglob('*') if path.is_file())
    assert all(path.is_relative_to(ROOT) and not path.is_symlink() for path in paths)
    OUTPUT.parent.mkdir(exist_ok=True)
    with tarfile.open(OUTPUT, 'w:gz') as archive:
        for path in sorted(paths):
            archive.add(path, arcname=path.relative_to(ROOT).as_posix(), recursive=False)
    print(f'{OUTPUT.name}: {OUTPUT.stat().st_size} bytes; sha256={hashlib.sha256(OUTPUT.read_bytes()).hexdigest()}')


if __name__ == '__main__':
    main()
