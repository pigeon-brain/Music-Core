"""Portable playlist documents. Resolve catalog paths only; never open input paths/URLs."""
import base64
import binascii
import hashlib
import json
import re
import unicodedata
from collections import defaultdict
from typing import Literal
from urllib.parse import unquote, urlsplit
from uuid import UUID

from fastapi import Depends, HTTPException
from pydantic import BaseModel, ConfigDict, Field, field_validator
from sqlalchemy import select
from sqlalchemy.orm import load_only

from .models import FileAsset, Library, PlaylistReceipt
from .offline_playlists import PlaylistCommit

MAX_BYTES = 2 * 1024 * 1024
MAX_ENTRIES = 5000


class Input(BaseModel):
    model_config = ConfigDict(extra='forbid')


class PathMapping(Input):
    library_id: UUID
    root: str = Field(min_length=1, max_length=2000)


class M3UDocument(Input):
    content_base64: str = Field(max_length=4 * ((MAX_BYTES + 2) // 3))
    encoding: Literal['auto', 'utf-8', 'cp949', 'shift_jis', 'cp1252'] = 'auto'
    relative_library_id: UUID | None = None
    playlist_folder: str = Field(default='', max_length=2000)
    mappings: list[PathMapping] = Field(default_factory=list, max_length=32)


class M3UImport(Input):
    document: M3UDocument
    preview_revision: str = Field(pattern='^[0-9a-f]{64}$')
    choices: list[UUID | None] = Field(min_length=1, max_length=MAX_ENTRIES)
    skipped_confirmed: bool = False
    playlist_id: UUID
    operation_id: UUID
    user_id: str = Field(min_length=1, max_length=100)
    name: str = Field(min_length=1, max_length=200)

    @field_validator('name')
    @classmethod
    def nonblank_name(cls, value):
        if not value.strip():
            raise ValueError('목록 이름을 입력하세요.')
        return value.strip()


class M3UExport(Input):
    expected_version: int = Field(ge=1)
    roots: list[PathMapping] = Field(default_factory=list, max_length=32)


def canonical(value):
    return unicodedata.normalize('NFC', value)


def clean_path(value, folder=''):
    """Normalize a playlist path without the host OS's Windows/POSIX interpretation."""
    if any(ord(c) < 32 or ord(c) == 127 for c in value):
        raise ValueError('invalid')
    if value.lower().startswith('file:'):
        parsed = urlsplit(value)
        if parsed.query or parsed.fragment or parsed.username or parsed.password or parsed.port:
            raise ValueError('invalid')
        path = unquote(parsed.path, encoding='utf-8', errors='strict')
        host = parsed.hostname or ''
        value = ('//' + host + path) if host and host.lower() != 'localhost' else path
        if re.match(r'^/[A-Za-z]:/', value):
            value = value[1:]
        if any(ord(c) < 32 or ord(c) == 127 for c in value):
            raise ValueError('invalid')
    value = value.replace('\\', '/')
    if value.startswith(('//?/', '//./')):
        raise ValueError('unsupported')
    windows = bool(re.match(r'^[A-Za-z]:/', value) or value.startswith('//'))
    if re.match(r'^[A-Za-z]:/', value):
        anchor, tail = value[:3], value[3:]
    elif value.startswith('//'):
        pieces = value[2:].split('/')
        if len(pieces) < 2 or not pieces[0] or not pieces[1] or any(p in {'.', '..'} for p in pieces[:2]):
            raise ValueError('invalid')
        anchor, tail = '//' + '/'.join(pieces[:2]) + '/', '/'.join(pieces[2:])
    elif value.startswith('/'):
        anchor, tail = '/', value[1:]
    else:
        if re.match(r'^[A-Za-z][A-Za-z0-9+.-]*:', value):
            raise ValueError('unsupported')
        anchor, tail = '', (folder + '/' if folder else '') + value
    parts = []
    for part in tail.split('/'):
        if part in {'', '.'}:
            continue
        if part == '..':
            if not parts:
                raise ValueError('outside_root')
            parts.pop()
        else:
            parts.append(part)
    return canonical(anchor + '/'.join(parts)), bool(anchor), windows


def parse_document(document):
    try:
        raw = base64.b64decode(document.content_base64, validate=True)
        if len(raw) > MAX_BYTES:
            raise HTTPException(413, 'M3U 파일은 2MiB까지 지원합니다.')
        encoding = document.encoding
        if encoding == 'auto':
            encoding = 'utf-16' if raw.startswith((b'\xff\xfe', b'\xfe\xff')) else 'utf-8-sig'
        elif encoding == 'utf-8':
            encoding = 'utf-8-sig'
        text = raw.decode(encoding, errors='strict')
    except (ValueError, binascii.Error, UnicodeError):
        raise HTTPException(422, '파일을 해석할 수 없습니다. 인코딩을 선택하거나 M3U8로 다시 저장하세요.') from None
    if '\x00' in text:
        raise HTTPException(422, '텍스트 재생목록이 아닙니다. 인코딩을 확인하세요.')
    rows, name, title = [], '', ''
    for number, line in enumerate(text.replace('\r\n', '\n').replace('\r', '\n').split('\n'), 1):
        line = line.strip()
        if not line:
            continue
        if line.upper().startswith('#EXT-X-'):
            raise HTTPException(422, 'HLS 스트리밍 목록은 가져올 수 없습니다. 음악 파일 목록을 사용하세요.')
        if line.upper().startswith('#PLAYLIST:'):
            name = line.split(':', 1)[1].strip()[:200]
        elif line.upper().startswith('#EXTINF:'):
            title = line.split(',', 1)[1][:300] if ',' in line else ''
        elif not line.startswith('#'):
            if len(line) > 4000 or len(rows) >= MAX_ENTRIES:
                raise HTTPException(422, '목록은 최대 5,000항목이며 한 경로는 4,000자까지 지원합니다.')
            rows.append({'line': number, 'source': line, 'label': title})
            title = ''
    if not rows:
        raise HTTPException(422, '목록에 음악 파일 경로가 없습니다.')
    return name, encoding, rows


def preview(db, actor, document, allowed_ids):
    name, encoding, rows = parse_document(document)
    libraries = {str(m.library_id) for m in document.mappings}
    if document.relative_library_id:
        libraries.add(str(document.relative_library_id))
    if not libraries or not libraries <= set(allowed_ids(db, actor)):
        raise HTTPException(403, '접근할 수 있는 음악 폴더를 선택하세요.')
    try:
        folder, absolute, _ = clean_path(document.playlist_folder)
        if absolute:
            raise ValueError()
        mappings = []
        for mapping in document.mappings:
            root, absolute, windows = clean_path(mapping.root)
            if not absolute:
                raise ValueError()
            mappings.append((root.rstrip('/'), str(mapping.library_id), windows))
    except ValueError:
        raise HTTPException(422, '원본 음악 폴더는 절대 경로, 목록 위치는 음악 폴더 안의 상대 경로로 입력하세요.') from None
    # Only path/id/status are loaded for matching. Tags are read for matched candidates below.
    exact, folded = defaultdict(list), defaultdict(list)
    for asset_id, library_id, path, status, library_status in db.execute(select(
            FileAsset.id, FileAsset.library_id, FileAsset.relative_path, FileAsset.status, Library.status)
            .join(Library).where(FileAsset.library_id.in_(libraries))):
        value = {'id': asset_id, 'library_id': library_id, 'path': path,
                 'available': status == 'available' and library_status not in {'unavailable', 'not_scanned'}}
        normalized = canonical(path.replace('\\', '/'))
        exact[(library_id, normalized)].append(value)
        folded[(library_id, normalized.casefold())].append(value)
    results, selected_ids, resolved = [], set(), {}
    for row in rows:
        result = {**row, 'status': 'missing', 'match': None, 'candidates': []}
        try:
            path, absolute, _ = clean_path(row['source'], folder)
            targets = []
            if absolute:
                matches = []
                parts = path.split('/')
                for root, library_id, windows in mappings:
                    prefix = root.split('/')
                    left, right = parts[:len(prefix)], prefix
                    if windows:
                        left, right = [v.casefold() for v in left], [v.casefold() for v in right]
                    if len(parts) > len(prefix) and left == right:
                        matches.append((len(prefix), library_id, '/'.join(parts[len(prefix):])))
                if matches:
                    longest = max(m[0] for m in matches)
                    targets = [(lib, part) for size, lib, part in matches if size == longest]
                else:
                    result['status'] = 'unmapped_root'
            elif document.relative_library_id:
                targets = [(str(document.relative_library_id), path)]
            else:
                result['status'] = 'unmapped_root'
            key = tuple(targets)
            if key not in resolved:
                candidates = {item['id']: item for target in targets for item in exact[target]}
                method = 'exact'
                if not candidates:
                    candidates = {item['id']: item for lib, part in targets for item in folded[(lib, part.casefold())]}
                    method = 'case_insensitive'
                values = sorted(candidates.values(), key=lambda item: item['id'])
                signature = hashlib.sha256(json.dumps(values, sort_keys=True, separators=(',', ':')).encode()).hexdigest()
                resolved[key] = (values[:20], len(values), signature, method)
            values, count, signature, method = resolved[key]
            if count:
                result.update(candidates=values, candidate_count=count, candidate_revision=signature,
                              match=method, status='ambiguous' if count > 1 else 'matched' if values[0]['available'] else 'unavailable')
                selected_ids.update(c['id'] for c in values)
        except ValueError as error:
            result['status'] = str(error) if str(error) in {'unsupported', 'outside_root'} else 'invalid'
        results.append(result)
    metadata = {a.id: a.tags for a in db.scalars(select(FileAsset).where(FileAsset.id.in_(selected_ids))
        .options(load_only(FileAsset.id, FileAsset.tags)))} if selected_ids else {}
    # Revision includes every ambiguous candidate, not just the bounded UI examples.
    revision = hashlib.sha256(json.dumps({'user': actor.user_id, 'document': document.model_dump(mode='json'),
        'results': results}, sort_keys=True, separators=(',', ':')).encode()).hexdigest()
    assets = {}
    for result in results:
        result['candidate_count'] = result.get('candidate_count', 0)
        result.pop('candidate_revision', None)
        for candidate in result['candidates']:
            assets[candidate['id']] = {**candidate, 'title': str(metadata[candidate['id']].get('title') or '')[:500]}
        # Repeated entries share metadata; a 5,000-entry list must not repeat large tag documents.
        result['candidates'] = [c['id'] for c in result['candidates']]
    return {'name': name, 'encoding': encoding, 'revision': revision, 'items': results, 'assets': assets,
            'total': len(results), 'matched': sum(r['status'] == 'matched' for r in results),
            'unavailable': sum(r['status'] == 'unavailable' for r in results)}


def export_document(db, actor, playlist_id, body, allowed_ids, playlist_items, owned_playlist):
    item = owned_playlist(db, actor, str(playlist_id))
    if item.version != body.expected_version:
        raise HTTPException(409, '목록이 변경됐습니다. 새로고침한 뒤 내보내세요.')
    result = playlist_items(str(playlist_id), actor, db)
    if result['version'] != body.expected_version:
        raise HTTPException(409, '목록이 변경됐습니다. 새로고침한 뒤 내보내세요.')
    rows = result['items']
    assets = {a.id: a for a in db.scalars(select(FileAsset).where(FileAsset.id.in_({r['id'] for r in rows})))} if rows else {}
    used = {a.library_id for a in assets.values()}
    roots = {}
    try:
        for mapping in body.roots:
            library_id = str(mapping.library_id)
            path, absolute, _ = clean_path(mapping.root)
            if not absolute or library_id in roots:
                raise ValueError()
            roots[library_id] = path.rstrip('/')
    except ValueError:
        raise HTTPException(422, '라이브러리마다 플레이어에서 사용하는 절대 폴더 경로 하나를 입력하세요.') from None
    if not set(roots) <= set(allowed_ids(db, actor)):
        raise HTTPException(403, '접근할 수 없는 음악 폴더가 있습니다.')
    if (roots and not used <= set(roots)) or (not roots and len(used) > 1):
        raise HTTPException(422, '여러 라이브러리의 목록은 각 음악 폴더의 플레이어 경로를 입력해야 합니다.')
    def single_line(value):
        return re.sub(r'[\x00-\x1f\x7f]', ' ', str(value)).strip()
    lines = ['#EXTM3U', '#PLAYLIST:' + single_line(item.name)]
    for row in rows:
        asset = assets[row['id']]
        path = asset.relative_path
        if path != path.strip() or any(ord(c) < 32 or ord(c) == 127 for c in path):
            raise HTTPException(422, 'M3U 경로로 안전하게 표현할 수 없는 파일 이름이 있습니다.')
        path = (roots[asset.library_id] + '/' if roots else './') + path
        tags = row['metadata']; duration = tags.get('duration')
        artist = tags.get('artist') or []
        artist = ' · '.join(artist) if isinstance(artist, list) else str(artist)
        label = single_line((artist + ' - ' if artist else '') + str(tags.get('title') or asset.relative_path))
        lines.extend([f'#EXTINF:{int(duration) if isinstance(duration, (int, float)) and duration > 0 else -1},{label}', path])
    filename = re.sub(r'[<>:"/\\|?*\x00-\x1f]', '_', item.name).strip('. ')[:180] or 'playlist'
    text = '\r\n'.join(lines) + '\r\n'
    if len(text.encode('utf-8')) > MAX_BYTES:
        raise HTTPException(413, '내보내기 결과가 2MiB를 넘습니다. 목록을 나누세요.')
    return {'filename': filename + '.m3u8', 'text': text, 'version': item.version,
            'total': len(rows), 'kind': item.kind, 'unavailable': sum(not r['available'] for r in rows)}


def install_playlist_file_routes(app, auth, session, allowed_ids, playlist_items, owned_playlist, commit_playlist):
    @app.post('/api/playlist-files/preview')
    def import_preview(body: M3UDocument, actor=Depends(auth), db=Depends(session)):
        return preview(db, actor, body, allowed_ids)

    @app.post('/api/playlist-files/import')
    def import_playlist(body: M3UImport, actor=Depends(auth), db=Depends(session)):
        if not body.skipped_confirmed and any(choice is None for choice in body.choices):
            raise HTTPException(422, '선택하지 않은 항목을 제외할지 확인하세요.')
        entries = [value for value in body.choices if value is not None]
        if not entries:
            raise HTTPException(422, '가져올 곡을 한 곡 이상 선택하세요.')
        change = PlaylistCommit(operation_id=body.operation_id, user_id=body.user_id, expected_version=0,
                                name=body.name, kind='STATIC', entries=entries)
        # The receipt preserves the result even when files are rescanned after a lost response.
        # Its digest binds the exact final document (name, ordered IDs, duplicates, owner and ID).
        if db.get(PlaylistReceipt, (actor.user_id, str(body.operation_id))) is None:
            current = preview(db, actor, body.document, allowed_ids)
            if current['revision'] != body.preview_revision or len(current['items']) != len(body.choices):
                raise HTTPException(409, '경로 연결 결과가 변경됐습니다. 다시 미리 보세요.')
        return commit_playlist(body.playlist_id, change, actor, db)

    @app.post('/api/playlists/{playlist_id}/export-m3u')
    def export_playlist(playlist_id: UUID, body: M3UExport, actor=Depends(auth), db=Depends(session)):
        return export_document(db, actor, playlist_id, body, allowed_ids, playlist_items, owned_playlist)
