"""Check Git's upload candidates; report paths only, never matched secrets."""
import argparse
import json
import re
import subprocess
from pathlib import Path

root = Path(__file__).resolve().parents[1]
parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument('--staged', action='store_true', help='Inspect staged content instead of working files')
args = parser.parse_args()
command = ['git', 'diff', '--cached', '--name-only', '--diff-filter=ACMR', '-z'] if args.staged else ['git', 'ls-files', '--cached', '--others', '--exclude-standard', '-z']
names = sorted(set(subprocess.check_output(command, cwd=root).decode('utf-8').rstrip('\0').split('\0')) - {''})
patterns = {
    'private-key': re.compile(rb'-----BEGIN (?:RSA |EC |OPENSSH )?PRIVATE KEY-----'),
    'github-token': re.compile(rb'(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{35,})'),
    'cloud-key': re.compile(rb'AKIA[A-Z0-9]{16}'),
}
problems = []
for name in names:
    path = root / name
    assert path.resolve().is_relative_to(root)
    if args.staged:
        data = subprocess.check_output(['git', 'show', ':' + name], cwd=root)
    elif path.is_file():
        data = path.read_bytes()
    else:
        continue
    if path.name in ('.env', 'connections.json', 'core.env') or path.suffix.lower() in ('.db', '.sqlite', '.sqlite3', '.dump', '.pem', '.key', '.pfx', '.p12', '.keystore', '.jks'):
        problems.append({'path': name, 'kind': 'private-state'})
    if len(data) > 50 * 1024 * 1024:
        problems.append({'path': name, 'kind': 'large-artifact'})
    for kind, pattern in patterns.items():
        if pattern.search(data):
            problems.append({'path': name, 'kind': kind})
print(json.dumps({'checkedFiles': len(names), 'problems': problems}, ensure_ascii=False))
raise SystemExit(bool(problems))
