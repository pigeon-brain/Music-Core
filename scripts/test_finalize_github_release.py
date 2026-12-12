import base64
from copy import deepcopy
import hashlib
import io
import json
import os
from pathlib import Path
import shutil
import struct
import subprocess
import sys
import tarfile
import tempfile
import unittest
from unittest.mock import call, patch
import zipfile

import finalize_github_release as release


@unittest.skipUnless(shutil.which('mksquashfs') and shutil.which('unsquashfs'), 'SquashFS tools required')
class AppImageControllerTest(unittest.TestCase):
    def test_checks_the_real_installer_payload(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            files = root/'files'
            controller = files/'resources/app/controller'
            controller.mkdir(parents=True)
            (controller/'index.html').write_bytes(b'fixture HTML')
            payload = root/'payload.squashfs'
            subprocess.run(['mksquashfs', str(files), str(payload), '-noappend', '-no-progress',
                            '-processors', '1'], check=True, capture_output=True)
            header = bytearray(64)
            header[:6] = b'\x7fELF\x02\x01'
            header[8:11] = b'AI\x02'
            struct.pack_into('<Q', header, 40, len(header))
            appimage = root/'fixture.AppImage'
            appimage.write_bytes(header + payload.read_bytes())
            expected = {'path': 'index.html', 'bytes': 12, 'sha256': release.digest(controller/'index.html')}
            release.verify_appimage_controller(appimage, [expected])
            with self.assertRaisesRegex(ValueError, 'AppImage Controller inventory or contents differ'):
                release.verify_appimage_controller(appimage, [{**expected, 'sha256': '0'*64}])
            with self.assertRaisesRegex(ValueError, 'AppImage Controller inventory or contents differ'):
                release.verify_appimage_controller(appimage, [])


@unittest.skipUnless(shutil.which('openssl'), 'OpenSSL is required')
class QualificationTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        temporary = tempfile.TemporaryDirectory()
        cls.addClassCleanup(temporary.cleanup)
        cls.root = Path(temporary.name)
        cls.key = cls.root/'fixture.key'
        subprocess.run(['openssl', 'genpkey', '-algorithm', 'Ed25519', '-out', cls.key], check=True)
        cls.public_key = subprocess.check_output(['openssl', 'pkey', '-in', cls.key, '-pubout'])

    def setUp(self):
        report = {
            'version': '0.5.1',
            'source_commit': 'a'*40,
            'source_tree': 'b'*40,
            'previous_version': '0.5.0',
            'devices': {
                platform: {'sha256': 'c'*64, 'previous_sha256': 'd'*64,
                           'checks': dict.fromkeys(checks, True)}
                for platform, checks in release.DEVICE_CHECKS.items()
            },
            'core': {'sha256': 'e'*64, 'checks': dict.fromkeys(release.CORE_CHECKS, True)},
            'windows_signer_sha256': 'f'*64,
        }
        self.request = {k: report[k] for k in ('version', 'source_commit', 'source_tree')}
        self.request['qualification'] = report
        self.sign()

    def sign(self):
        message = self.root/'report'
        message.write_bytes(release.qualification_bytes(self.request['qualification']))
        signature = subprocess.check_output(
            ['openssl', 'pkeyutl', '-sign', '-inkey', self.key, '-rawin', '-in', message]
        )
        self.request['qualification_signature'] = base64.b64encode(signature).decode('ascii')

    def test_accepts_signed_evidence_for_exact_source(self):
        self.assertEqual(release.verify_qualification(self.request, self.public_key),
                         self.request['qualification'])

    def test_rejects_missing_or_incomplete_evidence_even_when_signed(self):
        baseline = deepcopy(self.request)
        for key in ('windows', 'linux', 'android', 'core'):
            with self.subTest(key=key):
                self.request = deepcopy(baseline)
                report = self.request['qualification']
                checks = report['core']['checks'] if key == 'core' else report['devices'][key]['checks']
                checks[next(iter(checks))] = False
                self.sign()
                with self.assertRaisesRegex(ValueError, 'Incomplete'):
                    release.verify_qualification(self.request, self.public_key)
        del self.request['qualification']
        with self.assertRaisesRegex(ValueError, 'Missing'):
            release.verify_qualification(self.request, self.public_key)

    def test_rejects_report_for_another_source_or_modified_package(self):
        self.request['source_commit'] = '0'*40
        with self.assertRaisesRegex(ValueError, 'does not match the candidate'):
            release.verify_qualification(self.request, self.public_key)
        self.request['source_commit'] = self.request['qualification']['source_commit']
        self.request['qualification']['devices']['linux']['sha256'] = '0'*64
        with self.assertRaisesRegex(ValueError, 'Invalid release qualification signature'):
            release.verify_qualification(self.request, self.public_key)

    def test_rejects_same_version_baseline_and_unstructured_fields(self):
        report = self.request['qualification']
        report['previous_version'] = report['version']
        self.sign()
        with self.assertRaisesRegex(ValueError, 'earlier release'):
            release.verify_qualification(self.request, self.public_key)
        report['previous_version'] = '0.5.0'
        report['tester_notes'] = 'fixture'
        self.sign()
        with self.assertRaisesRegex(ValueError, 'invalid release qualification'):
            release.verify_qualification(self.request, self.public_key)

    def test_previous_installers_must_match_the_published_release(self):
        assets = [{'id': index, 'name': name, 'state': 'uploaded', 'digest': 'sha256:'+'d'*64}
                  for index, name in enumerate(release.installer_names('0.5.0').values(), start=1)]
        with patch.object(release, 'api', return_value={'draft': False, 'tag_name': 'v0.5.0', 'assets': assets}):
            self.assertEqual(release.previous_android_asset(self.request['qualification']), 3)
            assets[0]['digest'] = 'sha256:'+'0'*64
            with self.assertRaisesRegex(ValueError, 'windows upgrade baseline'):
                release.previous_android_asset(self.request['qualification'])

    def test_078_unsigned_setup_is_only_a_verified_previous_installer(self):
        report = self.request['qualification']
        report['previous_version'] = '0.7.8'
        names = release.baseline_names('0.7.8')
        self.assertEqual(names['windows'], 'MusicCore-0.7.8-Setup-x64-unsigned.exe')
        self.assertEqual(release.installer_names('0.7.8')['windows'], 'MusicCore-0.7.8-Setup-x64.exe')
        self.assertEqual(release.baseline_names('0.8.0'), release.installer_names('0.8.0'))
        assets = [{'id': index, 'name': name, 'state': 'uploaded', 'digest': 'sha256:'+'d'*64}
                  for index, name in enumerate(names.values(), start=1)]
        previous = {'draft': False, 'tag_name': 'v0.7.8', 'assets': assets}
        with patch.object(release, 'api', return_value=previous):
            self.assertEqual(release.previous_android_asset(report), 3)
            assets.append(assets[0])
            with self.assertRaisesRegex(ValueError, 'Duplicate previous'):
                release.previous_android_asset(report)
            assets.pop()
            assets[0]['digest'] = 'sha256:'+'0'*64
            with self.assertRaisesRegex(ValueError, 'windows upgrade baseline'):
                release.previous_android_asset(report)


class QualificationPreparationTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.candidate = self.root/'candidate'
        self.previous = self.root/'previous'
        self.candidate.mkdir()
        self.previous.mkdir()
        for name in release.installer_names('0.5.1').values():
            (self.candidate/name).write_text(name)
        for name in release.installer_names('0.5.0').values():
            (self.previous/name).write_text(name)
        self.core = self.candidate/f"music-core-go-{'b'*12}-linux-amd64.tar.gz"
        self.core.write_bytes(b'core package')
        self.output = self.root/'qualification.json'
        self.argv = ['--source', 'candidate-ref', '--previous-version', '0.5.0',
                     '--candidate-dir', str(self.candidate), '--previous-dir', str(self.previous),
                     '--windows-signer-sha256', 'c'*64, '--output', str(self.output)]

    def prepare(self, assets):
        with patch.object(release.subprocess, 'check_output', side_effect=['a'*40, 'b'*40, '0.5.1']) as git:
            with patch.object(release, 'api', return_value={'tag_name': 'v0.5.0', 'draft': False, 'assets': assets}):
                release.qualification_command('prepare-qualification', self.argv)
            self.assertEqual(git.call_args.args[0], ['git', 'show', 'a'*40+':VERSION'])

    def baseline_assets(self):
        return [{'id': index, 'name': path.name, 'state': 'uploaded', 'digest': 'sha256:'+release.digest(path)}
                for index, path in enumerate(self.previous.iterdir(), start=1)]

    def test_prepares_exact_bytes_with_every_check_pending(self):
        self.prepare(self.baseline_assets())
        report = json.loads(self.output.read_bytes())
        self.assertEqual((report['version'], report['source_commit'], report['source_tree']), ('0.5.1', 'a'*40, 'b'*40))
        self.assertEqual(report['core']['sha256'], release.digest(self.core))
        self.assertEqual(report['core']['checks'], dict.fromkeys(release.CORE_CHECKS, False))
        for platform, checks in release.DEVICE_CHECKS.items():
            result = report['devices'][platform]
            self.assertEqual(result['checks'], dict.fromkeys(checks, False))
            self.assertEqual(result['sha256'], release.digest(self.candidate/release.installer_names('0.5.1')[platform]))
            self.assertEqual(result['previous_sha256'], release.digest(self.previous/release.installer_names('0.5.0')[platform]))
        self.assertNotIn(str(self.root), self.output.read_text())
        with self.assertRaises(FileExistsError):
            self.prepare(self.baseline_assets())

    def test_wrong_baseline_does_not_create_a_report(self):
        assets = self.baseline_assets()
        assets[0]['digest'] = 'sha256:'+'f'*64
        with self.assertRaisesRegex(ValueError, 'differs from the published installer'):
            self.prepare(assets)
        self.assertFalse(self.output.exists())

    def test_staged_qualification_checks_signatures_and_payloads_before_writing(self):
        inputs = self.root/'signing-inputs'
        inputs.mkdir()
        self.argv.extend(['--signing-inputs', str(inputs)])
        names = release.installer_names('0.5.1')
        for name in (names['linux'], self.core.name):
            shutil.copyfile(self.candidate/name, inputs/name)
        (inputs/names['windows']).write_bytes(b'unsigned setup')
        (inputs/'MusicCore-0.5.1-unsigned.apk').write_bytes(b'unsigned apk')
        (inputs/'candidate-inputs.json').write_text(json.dumps({
            'version': '0.5.1', 'source_commit': 'a'*40, 'source_tree': 'b'*40,
        }))
        (inputs/'SHA256SUMS').write_text(''.join(
            f'{release.digest(path)}  {path.name}\n' for path in sorted(inputs.iterdir())
        ))
        previous_apk = self.previous/release.installer_names('0.5.0')['android']
        with patch.object(release, 'verify_windows_setup') as windows, patch.object(release, 'verify_android_apk') as android:
            android.side_effect = ValueError('Android installer signer differs from the published baseline')
            with self.assertRaisesRegex(ValueError, 'published baseline'):
                self.prepare(self.baseline_assets())
            self.assertFalse(self.output.exists())
            windows.assert_called_once_with(inputs/names['windows'], self.candidate/names['windows'], 'c'*64)
            android.assert_called_once_with(self.candidate/names['android'], inputs/'MusicCore-0.5.1-unsigned.apk',
                                            previous_apk, '0.5.1')
            android.side_effect = None
            self.prepare(self.baseline_assets())
            self.assertTrue(self.output.is_file())
            self.output.unlink()
            (self.candidate/names['linux']).write_bytes(b'wrong Linux build')
            with self.assertRaisesRegex(ValueError, 'Linux AppImage differs'):
                self.prepare(self.baseline_assets())
            self.assertFalse(self.output.exists())

    def test_signing_input_requires_completed_checks_and_matches_verifier(self):
        self.prepare(self.baseline_assets())
        canonical = self.root/'qualification-to-sign.json'
        args = [str(self.output), '--output', str(canonical)]
        with self.assertRaisesRegex(ValueError, 'Incomplete'):
            release.qualification_command('qualification-signing-input', args)
        self.assertFalse(canonical.exists())
        report = json.loads(self.output.read_bytes())
        for result in [*report['devices'].values(), report['core']]:
            result['checks'] = dict.fromkeys(result['checks'], True)
        self.output.write_text(json.dumps(report, indent=2))
        release.qualification_command('qualification-signing-input', args)
        self.assertEqual(canonical.read_bytes(), release.qualification_bytes(report))

    def test_update_feed_can_be_prepared_before_device_checks_for_exact_installers(self):
        self.prepare(self.baseline_assets())
        output = self.root/'player-update.json'
        args = [str(self.output), '--candidate-dir', str(self.candidate), '--output', str(output)]
        notes = '배포 검증'
        with patch.object(release, 'release_notes', return_value=f'# Music Core\n\n- {notes}\n'.encode()) as source:
            release.qualification_command('prepare-update-feed', args)
            source.assert_called_once_with('a'*40, '0.5.1')
            installers = {platform: release.installer_descriptor(self.candidate/name)
                          for platform, name in release.installer_names('0.5.1').items()}
            raw = output.read_bytes()
            self.assertEqual(raw, release.update_feed_bytes(release.update_feed('0.5.1', [notes], installers)))
            self.assertIn(notes.encode(), raw)
            self.assertNotIn(str(self.root).encode(), raw)
            output.unlink()
            (self.candidate/installers['linux']['name']).write_bytes(b'changed after preparation')
            with self.assertRaisesRegex(ValueError, 'linux installer differs'):
                release.qualification_command('prepare-update-feed', args)
            self.assertFalse(output.exists())

    def test_update_feed_checks_notes_privacy_and_player_limits(self):
        marker = 'LXC ' + '9876'
        with self.assertRaisesRegex(ValueError, 'rejected the update notes'):
            release.update_feed('0.5.1', [marker], {})
        with self.assertRaisesRegex(ValueError, 'notes exceed'):
            release.update_feed('0.5.1', ['♫'*501], {})
        feed = release.update_feed('0.5.1', ['가'*500]*20, {})
        with self.assertRaisesRegex(ValueError, 'feed exceeds'):
            release.update_feed_bytes(feed)

    def test_finalizer_rejects_update_notes_from_another_candidate_before_github_access(self):
        request = self.root/'0.5.1.json'
        request.write_text(json.dumps({
            'version': '0.5.1', 'source_commit': 'a'*40,
            'update_notes': ['이전 후보'],
            'update_feed': {'notes': ['이전 후보']},
        }))
        argv = [release.__file__, str(request), '--windows-setup', 'setup.exe', '--android-apk', 'app.apk']
        notes = '# Music Core\n\n- 현재 후보\n'.encode()
        with patch.dict(os.environ, {'GITHUB_REPOSITORY': release.REPOSITORY}), patch('sys.argv', argv):
            with patch.object(release, 'release_notes', return_value=notes) as source, patch.object(release, 'api') as api:
                with patch.object(release.subprocess, 'run'), self.assertRaisesRegex(
                    ValueError, 'Update notes differ from the candidate release notes',
                ):
                    release.main()
                source.assert_called_once_with('a'*40, '0.5.1')
                api.assert_not_called()


class ReleaseDraftTest(unittest.TestCase):
    def setUp(self):
        self.draft = {
            'tag_name': 'v0.5.1', 'target_commitish': 'a'*40,
            'name': 'Music Core 0.5.1', 'body': 'Reviewed release notes.\n',
            'draft': True, 'prerelease': False,
        }

    def test_finds_drafts_on_later_pages_and_rejects_duplicate_tags(self):
        unrelated = [{'tag_name': f'v0.4.{index}'} for index in range(100)]
        with patch.object(release, 'api', side_effect=[unrelated, [self.draft]]) as api:
            self.assertEqual(release.find_release(self.draft['tag_name']), self.draft)
            self.assertTrue(api.call_args.args[0].endswith('page=2'))
        with patch.object(release, 'api', return_value=[self.draft, dict(self.draft, draft=False)]):
            with self.assertRaisesRegex(ValueError, 'Multiple releases'):
                release.find_release(self.draft['tag_name'])

    def test_only_deliverables_and_signed_update_metadata_are_published(self):
        with tempfile.TemporaryDirectory() as temp:
            folder = Path(temp)
            expected = {'manifest.json', 'player-update.json', 'player-update.sig',
                        'MusicCore-0.8.0-Setup-x64.exe', 'MusicCore-0.8.0-dev.apk', 'MusicCore-0.8.0-x64.AppImage',
                        'MusicCore-0.8.0-Core-windows-amd64.zip', 'MusicCore-0.8.0-Core-linux-amd64.tar.gz',
                        'MusicCore-0.8.0-Windows-source.tar.gz', 'MusicCore-0.8.0-Linux-source.tar.gz',
                        'MusicCore-0.8.0-Windows-x64.zip', 'MusicCore-0.8.0-Linux-x64.tar.gz'}
            for name in expected:
                (folder / name).touch()
            self.assertEqual({p.name for p in release.public_files(folder, '0.8.0')}, expected)
            for extra in ('SHA256SUMS', 'private-report.json', 'MusicCore-0.8.0-Setup-x64-unsigned.exe'):
                (folder / extra).touch()
                with self.assertRaisesRegex(ValueError, 'approved public files'):
                    release.public_files(folder, '0.8.0')
                (folder / extra).unlink()
            (folder / 'player-update.sig').unlink()
            with self.assertRaisesRegex(ValueError, 'approved public files'):
                release.public_files(folder, '0.8.0')

    def test_release_publication_requires_successful_runtime_source_and_metadata_scans(self):
        scanner = Path('check-publication.py')
        packages = [Path(name) for name in release.installer_names('0.5.1').values()]
        sources = {
            Path('MusicCore-0.5.1-Windows-source.tar.gz'): 'c'*64,
            Path('MusicCore-0.5.1-Linux-source.tar.gz'): 'd'*64,
        }
        metadata = [Path('manifest.json'), Path('player-update.json')]
        source_tree = 'b'*40
        commands = [
            call([sys.executable, str(scanner), '--artifacts', *map(str, packages)], check=True),
            call([sys.executable, str(scanner), '--source-tree', source_tree,
                  '--source-sha256', 'c'*64, 'd'*64,
                  '--source-artifacts', *map(str, sources)], check=True),
            call([sys.executable, str(scanner), '--files', *map(str, metadata)], check=True),
        ]
        with patch.object(release.subprocess, 'run') as run:
            release.check_release_publication(scanner, packages, sources, metadata, source_tree)
            self.assertEqual(run.call_args_list, commands)
        for failing_step in range(len(commands)):
            with self.subTest(failing_step=failing_step), patch.object(release.subprocess, 'run') as run:
                run.side_effect = [None] * failing_step + [subprocess.CalledProcessError(1, 'check-publication.py')]
                with self.assertRaises(subprocess.CalledProcessError):
                    release.check_release_publication(scanner, packages, sources, metadata, source_tree)
                self.assertEqual(run.call_args_list, commands[:failing_step + 1])

    def test_rejects_published_release_or_unreviewed_draft_metadata(self):
        release.verify_release_metadata(dict(self.draft, id=7), self.draft)
        with self.assertRaisesRegex(ValueError, 'Published release preserved'):
            release.verify_release_metadata(dict(self.draft, draft=False), self.draft)
        for change in ({'name': 'Unreviewed title'}, {'body': 'Unreviewed text'},
                       {'target_commitish': 'main'}, {'prerelease': True}):
            with self.subTest(fields=tuple(change)):
                with self.assertRaisesRegex(ValueError, 'metadata differs'):
                    release.verify_release_metadata(dict(self.draft, **change), self.draft)

    def test_requires_only_verified_unlabeled_assets_before_publication(self):
        expected = {'candidate.zip': 'a'*64, 'manifest.json': 'b'*64}
        archive = {'name': 'candidate.zip', 'state': 'uploaded', 'label': None, 'digest': 'sha256:'+'a'*64}
        manifest = {'name': 'manifest.json', 'state': 'uploaded', 'label': '', 'digest': 'sha256:'+'b'*64}
        release.verify_release_assets([archive], expected, complete=False)
        release.verify_release_assets([archive, manifest], expected, complete=True)
        with self.assertRaisesRegex(ValueError, 'missing expected assets'):
            release.verify_release_assets([archive], expected, complete=True)
        for change in ({'label': 'Unreviewed label'}, {'digest': 'sha256:'+'f'*64}, {'state': 'starter'}):
            with self.subTest(fields=tuple(change)):
                with self.assertRaisesRegex(ValueError, 'metadata or digest differs'):
                    release.verify_release_assets([dict(archive, **change)], expected, complete=False)


class PackagePayloadTest(unittest.TestCase):
    def test_artifact_checksums_cover_every_packaged_file(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            apk = root/'MusicCore-0.5.1-unsigned.apk'
            metadata = root/'BUILD.json'
            apk.write_bytes(b'apk fixture')
            metadata.write_text('{}')
            with self.assertRaisesRegex(ValueError, 'missing SHA256SUMS'):
                release.verify_artifact_checksums(root)
            manifest = root/'SHA256SUMS'
            entry = f'{release.digest(apk)}  {apk.name}\n'
            manifest.write_text(entry)
            with self.assertRaisesRegex(ValueError, 'list is incomplete'):
                release.verify_artifact_checksums(root)
            script = Path(release.__file__).with_name('add_installer_checksums.py')
            subprocess.run([sys.executable, script, root], check=True)
            release.verify_artifact_checksums(root)
            apk.write_bytes(b'changed apk')
            with self.assertRaisesRegex(ValueError, 'file checksum mismatch'):
                release.verify_artifact_checksums(root)
            apk.write_bytes(b'apk fixture')
            with manifest.open('a') as out:
                out.write(entry)
            with self.assertRaisesRegex(ValueError, 'Invalid build artifact checksum entry'):
                release.verify_artifact_checksums(root)

    def test_apk_payload_excludes_signature_entries_and_detects_changed_content(self):
        with tempfile.TemporaryDirectory() as directory:
            original = Path(directory)/'unsigned.apk'
            signed = Path(directory)/'signed.apk'
            modified = Path(directory)/'modified.apk'
            for path, dex in ((original, b'payload'), (signed, b'payload'), (modified, b'changed')):
                with zipfile.ZipFile(path, 'w') as archive:
                    archive.writestr('classes.dex', dex)
                    archive.writestr('META-INF/services/fixture', b'preserve')
                    if path != original:
                        archive.writestr('META-INF/CERT.SF', b'fixture signature')
                        archive.writestr('META-INF/CERT.RSA', b'fixture certificate')
                        archive.writestr('META-INF/MANIFEST.MF', b'fixture manifest')
            expected = release.apk_payload(original)
            self.assertEqual(expected['META-INF/services/fixture'], hashlib.sha256(b'preserve').hexdigest())
            self.assertEqual(expected, release.apk_payload(signed))
            self.assertNotEqual(expected, release.apk_payload(modified))

    def test_android_preflight_checks_baseline_signer_and_upgrade_version(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            unsigned, signed, previous = (root/name for name in ('unsigned.apk', 'signed.apk', 'previous.apk'))
            for apk in (unsigned, signed):
                with zipfile.ZipFile(apk, 'w') as archive:
                    archive.writestr('classes.dex', b'payload')
            with patch.object(release, 'certificate', side_effect=[['a'*64], ['b'*64]]):
                with self.assertRaisesRegex(ValueError, 'published baseline'):
                    release.verify_android_apk(signed, unsigned, previous, '0.5.1')
            with patch.object(release, 'certificate', return_value=['a'*64]):
                with patch.object(release, 'android_package', side_effect=[(117, '0.5.1-dev'), (117, '0.5.0-dev')]):
                    with self.assertRaisesRegex(ValueError, 'higher version code'):
                        release.verify_android_apk(signed, unsigned, previous, '0.5.1')
                with patch.object(release, 'android_package', side_effect=[(118, '0.5.1-dev'), (117, '0.5.0-dev')]):
                    release.verify_android_apk(signed, unsigned, previous, '0.5.1',
                                               expected_signer='a'*64, expected_code=118)

    def test_windows_core_archive_is_identical_when_a_draft_is_retried(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            desktop, source = root/'desktop.zip', root/'source.tar.gz'
            inputs = {'resources/app/native/core/MusicCoreGo/music-core-go.exe': b'fixture core',
                      'resources/app/controller/index.html': b'fixture controller'}
            with zipfile.ZipFile(desktop, 'w') as archive:
                for name, data in inputs.items():
                    archive.writestr(name, data)
                archive.writestr('MANIFEST.json', json.dumps([
                    {'path': name, 'sha256': hashlib.sha256(data).hexdigest()}
                    for name, data in inputs.items()
                ]))
            with tarfile.open(source, 'w:gz') as archive:
                for name in ('run-core.ps1', 'config.env.example', 'README.ko.md'):
                    entry = tarfile.TarInfo('fixture/deploy/go-windows/'+name)
                    entry.size = len(b'fixture')
                    archive.addfile(entry, io.BytesIO(b'fixture'))

            def package(attempt, timestamp):
                output = root/attempt/'release'/'core.zip'
                output.parent.mkdir(parents=True)
                write_bytes = Path.write_bytes

                def set_timestamp(path, data):
                    written = write_bytes(path, data)
                    os.utime(path, (timestamp, timestamp))
                    return written

                with patch.object(Path, 'write_bytes', set_timestamp):
                    release.windows_core(desktop, source, output)
                return output

            first = package('first', 1700000000)
            retry = package('retry', 1700000600)
            self.assertEqual(release.digest(first), release.digest(retry))

    def test_cannot_disable_checks_with_python_optimization(self):
        result = subprocess.run([sys.executable, '-O', release.__file__, '--help'], capture_output=True, text=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('requires Python assertions', result.stderr)


if __name__ == '__main__':
    unittest.main()
