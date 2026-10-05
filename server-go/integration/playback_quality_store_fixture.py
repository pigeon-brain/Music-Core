"""Actual QualityService/routes against disposable in-memory SQLite only."""
from copy import deepcopy
import json
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch
from uuid import UUID

from fastapi import FastAPI, HTTPException
from sqlalchemy import create_engine, select
from sqlalchemy.orm import Session

from core.models import StreamPreference
from core.stream_quality import Context, QualityService, SavePreferences, install_routes

PROFILE = '11111111-1111-4111-8111-111111111111'
OTHER = '22222222-2222-4222-8222-222222222222'
MISSING = '33333333-3333-4333-8333-333333333333'
OWNER = 'synthetic-quality-owner'
SECOND = 'synthetic-quality-other'
ASSET = {'id': '44444444-4444-4444-8444-444444444444', 'size': '12000000', 'content_hash': None,
         'tags': {'codec': 'FLAC', 'sample_rate': 96000, 'duration': 60, 'channels': 2, 'bit_depth': 24, 'bitrate': 1400000}}


def database():
    engine = create_engine('sqlite://')
    StreamPreference.__table__.create(engine)
    return engine


def snapshot(db):
    return [{'owner': row.owner_id, 'profile': row.profile_id, 'version': row.version,
             'preferences': row.preferences}
            for row in db.scalars(select(StreamPreference).order_by(StreamPreference.owner_id, StreamPreference.profile_id))]


def route_fixtures():
    engine = database()
    service = QualityService()
    app = FastAPI()
    install_routes(app, service, lambda: None, lambda: None)
    get = next(route.endpoint for route in app.routes if getattr(route, 'methods', None) == {'GET'} and route.path.startswith('/api/stream-settings'))
    put = next(route.endpoint for route in app.routes if getattr(route, 'methods', None) == {'PUT'} and route.path.startswith('/api/stream-settings'))
    operations = [
        ('get', OWNER, PROFILE, None, None),
        ('put', OWNER, PROFILE, 1, {'mode': 'original'}),
        ('put', OWNER, PROFILE, 0, {}),
        ('put', OWNER, PROFILE, 0, {'mode': 'original'}),
        ('put', OWNER, PROFILE, 1, {'mode': 'custom', 'custom_kbps': 96}),
        ('put', OWNER, PROFILE, 1, {'mode': 'original'}),
        ('get', OWNER, PROFILE, None, None),
        ('get', SECOND, PROFILE, None, None),
        ('put', SECOND, PROFILE, 0, {'mode': 'original'}),
        ('put', OWNER, OTHER, 0, {'network_mode': 'unmetered', 'unmetered_kbps': 128}),
        ('put', OWNER, PROFILE, 2, {'metered_kbps': False, 'unmetered_kbps': 64.0}),
        ('put', OWNER, PROFILE, 2147483648, {'mode': 'original'}),
        ('get', OWNER, OTHER, None, None),
        ('get', SECOND, PROFILE, None, None),
        ('put', SECOND, OTHER, 1, {}),
        ('put', OWNER, PROFILE, 3, {'mode': 'original'}),
        ('get', OWNER, PROFILE, None, None),
    ]
    fixtures = []
    with Session(engine) as db:
        for index, (method, owner, profile, version, preferences) in enumerate(operations):
            case = {'name': f'{index} {method}', 'method': method, 'owner': owner, 'profile': profile}
            actor = SimpleNamespace(user_id=owner)
            try:
                if method == 'get':
                    case['expected'] = get(UUID(profile), actor, db)
                else:
                    body = SavePreferences(expected_version=version, preferences=preferences)
                    case.update(expected_version=body.expected_version, preferences=body.preferences.model_dump(mode='json'))
                    case['expected'] = put(UUID(profile), body, actor, db)
            except HTTPException as exc:
                case.update(error_status=exc.status_code, error_detail=exc.detail)
            case['stored'] = deepcopy(snapshot(db))
            fixtures.append(case)
    engine.dispose()
    return fixtures


def decision_fixtures():
    engine = database()
    stored = [
        {'owner': OWNER, 'profile': PROFILE, 'version': 7, 'preferences': {'mode': 'custom', 'custom_kbps': 128}},
        {'owner': OWNER, 'profile': OTHER, 'version': 4, 'preferences': {'mode': 'original'}},
        {'owner': SECOND, 'profile': PROFILE, 'version': 2, 'preferences': {'mode': 'custom', 'custom_kbps': 64}},
    ]
    row = {'id': '55555555-5555-4555-8555-555555555555', 'owner_id': OWNER, 'output_id': PROFILE,
           'output_generation': 1, 'playback_id': '66666666-6666-4666-8666-666666666666'}
    metered = {'profile_id': PROFILE, 'network': 'metered'}
    operations = [
        {'name': 'legacy original despite saved custom', 'at': 1000},
        {'name': 'explicit context negotiates saved profile', 'at': 1001, 'context': metered},
        {'name': 'remembered context wins output profile', 'at': 1002, 'row': {'output_id': OTHER}},
        {'name': 'explicit context replaces remembered', 'at': 1003, 'context': {'profile_id': OTHER}},
        {'name': 'missing stored profile uses defaults', 'at': 1004, 'context': {'profile_id': MISSING}},
        {'name': 'runtime remains before 120 seconds', 'at': 1123.999},
        {'name': 'runtime expires exactly 120 seconds', 'at': 1124},
        {'name': 'negotiation recovers after expiry', 'at': 1125, 'context': metered},
        {'name': 'stream remember refreshes context age', 'at': 1200, 'stream': {'profile': None, 'codec': 'FLAC'}},
        {'name': 'track change keeps context hides stream', 'at': 1201, 'row': {'playback_id': '77777777-7777-4777-8777-777777777777'}},
        {'name': 'new output generation drops context', 'at': 1202, 'row': {'output_generation': 2}},
        {'name': 'new generation negotiation', 'at': 1203, 'context': metered},
        {'name': 'process recovery loses negotiated context', 'at': 1204, 'recover': True},
        {'name': 'process recovery retains stored settings', 'at': 1205, 'context': metered},
        {'name': 'owner preference isolation', 'at': 1206, 'row': {'owner_id': SECOND}, 'context': metered},
        {'name': 'null output legacy defaults', 'at': 1207, 'recover': True, 'row': {'owner_id': OWNER, 'output_id': None}},
        {'name': 'verified route plus unknown profile', 'at': 1208, 'context': {'profile_id': MISSING, 'network': 'unmetered', 'route': 'usb', 'route_verified': True, 'max_sample_rate': 48000}},
        {'name': 'unsupported adapter cap retains context', 'at': 1209, 'context': {'profile_id': MISSING, 'max_stream_kbps': 32}},
        {'name': 'next decision still sees rejected policy context', 'at': 1210},
        {'name': 'explicit context clears rejected policy', 'at': 1211, 'context': {'profile_id': MISSING, 'network': 'unmetered'}},
        {'name': 'unindexed FLAC uses exact stored size', 'at': 1212, 'context': metered,
         'asset': {**ASSET, 'tags': {**ASSET['tags'], 'bitrate': 0}}},
        {'name': 'MP3 without hash uses size fallback', 'at': 1213, 'context': metered,
         'asset': {**ASSET, 'tags': {**ASSET['tags'], 'codec': 'MP3', 'bitrate': 0}}},
        {'name': 'MP3 indexed bitrate does not probe', 'at': 1214, 'context': metered,
         'asset': {**ASSET, 'content_hash': 'a'*64, 'tags': {**ASSET['tags'], 'codec': 'MP3', 'bitrate': 96000}}},
    ]
    for index, codec in enumerate(('MP3', 'M4A', 'MP4', 'OGG', 'OPUS', 'mp3')):
        operations.append({'name': 'header measurement '+codec, 'at': 1300+index,
                           'context': {'profile_id': MISSING, 'network': 'metered'},
                           'asset': {**ASSET, 'content_hash': 'b'*64, 'tags': {**ASSET['tags'], 'codec': codec, 'bitrate': 0}},
                           'probe_bitrate': 96000, 'requires_probe': True})
    operations.append({'name': 'header failure caches zero before size fallback', 'at': 1310,
                       'context': metered, 'asset': {**ASSET, 'content_hash': 'c'*64, 'tags': {**ASSET['tags'], 'codec': 'MP3', 'bitrate': 0}},
                       'probe_bitrate': 0, 'requires_probe': True})
    results = []
    with Session(engine) as db:
        for item in stored:
            db.add(StreamPreference(owner_id=item['owner'], profile_id=item['profile'], version=item['version'], preferences=item['preferences']))
        db.commit()
        service = QualityService()
        for operation in operations:
            if operation.get('recover'):
                service = QualityService()
            row.update(operation.get('row', {}))
            selected = deepcopy(operation.get('asset', ASSET))
            case = {**deepcopy(operation), 'row': deepcopy(row), 'asset': selected}
            context = Context.model_validate(operation['context']) if 'context' in operation else None
            if context is not None:
                case['context'] = context.model_dump(mode='json')
            namespace = SimpleNamespace(**row)
            bitrate = operation.get('probe_bitrate', 0)
            with patch('core.stream_quality.time.monotonic', return_value=operation['at']), \
                    patch('core.media.resolve_asset', return_value='synthetic-unused-path'), \
                    patch('mutagen.File', return_value=SimpleNamespace(info=SimpleNamespace(bitrate=bitrate))):
                if 'stream' in operation:
                    service.remember(namespace, stream=operation['stream'])
                try:
                    case['expected'] = service.decision(db, namespace, SimpleNamespace(**selected), context)
                except HTTPException as exc:
                    case.update(error_status=exc.status_code, error_detail=exc.detail)
                case['view'] = deepcopy(service.view(db, namespace))
                runtime = deepcopy(service.runtime(namespace))
                runtime.pop('at', None)
                if runtime.get('stream', {}).get('playback_id') != row['playback_id']:
                    runtime.pop('stream', None)
                case['runtime'] = runtime
            results.append(case)
    engine.dispose()
    return {'stored': stored, 'steps': results}


def main():
    result = {'crud': route_fixtures(), 'decisions': decision_fixtures()}
    path = Path(__file__).resolve().parents[1] / 'playback_quality_store_fixture.json'
    path.write_text(json.dumps(result, ensure_ascii=False, separators=(',', ':'))+'\n', encoding='utf-8')
    print(json.dumps({'crud': len(result['crud']), 'decisions': len(result['decisions']['steps']),
                      'header_probe_cases': sum(bool(step.get('requires_probe')) for step in result['decisions']['steps'])}))


if __name__ == '__main__':
    main()
