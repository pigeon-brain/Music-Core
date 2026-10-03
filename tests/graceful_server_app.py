"""Isolated subprocess fixture; never loaded by production entrypoints."""
import argparse
import asyncio
import signal
import sys
import threading
from pathlib import Path

import psutil
import uvicorn
from core.api import create_app
from core.server import CoreServer
from core.settings import Settings


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('directory')
    parser.add_argument('--port', type=int, required=True)
    parser.add_argument('--plain', action='store_true')
    args = parser.parse_args()
    directory = Path(args.directory)
    song = directory / 'music' / 'song.wav'
    app = create_app(Settings('sqlite:///' + (directory/'core.db').as_posix(),
        'graceful-shutdown-isolated-test-token', [directory/'music'],
        artwork_precache=False, artwork_cache_dir=str(directory/'artwork'),
        transcode_cache_dir=str(directory/'transcodes')))

    @app.get('/test/resources')
    def resources():
        return {'subscribers': len(app.state.playback.events.subscribers),
            'audio_open_files': sum(Path(item.path).resolve() == song.resolve()
                for item in psutil.Process().open_files())}

    class SlowAudio:
        # Exercise the real authenticated FileResponse with a finite slow reader.
        def __init__(self, app): self.app = app
        async def __call__(self, scope, receive, send):
            async def paced(message):
                if message['type'] == 'http.response.body' and message.get('body'):
                    await asyncio.sleep(0.04)
                await send(message)
            await self.app(scope, receive, paced if scope.get('path','').endswith('/stream') else send)

    app.add_middleware(SlowAudio)
    config = uvicorn.Config(app, host='127.0.0.1', port=args.port,
        access_log=False, proxy_headers=False, log_level='info', http='h11')
    server = uvicorn.Server(config) if args.plain else CoreServer(config, playback_events=app.state.playback.events)

    def control():
        if sys.stdin.readline().strip() == 'SIGTERM':
            # A real signal, including on Windows where parent terminate() is abrupt.
            signal.raise_signal(signal.SIGTERM)

    threading.Thread(target=control, daemon=True).start()
    server.run()


if __name__ == '__main__':
    main()
