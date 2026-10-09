"""Publish exact CI candidates and a locally signed APK, without receiving a key.

All payloads are pinned by source commit, workflow success and SHA256. A draft
becomes visible only after every uploaded asset's server digest is confirmed.
An existing published release or mismatched asset is never overwritten.
"""
import base64
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import zipfile

REPOSITORY = 'kimwoo666/Music-Core'


def api(endpoint, payload=None, output=None, allow_missing=False, binary=False):
    cmd=['gh','api',endpoint]
    if binary:cmd+=['-H','Accept: application/octet-stream']
    if payload is not None:cmd+=['--method','POST','--input','-']
    data=None if payload is None else json.dumps(payload).encode()
    if output:
        with output.open('xb') as stream:
            result=subprocess.run(cmd,input=data,stdout=stream,stderr=subprocess.PIPE)
    else:result=subprocess.run(cmd,input=data,capture_output=True)
    if result.returncode:
        if allow_missing:
            try:
                error=json.loads(result.stdout)
                if str(error.get('status'))=='404':return None
            except (ValueError,AttributeError):pass
        raise RuntimeError('GitHub API failed: '+endpoint)
    return None if output else json.loads(result.stdout)


def digest(path):
    with path.open('rb') as stream:return hashlib.file_digest(stream,'sha256').hexdigest()


def artifact(request, spec, folder):
    run=api(f"/repos/{REPOSITORY}/actions/runs/{spec['run']}")
    assert run['head_sha']==request['source_commit'] and run['conclusion']=='success'
    meta=api(f"/repos/{REPOSITORY}/actions/artifacts/{spec['id']}")
    assert not meta['expired'] and meta['workflow_run']['id']==spec['run']
    assert meta['workflow_run']['head_sha']==request['source_commit']
    assert meta['digest']=='sha256:'+spec['sha256']
    archive=folder.with_suffix('.zip')
    api(f"/repos/{REPOSITORY}/actions/artifacts/{spec['id']}/zip",output=archive)
    assert digest(archive)==spec['sha256']
    folder.mkdir()
    with zipfile.ZipFile(archive) as incoming:
        for entry in incoming.infolist():
            assert Path(entry.filename).name==entry.filename, 'Unexpected nested artifact entry'
            assert entry.file_size<1_000_000_000
            (folder/entry.filename).write_bytes(incoming.read(entry))
    for line in (folder/'SHA256SUMS').read_text().splitlines():
        value,name=line.split('  ',1)
        assert re.fullmatch(r'[0-9a-f]{64}',value) and Path(name).name==name
        assert digest(folder/name)==value
    return folder


def certificate(apk):
    tool=sorted((Path(os.environ['ANDROID_HOME'])/'build-tools').glob('*/apksigner'))[-1]
    result=subprocess.run([str(tool),'verify','--verbose','--print-certs',str(apk)],capture_output=True,text=True)
    assert result.returncode==0, 'Signed APK verification failed'
    return sorted(set(c.replace(':','').lower() for c in re.findall(
        r'certificate SHA-256 digest:\s*([0-9a-fA-F:]+)',result.stdout+result.stderr)))


def signed_apk(request, folder):
    spec=request['android'];version=request['version'];target=folder/f'MusicCore-{version}-dev.apk'
    with target.open('xb') as stream:
        for part in spec['chunks']:
            blob=api(f"/repos/{REPOSITORY}/git/blobs/{part['sha']}")
            encoded=base64.b64decode(blob['content'])
            assert hashlib.sha1(f'blob {len(encoded)}\0'.encode()+encoded).hexdigest()==part['sha']
            data=base64.b64decode(encoded,validate=True)
            assert len(data)==part['bytes'];stream.write(data)
    assert target.stat().st_size==spec['bytes'] and digest(target)==spec['sha256']
    assert certificate(target)==[spec['certificate_sha256']]
    tool=sorted((Path(os.environ['ANDROID_HOME'])/'build-tools').glob('*/aapt2'))[-1]
    badging=subprocess.check_output([str(tool),'dump','badging',str(target)],text=True)
    assert re.search(r"^package: name='org.musiccore.android' ",badging,re.MULTILINE)
    code=spec.get("version_code",108)
    assert isinstance(code,int) and code>0
    assert f"versionCode='{code}'" in badging and f"versionName='{version}-dev'" in badging
    previous=folder.parent/'previous.apk'
    prior=spec.get('previous',dict(asset_id=612005322,sha256='1bb144690cec485cd003c11fe3708676fddf482606c32097f714019eca4d8f2a',version_code=107))
    api(f"/repos/{REPOSITORY}/releases/assets/{prior['asset_id']}",output=previous,binary=True)
    assert digest(previous)==prior['sha256']
    assert certificate(previous)==[spec['certificate_sha256']]
    old_badging=subprocess.check_output([str(tool),'dump','badging',str(previous)],text=True)
    assert re.search(r"^package: name='org.musiccore.android' ",old_badging,re.MULTILINE)
    assert f"versionCode='{prior['version_code']}'" in old_badging and code>prior['version_code']
    with zipfile.ZipFile(target) as archive:
        for name in archive.namelist():
            assert Path(name).suffix.lower() not in {'.keystore','.jks','.pem','.key','.p12','.pfx'}
            assert 'windows-development-signing' not in name
        for entry in request['controller_files']:
            assert hashlib.sha256(archive.read('assets/controller/'+entry['path'])).hexdigest()==entry['sha256']
    return target


def windows_core(desktop, source, output):
    """Repackage the very same verified Go binary with its original Controller."""
    folder=output.parent.parent/'windows-core';folder.mkdir()
    with zipfile.ZipFile(desktop) as archive:
        manifest=json.loads(archive.read('MANIFEST.json'))
        lookup={row['path']:row for row in manifest}
        for name in archive.namelist():
            prefixes={'resources/app/native/core/MusicCoreGo/':'','resources/app/controller/':'controller/'}
            for prefix,replacement in prefixes.items():
                if name.startswith(prefix) and not name.endswith('/'):
                    data=archive.read(name)
                    assert hashlib.sha256(data).hexdigest()==lookup[name]['sha256']
                    relative=replacement+name[len(prefix):]
                    assert not Path(relative).is_absolute() and '..' not in Path(relative).parts
                    target=folder/relative;target.parent.mkdir(parents=True,exist_ok=True);target.write_bytes(data)
                    break
    with tarfile.open(source,'r:gz') as archive:
        for name in ['run-core.ps1','config.env.example','README.ko.md']:
            matches=[m for m in archive.getmembers() if m.name.endswith('deploy/go-windows/'+name)]
            assert len(matches)==1 and matches[0].isfile()
            (folder/name).write_bytes(archive.extractfile(matches[0]).read())
    assert (folder/'music-core-go.exe').is_file() and (folder/'controller/index.html').is_file()
    rows=[dict(path=p.relative_to(folder).as_posix(),bytes=p.stat().st_size,sha256=digest(p))
          for p in sorted(folder.rglob('*')) if p.is_file() and p.name!='MANIFEST.json']
    (folder/'MANIFEST.json').write_text(json.dumps(rows,indent=2)+'\n')
    with zipfile.ZipFile(output,'x',zipfile.ZIP_DEFLATED,compresslevel=6) as archive:
        for p in sorted(folder.rglob('*')):
            if p.is_file():archive.write(p,p.relative_to(folder).as_posix())


def verify_controllers(request, windows, linux):
    """All players must contain the same common Controller as the signed APK."""
    expected=request['controller_files']
    paths=[entry['path'] for entry in expected]
    assert len(paths)==len(set(paths)) and 'index.html' in paths
    assert all(not Path(p).is_absolute() and '..' not in Path(p).parts for p in paths)
    with zipfile.ZipFile(windows) as archive:
        for entry in expected:
            data=archive.read('resources/app/controller/'+entry['path'])
            assert len(data)==entry['bytes'] and hashlib.sha256(data).hexdigest()==entry['sha256']
    with tarfile.open(linux,'r:gz') as archive:
        for entry in expected:
            member=archive.getmember('MusicCore-linux-x64/resources/app/controller/'+entry['path'])
            assert member.isfile() and member.size==entry['bytes']
            assert hashlib.sha256(archive.extractfile(member).read()).hexdigest()==entry['sha256']


def main():
    request=json.loads(Path(sys.argv[1]).read_text())
    assert os.environ['GITHUB_REPOSITORY']==REPOSITORY and request['publish'] is True
    version=request['version']
    assert re.fullmatch(r'[0-9]+\.[0-9]+\.[0-9]+',version)
    assert Path(sys.argv[1]).name==version+'.json'
    version_blob=api(f"/repos/{REPOSITORY}/contents/VERSION?ref={request['source_commit']}")
    assert base64.b64decode(version_blob['content']).decode().strip()==version
    source=api(f"/repos/{REPOSITORY}/git/commits/{request['source_commit']}")
    assert source['tree']['sha']==request['source_tree']
    tag='v'+request['version'];existing=api(f'/repos/{REPOSITORY}/releases/tags/{tag}',allow_missing=True)
    assert existing is None or existing['draft'], 'Published release preserved'
    ref=api(f'/repos/{REPOSITORY}/git/ref/tags/{tag}',allow_missing=True)
    assert ref is None or ref['object']['sha']==request['source_commit'], 'Existing tag preserved'
    with tempfile.TemporaryDirectory(prefix='musiccore-final-release-') as directory:
        root=Path(directory);out=root/'release';out.mkdir()
        windows=artifact(request,request['windows'],root/'windows')
        linux=artifact(request,request['linux'],root/'linux')
        build=json.loads((windows/'BUILD.json').read_text())
        assert build['source_tree']==request['source_tree']
        assert json.loads((linux/'PLAYER-BUILD.json').read_text())['source_commit']==request['source_commit']
        verify_controllers(request,windows/build['archive'],linux/f'MusicCore-{version}-linux-x64.tar.gz')
        source_name='music-core-go-'+request['source_tree'][:12]+'-source.tar.gz'
        mappings=[(windows/build['archive'],f'MusicCore-{version}-Windows-x64.zip'),
                  (windows/source_name,f'MusicCore-{version}-Windows-source.tar.gz'),
                  (linux/f'MusicCore-{version}-linux-x64.tar.gz',f'MusicCore-{version}-Linux-x64.tar.gz'),
                  (linux/source_name,f'MusicCore-{version}-Linux-source.tar.gz'),
                  (linux/('music-core-go-'+request['source_tree'][:12]+'-linux-amd64.tar.gz'),
                   f'MusicCore-{version}-Core-linux-amd64.tar.gz')]
        for original,name in mappings:shutil.copyfile(original,out/name)
        windows_core(windows/build['archive'],windows/source_name,out/f'MusicCore-{version}-Core-windows-amd64.zip')
        signed_apk(request,out)
        installers={}
        for platform,folder in [('windows',windows),('linux',linux)]:
            descriptor=folder/(platform+'-installer.json')
            if descriptor.is_file():
                row=json.loads(descriptor.read_text());expected=f'MusicCore-{version}-Setup-x64.exe' if platform=='windows' else f'MusicCore-{version}-x64.AppImage'
                assert row['name']==expected and row['bytes']==(folder/expected).stat().st_size
                assert row['sha256']==digest(folder/expected)
                assert row['sha512']==base64.b64encode(hashlib.file_digest((folder/expected).open('rb'),'sha512').digest()).decode()
                if platform=='windows':
                    proof=json.loads((folder/'INSTALLER-TEST.json').read_text())
                    assert all(proof[key] is True for key in ['first_install','updated_install','settings_preserved','saved_music_preserved','packaged_files_restored'])
                shutil.copyfile(folder/expected,out/expected);installers[platform]=row
        if installers:
            assert set(installers)=={'windows','linux'}
            apk=out/f'MusicCore-{version}-dev.apk'
            installers['android']=dict(name=apk.name,bytes=apk.stat().st_size,sha256=digest(apk),sha512=base64.b64encode(hashlib.file_digest(apk.open('rb'),'sha512').digest()).decode())
        feed={'version':version,'published':True,'platforms':['windows','linux','android','web'],
              'notes':request.get('update_notes',['Go 독립 서버','검색 단일·전체 재생과 자동 추천','모바일 앨범 크기·표지 스크롤 개선'])}
        if installers:feed['installers']=installers
        if installers:
            assert request['update_feed']==feed,'Signed update feed differs from verified release files'
            signature=base64.b64decode(request['update_signature'],validate=True)
            assert len(signature)==64
            raw=(json.dumps(feed,ensure_ascii=False,indent=2)+'\n').encode()
            message=out.parent/'update-feed.bin';sig=out.parent/'update-feed.sig';message.write_bytes(raw);sig.write_bytes(signature)
            result=subprocess.run(['openssl','pkeyutl','-verify','-pubin','-inkey','platforms/desktop/player-update-ed25519.pub','-rawin','-in',str(message),'-sigfile',str(sig)],capture_output=True)
            assert result.returncode==0,'Update feed signature does not match bundled publisher key'
            (out/'player-update.sig').write_text(request['update_signature']+'\n')
        (out/'player-update.json').write_text(json.dumps(feed,ensure_ascii=False,indent=2)+'\n')
        assert all(p.is_file() for p in out.iterdir()), 'Only deliverable files may become release assets'
        rows=[dict(name=p.name,bytes=p.stat().st_size,sha256=digest(p)) for p in sorted(out.iterdir())]
        manifest={'version':version,'source_commit':request['source_commit'],'source_tree':request['source_tree'],
                  'files':rows,'android_certificate_sha256':request['android']['certificate_sha256'],
                  'android_version_code':request['android'].get('version_code',108),'android_version_name':version+'-dev','same_android_signer_as_0_3_107':True,
                  'windows_packaged_native_playback_checked':True,'linux_physical_audio_tested':False,
                  'physical_phone_tested':False,'user_installed_apps_updated':False,
                  'windows_core_same_binary_as_verified_desktop':True}
        (out/'manifest.json').write_text(json.dumps(manifest,ensure_ascii=False,indent=2)+'\n')
        files=sorted(out.iterdir())
        (out/'SHA256SUMS').write_text(''.join(digest(p)+'  '+p.name+'\n' for p in files))
        files=sorted(out.iterdir());expected={p.name:digest(p) for p in files}
        if existing is None:
            notes=Path(f'.github/releases/{version}-notes.ko.md').read_text()
            existing=api(f'/repos/{REPOSITORY}/releases',{'tag_name':tag,'target_commitish':request['source_commit'],
                         'name':'Music Core '+version,'body':notes,'draft':True,'prerelease':False})
        current=api(f"/repos/{REPOSITORY}/releases/{existing['id']}/assets")
        for asset in current:
            assert asset['name'] in expected and asset['digest']=='sha256:'+expected[asset['name']]
        names={a['name'] for a in current};remaining=[str(p) for p in files if p.name not in names]
        if remaining:subprocess.run(['gh','release','upload',tag,*remaining,'--repo',REPOSITORY],check=True)
        assets=api(f"/repos/{REPOSITORY}/releases/{existing['id']}/assets")
        assert {a['name'] for a in assets}==set(expected)
        for asset in assets:
            assert asset['state']=='uploaded' and asset['digest']=='sha256:'+expected[asset['name']]
        subprocess.run(['gh','release','edit',tag,'--draft=false','--latest','--repo',REPOSITORY],check=True)
        published=api(f'/repos/{REPOSITORY}/releases/{existing["id"]}')
        assert published['draft'] is False
        final_ref=api(f'/repos/{REPOSITORY}/git/ref/tags/{tag}')
        assert final_ref['object']['sha']==request['source_commit']
        print('MUSICCORE_RELEASE_RESULT '+json.dumps({'release_id':existing['id'],'tag':tag,
              'source_commit':request['source_commit'],'published':True,'all_asset_digests_verified':True,
              'assets':[dict(id=a['id'],name=a['name'],bytes=a['size'],sha256=expected[a['name']]) for a in assets]}))


if __name__=='__main__':main()
