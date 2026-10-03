"""Core server lifecycle: drain notifications before waiting for media responses."""
import argparse

import uvicorn


class CoreServer(uvicorn.Server):
    def __init__(self, config, *, playback_events):
        super().__init__(config)
        self.playback_events = playback_events

    async def shutdown(self, sockets=None):
        # Uvicorn sends lifespan.shutdown only after open HTTP responses finish.
        # An SSE stream has no natural end. Audio responses keep Uvicorn's drain.
        self.playback_events.close()
        await super().shutdown(sockets=sockets)


def main():
    parser = argparse.ArgumentParser(description='Run Music Core with notification draining.')
    parser.add_argument('--host', default='127.0.0.1')
    parser.add_argument('--port', type=int, default=8780)
    parser.add_argument('--access-log', action=argparse.BooleanOptionalAction, default=False)
    parser.add_argument('--proxy-headers', action=argparse.BooleanOptionalAction, default=False)
    parser.add_argument('--forwarded-allow-ips', default='127.0.0.1')
    parser.add_argument('--timeout-graceful-shutdown', type=int, default=None)
    parser.add_argument('--log-level', choices=('critical', 'error', 'warning', 'info', 'debug', 'trace'), default='info')
    args = parser.parse_args()
    if not 0 <= args.port <= 65535:
        parser.error('--port must be 0..65535')
    if args.timeout_graceful_shutdown is not None and args.timeout_graceful_shutdown < 0:
        parser.error('--timeout-graceful-shutdown must be nonnegative')
    from .main import app
    config = uvicorn.Config(app, **vars(args))
    CoreServer(config, playback_events=app.state.playback.events).run()


if __name__ == '__main__':
    main()
