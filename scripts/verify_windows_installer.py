"""Exercise NSIS install/update with an isolated profile on the Windows CI runner."""
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time

installer,packaged,report=map(Path,sys.argv[1:4])
assert sys.platform=='win32' and installer.is_file() and packaged.is_dir()
with tempfile.TemporaryDirectory(prefix='musiccore-installer-ci-') as temporary:
    root=Path(temporary);target=root/'application';roaming=root/'Roaming';profile=roaming/'music-core-desktop';profile.mkdir(parents=True)
    saved=b'{"version":1,"items":[],"activeId":null,"installer_preservation_probe":"synthetic"}\n'
    settings=profile/'connections.json';settings.write_bytes(saved)
    music=profile/'direct-media'/'synthetic-scope'/'synthetic.audio';music.parent.mkdir(parents=True);music.write_bytes(b'synthetic saved music')
    env=os.environ.copy();env['APPDATA']=str(roaming);env['LOCALAPPDATA']=str(root/'Local')
    def close():
        # Restrict cleanup to processes whose executable is this exact CI target.
        code="$target='"+str(target/'MusicCore.exe').replace("'","''")+"'; Get-CimInstance Win32_Process | Where-Object { $_.ExecutablePath -eq $target } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }"
        subprocess.run(['powershell','-NoProfile','-Command',code],capture_output=True,check=True)
    def install(updated):
        args=[str(installer),'/S']+(['--updated'] if updated else [])+['/D='+str(target)]
        result=subprocess.run(args,env=env,capture_output=True,timeout=180)
        assert result.returncode==0,'NSIS installation failed'
        for _ in range(40):
            if (target/'MusicCore.exe').is_file():break
            time.sleep(.25)
        close()
        assert settings.read_bytes()==saved and music.read_bytes()==b'synthetic saved music'
        for relative in ['resources/app/main.cjs','resources/app/player-updater.cjs','resources/app/controller/index.html','resources/app/native/core/MusicCoreGo/music-core-go.exe']:
            assert hashlib.sha256((target/relative).read_bytes()).digest()==hashlib.sha256((packaged/relative).read_bytes()).digest(),relative
    try:
        install(False)
        (target/'resources/app/player-updater.cjs').write_bytes(b'synthetic old application file')
        install(True)
        report.write_text(json.dumps(dict(first_install=True,updated_install=True,settings_preserved=True,saved_music_preserved=True,packaged_files_restored=True,user_machine_installed=False),indent=2)+'\n')
    finally:close()
