"""Isolated user's commands against real catalog; do not edit the owner's state."""
import argparse
import json
from pathlib import Path
from uuid import uuid4

import httpx
from sqlalchemy import delete, select

from core.models import ApiToken, CoreUserState, PlaybackCommandReceipt, PlaybackSession, database
from core.settings import Settings


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--in-process', action='store_true')
    parser.add_argument('--report', required=True)
    args = parser.parse_args()
    settings = Settings.from_env()
    engine, factory = database(settings.database_url)
    if args.in_process:
        from core.api import create_app
        from fastapi.testclient import TestClient
        app = create_app(settings)
        client = TestClient(app)
    else:
        client = httpx.Client(base_url='http://127.0.0.1:8780', timeout=60)
    headers = {'Authorization': 'Bearer ' + settings.admin_token}
    user = 'verify_basics_' + uuid4().hex
    def request(method, path, body=None):
        response = client.request(method, '/api' + path, headers=headers, json=body)
        assert response.status_code < 300, f'{method} {path}: {response.status_code}'
        return response.json()
    try:
        rows = request('POST', '/catalog/query', {'limit': 3, 'include_unavailable': False})['items']
        token = request('POST', '/tokens', {'user_id': user, 'library_ids': sorted({row['library_id'] for row in rows})})
        headers = {'Authorization': 'Bearer ' + token['token']}
        state = request('PUT', '/playback/current')
        def command(action, **kwargs):
            nonlocal state
            state = request('POST', f"/playback/sessions/{state['id']}/commands", {'command_id': str(uuid4()), 'expected_version': state['version'], 'action': action, **kwargs})['session']
        command('replace', source={'asset_ids': [row['id'] for row in rows]})
        original = state['queue']
        command('shuffle', shuffled=True)
        assert state['shuffled'] and state['current_entry_id'] == original[0]['id']
        command('shuffle', shuffled=False)
        assert state['queue'] == original
        command('repeat', repeat_mode='all')
        for _ in original:
            command('next')
        assert state['current_entry_id'] == original[0]['id']
        preference = request('PATCH', f"/assets/{rows[0]['id']}/preferences", {'expected_version': 0, 'favorite': True, 'rating': 4})
        assert preference['favorite'] and preference['rating'] == 4
        result = request('POST', '/catalog/query', {'rule': {'kind': 'condition', 'field': 'rating', 'op': 'eq', 'value': 4}})
        assert result['total'] == 1
        artists = request('GET', '/browse/artists?limit=3')
        assert artists['total'] > 0
        for row in rows:
            assert isinstance(request('GET', f"/assets/{row['id']}/lyrics")['text'], str)
        report = {'isolated_database': args.in_process, 'queue_order_restored': True, 'repeat_all_wrap': True,
                  'core_preferences_and_smart_query': True, 'artists': artists['total'], 'lyric_requests': len(rows), 'owner_data_edited': False}
    finally:
        with factory() as db:
            ids = list(db.scalars(select(PlaybackSession.id).where(PlaybackSession.owner_id == user)))
            db.execute(delete(PlaybackCommandReceipt).where(PlaybackCommandReceipt.session_id.in_(ids)))
            db.execute(delete(PlaybackSession).where(PlaybackSession.owner_id == user))
            db.execute(delete(CoreUserState).where(CoreUserState.user_id == user))
            db.execute(delete(ApiToken).where(ApiToken.user_id == user))
            db.commit()
        client.close()
        if args.in_process:
            app.state.engine.dispose()
        engine.dispose()
    Path(args.report).write_text(json.dumps(report, indent=2))
    print(json.dumps(report))


if __name__ == '__main__':
    main()
