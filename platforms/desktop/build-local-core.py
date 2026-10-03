"""Run with the Core virtualenv after building the common Controller."""
from pathlib import Path
import argparse, subprocess, sys, shutil, sysconfig
root=Path(__file__).resolve().parents[2]
parser=argparse.ArgumentParser(description=__doc__)
parser.add_argument('--dist-dir',type=Path,default=root/'platforms/desktop/native/core')
parser.add_argument('--work-dir',type=Path,default=root/'.local/pyinstaller-work')
parser.add_argument('--spec-dir',type=Path,default=root/'.local')
parser.add_argument('--snapshot-dir',type=Path)
args=parser.parse_args()
dist=args.dist_dir.resolve();work=args.work_dir.resolve();spec=args.spec_dir.resolve()
snapshot=(args.snapshot_dir or root/'.local/local-core-controller').resolve()
local=(root/'.local').resolve()
if snapshot == local or not snapshot.is_relative_to(local):
    parser.error('--snapshot-dir must be a child directory of the project .local directory')
if snapshot.exists():
    if args.snapshot_dir:
        parser.error('--snapshot-dir already exists; select a fresh staging directory')
    shutil.rmtree(snapshot)
snapshot.parent.mkdir(parents=True,exist_ok=True)
shutil.copytree(root/'controller/dist', snapshot)
try:
    subprocess.run([sys.executable,'-m','PyInstaller','--noconfirm','--clean','--name','MusicCoreLocal',
    '--distpath',str(dist),
    '--workpath',str(work),
    '--specpath',str(spec),
    '--paths',str(root),
    '--add-data',str(snapshot)+':controller/dist',
    '--collect-submodules','core','--collect-submodules','mutagen',
    # Core uses importlib.metadata, never the setuptools build/runtime shim.
    # Collecting setuptools adds a runtime hook that eagerly imports its tools.
    '--exclude-module','setuptools','--exclude-module','_distutils_hack',
    '--hidden-import','sqlalchemy.dialects.sqlite','--hidden-import','uvicorn.logging',
    '--hidden-import','uvicorn.loops.auto','--hidden-import','uvicorn.protocols.http.auto',
    '--hidden-import','uvicorn.lifespan.on',
    str(root/'platforms/desktop/local_core.py')],check=True,cwd=root)
finally:
    shutil.rmtree(snapshot)

# Carry runtime and build-tool license texts without copying environment settings.
import importlib.metadata, shutil
notices=dist/'MusicCoreLocal/licenses'
notices.mkdir(exist_ok=True)
for distribution in importlib.metadata.distributions():
    for item in distribution.files or []:
        if not any('.dist-info' in part for part in item.parts):continue
        if not any(word in item.name.upper() for word in ('LICENSE','COPYING','NOTICE')):continue
        source=Path(distribution.locate_file(item))
        if source.is_file():
            destination=notices/distribution.metadata['Name']/Path(*item.parts[1:])
            destination.parent.mkdir(parents=True,exist_ok=True)
            shutil.copy2(source,destination)
for license in (Path(sys.base_prefix)/'LICENSE.txt', Path(sys.base_prefix)/'LICENSE_PYTHON.txt',
                Path(sysconfig.get_path('stdlib'))/'LICENSE.txt'):
    if license.exists():
        shutil.copy2(license,notices/'Python-LICENSE.txt')
        break
