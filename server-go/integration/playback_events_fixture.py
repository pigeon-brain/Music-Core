"""Pure fixtures from the actual Python PlaybackEvents (no DB or HTTP server)."""
import asyncio
from copy import deepcopy
import json
import math
from pathlib import Path
from types import SimpleNamespace

from fastapi import FastAPI, HTTPException
from starlette.requests import Request

from core.playback_events import PlaybackEvents


BASE = {'id': 'session', 'version': 1, 'queue_version': 1, 'transport_revision': 1,
        'seek_revision': 1, 'observed_state': 'paused', 'position': 0,
        'output': {'id': 'output', 'generation': 1, 'connected': True}}


def publish(owner='owner', **changes):
    return {'op': 'publish', 'owner': owner, 'view': {**deepcopy(BASE), **changes}}


async def fixture(name, steps, owners=('owner', 'other')):
    events = PlaybackEvents()
    subscriptions = {}
    for owner in owners:
        subscription = (owner, asyncio.get_running_loop(), asyncio.Queue(maxsize=1))
        subscriptions[owner] = subscription
        events.subscribers.add(subscription)
    result = {'name': name, 'owners': list(owners), 'steps': []}
    for operations in steps:
        for operation in operations:
            action = operation['op']
            if action == 'publish':
                events.publish(operation['owner'], deepcopy(operation['view']))
            elif action == 'fill':
                for index in range(operation['count']):
                    view = {**deepcopy(operation['view']), 'id': operation['prefix']+str(index)}
                    events.publish(operation['owner'], view)
            elif action == 'close':
                events.close()
            elif action == 'unsubscribe':
                events.subscribers.discard(subscriptions[operation['owner']])
            else:
                raise AssertionError(action)
        # Execute actual call_soon_threadsafe deliveries in their original order.
        await asyncio.sleep(0)
        queues = {}
        for owner, (_, _, queue) in subscriptions.items():
            pending = []
            while not queue.empty():
                message = queue.get_nowait()
                pending.append(None if message is None else json.dumps(message, separators=(',', ':')))
            queues[owner] = pending
        keys = list(events.views)
        result['steps'].append({'operations': operations, 'queues': queues,
                                'views': len(keys), 'subscribers': len(events.subscribers),
                                'closed': events.closed,
                                'oldest': keys[0] if keys else None,
                                'newest': keys[-1] if keys else None})
    events.close()
    await asyncio.sleep(0)
    return result


async def main():
    cases = []
    changes = [[publish()], [publish()],
               [publish(name='ignored', server_time='ignored', queue_count=123, current={'id': 'ignored'},
                        output={**BASE['output'], 'label': 'ignored', 'quality': {'codec': 'ignored'}})],
               [publish(position=0.49)], [publish(position=0.5)], [publish(position=0.51)],
               [publish(version=2)], [publish(queue_version=2)], [publish(transport_revision=2)],
               [publish(seek_revision=2)], [publish(observed_state='playing')],
               [publish(output={**BASE['output'], 'generation': 2})],
               [publish(output={**BASE['output'], 'connected': False})],
               [publish(output={**BASE['output'], 'id': None})],
               [publish('other')], [publish('unsubscribed')], [publish(id='different')]]
    cases.append(await fixture('fingerprint fields and owner scope', changes))
    for key, value in [('version', 2), ('queue_version', 2), ('transport_revision', 2),
                       ('seek_revision', 2), ('observed_state', 'playing'), ('position', 1),
                       ('output', {**BASE['output'], 'id': 'different'}),
                       ('output', {**BASE['output'], 'generation': 2}),
                       ('output', {**BASE['output'], 'connected': False})]:
        cases.append(await fixture('isolated fingerprint '+key+':'+str(value), [[publish()], [publish(**{key: value})]]))
    cases.append(await fixture('numeric tuple equality', [[publish()], [publish(version=1.0, queue_version=True)],
                  [publish(version=9007199254740992)], [publish(version=9007199254740992.0)],
                  [publish(version=9007199254740993)], [publish(version=9007199254740993.0)],
                  [publish(version=1.5)], [publish(version=1.5)]]))
    missing = publish()
    del missing['view']['queue_version']
    cases.append(await fixture('missing and null queue version', [[missing], [publish(queue_version=None)], [publish()]]))
    cases.append(await fixture('wire ASCII escapes', [[publish(id='세션\n🎵/"\\\x7f<>&\u2028',
                  output={**BASE['output'], 'id': 'É\r\t\b\f\x00\U0010ffff'})]]))
    positions = [-86400.5, -4.5, -3.5, -2.5, -1.5, -0.5, -0.0, 0, 0.5, 1.5, 2.5, 3.5, 4.5,
                 math.nextafter(0.5, 0), math.nextafter(0.5, 1), math.nextafter(1.5, 1),
                 math.nextafter(1.5, 2), 86399.5, 86400.5, 9007199254740993,
                 float(9007199254740993), 1e100, -1e100, 5e-324, True, False]
    cases.append(await fixture('bankers rounding and precision', [[publish(version=i, position=p)] for i, p in enumerate(positions)]))
    cases.append(await fixture('latest replacement per owner', [
        [publish(version=i) for i in range(20)]+[publish('other', version=i) for i in range(10)],
        [publish(version=21), publish('unsubscribed', version=99), publish(version=22)],
        [{'op': 'unsubscribe', 'owner': 'owner'}, publish(version=23), publish('other', version=10)],
    ]))
    cases.append(await fixture('close replaces pending publications', [
        [publish(), publish(version=2), {'op': 'close'}, publish(version=3)],
        [{'op': 'close'}, publish(version=4)],
        [{'op': 'unsubscribe', 'owner': 'owner'}, {'op': 'unsubscribe', 'owner': 'other'}],
    ]))
    cases.append(await fixture('LRU bound and equal fingerprint refresh', [
        [{'op': 'fill', 'owner': 'owner', 'prefix': 's', 'view': deepcopy(BASE), 'count': 1024}],
        [publish(id='s0')], [publish(id='s1024')], [publish(id='s0')], [publish(id='s1')],
        [publish('other', id='s0')], [publish(id='s2')],
    ]))

    events = PlaybackEvents()
    app = FastAPI()
    events.install(app, lambda: SimpleNamespace(user_id='owner'))
    route = next(route for route in app.routes if route.path == '/api/playback/events')
    request = Request({'type': 'http', 'headers': []})
    response = await route.endpoint(request, SimpleNamespace(user_id='owner'))
    ready = await anext(response.body_iterator)
    events.close()
    await asyncio.sleep(0)
    try:
        await anext(response.body_iterator)
        raise AssertionError('closed stream continued')
    except StopAsyncIteration:
        pass
    assert not events.subscribers
    try:
        await route.endpoint(request, SimpleNamespace(user_id='owner'))
        raise AssertionError('closed service accepted subscription')
    except HTTPException as exc:
        http = {'ready': ready, 'headers': dict(response.headers), 'closed_status': exc.status_code,
                'closed_detail': exc.detail, 'closed_headers': exc.headers}
    result = {'cases': cases, 'http': http}
    path = Path(__file__).resolve().parents[1] / 'playback_events_fixture.json'
    path.write_text(json.dumps(result, ensure_ascii=True, separators=(',', ':'))+'\n', encoding='utf-8')
    print(json.dumps({'cases': len(cases), 'steps': sum(len(case['steps']) for case in cases),
                      'publications': sum(operation.get('count', 1) for case in cases for step in case['steps']
                                          for operation in step['operations'] if operation['op'] in ('fill', 'publish'))}))


if __name__ == '__main__':
    asyncio.run(main())
