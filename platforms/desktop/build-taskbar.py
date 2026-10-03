"""Build the small Windows DWM adapter; fixed public Node-API headers (MIT)."""
from pathlib import Path
import subprocess
import urllib.request

root = Path(__file__).resolve().parent
source = root / 'native' / 'taskbar'
headers = source / 'include'
headers.mkdir(exist_ok=True)
for name in ['node_api.h', 'node_api_types.h', 'js_native_api.h', 'js_native_api_types.h']:
    target = headers / name
    if not target.exists():
        target.write_bytes(urllib.request.urlopen(f'https://raw.githubusercontent.com/nodejs/node/v22.14.0/src/{name}', timeout=30).read())
license_file = headers / 'LICENSE-Node.txt'
if not license_file.exists():
    license_file.write_bytes(urllib.request.urlopen('https://raw.githubusercontent.com/nodejs/node/v22.14.0/LICENSE', timeout=30).read())
installer = Path(r'C:\Program Files (x86)\Microsoft Visual Studio\Installer\vswhere.exe')
vs = subprocess.check_output([str(installer), '-latest', '-products', '*', '-requires', 'Microsoft.VisualStudio.Component.VC.Tools.x86.x64', '-property', 'installationPath'], text=True).strip()
if not vs:
    raise RuntimeError('Visual Studio C++ build tools required')
setup = Path(vs) / 'VC' / 'Auxiliary' / 'Build' / 'vcvars64.bat'
output = root / 'native' / 'taskbar-preview.node'
command = f'"{setup}" >nul && cl /nologo /LD /O2 /MT /EHsc /utf-8 /std:c++17 /I"{headers}" "{source / "preview.cc"}" /link dwmapi.lib gdi32.lib user32.lib /OUT:"{output}"'
subprocess.run('cmd.exe /d /s /c "' + command + '"', cwd=source, check=True)
for name in ['preview.obj', 'preview.lib', 'preview.exp', 'taskbar-preview.lib', 'taskbar-preview.exp']:
    for folder in [source, output.parent]:
        (folder / name).unlink(missing_ok=True)
print(f'Windows taskbar adapter: {output.stat().st_size} bytes')
