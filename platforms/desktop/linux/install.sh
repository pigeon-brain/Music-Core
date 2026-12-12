#!/bin/sh
set -eu
app_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)
test -x "$app_dir/MusicCore"
# Register this extracted folder. Application data stays in the user's profile.
python3 - "$app_dir" <<'PY'
import os, pathlib, tempfile, sys
folder = pathlib.Path(sys.argv[1]).resolve()
data = pathlib.Path(os.environ.get('XDG_DATA_HOME') or pathlib.Path.home() / '.local/share')
if not data.is_absolute():
    raise SystemExit('XDG_DATA_HOME must be an absolute path')
applications = data / 'applications'
applications.mkdir(parents=True, exist_ok=True)
def quoted(value):
    if any(ord(c) < 32 for c in str(value)):
        raise SystemExit('The application path contains unsupported control characters')
    text = str(value).replace('%', '%%')
    for c in ('\\', '"', '`', '$'):
        text = text.replace(c, '\\' + c)
    # Desktop Entry string decoding happens before Exec argument decoding.
    return '"' + text.replace('\\', '\\\\') + '"'
def entry(value):
    return str(value).replace('\\', '\\\\').replace('\n', '\\n').replace('\r', '\\r')
content = '\n'.join([
    '[Desktop Entry]', 'Type=Application', 'Name=Music Core',
    'Comment=Music player for local files, Music Core and OpenSubsonic',
    # Launchers may look up the first word before expanding literal %%.
    # Keep the shell program constant and pass the application path as data.
    'Exec=/bin/sh -c ' + quoted('exec "$@"') + ' music-core ' + quoted(folder / 'MusicCore'),
    'TryExec=' + entry(folder / 'MusicCore'), 'Icon=' + entry(folder / 'music-core.svg'),
    'Terminal=false', 'Categories=AudioVideo;Audio;Player;',
    'StartupWMClass=org.musiccore.desktop', 'StartupNotify=true', '',
])
target = applications / 'org.musiccore.desktop.desktop'
with tempfile.NamedTemporaryFile('w', encoding='utf-8', dir=applications, delete=False) as stream:
    stream.write(content)
    temp = pathlib.Path(stream.name)
try:
    temp.chmod(0o644)
    temp.replace(target)
finally:
    temp.unlink(missing_ok=True)
print('Registered:', target)
print('Keep the extracted application folder at:', folder)
PY
if command -v update-desktop-database >/dev/null 2>&1; then
    update-desktop-database "${XDG_DATA_HOME:-$HOME/.local/share}/applications"
fi
