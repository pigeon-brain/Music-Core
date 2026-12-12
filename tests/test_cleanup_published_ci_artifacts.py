import contextlib
import importlib.util
import io
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('artifact_cleanup', Path(__file__).parents[1]/'scripts/cleanup_published_ci_artifacts.py')
cleanup = importlib.util.module_from_spec(spec)
spec.loader.exec_module(cleanup)

class PublishedCopies(unittest.TestCase):
    def setUp(self):
        self.folder = tempfile.TemporaryDirectory()
        self.previous = Path.cwd()
        os.chdir(self.folder.name)
        self.addCleanup(os.chdir, self.previous)
        self.addCleanup(self.folder.cleanup)
        Path('.github/releases').mkdir(parents=True)
        self.deleted = []
        self.invalid = None
        self.extra = False
        self.legacy_checksums = True
        self.version = '0.4.5'
        for version in ['0.4.4', '0.4.5']:
            request = dict(version=version,publish=True,source_commit='a'*40,source_tree='b'*40,
                           windows=dict(id=10,run=1,sha256='c'*64),linux=dict(id=20,run=2,sha256='d'*64))
            Path('.github/releases',version+'.json').write_text(json.dumps(request))
        self.patch = patch.object(cleanup, 'api', self.api)
        self.patch.start()
        self.addCleanup(self.patch.stop)

    def api(self, endpoint, *, output=None, delete=False):
        if delete:
            self.deleted.append(endpoint)
            return
        if endpoint.startswith('/releases/tags/'):
            self.version = endpoint.rsplit('/v',1)[1]
            names = ['manifest.json','SHA256SUMS','player-update.json','player-update.sig',
                     f'MusicCore-{self.version}-dev.apk',f'MusicCore-{self.version}-Setup-x64.exe',f'MusicCore-{self.version}-x64.AppImage']+[f'fixture-{i}' for i in range(6)]
            if not self.legacy_checksums:
                names.remove('SHA256SUMS')
            self.manifest = dict(version=self.version,source_commit='a'*40,source_tree='b'*40,
                                 files=[dict(name=n,bytes=1,sha256='e'*64) for n in names if n not in ['manifest.json','SHA256SUMS']])
            self.raw = json.dumps(self.manifest).encode()
            self.digest = cleanup.hashlib.sha256(self.raw).hexdigest()
            return dict(tag_name='v'+self.version,draft=self.invalid=='draft',assets=[dict(name=n,id=i,state='uploaded',size=1,digest='sha256:'+(self.digest if n=='manifest.json' else 'e'*64)) for i,n in enumerate(names)])
        if endpoint.startswith('/git/ref/'):
            bad = self.invalid=='tag' or self.invalid=='second' and self.version=='0.4.5'
            return dict(object=dict(type='commit',sha=('f' if bad else 'a')*40))
        if output:
            output.write_bytes(self.raw + (b' ' if self.invalid=='manifest' else b''))
            return
        if endpoint.endswith('/artifacts?per_page=100'):
            run = int(endpoint.split('/')[3]);artifact = 10 if run==1 else 20
            names = ['musiccore-desktop-go-candidate'] if run==1 else ['musiccore-linux-core-player-candidate','musiccore-android-unsigned-candidate']
            rows = [dict(id=artifact+i,name=name,size_in_bytes=100,digest='sha256:'+('c' if run==1 else 'd')*64,workflow_run=dict(id=run,head_sha=('f' if self.invalid=='artifact' else 'a')*40)) for i,name in enumerate(names)]
            if self.extra:rows.append(dict(id=99,name='unrelated-artifact'))
            return dict(total_count=len(rows),artifacts=rows)
        if endpoint.startswith('/actions/runs/'):
            return dict(head_sha='a'*40,conclusion='failure' if self.invalid=='run' else 'success')
        raise AssertionError(endpoint)

    def execute(self, versions, apply=True):
        Path('request.json').write_text(json.dumps(dict(versions=versions)))
        with patch.object(cleanup.sys,'argv',['cleanup','request.json',*(['--apply'] if apply else [])]),contextlib.redirect_stdout(io.StringIO()):
            cleanup.main()

    def test_verified_copies_only_and_dry_run(self):
        self.extra=True
        self.execute(['0.4.5'],apply=False)
        self.assertEqual(self.deleted,[])
        self.execute(['0.4.5'])
        self.assertEqual(self.deleted,['/actions/artifacts/10','/actions/artifacts/20','/actions/artifacts/21'])

    def test_invalid_evidence_prevents_every_deletion(self):
        for invalid in ['draft','tag','manifest','run','artifact']:
            with self.subTest(invalid=invalid):
                self.invalid=invalid
                with self.assertRaises(AssertionError):self.execute(['0.4.5'])
                self.assertEqual(self.deleted,[])

    def test_manifest_digests_are_required_without_a_standalone_checksum_file(self):
        self.legacy_checksums = False
        self.invalid = 'manifest'
        with self.assertRaises(AssertionError):
            self.execute(['0.4.5'])
        self.assertEqual(self.deleted, [])
        self.invalid = None
        self.execute(['0.4.5'])
        self.assertEqual(self.deleted, ['/actions/artifacts/10', '/actions/artifacts/20', '/actions/artifacts/21'])

    def test_second_invalid_release_does_not_delete_first_verified_group(self):
        self.invalid='second'
        with self.assertRaises(AssertionError):self.execute(['0.4.4','0.4.5'])
        self.assertEqual(self.deleted,[])

    def test_superseded_inventory_keeps_unrelated_pending_and_newer_sources(self):
        def artifact(identity,source='a'*40,**patches):
            return dict(id=identity,name='musiccore-desktop-go-candidate',size_in_bytes=100,created_at='2026-01-01T00:00:00Z',workflow_run=dict(id=identity,head_branch='main',head_sha=source))|patches
        rows=[artifact(1),artifact(2,'f'*40),artifact(3),artifact(4,name='unrelated-artifact'),artifact(5,created_at='2026-03-01T00:00:00Z')]
        def api(endpoint,**kwargs):
            if endpoint.startswith('/releases/tags/'):
                return dict(published_at='2026-02-01T00:00:00Z')
            if endpoint.startswith('/actions/artifacts?'):
                return dict(artifacts=rows)
            if endpoint.startswith('/compare/'):
                return dict(status='behind')
            if endpoint.startswith('/actions/runs/'):
                return dict(head_sha='a'*40,status='in_progress' if endpoint.endswith('/3') else 'completed')
            raise AssertionError(endpoint)
        with patch.object(cleanup,'candidates',return_value=[]),patch.object(cleanup,'api',api):
            selected=cleanup.superseded('0.4.5',Path(self.folder.name))
        self.assertEqual([r['id'] for r in selected],[1])

if __name__=='__main__':unittest.main()
