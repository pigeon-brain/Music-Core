"""Run with the Core virtualenv after building the common Controller."""
from pathlib import Path
import subprocess, sys, shutil
root=Path(__file__).resolve().parents[2]
snapshot=root/'.local/local-core-controller'
assert snapshot.resolve().parent == (root/'.local').resolve()
if snapshot.exists(): shutil.rmtree(snapshot)
shutil.copytree(root/'controller/dist', snapshot)
try:
    subprocess.run([sys.executable,'-m','PyInstaller','--noconfirm','--clean','--name','MusicCoreLocal',
    '--distpath',str(root/'platforms/desktop/native/core'),
    '--workpath',str(root/'.local/pyinstaller-work'),
    '--specpath',str(root/'.local'),
    '--paths',str(root),
    '--add-data',str(snapshot)+':controller/dist',
    '--collect-submodules','core','--collect-submodules','mutagen',
    '--hidden-import','sqlalchemy.dialects.sqlite','--hidden-import','uvicorn.logging',
    '--hidden-import','uvicorn.loops.auto','--hidden-import','uvicorn.protocols.http.auto',
    '--hidden-import','uvicorn.lifespan.on',
    str(root/'platforms/desktop/local_core.py')],check=True,cwd=root)
finally:
    shutil.rmtree(snapshot)

# Carry runtime and build-tool license texts without copying environment settings.
import importlib.metadata, shutil
notices=root/'platforms/desktop/native/core/MusicCoreLocal/licenses'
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
for name in ('LICENSE.txt', 'LICENSE_PYTHON.txt'):
    license=Path(sys.base_prefix)/name
    if license.exists():
        shutil.copy2(license,notices/'Python-LICENSE.txt')
        break
