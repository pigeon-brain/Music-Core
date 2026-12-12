from contextlib import redirect_stdout
from copy import deepcopy
import io
import json
from pathlib import Path
import tarfile
import tempfile
import unittest
from unittest.mock import patch
import zipfile

import prepare_release_candidates as prepare
import finalize_github_release as release


class CandidatePreparationTest(unittest.TestCase):
    identity = {'version': '0.5.1', 'source_commit': 'a'*40, 'source_tree': 'b'*40}
    run_ids = {'windows': 10, 'linux': 20, 'android': 20}
    artifact_ids = {'windows': 11, 'linux': 21, 'android': 22}

    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.endpoint = f'/repos/{release.REPOSITORY}/actions'
        self.runs = {
            run: {'head_sha': self.identity['source_commit'], 'status': 'completed', 'conclusion': 'success',
                  'path': release.BUILD_ORIGINS[platform][0]}
            for platform, run in self.run_ids.items()
        }
        self.artifacts = {
            self.artifact_ids[platform]: {'id': self.artifact_ids[platform], 'name': name, 'expired': False,
                                          'digest': 'sha256:'+'c'*64,
                                          'workflow_run': {'id': self.run_ids[platform],
                                                           'head_sha': self.identity['source_commit']}}
            for platform, (_, name) in release.BUILD_ORIGINS.items()
        }

    def api(self, endpoint, output=None):
        tail = endpoint.removeprefix(self.endpoint).split('/')
        if tail[1] == 'runs':
            run = int(tail[2])
            if len(tail) == 3:
                return self.runs[run]
            rows = [entry for entry in self.artifacts.values() if entry['workflow_run']['id'] == run]
            return {'total_count': len(rows), 'artifacts': rows}
        artifact = int(tail[2])
        if output:
            output.write_bytes((self.root/f'{artifact}.zip').read_bytes())
            return None
        return self.artifacts[artifact]

    def test_requires_exact_completed_runs_and_unique_available_digests(self):
        with patch.object(release, 'api', side_effect=self.api):
            specs = prepare.build_specs(self.identity, 10, 20)
            self.assertEqual(specs['android'], {'run': 20, 'id': 22, 'sha256': 'c'*64})
            for field, value, message in (
                ('head_sha', 'd'*40, 'Unexpected source'),
                ('path', 'unrelated.yml', 'Unexpected source'),
                ('status', 'in_progress', 'must finish successfully'),
                ('conclusion', 'failure', 'must finish successfully'),
            ):
                with self.subTest(field=field), patch.dict(self.runs[20], {field: value}):
                    with self.assertRaisesRegex(ValueError, message):
                        prepare.build_specs(self.identity, 10, 20)
            with patch.dict(self.artifacts[22], {'expired': True}):
                with self.assertRaisesRegex(ValueError, 'one available android'):
                    prepare.build_specs(self.identity, 10, 20)
            with patch.dict(self.artifacts[22], {'digest': None}):
                with self.assertRaisesRegex(ValueError, 'artifact digest'):
                    prepare.build_specs(self.identity, 10, 20)
            duplicate = deepcopy(self.artifacts[22])
            duplicate['id'] = 23
            with patch.dict(self.artifacts, {23: duplicate}):
                with self.assertRaisesRegex(ValueError, 'one available android'):
                    prepare.build_specs(self.identity, 10, 20)

    def package(self, linux_controller=b'common HTML', core_controller=b'common HTML'):
        version = self.identity['version']
        tree = self.identity['source_tree'][:12]
        names = release.installer_names(version)
        windows, linux, android = (self.root/platform for platform in self.run_ids)
        for folder in (windows, linux, android):
            folder.mkdir()
        windows_archive = f'music-core-desktop-go-{tree}-windows-x64.zip'
        (windows/'BUILD.json').write_text(json.dumps({'source_tree': self.identity['source_tree'],
                                                     'archive': windows_archive}))
        (windows/'INSTALLER-TEST.json').write_text(json.dumps(dict.fromkeys((
            'first_install', 'updated_install', 'settings_preserved', 'saved_music_preserved', 'packaged_files_restored',
        ), True)))
        with zipfile.ZipFile(windows/windows_archive, 'w') as archive:
            archive.writestr('resources/app/controller/index.html', b'common HTML')
        with tarfile.open(linux/f'MusicCore-{version}-linux-x64.tar.gz', 'w:gz') as archive:
            entry = tarfile.TarInfo('MusicCore-linux-x64/resources/app/controller/index.html')
            entry.size = len(linux_controller)
            archive.addfile(entry, io.BytesIO(linux_controller))
        (linux/'PLAYER-BUILD.json').write_text(json.dumps({'source_commit': self.identity['source_commit']}))
        (android/'BUILD.json').write_text(json.dumps({'source_commit': self.identity['source_commit'],
                                                      'signed': False}))
        with zipfile.ZipFile(android/f'MusicCore-{version}-unsigned.apk', 'w') as archive:
            archive.writestr('assets/controller/index.html', b'common HTML')
        with tarfile.open(linux/f'music-core-go-{tree}-linux-amd64.tar.gz', 'w:gz') as archive:
            for name, data in (
                ('BUILD.json', json.dumps({'source_tree': self.identity['source_tree'], 'target': 'linux/amd64'}).encode()),
                ('controller/index.html', core_controller),
            ):
                entry = tarfile.TarInfo(name)
                entry.size = len(data)
                archive.addfile(entry, io.BytesIO(data))
        for platform, folder in (('windows', windows), ('linux', linux)):
            installer = folder/names[platform]
            installer.write_bytes(platform.encode())
            (folder/f'{platform}-installer.json').write_text(json.dumps(release.installer_descriptor(installer)))
        for platform, artifact in self.artifact_ids.items():
            folder = self.root/platform
            sums = ''.join(f'{release.digest(file)}  {file.name}\n' for file in sorted(folder.iterdir()))
            (folder/'SHA256SUMS').write_text(sums)
            bundle = self.root/f'{artifact}.zip'
            with zipfile.ZipFile(bundle, 'w') as archive:
                for file in folder.iterdir():
                    archive.write(file, file.name)
            self.artifacts[artifact]['digest'] = 'sha256:'+release.digest(bundle)
        return {**self.identity, **prepare.build_specs(self.identity, 10, 20)}

    def test_stages_verified_signing_inputs_without_extra_archives(self):
        output = self.root/'output'
        stdout = io.StringIO()
        argv = ['prepare_release_candidates.py', '--source', 'candidate', '--windows-run', '10',
                '--player-run', '20', '--stage', str(output)]
        with patch.object(release, 'api', side_effect=self.api):
            request = self.package()
            with patch.object(prepare, 'source_identity', return_value=self.identity), patch('sys.argv', argv):
                with redirect_stdout(stdout):
                    prepare.main()
        staged = json.loads(stdout.getvalue())
        self.assertEqual(len(staged['controller_files']), 1)
        self.assertEqual(staged, json.loads((output/'candidate-inputs.json').read_bytes()))
        self.assertEqual({p.name for p in output.iterdir()}, {
            'MusicCore-0.5.1-Setup-x64.exe', 'MusicCore-0.5.1-x64.AppImage', 'MusicCore-0.5.1-unsigned.apk',
            'music-core-go-bbbbbbbbbbbb-linux-amd64.tar.gz', 'candidate-inputs.json', 'SHA256SUMS',
        })
        release.verify_artifact_checksums(output)
        with self.assertRaisesRegex(ValueError, 'Output directory already exists'):
            prepare.stage(request, output)

    def test_mismatched_controller_never_leaves_signing_inputs(self):
        output = self.root/'output'
        with patch.object(release, 'api', side_effect=self.api):
            request = self.package(linux_controller=b'different build')
            with self.assertRaises(AssertionError):
                prepare.stage(request, output)
        self.assertFalse(output.exists())

    def test_standalone_core_controller_must_match_the_players(self):
        output = self.root/'output'
        with patch.object(release, 'api', side_effect=self.api):
            request = self.package(core_controller=b'stale Core HTML')
            with self.assertRaises(AssertionError):
                prepare.stage(request, output)
        self.assertFalse(output.exists())

    def test_partial_move_failure_removes_only_new_stage(self):
        output = self.root/'output'
        rename = Path.rename

        def fail_after_setup(path, target):
            if path.suffix == '.AppImage':
                raise OSError('fixture move failure')
            return rename(path, target)

        with patch.object(release, 'api', side_effect=self.api):
            request = self.package()
            with patch.object(Path, 'rename', fail_after_setup):
                with self.assertRaisesRegex(OSError, 'fixture move failure'):
                    prepare.stage(request, output)
        self.assertFalse(output.exists())
        self.assertTrue((self.root/'11.zip').is_file())


if __name__ == '__main__':
    unittest.main()
