"""Transfer already-built distributable bytes using Git data API, without any key.

The private repository's scoped workflow token stays in Actions. Unreferenced
blobs carry only existing APK/candidate bytes, never credentials, and are not
added to a branch or source history. This bridges clients whose artifact file
materialization fails; signing itself occurs on the development host.
"""
import base64
import hashlib
import json
import os
from pathlib import Path
import re
import runpy
import subprocess
import sys
import tempfile
import time
import zipfile


REPOSITORY = "kimwoo666/Music-Core-Next"
SOURCE = "6ddd860117283d2b528d8f83d279164b6c54eb12"
ARTIFACT_ID = 11527602817
ARTIFACT_SHA256 = "2b4b688bc3d7fdb89bf688d98f1549abe35203a99be3ba3c65acb7dbf4c3e367"
PREVIOUS_ASSET = 612005322
PREVIOUS_SHA256 = "1bb144690cec485cd003c11fe3708676fddf482606c32097f714019eca4d8f2a"
CERTIFICATE = "3bb265cbc659a3372f01936101804e0d588cd30a890a22d8c31c58c8215c8c85"


def gh_api(endpoint, payload=None, output=None, binary=False):
    cmd = ["gh", "api", endpoint]
    if binary:
        cmd += ["-H", "Accept: application/octet-stream"]
    if payload is not None:
        cmd += ["--method", "POST", "--input", "-"]
    data = None if payload is None else json.dumps(payload).encode()
    if output is not None:
        with output.open("xb") as stream:
            result = subprocess.run(cmd, input=data, stdout=stream, stderr=subprocess.PIPE)
    else:
        result = subprocess.run(cmd, input=data, capture_output=True)
    if result.returncode:
        raise RuntimeError(f"GitHub API operation failed: {endpoint}")
    return None if output is not None else json.loads(result.stdout)


def sha256(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def stage(path):
    rows = []
    with path.open("rb") as stream:
        while chunk := stream.read(512_000):
            encoded = base64.b64encode(chunk)
            blob = gh_api(f"/repos/{REPOSITORY}/git/blobs", {
                "content": encoded.decode(), "encoding": "utf-8",
            })
            expected = hashlib.sha1(f"blob {len(encoded)}\0".encode() + encoded).hexdigest()
            assert blob["sha"] == expected
            rows.append({"sha": expected, "bytes": len(chunk), "encoding": "base64-text"})
            # Keep content creation below GitHub's secondary rate limit.
            time.sleep(.8)
    return {"name": path.name, "bytes": path.stat().st_size,
            "sha256": sha256(path), "chunks": rows}


def main():
    global SOURCE, ARTIFACT_ID, ARTIFACT_SHA256, PREVIOUS_ASSET, PREVIOUS_SHA256
    version = "0.4.0"
    request = {}
    scanner = Path(__file__).with_name("check-publication.py")
    if len(sys.argv) > 1:
        request_path = Path(sys.argv[1])
        request_bytes = request_path.read_bytes()
        check = runpy.run_path(str(scanner))["file_problems"]
        if any(check(request_path.name, request_bytes)):
            raise SystemExit("Publication check rejected the transfer metadata.")
        request = json.loads(request_bytes)
        version = request['version']
        assert re.fullmatch(r'[0-9]+\.[0-9]+\.[0-9]+', version)
        assert request_path.name == version + '.json'
        SOURCE = request['source_commit']
        ARTIFACT_ID = request['artifact']['id']
        ARTIFACT_SHA256 = request['artifact']['sha256']
        PREVIOUS_ASSET = request['previous']['asset_id']
        PREVIOUS_SHA256 = request['previous']['sha256']
        assert re.fullmatch(r'[0-9a-f]{40}', SOURCE)
        assert re.fullmatch(r'[0-9a-f]{64}', ARTIFACT_SHA256)
        assert re.fullmatch(r'[0-9a-f]{64}', PREVIOUS_SHA256)
    assert os.environ["GITHUB_REPOSITORY"] == REPOSITORY
    subprocess.run([sys.executable, str(scanner), "--history", SOURCE], check=True)
    with tempfile.TemporaryDirectory(prefix="musiccore-public-apk-") as folder:
        root = Path(folder)
        metadata = gh_api(f"/repos/{REPOSITORY}/actions/artifacts/{ARTIFACT_ID}")
        assert metadata["workflow_run"]["head_sha"] == SOURCE
        assert not metadata["expired"] and metadata["digest"] == "sha256:" + ARTIFACT_SHA256
        candidate_zip = root / "candidate.zip"
        gh_api(f"/repos/{REPOSITORY}/actions/artifacts/{ARTIFACT_ID}/zip", output=candidate_zip)
        assert sha256(candidate_zip) == ARTIFACT_SHA256
        candidate = root / f"MusicCore-{version}-unsigned.apk"
        with zipfile.ZipFile(candidate_zip) as archive:
            build = json.loads(archive.read("BUILD.json"))
            assert build["source_commit"] == SOURCE and build["signed"] is False
            info = archive.getinfo(candidate.name)
            assert info.file_size < 30_000_000
            candidate.write_bytes(archive.read(info))
            expected = next(row for row in build["files"] if row["name"] == candidate.name)
            assert sha256(candidate) == expected["sha256"]
        previous = root / "previous.apk"
        gh_api(f"/repos/{REPOSITORY}/releases/assets/{PREVIOUS_ASSET}", output=previous, binary=True)
        assert sha256(previous) == PREVIOUS_SHA256
        tools = sorted((Path(os.environ["ANDROID_HOME"]) / "build-tools").glob("*/apksigner"))
        assert tools
        verification = subprocess.run([str(tools[-1]), "verify", "--print-certs", str(previous)],
                                      capture_output=True, text=True)
        assert verification.returncode == 0, "Existing APK signature verification failed"
        certificate_output = verification.stdout + verification.stderr
        certificates = re.findall(r"certificate SHA-256 digest:\s*([0-9a-fA-F:]+)", certificate_output)
        actual_certificates = sorted(set(c.replace(":", "").lower() for c in certificates))
        if not actual_certificates:
            print("Public APK verification output: " + certificate_output)
        assert actual_certificates, "Existing APK certificate SHA256 not found"
        files = [stage(previous), stage(candidate)]
        descriptors = {}
        for spec in request.get('installers', []):
            platform = spec['platform']
            assert platform in ('windows', 'linux') and platform not in descriptors
            artifact = gh_api(f"/repos/{REPOSITORY}/actions/artifacts/{spec['id']}")
            run = gh_api(f"/repos/{REPOSITORY}/actions/runs/{spec['run']}")
            assert run['conclusion'] == 'success' and run['head_sha'] == SOURCE
            assert artifact['workflow_run']['head_sha'] == SOURCE and artifact['workflow_run']['id'] == spec['run']
            assert not artifact['expired'] and artifact['digest'] == 'sha256:' + spec['sha256']
            archive = root / (platform + '.zip')
            gh_api(f"/repos/{REPOSITORY}/actions/artifacts/{spec['id']}/zip", output=archive)
            assert sha256(archive) == spec['sha256']
            with zipfile.ZipFile(archive) as incoming:
                row = json.loads(incoming.read(platform + '-installer.json'))
                expected = f'MusicCore-{version}-Setup-x64.exe' if platform == 'windows' else f'MusicCore-{version}-x64.AppImage'
                assert row['name'] == expected and 0 < row['bytes'] <= 1_000_000_000
                assert incoming.getinfo(expected).file_size == row['bytes']
                if platform == 'windows':
                    proof = json.loads(incoming.read('INSTALLER-TEST.json'))
                    assert all(proof[k] is True for k in ['first_install', 'updated_install', 'settings_preserved', 'saved_music_preserved', 'packaged_files_restored'])
                target = root / expected
                with incoming.open(expected) as source, target.open('xb') as output:
                    import shutil
                    shutil.copyfileobj(source, output, 65536)
                assert sha256(target) == row['sha256']
                with target.open('rb') as stream:
                    assert base64.b64encode(hashlib.file_digest(stream, 'sha512').digest()).decode() == row['sha512']
                descriptors[platform] = row
                files.append(stage(target))
                if platform == 'linux' and request.get('source_tree'):
                    tree = request['source_tree']
                    assert re.fullmatch(r'[0-9a-f]{40}', tree)
                    name = 'music-core-go-' + tree[:12] + '-linux-amd64.tar.gz'
                    checksums = dict(line.split('  ', 1)[::-1] for line in incoming.read('SHA256SUMS').decode().splitlines())
                    core = root / name
                    with incoming.open(name) as source, core.open('xb') as output:
                        shutil.copyfileobj(source, output, 65536)
                    assert sha256(core) == checksums[name]
                    files.append(stage(core))
        report = {"version": version, "source_commit": SOURCE, "original_apk_signature_verified": True,
                  "original_apk_certificate_sha256": actual_certificates,
                  "matches_received_key_certificate": actual_certificates == [CERTIFICATE],
                  "files": files, "installers": descriptors, "contains_signing_key": False}
        print("MUSICCORE_APK_TRANSFER " + json.dumps(report, separators=(",", ":")))


if __name__ == "__main__":
    main()
