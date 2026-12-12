"""Remove only CI duplicates whose exact source is preserved in a verified release.

Never delete releases, tags, source, logs or artifacts from unpublished builds.
All release/manifest/artifact checks finish before the first deletion.
"""
import hashlib
import json
from pathlib import Path
import re
import subprocess
import sys
import tempfile

REPOSITORY = 'pigeon-brain/Music-Core'
NAMES = {'musiccore-desktop-go-candidate', 'musiccore-linux-core-player-candidate', 'musiccore-android-unsigned-candidate'}

def api(endpoint, *, output=None, delete=False):
    command = ['gh', 'api', '/repos/'+REPOSITORY+endpoint]
    if delete:
        assert re.fullmatch(r'/actions/artifacts/[0-9]+', endpoint)
        command += ['--method', 'DELETE']
    if output:
        command += ['-H', 'Accept: application/octet-stream']
        with output.open('xb') as stream:
            result = subprocess.run(command, stdout=stream, stderr=subprocess.PIPE)
    else:
        result = subprocess.run(command, capture_output=True)
    if result.returncode:
        raise RuntimeError('GitHub artifact maintenance failed: '+endpoint)
    return None if output or delete else json.loads(result.stdout)

def candidates(version, folder):
    assert re.fullmatch(r'0\.[0-9]+\.[0-9]+', version)
    spec = json.loads(Path('.github/releases', version+'.json').read_text())
    assert spec['version'] == version and spec['publish'] is True
    release = api('/releases/tags/v'+version)
    assert release['draft'] is False and release['tag_name'] == 'v'+version
    ref = api('/git/ref/tags/v'+version)['object']
    for _ in range(3):
        if ref['type'] == 'commit':
            break
        assert ref['type'] == 'tag'
        ref = api('/git/tags/'+ref['sha'])['object']
    assert ref['type'] == 'commit' and ref['sha'] == spec['source_commit']
    assets = {a['name']: a for a in release['assets']}
    # Older stable releases have an additional standalone checksum list.
    assert len(assets) == len(release['assets']) == 12 + int('SHA256SUMS' in assets)
    required = {'manifest.json', 'player-update.json', 'player-update.sig',
                f'MusicCore-{version}-dev.apk', f'MusicCore-{version}-Setup-x64.exe', f'MusicCore-{version}-x64.AppImage'}
    assert required <= assets.keys()
    for row in assets.values():
        assert row['state'] == 'uploaded' and row['size'] > 0
        assert re.fullmatch(r'sha256:[a-f0-9]{64}', row['digest'])
    target = folder/(version+'-manifest.json')
    api('/releases/assets/'+str(assets['manifest.json']['id']), output=target)
    assert hashlib.sha256(target.read_bytes()).hexdigest() == assets['manifest.json']['digest'].removeprefix('sha256:')
    manifest = json.loads(target.read_text())
    assert manifest['version'] == version and manifest['source_commit'] == spec['source_commit'] and manifest['source_tree'] == spec['source_tree']
    assert {r['name'] for r in manifest['files']} == assets.keys()-{'manifest.json', 'SHA256SUMS'}
    for row in manifest['files']:
        asset = assets[row['name']]
        assert asset['size'] == row['bytes'] and asset['digest'] == 'sha256:'+row['sha256']
    found = {}
    for platform in ['windows', 'linux']:
        pinned = spec[platform]
        run = api('/actions/runs/'+str(pinned['run']))
        assert run['head_sha'] == spec['source_commit'] and run['conclusion'] == 'success'
        rows = api('/actions/runs/'+str(pinned['run'])+'/artifacts?per_page=100')
        assert rows['total_count'] <= 100
        for row in rows['artifacts']:
            if row['name'] not in NAMES:
                continue
            assert row['workflow_run']['head_sha'] == spec['source_commit'] and row['workflow_run']['id'] == pinned['run']
            if row['id'] == pinned['id']:
                assert row['digest'] == 'sha256:'+pinned['sha256']
            found[row['id']] = dict(id=row['id'], version=version, name=row['name'], bytes=row['size_in_bytes'])
    return list(found.values())

def main():
    if not __debug__:
        raise SystemExit('Artifact verification requires Python assertions to be enabled.')
    request = json.loads(Path(sys.argv[1]).read_text())
    versions = request.get('versions', [request.get('version')])
    assert versions and len(versions) <= 10 and len(set(versions)) == len(versions)
    with tempfile.TemporaryDirectory(prefix='musiccore-published-artifacts-') as folder:
        rows = [row for version in versions for row in candidates(version, Path(folder))]
        if request.get('superseded_by_version'):
            rows += superseded(request['superseded_by_version'], Path(folder))
    rows = list({r['id']:r for r in rows}.values())
    print(json.dumps(dict(phase='verified',artifacts=rows,bytes=sum(r['bytes'] for r in rows))))
    if '--apply' in sys.argv[2:]:
        for row in rows:
            api('/actions/artifacts/'+str(row['id']), delete=True)
        print(json.dumps(dict(phase='removed',artifacts=len(rows),bytes=sum(r['bytes'] for r in rows),releases_preserved=True)))

def superseded(version, folder):
    # Failed or abandoned main candidates may precede the released commit.
    # Their source/logs remain; only recognized build archives are redundant.
    coverage = folder/'superseded'
    coverage.mkdir()
    candidates(version, coverage)
    spec = json.loads(Path('.github/releases', version+'.json').read_text())
    release = api('/releases/tags/v'+version)
    ancestry, rows = {}, []
    for page in range(1,11):
        inventory = api(f'/actions/artifacts?per_page=100&page={page}')
        for row in inventory['artifacts']:
            run = row.get('workflow_run', {})
            if row['name'] not in NAMES or run.get('head_branch') != 'main' or row['created_at'] > release['published_at']:
                continue
            source = run['head_sha']
            if source not in ancestry:
                ancestry[source] = source == spec['source_commit'] or api('/compare/'+source+'...'+spec['source_commit'])['status'] == 'ahead'
            if not ancestry[source]:
                continue
            status = api('/actions/runs/'+str(run['id']))
            if status['head_sha'] != source or status['status'] != 'completed':
                continue
            rows.append(dict(id=row['id'],version=version,name=row['name'],bytes=row['size_in_bytes'],superseded_main_candidate=True))
        if len(inventory['artifacts']) < 100:
            return rows
    raise RuntimeError('Artifact inventory exceeded the bounded maintenance scope')

if __name__ == '__main__':
    main()
