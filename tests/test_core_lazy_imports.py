"""Fresh-process checks; test clients themselves import optional HTTP libraries."""
import json
from pathlib import Path
import subprocess
import sys
import textwrap


def test_local_startup_routes_and_requests_keep_optional_workers_unloaded(tmp_path):
    script = textwrap.dedent('''
        import asyncio, base64, hashlib, json, secrets, sys
        from pathlib import Path
        from core.api import create_app
        from core.settings import Settings
        directory = Path(sys.argv[1])
        secret = secrets.token_hex(24)
        app = create_app(Settings('sqlite:///' + (directory/'library.db').as_posix(), secret, [],
            artwork_cache_dir=str(directory/'artwork'), transcode_cache_dir=str(directory/'transcode')))
        optional = ('PIL.Image', 'cryptography.fernet', 'httpx')
        def assert_unloaded():
            assert not any(name in sys.modules for name in optional), [name for name in optional if name in sys.modules]
        assert_unloaded()
        assert len(app.routes) >= 108
        assert app.openapi_schema is None
        async def request(path, method='GET', body=b''):
            messages = []
            async def receive():
                return {'type':'http.request', 'body':body, 'more_body':False}
            async def send(message):
                messages.append(message)
            await app({'type':'http', 'asgi':{'version':'3.0'}, 'http_version':'1.1', 'method':method,
                'scheme':'http', 'path':path, 'raw_path':path.encode(), 'query_string':b'', 'root_path':'',
                'headers':[(b'authorization', ('Bearer '+secret).encode()), (b'content-type', b'application/json')],
                'client':('127.0.0.1',1), 'server':('127.0.0.1',0)}, receive, send)
            assert messages[0]['status'] == 200, messages[0]
            return json.loads(b''.join(message.get('body',b'') for message in messages))
        async def verify():
            async with app.router.lifespan_context(app):
                await request('/health')
                await request('/api/status')
                result = await request('/api/catalog/query', 'POST', b'{}')
                assert result['items'] == []
                assert_unloaded()
                from cryptography.fernet import Fernet
                domains = [(app.state.sources, b'music-core:source-credentials:v1\\0', ['library','password']),
                           (app.state.source_playlist_sync, b'music-core:playlist-user-credentials:v1\\0', ['playlist','source','user','password'])]
                for service, domain, fields in domains:
                    assert 'cipher' not in service.__dict__
                    token = service.seal(*fields)
                    standard = Fernet(base64.urlsafe_b64encode(hashlib.sha256(domain+secret.encode()).digest()))
                    assert json.loads(standard.decrypt(token.encode())) == fields
                    assert service.cipher is service.cipher
        asyncio.run(verify())
        app.state.engine.dispose()
        print(json.dumps({'routes':len(app.routes), 'local_requests':True, 'encrypted_contracts':True}))
    ''')
    result = subprocess.run([sys.executable, '-c', script, str(tmp_path)],
                            cwd=Path(__file__).resolve().parents[1], capture_output=True, text=True, timeout=30)
    assert result.returncode == 0, result.stderr
    assert json.loads(result.stdout)['encrypted_contracts']
