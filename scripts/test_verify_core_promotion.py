from contextlib import redirect_stdout
import hashlib
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import io
import json
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import tempfile
from threading import Thread
import unittest
from unittest.mock import patch

import verify_core_promotion as promotion


def digest(value):
    return hashlib.sha256(value).hexdigest()


@unittest.skipUnless(Path('/proc/self/exe').exists(), 'Linux procfs required')
class PromotionTest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.binary = self.root/'bin/music-core-go'
        self.binary.parent.mkdir()
        shutil.copy2(sys.executable, self.binary)
        self.process = subprocess.Popen([self.binary, '-c', 'import time; time.sleep(30)'])
        self.addCleanup(self.process.wait)
        self.addCleanup(self.process.terminate)
        self.controller = self.root/'controller'
        self.controller.mkdir()
        self.page = self.controller/'index.html'
        self.page.write_bytes(b'html')
        build = {'source_commit': 'a'*40, 'source_tree': 'b'*40, 'version': '0.5.2'}
        self.build_path = self.root/'BUILD.json'
        self.build_path.write_text(json.dumps({**build, 'target': 'linux/amd64'}))
        self.old = {**build, 'binary_sha256': digest(self.binary.read_bytes()),
                    'controller_files': [{'path': 'index.html', 'bytes': 4, 'sha256': digest(b'html')}]}
        self.plan = self.root/'plan.json'
        self.plan.write_text(json.dumps({'schema_version': 1, 'old': self.old,
                                         'new': {**self.old, 'version': '0.5.3'}}))
        self.pin = digest(self.plan.read_bytes())

    def verify(self, stage='preflight', pin=None, extra=()):
        output = io.StringIO()
        with redirect_stdout(output):
            result = promotion.main(['--stage', stage, '--plan', str(self.plan),
                                     '--expected-plan-sha256', pin or self.pin, '--pid', str(self.process.pid),
                                     '--package-root', str(self.root), '--controller-root', str(self.controller), *extra])
        self.assertNotIn(str(self.root), output.getvalue())
        return result, json.loads(output.getvalue())

    def test_checks_the_pinned_stage_and_reports_no_paths(self):
        code, receipt = self.verify()
        self.assertEqual(code, 0)
        self.assertEqual(receipt['binary_sha256'], self.old['binary_sha256'])
        self.assertEqual(receipt['plan_sha256'], self.pin)
        self.assertEqual(receipt['controller_files'], 1)
        self.assertEqual(self.verify('postflight')[1]['failure'], 'package_build_identity_mismatch')
        self.plan.write_bytes(self.plan.read_bytes() + b'\n')
        self.assertEqual(self.verify()[1]['failure'], 'expected_plan_digest_mismatch')

    def test_web_missing_and_tampered(self):
        self.page.write_bytes(b'evil')
        self.assertEqual(self.verify()[1]['failure'], 'controller_file_mismatch')
        self.page.unlink()
        self.assertEqual(self.verify()[1]['failure'], 'controller_inventory_mismatch')
        self.page.symlink_to(self.plan)
        self.assertEqual(self.verify()[1]['failure'], 'invalid_controller_file')

    def test_same_bytes_at_a_different_inode_cannot_replace_the_running_executable(self):
        replacement = self.binary.with_name('replacement')
        shutil.copy2(self.binary, replacement)
        replacement.replace(self.binary)
        self.assertEqual(self.verify()[1]['failure'], 'running_executable_inode_mismatch')

    def test_process_change_during_controller_read_is_rejected(self):
        with patch.object(promotion, 'process_starttime', side_effect=[123, 124]):
            self.assertEqual(self.verify()[1]['failure'], 'process_changed')

    def test_process_change_during_http_read_invalidates_serving_receipt(self):
        build = json.loads(self.build_path.read_text())
        self.build_path.write_text(json.dumps({**build, 'version': '0.5.3'}))
        with patch.object(promotion, 'process_starttime', side_effect=[123, 123, 123, 124]):
            with patch.object(promotion, 'verify_http', return_value={'http_checked': True}) as verify_http:
                code, receipt = self.verify('postflight', extra=('--http-base-url', 'http://127.0.0.1'))
        verify_http.assert_called_once()
        self.assertEqual(code, 1)
        self.assertEqual(receipt['failure'], 'process_changed')
        self.assertFalse(receipt['http_checked'])

    def test_executable_replaced_during_controller_read_is_rejected(self):
        verify_controller = promotion.verify_controller

        def replace_after_read(*args):
            digest = verify_controller(*args)
            replacement = self.binary.with_name('replacement')
            shutil.copy2(self.binary, replacement)
            replacement.replace(self.binary)
            return digest

        with patch.object(promotion, 'verify_controller', side_effect=replace_after_read):
            self.assertEqual(self.verify()[1]['failure'], 'running_executable_changed')

    def test_legacy_preflight_requires_both_external_proofs(self):
        self.build_path.write_text(json.dumps({'source_tree': self.old['source_tree'], 'target': 'linux/amd64'}))
        self.assertEqual(self.verify()[1]['failure'], 'package_build_identity_mismatch')
        archive = self.root/'runtime.tar.gz'
        with tarfile.open(archive, 'w:gz') as tar:
            for path in (self.build_path, self.binary, self.page):
                tar.add(path, arcname=path.relative_to(self.root))
        archive_pin = digest(archive.read_bytes())
        record = {key: self.old[key] for key in ('source_commit', 'source_tree', 'version', 'binary_sha256')}
        record.update(server_and_web_deployed=True, runtime_sha256=archive_pin)
        receipt = self.root/'deployment.json'
        receipt.write_text(json.dumps(record))
        plan = json.loads(self.plan.read_text())
        plan.update(schema_version=2, legacy_old={'archive_sha256': archive_pin,
                                                   'deployment_receipt_sha256': digest(receipt.read_bytes())})
        self.plan.write_text(json.dumps(plan))
        self.pin = digest(self.plan.read_bytes())
        legacy_args = ('--legacy-old-archive', str(archive), '--legacy-old-receipt', str(receipt))
        self.assertEqual(self.verify()[1]['failure'], 'legacy_proof_required_or_unexpected')
        code, result = self.verify(extra=legacy_args)
        self.assertEqual(code, 0)
        self.assertEqual(result['identity_source'], 'legacy_archive_and_deployment_receipt')
        self.assertEqual(result['legacy_proof'], plan['legacy_old'])
        self.assertEqual(self.verify('postflight', extra=legacy_args)[1]['failure'],
                         'legacy_proof_required_or_unexpected')
        self.assertEqual(self.verify('postflight')[1]['failure'], 'package_build_identity_mismatch')
        with archive.open('ab') as stream:
            stream.write(b'modified')
        self.assertEqual(self.verify(extra=legacy_args)[1]['failure'], 'legacy_archive_digest_mismatch')
        receipt.write_text(json.dumps({**record, 'version': '9.9.9'}))
        self.assertEqual(self.verify(extra=legacy_args)[1]['failure'], 'legacy_receipt_digest_mismatch')
        plan['legacy_old']['deployment_receipt_sha256'] = digest(receipt.read_bytes())
        self.plan.write_text(json.dumps(plan))
        self.pin = digest(self.plan.read_bytes())
        self.assertEqual(self.verify(extra=legacy_args)[1]['failure'], 'legacy_receipt_identity_mismatch')

    def test_http_postflight_verifies_body_types_and_credentials(self):
        routes = {
            '/health': (200, 'application/json', b'{"status":"ok","mode":"standalone-migration",'
                        b'"database":"postgresql","python_fallback":false}'),
            '/api/status': (200, 'application/json', b'{"admin":true,"auth_mode":"token"}'),
            '/': (200, 'text/html; charset=utf-8', b'html'),
        }
        requests = []

        class Handler(BaseHTTPRequestHandler):
            def do_GET(self):
                requests.append((self.path, self.headers.get('Authorization')))
                code, content_type, body = routes.get(self.path, (404, 'text/plain', b''))
                self.send_response(code)
                self.send_header('Content-Type', content_type)
                self.send_header('Content-Length', str(len(body)))
                if code == 302:
                    self.send_header('Location', '/redirect-target')
                self.end_headers()
                if body:
                    self.wfile.write(body)

            def log_message(self, *args):
                pass

        server = ThreadingHTTPServer(('127.0.0.1', 0), Handler)
        self.addCleanup(server.server_close)
        thread = Thread(target=server.serve_forever, kwargs={'poll_interval': 0.01}, daemon=True)
        thread.start()
        self.addCleanup(thread.join)
        self.addCleanup(server.shutdown)
        origin = f'http://127.0.0.1:{server.server_port}'
        config = self.root/'service.env'
        token = 'synthetic-token-for-fixture-check'
        config.write_text(f'IGNORED=unrelated\nMUSIC_CORE_TOKEN="{token}"\n')
        config.chmod(0o600)
        build = json.loads(self.build_path.read_text())
        self.build_path.write_text(json.dumps({**build, 'version': '0.5.3'}))
        args = ('--http-base-url', origin, '--http-credential-file', str(config))
        self.assertEqual(self.verify()[1]['http_checked'], False)
        self.assertEqual(self.verify(extra=args)[1]['failure'], 'invalid_http_stage')
        code, receipt = self.verify('postflight', extra=args)
        self.assertEqual(code, 0, receipt)
        self.assertTrue(receipt['http_checked'] and receipt['http_auth_checked'])
        self.assertEqual(receipt['http_controller_files'], 1)
        self.assertEqual(requests, [('/health', None), ('/api/status', 'Bearer '+token), ('/', None)])
        self.assertNotIn(token, json.dumps(receipt))
        for response, error in (
            ((302, 'text/html', b''), 'http_unexpected_status'),
            ((200, 'application/json', b'html'), 'http_content_type_mismatch'),
            ((200, 'text/html', b'stale'), 'http_body_too_large'),
            ((200, 'text/html', b'evil'), 'http_controller_file_mismatch'),
        ):
            routes['/'] = response
            _, receipt = self.verify('postflight', extra=args)
            self.assertEqual(receipt['failure'], error)
            self.assertFalse(receipt['http_checked'])
        self.assertNotIn(('/redirect-target', None), requests)

    def test_http_paths_and_origins_cannot_escape_the_served_routes(self):
        self.assertEqual(promotion.controller_route('index.html'), '/')
        self.assertEqual(promotion.controller_route('Unicode-LICENSE.txt'), '/Unicode-LICENSE.txt')
        self.assertEqual(promotion.controller_route('assets/icons/logo.png'), '/assets/icons/logo.png')
        self.assertIsNone(promotion.controller_route('private-metadata.json'))
        for path in ('assets/../health.js', 'assets/name.js?q=x', 'assets/name.js#x',
                     'assets/%2e%2e/name.js', 'assets/main.js.map', 'assets//file.js'):
            with self.subTest(path=path), self.assertRaisesRegex(promotion.VerificationError, 'invalid_public_controller_path'):
                promotion.controller_route(path)
        for url in ('http://localhost', 'http://192.0.2.1', 'https://example.invalid/?q=x',
                    'https://example.invalid/#', 'https://user@example.invalid', 'https://example.invalid/%2F'):
            with self.subTest(url=url), self.assertRaisesRegex(promotion.VerificationError, 'invalid_http_origin'):
                promotion.http_connection(url)
