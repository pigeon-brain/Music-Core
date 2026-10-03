"""Compress queue/status JSON only. Never buffer or compress audio/Range streams."""
from starlette.middleware.gzip import GZipMiddleware


class PlaybackCompression:
    def __init__(self, app):
        self.app = app
        self.compressed = GZipMiddleware(app, minimum_size=2048, compresslevel=1)

    async def __call__(self, scope, receive, send):
        path = scope.get('path', '')
        target = self.compressed if scope['type'] == 'http' and path.startswith('/api/playback/') and path != '/api/playback/events' else self.app
        await target(scope, receive, send)
