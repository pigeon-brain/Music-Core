"""Run real artwork routes with synthetic assets, transient SQLite and images."""
import base64
from io import BytesIO
import json
from pathlib import Path
from tempfile import TemporaryDirectory
from types import SimpleNamespace

from fastapi import FastAPI, HTTPException
from fastapi.testclient import TestClient
from PIL import Image
from sqlalchemy import create_engine
from sqlalchemy.orm import Session, sessionmaker
from sqlalchemy.pool import StaticPool

from core import artwork_actions
from core.artwork import resize_artwork
from core.models import ArtworkState, ArtworkOverride, ReleaseTrack, RemoteAsset

ASSET = '12345678-1234-5678-abcd-1234567890ab'
RELEASE = '87654321-4321-8765-abcd-ba0987654321'
USER = 'fixture-reader'


def make_png():
    with BytesIO() as output:
        Image.new('RGB', (3, 2), (32, 96, 192)).save(output, format='PNG')
        return output.getvalue()


def route_case(name, method, operation, body=None, *, state=None, override=False,
               remote=False, folder='simple'):
    record = dict(name=name, method=method, operation=operation, remote=remote,
                  folder=folder, initial_override=override)
    if body is not None:
        record['body'] = body
    if state is not None:
        record['initial_state'] = dict(hidden=state[0], version=state[1])
    return record


def generate():
    png = make_png()
    upload = base64.b64encode(png).decode('ascii')
    cases = [
        route_case('album identity', 'GET', 'album-identity'),
        route_case('default artwork state', 'GET', 'artwork-state'),
        route_case('stored artwork state', 'GET', 'artwork-state', state=(True, 3)),
        route_case('hide first state', 'PATCH', 'artwork-state', {'expected_version': 0, 'hidden': True}),
        route_case('unhide existing state', 'PATCH', 'artwork-state', {'expected_version': 3, 'hidden': False}, state=(True, 3)),
        route_case('stale hidden version', 'PATCH', 'artwork-state', {'expected_version': 0, 'hidden': False}, state=(True, 1)),
        route_case('stale cover before mode validation', 'PUT', 'artwork-override', {'expected_version': 0}, state=(True, 1)),
        route_case('stale reset version', 'PUT', 'artwork-override', {'expected_version': 0, 'reset': True}, state=(True, 1), override=True),
        route_case('no cover mode', 'PUT', 'artwork-override', {'expected_version': 0}),
        route_case('false reset no mode', 'PUT', 'artwork-override', {'expected_version': 0, 'reset': False}),
        route_case('null filenames no mode', 'PUT', 'artwork-override', {'expected_version': 0, 'filename': None, 'content_base64': None}),
        route_case('reset and filename', 'PUT', 'artwork-override', {'expected_version': 0, 'reset': True, 'filename': 'cover.png'}),
        route_case('filename and upload', 'PUT', 'artwork-override', {'expected_version': 0, 'filename': 'cover.png', 'content_base64': upload}),
        route_case('all three modes', 'PUT', 'artwork-override', {'expected_version': 0, 'reset': True, 'filename': 'cover.png', 'content_base64': upload}),
        route_case('reset first state', 'PUT', 'artwork-override', {'expected_version': 0, 'reset': True}),
        route_case('reset removes override and unhides', 'PUT', 'artwork-override', {'expected_version': 3, 'reset': True}, state=(True, 3), override=True),
        route_case('valid PNG upload', 'PUT', 'artwork-override', {'expected_version': 0, 'content_base64': upload}),
        route_case('valid PNG replaces override and unhides', 'PUT', 'artwork-override', {'expected_version': 3, 'content_base64': upload}, state=(True, 3), override=True),
        route_case('truncated PNG image', 'PUT', 'artwork-override', {'expected_version': 0, 'content_base64': base64.b64encode(png[:16]).decode('ascii')}),
        route_case('same folder image selection', 'PUT', 'artwork-override', {'expected_version': 0, 'filename': 'cover.png'}),
        route_case('filename remains case sensitive', 'PUT', 'artwork-override', {'expected_version': 0, 'filename': 'Cover.png'}),
        route_case('empty filename not in folder', 'PUT', 'artwork-override', {'expected_version': 0, 'filename': ''}),
        route_case('missing filename', 'PUT', 'artwork-override', {'expected_version': 0, 'filename': 'missing.png'}),
        route_case('parent folder not selectable', 'PUT', 'artwork-override', {'expected_version': 0, 'filename': '../outside.png'}),
        route_case('nested folder not selectable', 'PUT', 'artwork-override', {'expected_version': 0, 'filename': 'sub/inside.png'}),
        route_case('candidate 128 accepted', 'PUT', 'artwork-override', {'expected_version': 0, 'filename': '127.png'}, folder='limited'),
        route_case('candidate 129 excluded', 'PUT', 'artwork-override', {'expected_version': 0, 'filename': '128.png'}, folder='limited'),
        route_case('remote filename unsupported', 'PUT', 'artwork-override', {'expected_version': 0, 'filename': 'cover.png'}, remote=True),
        route_case('remote upload accepted', 'PUT', 'artwork-override', {'expected_version': 0, 'content_base64': upload}, remote=True),
        route_case('remote reset accepted', 'PUT', 'artwork-override', {'expected_version': 0, 'reset': True}, remote=True),
    ]
    encodings = ('', 'AAAA', 'AAAA=', 'AAAA==', 'AAAA===', 'AAAA====', 'AAAA========',
                 'AA==', 'AB==', 'AAA=', 'AAB=', 'AA===', 'AAA==', 'AAAA=AAAA',
                 'AA==AA==', '=AAAA', '====', 'A', 'AA', 'AAA', 'A===', '!!!!',
                 'AAAA ', ' AAAA', 'AA AA', 'AAAA\n', 'AAAA\r\n', 'AAAA\t',
                 'AAAA\x00', '曲', '-___', '+///')
    base64_cases = []
    for index, value in enumerate(encodings):
        item = {'name': f'base64 {index}', 'value': value}
        try:
            decoded = base64.b64decode(value, validate=True)
            item.update(valid=True, decoded_base64=base64.b64encode(decoded).decode('ascii'))
        except ValueError:
            item['valid'] = False
        base64_cases.append(item)
        cases.append(route_case(item['name'], 'PUT', 'artwork-override', {'expected_version': 0, 'content_base64': value}))

    with TemporaryDirectory(prefix='musiccore-artwork-contract-') as temporary:
        root = Path(temporary)
        for folder in ('simple', 'limited'):
            (root / folder).mkdir()
            (root / folder / 'track.flac').write_bytes(b'synthetic-media-placeholder')
        (root / 'simple' / 'cover.png').write_bytes(png)
        (root / 'outside.png').write_bytes(png)
        (root / 'simple' / 'sub').mkdir()
        (root / 'simple' / 'sub' / 'inside.png').write_bytes(png)
        for index in range(129):
            (root / 'limited' / f'{index:03d}.png').write_bytes(png)
        original_resolve = artwork_actions.resolve_asset
        try:
            artwork_actions.resolve_asset = lambda asset, db: root / asset.folder / 'track.flac'
            for record in cases:
                run_route(record)
        finally:
            artwork_actions.resolve_asset = original_resolve
    return dict(asset_id=ASSET, release_id=RELEASE, png_base64=upload, cases=cases, base64=base64_cases)


def run_route(record):
    engine = create_engine('sqlite://', connect_args={'check_same_thread': False}, poolclass=StaticPool)
    ArtworkState.__table__.create(engine)
    ArtworkOverride.__table__.create(engine)

    class FixtureSession(Session):
        def get(self, entity, ident, **kwargs):
            if entity is ReleaseTrack:
                return SimpleNamespace(release_id=RELEASE)
            if entity is RemoteAsset:
                return SimpleNamespace(asset_id=ASSET) if record['remote'] else None
            return super().get(entity, ident, **kwargs)

    sessions = sessionmaker(bind=engine, class_=FixtureSession)
    try:
        with sessions() as db:
            if 'initial_state' in record:
                db.add(ArtworkState(user_id=USER, release_id=RELEASE, **record['initial_state']))
            if record['initial_override']:
                db.add(ArtworkOverride(user_id=USER, release_id=RELEASE, data=b'synthetic-old-derivative', digest='0'*64))
            db.commit()

        def session():
            with sessions() as db:
                yield db

        def auth():
            return SimpleNamespace(user_id=USER, admin=False)

        def accessible_asset(db, actor, ident):
            if ident != ASSET:
                raise HTTPException(404, '곡을 찾을 수 없습니다.')
            return SimpleNamespace(id=ASSET, release_track_id='fixture-track', folder=record['folder'])

        app = FastAPI()
        artwork_actions.install_routes(app, auth, session, accessible_asset,
                                       SimpleNamespace(renderer=resize_artwork), None, None)
        with TestClient(app) as client:
            kwargs = {'json': record['body']} if 'body' in record else {}
            response = client.request(record['method'], f'/api/assets/{ASSET}/{record["operation"]}', **kwargs)
            record.update(status=response.status_code, json=response.json())
        with sessions() as db:
            state = db.get(ArtworkState, (USER, RELEASE))
            record['after_state'] = dict(hidden=state.hidden, version=state.version) if state else dict(hidden=False, version=0)
            derivative = db.get(ArtworkOverride, (USER, RELEASE))
            record['after_override'] = derivative is not None
            if response.status_code == 200 and record['method'] == 'PUT' and not record['body'].get('reset'):
                assert derivative is not None and derivative.data and len(derivative.data) <= 2*1024*1024
                assert derivative.data != b'synthetic-old-derivative'
    finally:
        engine.dispose()


if __name__ == '__main__':
    fixture = generate()
    path = Path(__file__).resolve().parents[1] / 'artwork_actions_contract_fixture.json'
    path.write_text(json.dumps(fixture, ensure_ascii=True, separators=(',', ':'))+'\n', encoding='utf-8')
    successes = sum(case['status'] == 200 for case in fixture['cases'])
    print(f'{len(fixture["cases"])} real FastAPI artwork route cases ({successes} successful), '
          f'{len(fixture["base64"])} Python base64 contracts; transient DB and folders cleaned')
