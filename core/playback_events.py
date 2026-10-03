"""Bounded change notifications. Subscribers hydrate only after a changed view."""
import asyncio
import json
from collections import OrderedDict
from threading import Lock
from time import monotonic
from fastapi import Depends, HTTPException, Request
from fastapi.responses import StreamingResponse


class PlaybackEvents:
    def __init__(self):
        self.lock = Lock(); self.views = OrderedDict(); self.subscribers = set(); self.closed = False

    def close(self):
        """Finish notifications before the ASGI server waits for open responses."""
        with self.lock:
            self.closed = True
            subscribers = list(self.subscribers)
        for _, loop, queue in subscribers:
            def finish(queue=queue):
                if queue.full(): queue.get_nowait()
                queue.put_nowait(None)
            try: loop.call_soon_threadsafe(finish)
            except RuntimeError: pass

    def publish(self, user, view):
        key = (user, view['id'])
        output = view['output']
        fingerprint = (view['version'], view.get('queue_version'), view['transport_revision'], view['seek_revision'],
            view['observed_state'], round(view['position']), output['id'], output['generation'], output['connected'])
        with self.lock:
            if self.closed: return
            previous = self.views.get(key); self.views[key] = fingerprint; self.views.move_to_end(key)
            while len(self.views) > 1024: self.views.popitem(last=False)
            if previous == fingerprint: return
            subscribers = [(loop, queue) for owner, loop, queue in self.subscribers if owner == user]
        message = dict(session_id=view['id'], version=view['version'], transport_revision=view['transport_revision'],
            queue_version=view.get('queue_version'), output_id=output['id'], position=round(view['position']))
        for loop, queue in subscribers:
            def deliver(queue=queue):
                # A publication scheduled before close must not replace its sentinel.
                if self.closed: return
                if queue.full(): queue.get_nowait()
                queue.put_nowait(message)
            try:
                loop.call_soon_threadsafe(deliver)
            except RuntimeError:
                # A disconnected subscriber can close between publishing and
                # scheduling. It must not fail the playback command.
                pass

    def install(self, app, auth):
        @app.get('/api/playback/events')
        async def events(request: Request, actor=Depends(auth)):
            with self.lock:
                if self.closed:
                    raise HTTPException(503, '재생 알림 서비스가 종료 중입니다.', headers={'Retry-After': '1'})
            async def stream():
                queue = asyncio.Queue(maxsize=1); subscription = (actor.user_id, asyncio.get_running_loop(), queue)
                with self.lock:
                    if self.closed: return
                    self.subscribers.add(subscription)
                try:
                    checked=monotonic()
                    yield 'event: ready\ndata: {}\n\n'
                    while not self.closed and not await request.is_disconnected():
                        if monotonic()-checked>=15:
                            from starlette.concurrency import run_in_threadpool
                            try: await run_in_threadpool(auth,request,request.headers.get('authorization'))
                            except Exception: break
                            checked=monotonic()
                        try:
                            message = await asyncio.wait_for(queue.get(), 15)
                            if message is None: break
                            yield 'event: changed\ndata: ' + json.dumps(message, separators=(',', ':')) + '\n\n'
                        except asyncio.TimeoutError:
                            # Also bounds notification delay for expiry/external DB changes.
                            yield 'event: heartbeat\ndata: {}\n\n'
                finally:
                    with self.lock: self.subscribers.discard(subscription)
            return NotificationResponse(stream(), media_type='text/event-stream', headers={
                'Cache-Control':'private, no-store', 'X-Accel-Buffering':'no'})


class NotificationResponse(StreamingResponse):
    async def __call__(self, scope, receive, send):
        try:
            await super().__call__(scope, receive, send)
        finally:
            # ASGI 2.4 can fail send while the generator is suspended at yield.
            # Close explicitly so subscription cleanup never waits for GC.
            await self.body_iterator.aclose()
