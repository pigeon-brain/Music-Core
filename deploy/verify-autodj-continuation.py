"""Protocol-only output on isolated users; no real decoder or owner's session."""
import argparse
import json
import time
from pathlib import Path
from uuid import uuid4

import httpx
from sqlalchemy import delete, select

from core.models import ApiToken, MixRecipe, PlaybackCommandReceipt, PlaybackSession, database
from core.settings import Settings


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--in-process', action='store_true')
    parser.add_argument('--report', required=True)
    parser.add_argument('--seed', default='7b19bb06-2035-494f-b7ef-25eca7bcca2a')
    args = parser.parse_args()
    settings = Settings.from_env()
    engine, factory = database(settings.database_url)
    if args.in_process:
        from core.api import create_app
        from fastapi.testclient import TestClient
        app = create_app(settings)
        client = TestClient(app)
    else:
        client = httpx.Client(base_url='http://127.0.0.1:8780', timeout=45)
    user = 'verify_continuation_' + uuid4().hex
    headers = {'Authorization': 'Bearer ' + settings.admin_token}
    results = []

    def call(method, path, body=None):
        response = client.request(method, '/api' + path, headers=headers, json=body)
        assert response.status_code < 300, (path, response.status_code)
        return response.json()

    try:
        seed = call('POST', '/catalog/query', {'asset_ids': [args.seed], 'limit': 1})['items'][0]
        token = call('POST', '/tokens', {'user_id': user, 'library_ids': [seed['library_id']]})
        headers = {'Authorization': 'Bearer ' + token['token']}
        for source in ({'name': 'Library'}, {'name': 'AudioMuse', 'kind': 'sonic', 'seed_asset_id': args.seed}):
            saved = call('PUT', '/mix/recipes/' + str(uuid4()), {'name': 'Continuation verification', 'expected_version': 0,
                'recipe': {'count': 5, 'exclude_recent': 0, 'artist_gap': 0, 'album_gap': 0, 'sources': [source]}})
            state = call('POST', '/playback/sessions', {'id': str(uuid4()), 'name': source['name']})
            path = '/playback/sessions/' + state['id']
            def command(action, **kw):
                nonlocal state
                state = call('POST', path + '/commands', {'command_id': str(uuid4()), 'expected_version': state['version'], 'action': action, **kw})['session']
            command('replace', source={'asset_ids': [args.seed]}, play_when_ready=False)
            state = call('PUT', path + '/autodj', {'command_id': str(uuid4()), 'expected_version': state['version'],
                'enabled': True, 'recipe_id': saved['id'], 'target': 4, 'low_water': 0, 'sonic_seed_mode': 'current' if source.get('kind') else 'fixed'})['session']
            held = call('POST', path + '/output/claim', {'command_id': str(uuid4()), 'expected_version': state['version'],
                'client_id': str(uuid4()), 'label': 'Protocol verification; no audio'})
            state = held['session']
            sequence = 0
            def output(observed, position=0):
                nonlocal state, sequence
                sequence += 1
                body = {'generation': state['output']['generation'], 'lease_token': held['lease_token'], 'sequence': sequence,
                    'transport_revision': state['transport_revision'], 'entry_id': state['current_entry_id'], 'state': observed, 'position': position}
                result = call('POST', path + '/output/report', body)
                state = result['session']
                return body
            command('play')
            # An operating worker may prefill between play and ended; then use its
            # current tail. All operations remain confined to this temporary user.
            for attempt in range(5):
                state = call('GET', path)
                if state['current_entry_id'] != state['queue'][-1]['id']:
                    command('select', entry_id=state['queue'][-1]['id'])
                ended_body = output('ended', state['current']['track']['metadata']['duration'])
                if state['auto_dj']['waiting_until']:
                    break
            else:
                raise AssertionError('Could not observe natural tail exhaustion')
            before = state
            started = time.monotonic()
            if args.in_process:
                app.state.autodj.refill(state['id'])
            last_report = time.monotonic()
            while True:
                state = call('GET', path)
                if state['desired_state'] == 'playing':
                    break
                assert time.monotonic() - started < 25, state['auto_dj']['message']
                if time.monotonic() - last_report >= 3:
                    output('stopped')
                    last_report = time.monotonic()
                time.sleep(.15)
            elapsed = round((time.monotonic() - started) * 1000, 1)
            added = state['queue'][len(before['queue']):]
            assert len(added) == 5 and state['queue'][:len(before['queue'])] == before['queue']
            assert state['current_entry_id'] == added[0]['id'] and state['playback_id'] != before['playback_id']
            assert state['transport_revision'] == before['transport_revision'] + 1
            assert state['seek_revision'] == before['seek_revision'] + 1 and state['desired_position'] == 0
            assert state['auto_dj']['waiting_until'] is None
            assert state['output']['generation'] == before['output']['generation']
            assert not call('POST', path + '/output/report', ended_body)['accepted']
            output('loading')
            if source.get('kind'):
                assert all(e['origin']['method'] == 'sonic' and e['origin']['seed_asset_id'] == before['current']['asset_id'] for e in added)
            results.append({'source': source['name'], 'added': len(added), 'elapsed_ms': elapsed,
                'original_queue_preserved': True, 'first_new_entry_selected': True, 'same_output_generation': True, 'duplicate_ended_ignored': True})
            command('release_output')
        evidence = {'in_process': args.in_process, 'results': results, 'owner_modified': False, 'audio_output_verified': False}
    finally:
        with factory() as db:
            ids = select(PlaybackSession.id).where(PlaybackSession.owner_id == user)
            db.execute(delete(PlaybackCommandReceipt).where(PlaybackCommandReceipt.session_id.in_(ids)))
            db.execute(delete(PlaybackSession).where(PlaybackSession.owner_id == user))
            db.execute(delete(MixRecipe).where(MixRecipe.owner_id == user))
            db.execute(delete(ApiToken).where(ApiToken.user_id == user))
            db.commit()
        client.close()
        engine.dispose()
        if args.in_process:
            app.state.engine.dispose()
    Path(args.report).write_text(json.dumps(evidence, indent=2) + '\n')
    print(json.dumps(evidence))


if __name__ == '__main__':
    main()
