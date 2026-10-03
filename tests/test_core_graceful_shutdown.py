import asyncio
import hashlib
import http.client
import json
import os
import socket
import sqlite3
import subprocess
import sys
import time
import wave
from pathlib import Path
from types import SimpleNamespace
from uuid import uuid4

import httpx
import pytest
from fastapi import FastAPI, HTTPException
from starlette.requests import ClientDisconnect

from core.playback_events import PlaybackEvents


TOKEN = 'graceful-shutdown-isolated-test-token'
ROOT = Path(__file__).resolve().parents[1]


def fingerprint(path):
    with sqlite3.connect(path) as db:
        tables = [name for name, in db.execute("SELECT name FROM sqlite_master WHERE type='table' ORDER BY name")]
        return {name: hashlib.sha256(repr(sorted(db.execute('SELECT * FROM "' + name.replace('"','""') + '"').fetchall(), key=repr)).encode()).hexdigest()
            for name in tables}


@pytest.fixture
def subprocess_core(tmp_path):
    pytest.importorskip('psutil', reason='isolated audio descriptor inspection requires psutil')
    music = tmp_path/'music'; music.mkdir()
    song = music/'song.wav'
    with wave.open(str(song), 'wb') as out:
        out.setparams((1, 2, 8000, 0, 'NONE', 'not compressed'))
        out.writeframes(b'\x00\x00' * 8000 * 120)
    children = []

    def start(plain=False):
        with socket.socket() as sock:
            sock.bind(('127.0.0.1',0)); port = sock.getsockname()[1]
        log = (tmp_path/('plain.log' if plain else 'core.log')).open('w+', encoding='utf-8')
        process = subprocess.Popen([sys.executable, str(ROOT/'tests/graceful_server_app.py'), str(tmp_path), '--port', str(port),
            *(['--plain'] if plain else [])], cwd=ROOT, env={**os.environ, 'PYTHONPATH':str(ROOT)}, stdin=subprocess.PIPE, stdout=log, stderr=log, text=True,
            creationflags=subprocess.CREATE_NO_WINDOW if os.name=='nt' else 0)
        children.append((process, log))
        client = httpx.Client(base_url=f'http://127.0.0.1:{port}', headers={'Authorization':'Bearer '+TOKEN}, timeout=5)
        deadline = time.monotonic()+15
        while time.monotonic()<deadline:
            try:
                if client.get('/health').status_code==200: break
            except httpx.HTTPError: pass
            assert process.poll() is None, 'isolated server exited before health'
            time.sleep(0.05)
        else: pytest.fail('isolated server health timeout')
        return process, client, port, log

    yield start, tmp_path, song
    for process, log in children:
        if process.poll() is None:
            # Cleanup applies only to the child PID created by this fixture.
            process.kill(); process.wait(timeout=5)
        log.close()


def open_sse(port):
    connection = http.client.HTTPConnection('127.0.0.1',port,timeout=5)
    connection.request('GET','/api/playback/events',headers={'Authorization':'Bearer '+TOKEN})
    response = connection.getresponse()
    assert response.status==200 and response.getheader('X-Accel-Buffering')=='no'
    assert response.readline()==b'event: ready\n'
    assert response.readline()==b'data: {}\n'
    assert response.readline()==b'\n'
    return connection, response


def terminate(process):
    process.stdin.write('SIGTERM\n'); process.stdin.flush()


def log_text(log):
    log.flush(); log.seek(0); return log.read()


def test_plain_uvicorn_reproduces_wait_but_core_drains_idle_notifications(subprocess_core):
    start, directory, song = subprocess_core
    process, client, port, log = start(plain=True)
    connection, response = open_sse(port)
    terminate(process)
    time.sleep(0.6)
    assert process.poll() is None
    assert 'Waiting for connections to close' in log_text(log)
    response.close(); connection.close(); client.close()
    process.wait(timeout=5)

    process, client, port, log = start()
    state = client.put('/api/playback/current').json()
    claim = client.post(f"/api/playback/sessions/{state['id']}/output/claim",json={
        'command_id':str(uuid4()),'expected_version':state['version'],'client_id':str(uuid4()),'label':'Isolated idle output'})
    assert claim.status_code==200
    before = fingerprint(directory/'core.db'); song_hash = hashlib.sha256(song.read_bytes()).digest()
    assert client.get('/api/playback/events',headers={'Authorization':'Bearer invalid'}).status_code==401
    connection, response = open_sse(port)
    assert client.get('/test/resources').json()['subscribers']==1
    started = time.monotonic(); terminate(process)
    assert response.read()==b''  # Normal HTTP body completion while the client stays open.
    process.wait(timeout=5)
    assert time.monotonic()-started<5
    assert 'Application shutdown complete' in log_text(log)
    assert 'timeout graceful shutdown exceeded' not in log_text(log)
    assert fingerprint(directory/'core.db')==before
    assert hashlib.sha256(song.read_bytes()).digest()==song_hash
    response.close(); connection.close(); client.close()


def test_shutdown_preserves_authenticated_audio_and_closes_descriptors(subprocess_core):
    start, directory, song = subprocess_core
    process, client, port, log = start()
    library = client.post('/api/libraries',json={'name':'Isolated','path':str(song.parent)}).json()['id']
    assert client.post(f'/api/libraries/{library}/scan').status_code==200
    asset_id = client.post('/api/catalog/query',json={}).json()['items'][0]['id']
    endpoint = f'/api/assets/{asset_id}/stream'
    assert client.get(endpoint,headers={'Authorization':'Bearer invalid'}).status_code==401
    assert client.head(endpoint).status_code==200
    with client.stream('GET',endpoint,headers={'Range':'bytes=4-127'}) as part:
        assert part.status_code==206 and part.read()==song.read_bytes()[4:128]
    with client.stream('GET',endpoint) as cancelled:
        assert next(cancelled.iter_bytes())
    deadline=time.monotonic()+4
    while client.get('/test/resources').json()['audio_open_files']:
        assert time.monotonic()<deadline
        time.sleep(0.05)
    connection, response = open_sse(port)
    before = fingerprint(directory/'core.db')
    expected = song.read_bytes()
    with client.stream('GET',endpoint) as audio:
        chunks=audio.iter_bytes(); first=next(chunks)
        assert client.get('/test/resources').json()['audio_open_files']==1
        terminate(process)
        assert response.read()==b''
        assert process.poll() is None  # Finite audio is still draining.
        actual=first+b''.join(chunks)
    assert actual==expected
    process.wait(timeout=5)
    assert 'Application shutdown complete' in log_text(log)
    assert 'Exception in ASGI application' not in log_text(log)
    assert fingerprint(directory/'core.db')==before
    assert hashlib.sha256(song.read_bytes()).digest()==hashlib.sha256(expected).digest()
    response.close(); connection.close(); client.close()


@pytest.mark.parametrize('spec,disconnect', [('2.3',True),('2.4',False)])
def test_notification_disconnect_and_failed_send_cleanup(spec,disconnect):
    async def run():
        events=PlaybackEvents(); app=FastAPI()
        events.install(app, lambda: SimpleNamespace(user_id='owner'))
        route=next(route for route in app.routes if route.path=='/api/playback/events')
        scope={'type':'http','method':'GET','path':route.path,'headers':[], 'asgi':{'spec_version':spec}}
        from starlette.requests import Request
        yielded=asyncio.Event()
        async def send(message):
            if message['type']=='http.response.body':
                yielded.set()
                if not disconnect: raise OSError('isolated disconnected socket')
        async def receive():
            await yielded.wait()
            return {'type':'http.disconnect'}
        response=await route.endpoint(Request(scope,receive),SimpleNamespace(user_id='owner'))
        try: await response(scope,receive,send)
        except ClientDisconnect: pass
        assert not events.subscribers
    asyncio.run(run())


def test_shutdown_wins_over_queued_notifications_and_auth_remains_required():
    async def run():
        events=PlaybackEvents(); app=FastAPI(); events.install(app, lambda:SimpleNamespace(user_id='owner'))
        route=next(route for route in app.routes if route.path=='/api/playback/events')
        from starlette.requests import Request
        request=Request({'type':'http','headers':[]})
        response=await route.endpoint(request,SimpleNamespace(user_id='owner'))
        iterator=response.body_iterator
        assert (await anext(iterator)).startswith('event: ready')
        view={'id':'session','version':1,'transport_revision':1,'seek_revision':1,'observed_state':'paused','position':0,
              'output':{'id':'output','generation':1,'connected':True}}
        events.publish('owner',view); events.close(); events.close()
        await asyncio.sleep(0)
        with pytest.raises(StopAsyncIteration): await anext(iterator)
        assert not events.subscribers
        with pytest.raises(HTTPException) as error:
            await route.endpoint(request,SimpleNamespace(user_id='owner'))
        assert error.value.status_code==503
    asyncio.run(run())


def test_notifications_keep_latest_view_and_user_scope_before_shutdown():
    async def run():
        events=PlaybackEvents(); app=FastAPI(); events.install(app, lambda:SimpleNamespace(user_id='owner'))
        route=next(route for route in app.routes if route.path=='/api/playback/events')
        from starlette.requests import Request
        async def receive(): await asyncio.Event().wait()
        request=Request({'type':'http','headers':[]},receive)
        streams=[]
        for owner in ('owner','other'):
            response=await route.endpoint(request,SimpleNamespace(user_id=owner))
            streams.append(response.body_iterator)
            assert 'event: ready' in await anext(streams[-1])
        view={'id':'session','version':1,'transport_revision':1,'seek_revision':1,'observed_state':'paused','position':0,
              'output':{'id':'output','generation':1,'connected':True}}
        events.publish('owner',view)
        events.publish('owner',{**view,'version':2})
        await asyncio.sleep(0)
        message=await asyncio.wait_for(anext(streams[0]),timeout=1)
        assert message.startswith('event: changed') and '"version":2' in message
        with events.lock:
            other_queue=next(queue for owner,_,queue in events.subscribers if owner=='other')
        assert other_queue.empty()
        for stream in streams: await stream.aclose()
        assert not events.subscribers
    asyncio.run(run())
