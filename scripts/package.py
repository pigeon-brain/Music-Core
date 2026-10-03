"""Package only deployable code and built Controller assets, never local state."""
import hashlib
import tarfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
OUTPUT = ROOT / '.local/music-core-update.tar.gz'


def main():
    assert (ROOT / 'controller/dist/index.html').is_file(), 'Build the Controller first'
    paths = [ROOT / name for name in ('alembic.ini', 'requirements.lock', 'pyproject.toml', 'LICENSE', 'README.md')]
    for directory in ('core', 'migrations', 'deploy', 'controller/dist'):
        paths.extend(path for path in (ROOT / directory).rglob('*')
                     if path.is_file() and '__pycache__' not in path.parts and path.suffix != '.pyc')
    assert all(path.is_relative_to(ROOT) and not path.is_symlink() for path in paths)
    OUTPUT.parent.mkdir(exist_ok=True)
    with tarfile.open(OUTPUT, 'w:gz') as archive:
        for path in sorted(paths):
            archive.add(path, arcname=path.relative_to(ROOT).as_posix(), recursive=False)
    print(f'{OUTPUT.name}: {OUTPUT.stat().st_size} bytes; sha256={hashlib.sha256(OUTPUT.read_bytes()).hexdigest()}')


if __name__ == '__main__':
    main()
