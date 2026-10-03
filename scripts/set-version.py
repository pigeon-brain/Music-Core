"""Set the coordinated product version, retaining Android's monotonic code."""
import argparse
import json
import re
from pathlib import Path

root = Path(__file__).resolve().parents[1]
parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument('version')
args = parser.parse_args()
if not re.fullmatch(r'\d+\.\d+\.\d+', args.version):
    parser.error('Expected MAJOR.MINOR.PATCH')
current = (root / 'VERSION').read_text().strip()
if tuple(map(int, args.version.split('.'))) <= tuple(map(int, current.split('.'))):
    parser.error('The new version must be greater than VERSION')
desktop = root / 'platforms/desktop'
for name in ('package.json', 'package-lock.json'):
    path = desktop / name
    data = json.loads(path.read_text(encoding='utf-8'))
    data['version'] = args.version
    if name == 'package-lock.json':
        data['packages']['']['version'] = args.version
    path.write_text(json.dumps(data, indent=2, ensure_ascii=False) + '\n', encoding='utf-8')
android = root / 'platforms/android/app/build.gradle.kts'
text = android.read_text(encoding='utf-8')
text, count = re.subn(r'versionCode\s*=\s*(\d+)', lambda m: f'versionCode = {int(m[1]) + 1}', text)
assert count == 1
text, count = re.subn(r'versionName\s*=\s*"[^"\n]+"', f'versionName = "{args.version}-dev"', text)
assert count == 1
android.write_text(text, encoding='utf-8')
(root / 'VERSION').write_text(args.version + '\n', encoding='utf-8')
print(f'Product version: {current} -> {args.version}; rebuild before publishing.')
