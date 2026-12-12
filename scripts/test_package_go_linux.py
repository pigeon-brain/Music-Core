from pathlib import Path
import subprocess
import tempfile
import unittest

from package_go_linux import source_identity


class PackageSourceIdentityTest(unittest.TestCase):
    def test_commit_tag_and_tree_use_committed_version(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)

            def git(*args):
                return subprocess.check_output(['git', *args], cwd=root, text=True).strip()

            git('init', '-q')
            git('config', 'user.name', 'Build Fixture')
            git('config', 'user.email', 'build@example.invalid')
            version = root/'VERSION'
            version.write_text('0.5.3\n', encoding='ascii')
            git('add', 'VERSION')
            git('commit', '-qm', 'Fixture snapshot')
            git('tag', '-am', 'Fixture tag', 'candidate')
            commit = git('rev-parse', 'HEAD')
            tree = git('rev-parse', 'HEAD^{tree}')
            version.write_text('9.9.9\n', encoding='ascii')

            expected = {'source_commit': commit, 'source_tree': tree, 'version': '0.5.3'}
            self.assertEqual(source_identity('HEAD', root), expected)
            self.assertEqual(source_identity('candidate', root), expected)
            self.assertEqual(source_identity(tree, root), {**expected, 'source_commit': None})
