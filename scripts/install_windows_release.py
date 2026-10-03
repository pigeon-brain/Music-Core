"""Install a prepared Windows release, then prune verified obsolete artifacts."""
import ctypes, hashlib, json, os, shutil, subprocess, time, sys, re
from datetime import datetime, timezone
from pathlib import Path
import psutil

root = Path(__file__).resolve().parents[1]
if len(sys.argv) != 2 or not re.fullmatch(r'\d+\.\d+\.\d+', sys.argv[1]):
    raise SystemExit('Usage: python scripts/install_windows_release.py VERSION')
version=sys.argv[1]
installed = (root / 'platforms/desktop/dist/MusicCore-win32-x64').resolve()
release = (root / f'output/release-{version}/MusicCore-win32-x64').resolve()
target = installed
source = release
assert target.is_relative_to(root) and source.is_relative_to(root)
assert target.parent == (root / 'platforms/desktop/dist').resolve() and target.name == 'MusicCore-win32-x64'
assert json.loads((source / 'resources/app/package.json').read_text())['version'] == version
digest = lambda file: hashlib.sha256(file.read_bytes()).hexdigest()
exe = installed / 'MusicCore.exe'
runtime_unchanged = all(digest(installed / name) == digest(release / name) for name in ['version','ffmpeg.dll','resources.pak','v8_context_snapshot.bin'])
profile = Path(os.environ['APPDATA']) / 'music-core-desktop'
connection = profile / 'connections.json'
saved_hash = digest(connection)
stamp = datetime.now(timezone.utc).strftime('%Y%m%dT%H%M%SZ')
staging = target.parent / ('MusicCore.pending-' + stamp)
rollback = target.parent / ('MusicCore.previous-' + stamp)
assert all(p.resolve().parent == target.parent for p in [staging, rollback])
shutil.copytree(source, staging)
roots = []
for p in psutil.process_iter(['exe', 'cmdline']):
    try:
        if p.info['exe'] and Path(p.info['exe']).resolve() == exe and not any(a.startswith('--type=') for a in p.info['cmdline'] or []): roots.append(p)
    except (psutil.Error, OSError): pass
assert len(roots) <= 1, 'Inspect multiple app roots before replacement'
if roots:
    user32 = ctypes.windll.user32
    @ctypes.WINFUNCTYPE(ctypes.c_bool, ctypes.c_void_p, ctypes.c_void_p)
    def close(hwnd, param):
        pid = ctypes.c_ulong()
        user32.GetWindowThreadProcessId(hwnd, ctypes.byref(pid))
        if pid.value == roots[0].pid:
            title = ctypes.create_unicode_buffer(512)
            user32.GetWindowTextW(hwnd, title, len(title))
            if title.value.startswith('Music Core'): user32.PostMessageW(hwnd, 0x10, 0, 0)
        return True
    user32.EnumWindows(close, 0)
    roots[0].wait(15)
target.rename(rollback)
try: staging.rename(target)
except Exception:
    rollback.rename(target)
    raise
startup = subprocess.STARTUPINFO()
startup.dwFlags |= subprocess.STARTF_USESHOWWINDOW
startup.wShowWindow = 0
launched_at = datetime.now(timezone.utc)
process = subprocess.Popen([str(exe), '--background'], cwd=installed, startupinfo=startup)
diagnostic = profile / 'connection-startup.json'
for _ in range(80):
    time.sleep(.5)
    try:
        log = json.loads(diagnostic.read_text('utf-8'))
        recorded_at = datetime.fromisoformat(log.get('time','').replace('Z','+00:00'))
        if (log.get('version') == version and log.get('phase') == 'connected'
                and log.get('pid') == process.pid and recorded_at >= launched_at
                and process.poll() is None): break
    except (OSError, ValueError): pass
else: raise RuntimeError('Installed app connection is not confirmed; rollback preserved at ' + str(rollback))
result = {'installedVersion': version, 'sameExecutablePath': True, 'runtimeUnchanged': runtime_unchanged,
          'connectionFileUnchanged': digest(connection) == saved_hash,
          'phase': log.get('phase'), 'connectionCount': log.get('connections'),
          'backup': str(rollback), 'pid': process.pid}
assert result['connectionFileUnchanged'], 'Inspect unexpected connection-store mutation'
(root / f'output/windows-release-{version}-installed.json').write_text(json.dumps(result, indent=2), 'utf-8')
print(json.dumps(result))

# Only discard rollback and duplicate packages after startup and saved settings
# have been verified. A failed install above retains the recovery copy.
subprocess.run([sys.executable, str(root/'scripts/cleanup_artifacts.py'),
                '--confirmed-version', version, '--prune-identical-current', '--apply'], check=True, cwd=root)
