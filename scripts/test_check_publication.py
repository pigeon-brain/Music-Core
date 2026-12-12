import hashlib
import io
import json
import os
import runpy
import shutil
import struct
import subprocess
import sys
import tarfile
import tempfile
import unittest
import zipfile
from pathlib import Path


class CheckPublicationTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.git('init', '--quiet')
        self.git('config', 'user.name', 'Publication Test')
        self.git('config', 'user.email', 'test@example.invalid')
        scripts = self.root / 'scripts'
        scripts.mkdir()
        self.scanner = scripts / 'check-publication.py'
        shutil.copyfile(Path(__file__).with_name(self.scanner.name), self.scanner)

    def git(self, *args):
        return subprocess.check_output(['git', *args], cwd=self.root, text=True).strip()

    def commit(self, filename, content):
        (self.root / filename).write_text(content, encoding='utf-8')
        self.git('add', '--', filename)
        self.git('commit', '--quiet', '-m', 'Test snapshot')

    def scan(self, *args):
        return subprocess.run([sys.executable, str(self.scanner), *args], cwd=self.root,
                              capture_output=True, text=True)

    def test_clean_tip_can_still_have_private_ancestor(self):
        marker = 'LXC 9876'
        self.commit('guide.md', 'Synthetic test deployment: ' + marker + '\n')
        self.commit('guide.md', 'Deployment instructions.\n')
        self.commit('README.md', 'Product information.\n')
        (self.root / 'guide.md').write_text(marker, encoding='utf-8')

        tip = self.scan('--ref', self.git('rev-parse', 'HEAD^{tree}'))
        self.assertEqual(tip.returncode, 0, tip.stderr)
        self.assertEqual(json.loads(tip.stdout), {'checkedFiles': 2, 'problems': []})

        history = self.scan('--history', 'HEAD')
        self.assertEqual(history.returncode, 1, history.stderr)
        self.assertNotIn(marker, history.stdout + history.stderr)
        self.assertEqual(json.loads(history.stdout), {
            'checkedTrees': 3,
            'checkedCommits': 3,
            'checkedTags': 0,
            'checkedFiles': 3,
            'problems': [{'path': 'guide.md', 'kind': 'infrastructure-id'}],
        })

    def test_history_checks_commit_messages_and_nested_tag_annotations(self):
        self.commit('README.md', 'Product information.\n')
        private_ip = '.'.join(('192', '168', '252', '244'))
        volume = '/vol' + 'ume23/'
        private_host = 'private-qa-fixture.' + 'home.arpa'
        self.git('commit', '--quiet', '--allow-empty', '-m', f'Test address {private_ip}')
        commit = self.git('rev-parse', 'HEAD')
        self.git('tag', '-a', 'fixture-inner', '-m', 'Synthetic share '+volume)
        inner = self.git('rev-parse', 'fixture-inner')
        self.git('-c', 'advice.nestedTag=false', 'tag', '-a', 'fixture-outer', 'fixture-inner', '-m', private_host)
        outer = self.git('rev-parse', 'fixture-outer')

        self.assertEqual(self.scan('--ref', 'fixture-outer').returncode, 0)
        result = self.scan('--history', 'fixture-outer')
        self.assertEqual(result.returncode, 1, result.stderr)
        report = json.loads(result.stdout)
        self.assertEqual((report['checkedTrees'], report['checkedCommits'], report['checkedTags']), (1, 2, 2))
        self.assertCountEqual(report['problems'], [
            {'path': f'<commit {commit}>', 'kind': 'private-address'},
            {'path': f'<tag {inner}>', 'kind': 'storage-path'},
            {'path': f'<tag {outer}>', 'kind': 'private-hostname'},
        ])
        for value in (private_ip, volume, private_host):
            self.assertNotIn(value, result.stdout + result.stderr)

    def test_private_configuration_and_filename_are_checked(self):
        private_host = 'private-qa-fixture.' + 'lan'
        private_ip = '.'.join(('10', '249', '253', '242'))
        filename = private_host + '.json'
        self.commit(filename, json.dumps({'endpoint': 'https://' + private_ip}))
        self.commit('.env.production', 'SAMPLE=fixture\n')
        self.commit('.env.example', 'SAMPLE=fixture\n')
        self.commit('index.sqlite-wal', 'Synthetic runtime state\n')

        result = self.scan('--ref', 'HEAD')
        self.assertEqual(result.returncode, 1, result.stderr)
        for value in (private_ip, private_host):
            self.assertNotIn(value, result.stdout + result.stderr)
        findings = json.loads(result.stdout)['problems']
        self.assertCountEqual([row['kind'] for row in findings],
                              ['private-address', 'private-hostname', 'private-state', 'private-state'])
        redacted = [row['path'] for row in findings if row['kind'] != 'private-state']
        self.assertEqual(len(set(redacted)), 1)
        self.assertTrue(redacted[0].startswith('<redacted filename '))

    def test_packaged_korean_guide_detects_deployment_identifiers(self):
        labels = ('운영' + '928 전환', '934' + ' 운영 서버')
        hostname = 'private-qa-fixture.' + 'home'
        filename = 'deploy/go-linux/README.ko.md'
        (self.root / filename).parent.mkdir(parents=True)
        self.commit(filename, f'{labels[0]}: {hostname}\n')
        self.commit('README.md', '운영 시간은 60초입니다. 버전 0.5.0을 설치합니다.\n')
        self.commit('setup.sh', "python -c 'from pathlib import Path; print(Path.home())'\n")
        self.git('commit', '--quiet', '--allow-empty', '-m', labels[1])
        commit = self.git('rev-parse', 'HEAD')

        result = self.scan('--history', 'HEAD')
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertCountEqual(json.loads(result.stdout)['problems'], [
            {'path': filename, 'kind': 'infrastructure-id'},
            {'path': filename, 'kind': 'private-hostname'},
            {'path': f'<commit {commit}>', 'kind': 'infrastructure-id'},
        ])
        for value in (*labels, hostname):
            self.assertNotIn(value, result.stdout + result.stderr)

    def test_staged_link_replacing_regular_file_is_blocked(self):
        self.commit('guide.md', 'Product information.\n')
        target = self.root / 'link-target.txt'
        target.write_text('/outside-local-fixture', encoding='utf-8')
        blob = self.git('hash-object', '-w', str(target))
        self.git('update-index', '--cacheinfo', '120000', blob, 'guide.md')
        result = self.scan('--staged')
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertEqual(json.loads(result.stdout), {
            'checkedFiles': 1,
            'problems': [{'path': 'guide.md', 'kind': 'symbolic-link'}],
        })

    def test_java_service_class_name_is_not_a_hostname(self):
        path = 'META-INF/services/example.fixture.internal.ServiceFactory'
        (self.root / path).parent.mkdir(parents=True)
        self.commit(path, 'example.fixture.Service\n')
        result = self.scan('--ref', 'HEAD')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(json.loads(result.stdout)['problems'], [])

    def test_standalone_release_notes_are_scanned_without_exposing_the_local_path(self):
        notes = self.root / 'notes.md'
        notes.write_text('Generated release note: ' + '/ho' + 'me/qa-author/Documents/', encoding='utf-8')
        result = self.scan('--files', str(notes))
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertEqual(json.loads(result.stdout), {
            'checkedFiles': 1,
            'problems': [{'path': 'notes.md', 'kind': 'personal-path'}],
        })
        self.assertNotIn(str(self.root), result.stdout + result.stderr)

    def test_product_archives_scan_nested_payloads_and_redact_findings(self):
        endpoint = 'qa-fixture.' + 'home.arpa'
        synthetic_token = 'gh' + 'p_' + 'Q' * 36
        nested_zip = io.BytesIO()
        with zipfile.ZipFile(nested_zip, 'w', compression=zipfile.ZIP_DEFLATED) as archive:
            archive.writestr('private-state/connections.json', '{}')
            archive.writestr('data.txt', synthetic_token)
        apk = self.root / 'player.apk'
        with zipfile.ZipFile(apk, 'w') as archive:
            archive.writestr('assets/settings.zip', nested_zip.getvalue())
            archive.writestr('assets/controller.js', f'const endpoint="https://{endpoint}/api";')
            archive.writestr('assets/logic.cjs', 'connections.local();')
        core = self.root / 'core.tar.gz'
        with tarfile.open(core, 'w:gz') as archive:
            data = ('Synthetic test deployment ' + 'LXC 9876').encode()
            entry = tarfile.TarInfo('docs/operations.md')
            entry.size = len(data)
            archive.addfile(entry, io.BytesIO(data))
        result = self.scan('--artifacts', str(apk), str(core))
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertEqual(json.loads(result.stdout), {'checkedFiles': 6, 'problems': [
            {'path': 'core.tar.gz!docs/operations.md', 'kind': 'infrastructure-id'},
            {'path': 'player.apk!assets/controller.js', 'kind': 'private-hostname'},
            {'path': 'player.apk!assets/settings.zip!data.txt', 'kind': 'github-token'},
            {'path': 'player.apk!assets/settings.zip!private-state/connections.json', 'kind': 'private-state'},
        ]})
        for sensitive in (endpoint, synthetic_token, str(self.root)):
            self.assertNotIn(sensitive, result.stdout + result.stderr)

    def test_artifacts_fail_closed_on_unsafe_entries_and_unreadable_installers(self):
        bad_archive = self.root / 'bad.zip'
        with zipfile.ZipFile(bad_archive, 'w') as archive:
            archive.writestr('../escape.txt', 'No extraction must take place.')
        unsupported = self.root / 'opaque.apk'
        with zipfile.ZipFile(unsupported, 'w') as archive:
            archive.writestr('resources/app.asar', b'opaque payload')
        core = self.root / 'core.tar.gz'
        with tarfile.open(core, 'w:gz') as archive:
            link = tarfile.TarInfo('link')
            link.type = tarfile.SYMTYPE
            link.linkname = '../outside'
            archive.addfile(link)
        appimage = self.root / 'invalid.AppImage'
        appimage.write_bytes(b'Invalid executable')
        result = self.scan('--artifacts', str(bad_archive), str(unsupported), str(core), str(appimage))
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertEqual(json.loads(result.stdout), {'checkedFiles': 1, 'problems': [
            {'path': 'bad.zip', 'kind': 'uninspected-artifact'},
            {'path': 'core.tar.gz!link', 'kind': 'special-archive-member'},
            {'path': 'invalid.AppImage', 'kind': 'uninspected-artifact'},
            {'path': 'opaque.apk!resources/app.asar', 'kind': 'uninspected-archive'},
        ]})

    @unittest.skipUnless(shutil.which('mksquashfs') and shutil.which('unsquashfs'), 'SquashFS tools required')
    def test_type_2_appimage_is_read_without_executing_its_runtime(self):
        app = self.root / 'image-files/resources/app'
        app.mkdir(parents=True)
        (app / 'local.properties').write_text('synthetic=true\n', encoding='utf-8')
        payload = self.root / 'payload.squashfs'
        subprocess.run(['mksquashfs', str(self.root / 'image-files'), str(payload),
                        '-noappend', '-no-progress', '-processors', '1'], check=True, capture_output=True)
        header = bytearray(64)
        header[:6] = b'\x7fELF\x02\x01'
        header[8:11] = b'AI\x02'
        struct.pack_into('<Q', header, 40, len(header))
        image = self.root / 'fixture.AppImage'
        image.write_bytes(header + payload.read_bytes())
        result = self.scan('--artifacts', str(image))
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertEqual(json.loads(result.stdout), {'checkedFiles': 1, 'problems': [
            {'path': 'fixture.AppImage!resources/app/local.properties', 'kind': 'private-state'},
        ]})

    def test_source_artifact_matches_git_export_and_authenticated_dependency_bytes(self):
        selectors = (*runpy.run_path(str(self.scanner))['source_selectors'], 'deploy/go-linux')
        for selector in selectors:
            name = Path(selector)
            if name.parts[0] in {'server-go', 'controller', 'platforms', 'deploy'}:
                name /= 'fixture.txt'
            path = self.root / name
            path.parent.mkdir(parents=True, exist_ok=True)
            if path != self.scanner:
                path.write_text('Synthetic project source.\n', encoding='utf-8')
        self.git('add', '--', *selectors)
        self.git('commit', '--quiet', '-m', 'Source projection fixture')
        tree = self.git('rev-parse', 'HEAD^{tree}')
        snapshot = subprocess.check_output(['git', 'archive', tree, '--', *selectors], cwd=self.root)
        bridge = 'third-party/go-taglib-' + 'd' * 40
        dependencies = ('MusicCore/server-go/vendor/modules.txt', 'go-toolchain-source/LICENSE',
                        'go-toolchain-source/PATENTS', 'go-toolchain-source/README.md',
                        'go-toolchain-source/VERSION', 'go-toolchain-source/src/go.mod',
                        f'{bridge}/taglib.wasm', f'{bridge}/taglib/CMakeLists.txt',
                        f'{bridge}/taglib/3rdparty/utfcpp/CMakeLists.txt')
        build = json.dumps({'source_tree': tree, 'target': 'linux/amd64',
                            'source_archive': f'music-core-go-{tree[:12]}-source.tar.gz',
                            'bridge_commit': 'd' * 40}).encode()
        source = self.root / 'fixture-Linux-source.tar.gz'

        def write_archive(changed=None, dependency_data=b'Pinned fixture.'):
            with tarfile.open(source, 'w:gz') as archive:
                def add(name, data):
                    info = tarfile.TarInfo(name)
                    info.size = len(data)
                    archive.addfile(info, io.BytesIO(data))

                add('BUILD.json', build)
                with tarfile.open(fileobj=io.BytesIO(snapshot)) as original:
                    for entry in original:
                        data = original.extractfile(entry).read() if entry.isreg() else None
                        entry.name = 'MusicCore/' + entry.name
                        if entry.name == changed:
                            add(entry.name, b'Changed project source.')
                        else:
                            archive.addfile(entry, None if data is None else io.BytesIO(data))
                for name in dependencies:
                    add(name, dependency_data)
            return hashlib.sha256(source.read_bytes()).hexdigest()

        def verify(expected):
            return self.scan('--source-artifacts', str(source), '--source-tree', tree, '--source-sha256', expected)

        trusted = write_archive()
        clean = verify(trusted)
        self.assertEqual(clean.returncode, 0, clean.stderr)
        self.assertEqual(json.loads(clean.stdout)['problems'], [])

        write_archive(dependency_data=b'Tampered upstream source.')
        changed_dependency = verify(trusted)
        self.assertEqual(changed_dependency.returncode, 1, changed_dependency.stderr)
        self.assertEqual(json.loads(changed_dependency.stdout)['problems'], [
            {'path': source.name, 'kind': 'source-digest-mismatch'},
        ])

        changed_project = verify(write_archive(changed='MusicCore/controller/fixture.txt'))
        self.assertEqual(changed_project.returncode, 1, changed_project.stderr)
        self.assertEqual(json.loads(changed_project.stdout)['problems'], [
            {'path': source.name, 'kind': 'source-tree-mismatch'},
        ])

    def test_release_entry_points_reject_unsafe_history_before_github(self):
        self.commit('README.md', 'Product information.\n')
        version = '0.5.0'
        notes = self.root / '.github/releases' / (version+'-notes.ko.md')
        notes.parent.mkdir(parents=True)
        self.commit(notes.relative_to(self.root), 'Synthetic release notes.\n')
        marker = 'Synthetic test ' + 'LXC 9876'
        self.git('commit', '--quiet', '--allow-empty', '-m', marker)
        notes.write_text(marker+'\n', encoding='utf-8')
        request = self.root / (version+'.json')
        request.write_text(json.dumps({
            'publish': True, 'version': version, 'source_commit': self.git('rev-parse', 'HEAD'),
            'artifact': {'id': 1, 'sha256': 'a' * 64}, 'previous': {'asset_id': 1, 'sha256': 'b' * 64},
        }), encoding='utf-8')
        for filename in ('finalize_github_release.py', 'github_release_transfer.py'):
            with self.subTest(filename=filename):
                script = self.scanner.with_name(filename)
                shutil.copyfile(Path(__file__).with_name(filename), script)
                # Run with no executables other than the scanner's Git.
                bin_dir = self.root / 'bin'
                bin_dir.mkdir(exist_ok=True)
                git = Path(shutil.which('git'))
                git_link = bin_dir / git.name
                if not git_link.exists():
                    shutil.copyfile(git, git_link)
                    git_link.chmod(0o755)
                args = [sys.executable, str(script), str(request)]
                if filename == 'finalize_github_release.py':
                    args += ['--windows-setup', 'fixture.exe', '--android-apk', 'fixture.apk']
                result = subprocess.run(args, cwd=self.root,
                                        env=dict(os.environ, PATH=str(bin_dir), GITHUB_REPOSITORY='kimwoo666/Music-Core-Next'),
                                        capture_output=True, text=True)
                self.assertNotEqual(result.returncode, 0)
                self.assertEqual(json.loads(result.stdout)['problems'], [
                    {'path': f'<commit {self.git("rev-parse", "HEAD")}>', 'kind': 'infrastructure-id'},
                ])
                self.assertNotIn(marker, result.stdout + result.stderr)
                self.assertNotIn('No such file or directory', result.stderr)

    def test_history_refuses_shallow_repository(self):
        self.commit('README.md', 'Product information.\n')
        (self.root / '.git' / 'shallow').write_text(self.git('rev-parse', 'HEAD') + '\n', encoding='ascii')
        result = self.scan('--history', 'HEAD')
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('requires a complete Git history', result.stderr)
        self.assertEqual(result.stdout, '')


if __name__ == '__main__':
    unittest.main()
