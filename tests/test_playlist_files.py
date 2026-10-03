import base64
import unicodedata
from concurrent.futures import ThreadPoolExecutor
from uuid import uuid4

import pytest
from sqlalchemy import select

from conftest import make_song
from core.models import FileAsset, Library, Playlist


def fixture(environment):
    client, root, library, app = environment
    for path, title in [('Artist/夜.wav', 'Night'), ('Artist/낮.wav', 'Day'), ('Artist/Café.wav', 'Cafe')]:
        make_song(root / path, title=title)
    assert client.post(f'/api/libraries/{library}/scan').status_code == 200
    with app.state.factory() as db:
        ids = {a.relative_path: a.id for a in db.scalars(select(FileAsset))}
    return client, library, ids, app


def document(text, library, **values):
    raw = text.encode('utf-8') if isinstance(text, str) else text
    return {'content_base64': base64.b64encode(raw).decode(), 'relative_library_id': library, **values}


def preview(client, doc):
    response = client.post('/api/playlist-files/preview', json=doc)
    assert response.status_code == 200, response.text
    result = response.json()
    for item in result['items']:
        item['candidates'] = [result['assets'][ident] for ident in item['candidates']]
    return result


def import_body(doc, result, **changes):
    return {'document': doc, 'preview_revision': result['revision'], 'playlist_id': str(uuid4()),
            'operation_id': str(uuid4()), 'user_id': 'owner', 'name': result['name'] or 'Imported',
            'choices': [r['candidates'][0]['id'] if r['status'] in {'matched', 'unavailable'} else None for r in result['items']], **changes}


def test_utf8_bom_crlf_parent_relative_order_and_duplicates(environment):
    client, lib, ids, _ = fixture(environment)
    doc = document('\ufeff#EXTM3U\r\n#PLAYLIST:MusicBee 목록\r\n#EXTINF:20,Night\r\n../Artist/夜.wav\r\n../Artist/낮.wav\r\n../Artist/夜.wav\r\n', lib, playlist_folder='Playlists')
    result = preview(client, doc)
    assert result['name'] == 'MusicBee 목록' and result['matched'] == 3
    assert result['items'][0]['line'] == 4 and result['items'][0]['label'] == 'Night'
    body = import_body(doc, result)
    first = client.post('/api/playlist-files/import', json=body)
    assert first.status_code == 200, first.text
    expected = [ids['Artist/夜.wav'], ids['Artist/낮.wav'], ids['Artist/夜.wav']]
    assert first.json()['entries'] == expected and first.json()['kind'] == 'STATIC'
    assert client.post('/api/playlist-files/import', json=body).json() == first.json()
    assert client.post('/api/playlist-files/import', json={**body, 'choices': list(reversed(expected[:-1]))}).status_code == 409


@pytest.mark.parametrize('encoding', ['utf-16', 'cp949', 'shift_jis', 'cp1252'])
def test_legacy_encoding_is_explicit_except_bom(environment, encoding):
    client, lib, ids, _ = fixture(environment)
    filename = 'Artist/낮.wav' if encoding == 'cp949' else 'Artist/Café.wav' if encoding == 'cp1252' else 'Artist/夜.wav'
    doc = document(filename.encode(encoding), lib, encoding='auto' if encoding == 'utf-16' else encoding)
    result = preview(client, doc)
    assert result['items'][0]['candidates'][0]['id'] == ids[filename]
    if encoding != 'utf-16':
        assert client.post('/api/playlist-files/preview', json={**doc, 'encoding': 'auto'}).status_code == 422


def test_windows_unc_file_uri_longest_root_and_prefix_boundary(environment):
    client, lib, ids, _ = fixture(environment)
    doc = document('C:\\Music\\Artist\\夜.wav\nfile:///C:/Music/Artist/%E5%A4%9C.wav\n\\\\NAS\\music\\Artist\\낮.wav\nC:/Music-old/Artist/夜.wav', lib,
        mappings=[{'library_id': lib, 'root': 'C:/Music'}, {'library_id': lib, 'root': '//nas/music'}])
    result = preview(client, doc)
    assert [r['status'] for r in result['items']] == ['matched', 'matched', 'matched', 'unmapped_root']
    assert result['items'][0]['candidates'][0]['id'] == ids['Artist/夜.wav']
    assert result['items'][2]['candidates'][0]['id'] == ids['Artist/낮.wav']
    # Folded prefix length can change for Unicode, so slicing the original string is unsafe.
    unicode_root = document('C:/STRASSE/Artist/夜.wav', lib, mappings=[{'library_id': lib, 'root': 'C:/Straße'}])
    assert preview(client, unicode_root)['matched'] == 1


def test_unicode_normalization_and_ambiguous_case_matches_are_not_guessed(environment):
    client, lib, ids, app = fixture(environment)
    nfd = unicodedata.normalize('NFD', 'Artist/Café.wav')
    assert preview(client, document(nfd, lib))['matched'] == 1
    with app.state.factory() as db:
        original = db.get(FileAsset, ids['Artist/Café.wav'])
        duplicate = {c.name: getattr(original, c.name) for c in FileAsset.__table__.columns}
        duplicate.update(id=str(uuid4()), relative_path='artist/CAFÉ.wav')
        db.add(FileAsset(**duplicate)); db.commit()
    result = preview(client, document('ARTIST/café.wav', lib))
    assert result['items'][0]['status'] == 'ambiguous' and result['items'][0]['candidate_count'] == 2
    assert preview(client, document('Artist/Café.wav', lib))['items'][0]['match'] == 'exact'


def test_missing_unsupported_and_escape_are_reported_and_partial_import_requires_confirmation(environment):
    client, lib, ids, _ = fixture(environment)
    doc = document('Artist/夜.wav\nhttps://example.invalid/song.mp3\n../../etc/passwd\nArtist/absent.wav', lib)
    result = preview(client, doc)
    assert [r['status'] for r in result['items']] == ['matched', 'unsupported', 'outside_root', 'missing']
    body = import_body(doc, result)
    assert client.post('/api/playlist-files/import', json=body).status_code == 422
    body['skipped_confirmed'] = True
    imported = client.post('/api/playlist-files/import', json=body)
    assert imported.status_code == 200 and imported.json()['entries'] == [ids['Artist/夜.wav']]
    assert client.post('/api/playlist-files/import', json={**body, 'operation_id': str(uuid4()), 'choices': [None] * 4}).status_code == 422


def test_stale_preview_requires_refresh_but_lost_response_can_retry_after_scan(environment):
    client, lib, ids, app = fixture(environment)
    doc = document('Artist/夜.wav', lib)
    result = preview(client, doc); body = import_body(doc, result)
    with app.state.factory() as db:
        db.get(FileAsset, ids['Artist/夜.wav']).status = 'missing'; db.commit()
    assert client.post('/api/playlist-files/import', json=body).status_code == 409
    result = preview(client, doc)
    assert result['unavailable'] == 1
    body['preview_revision'] = result['revision']
    saved = client.post('/api/playlist-files/import', json=body)
    assert saved.status_code == 200 and saved.json()['entries'] == [ids['Artist/夜.wav']]
    with app.state.factory() as db:
        db.get(FileAsset, ids['Artist/夜.wav']).relative_path = 'moved.wav'; db.commit()
    assert client.post('/api/playlist-files/import', json=body).json() == saved.json()


def test_scope_and_owner_are_checked_at_preview_commit_and_export(environment):
    client, lib, _, _ = fixture(environment)
    doc = document('Artist/夜.wav', lib); result = preview(client, doc); body = import_body(doc, result)
    saved = client.post('/api/playlist-files/import', json=body).json()
    token = client.post('/api/tokens', json={'user_id': 'other', 'library_ids': []}).json()
    headers = {'Authorization': 'Bearer ' + token['token']}
    assert client.post('/api/playlist-files/preview', headers=headers, json=doc).status_code == 403
    assert client.post('/api/playlist-files/import', headers=headers, json=body).status_code in {403, 404}
    assert client.post(f"/api/playlists/{saved['id']}/export-m3u", headers=headers, json={'expected_version': 1}).status_code == 404
    assert client.post('/api/playlist-files/import', json={**body, 'user_id': 'other'}).status_code == 403


def test_concurrent_imports_use_existing_atomic_playlist_receipts(environment):
    client, lib, _, app = fixture(environment)
    doc = document('Artist/夜.wav\nArtist/夜.wav', lib); body = import_body(doc, preview(client, doc))
    with ThreadPoolExecutor(4) as pool:
        responses = list(pool.map(lambda _: client.post('/api/playlist-files/import', json=body), range(4)))
    assert all(r.status_code == 200 for r in responses), [r.text for r in responses]
    assert all(r.json() == responses[0].json() for r in responses)
    with app.state.factory() as db:
        assert len(list(db.scalars(select(Playlist)))) == 1


def test_export_roundtrip_preserves_order_duplicates_missing_files_and_sanitizes_headers(environment):
    client, lib, ids, app = fixture(environment)
    item = client.post('/api/playlists', json={'name': 'Night\r\n#bad/Name', 'kind': 'STATIC',
        'entries': [ids['Artist/夜.wav'], ids['Artist/낮.wav'], ids['Artist/夜.wav']]}).json()
    with app.state.factory() as db:
        asset = db.get(FileAsset, ids['Artist/낮.wav']); asset.status = 'missing'
        asset.tags = {**asset.tags, 'title': 'title\nhttps://invalid'}; db.commit()
    path = f"/api/playlists/{item['id']}/export-m3u"
    output = client.post(path, json={'expected_version': 1}).json()
    assert output['filename'] == 'Night__#bad_Name.m3u8' and output['unavailable'] == 1 and output['total'] == 3
    assert output['text'].startswith('#EXTM3U\r\n#PLAYLIST:Night  #bad/Name\r\n')
    back = preview(client, document(output['text'], lib))
    assert [r['candidates'][0]['id'] for r in back['items']] == item['entries']
    absolute = client.post(path, json={'expected_version': 1, 'roots': [{'library_id': lib, 'root': '//nas/Music'}]}).json()
    back = preview(client, document(absolute['text'], lib, mappings=[{'library_id': lib, 'root': '//nas/Music'}]))
    assert [r['candidates'][0]['id'] for r in back['items']] == item['entries']
    assert client.post(path, json={'expected_version': 2}).status_code == 409


def test_smart_export_is_a_current_static_snapshot_and_hls_or_oversize_are_rejected(environment):
    client, lib, ids, _ = fixture(environment)
    item = client.post('/api/playlists', json={'name': 'smart', 'kind': 'SMART',
        'rule': {'kind': 'condition', 'field': 'title', 'op': 'eq', 'value': 'Night'}}).json()
    output = client.post(f"/api/playlists/{item['id']}/export-m3u", json={'expected_version': 1}).json()
    assert output['kind'] == 'SMART' and output['total'] == 1
    assert preview(client, document(output['text'], lib))['items'][0]['candidates'][0]['id'] == ids['Artist/夜.wav']
    assert client.post('/api/playlist-files/preview', json=document('#EXTM3U\n#EXT-X-VERSION:3\nsegment.ts', lib)).status_code == 422
    assert client.post('/api/playlist-files/preview', json=document('a\n' * 5001, lib)).status_code == 422
    assert client.post('/api/playlist-files/preview', json=document(b'x' * (2 * 1024 * 1024 + 1), lib)).status_code in {413, 422}
    result = preview(client, document('Artist/夜.wav\n' * 5000, lib))
    assert result['total'] == result['matched'] == 5000


def test_multi_library_longest_mapping_explicit_export_roots_and_manual_permission(environment):
    client, lib, ids, app = fixture(environment)
    with app.state.factory() as db:
        original = db.get(FileAsset, ids['Artist/夜.wav'])
        second = str(uuid4())
        db.add(Library(id=second, name='Second', root='/fixture/second', root_identity='fixture-second', status='complete'))
        db.flush()
        values = {c.name: getattr(original, c.name) for c in FileAsset.__table__.columns}
        other = str(uuid4()); values.update(id=other, library_id=second)
        db.add(FileAsset(**values)); db.commit()
    doc = document('C:/Music/Artist/夜.wav\nC:/Music/Special/Artist/夜.wav\nnot-found.wav', lib,
        mappings=[{'library_id':lib,'root':'C:/Music'},{'library_id':second,'root':'C:/Music/Special'}])
    result = preview(client, doc)
    assert [r['candidates'][0]['id'] for r in result['items'][:2]] == [ids['Artist/夜.wav'], other]
    body = import_body(doc, result, choices=[ids['Artist/夜.wav'],other,ids['Artist/낮.wav']])
    saved = client.post('/api/playlist-files/import', json=body).json()
    path = f"/api/playlists/{saved['id']}/export-m3u"
    assert client.post(path, json={'expected_version':1}).status_code == 422
    output = client.post(path, json={'expected_version':1,'roots':doc['mappings']}).json()
    assert [r['candidates'][0]['id'] for r in preview(client, document(output['text'],lib,mappings=doc['mappings']))['items']] == body['choices']
    limited = client.post('/api/tokens', json={'user_id':'limited','library_ids':[lib]}).json()
    headers={'Authorization':'Bearer '+limited['token']}
    safe = document('not-found.wav',lib)
    p = client.post('/api/playlist-files/preview',json=safe,headers=headers).json()
    denied = import_body(safe,p,choices=[other],user_id='limited')
    assert client.post('/api/playlist-files/import',json=denied,headers=headers).status_code==404
    assert client.post('/api/playlist-files/import',json={**body,'name':'   '}).status_code==422


def test_large_preview_shares_metadata_and_imports_all_duplicate_positions(environment):
    client, lib, ids, _ = fixture(environment)
    doc=document('Artist/夜.wav\n'*5000,lib)
    response=client.post('/api/playlist-files/preview',json=doc)
    result=response.json()
    assert len(result['assets'])==1 and len(response.content)<1500000
    body=import_body(doc,preview(client,doc))
    saved=client.post('/api/playlist-files/import',json=body)
    assert saved.status_code==200 and saved.json()['entries']==[ids['Artist/夜.wav']]*5000


def test_deployment_verifier_uses_real_status_codes_and_cleans_its_principal(environment, monkeypatch, tmp_path):
    import importlib.util
    import sys
    from pathlib import Path
    from core.settings import Settings
    from core.models import ApiToken, PlaylistReceipt
    client, lib, ids, app = fixture(environment)
    spec = importlib.util.spec_from_file_location('verify_playlist_files', Path(__file__).parents[1] / 'deploy/verify-playlist-files.py')
    module = importlib.util.module_from_spec(spec); spec.loader.exec_module(module)
    settings = Settings(str(app.state.engine.url), 'owner-secret-token-for-tests', [environment[1]])
    monkeypatch.setattr(module.Settings, 'from_env', lambda: settings)
    monkeypatch.setattr(sys, 'argv', ['verify', '--in-process', '--report', str(tmp_path / 'report.json')])
    module.main()
    with app.state.factory() as db:
        assert not list(db.scalars(select(Playlist)))
        assert not list(db.scalars(select(PlaylistReceipt)))
        assert not list(db.scalars(select(ApiToken)))
