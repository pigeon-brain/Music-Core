from copy import deepcopy

import pytest
from fastapi.testclient import TestClient

from core.api import create_app
from core.settings import Settings
from conftest import make_song


@pytest.fixture
def trusted_app(tmp_path):
    music = tmp_path / 'music'
    music.mkdir()
    settings = Settings(f"sqlite:///{tmp_path / 'access.db'}", 'a-server-only-secret-for-tests', [music],
        local_origins=['http://127.0.0.1:8780', 'http://localhost:8780'],
        tailscale_origins=['https://tail-example.ts.net:8443'],
        tailscale_user_ids=['42'], tailscale_node_ids=['n-approved-tagged'])
    app = create_app(settings)
    yield app, music
    app.state.engine.dispose()


def source_headers(**extra):
    return {'X-Forwarded-For': '100.90.80.70', 'X-Forwarded-Host': 'tail-example.ts.net:8443',
            'X-Forwarded-Proto': 'https', 'X-Music-Core-Request': 'controller', **extra}


def identity(**node):
    return {'Node': {'ID': 7, 'StableID': 'n-owner-device', 'User': 42,
                     'Addresses': ['100.90.80.70/32'], 'KeyExpiry': '2999-01-01T00:00:00Z', **node},
            'UserProfile': {'ID': 42}}


def test_main_pc_enters_edits_and_plays_without_any_token(trusted_app):
    app, music = trusted_app
    make_song(music / 'one.wav')
    with TestClient(app, base_url='http://127.0.0.1:8780', client=('127.0.0.1', 10000)) as client:
        status = client.get('/api/status')
        assert status.status_code == 200 and status.json()['auth_mode'] == 'local'
        assert 'set-cookie' not in status.headers
        client.headers['X-Music-Core-Request'] = 'controller'
        library = client.post('/api/libraries', json={'name': 'Music', 'path': str(music)}).json()['id']
        assert client.post(f'/api/libraries/{library}/scan').status_code == 200
        song = client.post('/api/catalog/query', json={}).json()['items'][0]['id']
        saved = client.post('/api/playlists', json={'name': 'Mine', 'kind': 'STATIC', 'entries': [song]})
        assert saved.status_code == 201
        ticket = client.post(f'/api/assets/{song}/playback-ticket')
        assert ticket.status_code == 200
        assert client.get(ticket.json()['url'], headers={'Range': 'bytes=0-15'}).status_code == 206


@pytest.mark.parametrize('address', ['192.0.2.10', '100.90.80.70'])
def test_network_address_or_spoofed_headers_do_not_grant_access(trusted_app, address):
    app, _ = trusted_app
    with TestClient(app, base_url='http://127.0.0.1:8780', client=(address, 10000)) as client:
        assert client.get('/api/status').status_code == 401
        assert client.get('/api/status', headers=source_headers(**{'Tailscale-User-Login': 'owner@example.com'})).status_code == 401


def test_localhost_does_not_trust_rebinding_cross_origin_or_proxy_fallback(trusted_app):
    app, _ = trusted_app
    with TestClient(app, base_url='http://127.0.0.1:8780', client=('127.0.0.1', 10000)) as client:
        assert client.get('/api/status', headers={'Host': 'evil.invalid'}).status_code == 401
        assert client.get('/api/status', headers={'Origin': 'https://evil.invalid'}).status_code == 403
        assert client.get('/api/status', headers={'Sec-Fetch-Site': 'cross-site'}).status_code == 403
        assert client.get('/api/status', headers={'X-Forwarded-For': '127.0.0.1'}).status_code == 401
        assert client.get('/api/status', headers={'Tailscale-User-Login': 'fake'}).status_code == 401
        assert client.post('/api/catalog/query', json={}).status_code == 403
        assert client.post('/api/catalog/query', json={}, headers={'X-Music-Core-Request': 'controller', 'Origin': 'http://127.0.0.1:8780'}).status_code == 200


def test_tailscale_requires_verified_identity_and_configured_origin(trusted_app, monkeypatch):
    app, _ = trusted_app
    device = identity()
    monkeypatch.setattr(app.state.trusted_access, 'whois', lambda _: deepcopy(device))
    with TestClient(app, base_url='http://127.0.0.1:8780', client=('127.0.0.1', 10000), headers=source_headers()) as client:
        result = client.get('/api/status')
        assert result.status_code == 200 and result.json()['auth_mode'] == 'tailscale'
        assert client.post('/api/catalog/query', json={}, headers={'Origin': 'https://tail-example.ts.net:8443'}).status_code == 200
        assert client.get('/api/status', headers={'Tailscale-Funnel-Request': 'true'}).status_code == 401
        assert client.get('/api/status', headers={'X-Forwarded-Host': 'tail-example-2.ts.net'}).status_code == 401
        assert client.get('/api/status', headers={'Origin': 'https://evil.invalid'}).status_code == 403
        device['Node']['User'] = device['UserProfile']['ID'] = 99
        assert client.get('/api/status').status_code == 401
        device['Node']['User'] = device['UserProfile']['ID'] = 42
        device['Node']['Expired'] = True
        assert client.get('/api/status').status_code == 401
        device['Node']['Expired'] = False
        device['Node']['Addresses'] = ['100.80.70.60/32']
        assert client.get('/api/status').status_code == 401
    monkeypatch.setattr(app.state.trusted_access, 'whois', lambda _: None)
    with TestClient(app, base_url='http://127.0.0.1:8780', client=('127.0.0.1', 10000)) as client:
        assert client.get('/api/status', headers=source_headers()).status_code == 401


def test_only_explicitly_enrolled_tagged_device_is_trusted(trusted_app, monkeypatch):
    app, _ = trusted_app
    device = identity(Tags=['tag:server'])
    monkeypatch.setattr(app.state.trusted_access, 'whois', lambda _: device)
    with TestClient(app, base_url='http://127.0.0.1:8780', client=('127.0.0.1', 10000), headers=source_headers()) as client:
        assert client.get('/api/status').status_code == 401
        device['Node']['StableID'] = 'n-approved-tagged'
        assert client.get('/api/status').status_code == 200


def test_explicit_scoped_token_is_not_promoted_by_local_access(trusted_app):
    app, _ = trusted_app
    with TestClient(app, base_url='http://127.0.0.1:8780', client=('127.0.0.1', 10000), headers={'X-Music-Core-Request': 'controller'}) as client:
        guest = client.post('/api/tokens', json={'user_id': 'guest', 'library_ids': []}).json()
        status = client.get('/api/status', headers={'Authorization': f"Bearer {guest['token']}"}).json()
        assert status['user_id'] == 'guest' and status['admin'] is False
        assert status['auth_mode'] == 'token'
        assert client.get('/api/status', headers={'Authorization': 'Bearer invalid'}).status_code == 401


def test_serve_from_main_pc_checks_running_local_tailscale_identity(trusted_app, monkeypatch):
    import subprocess
    app, _ = trusted_app
    state = {'BackendState': 'Running', 'Self': {'ID': 'n-self', 'UserID': 42, 'TailscaleIPs': ['100.90.80.70']}}
    def command(*arguments):
        if arguments[0] == 'whois':
            raise subprocess.CalledProcessError(1, 'tailscale')
        assert arguments == ('status', '--json')
        return state
    access = app.state.trusted_access
    monkeypatch.setattr(access, 'command', command)
    assert access.authorized_node('100.90.80.70')
    assert not access.authorized_node('100.90.80.71')
    access.cache.clear()
    state['BackendState'] = 'Stopped'
    assert not access.authorized_node('100.90.80.70')
