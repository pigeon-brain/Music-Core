"""Registered OpenSubsonic libraries. Only administrators can supply destinations.

The Core, not the source server, owns sessions and playlists. Credentials never
leave the Core. A source is an explicitly shareable library, using the same token
library grants as folders. A failed scan leaves the last complete index intact.
"""
import base64
import hashlib
import json
import time
from urllib.parse import urlsplit, urlunsplit

from functools import cached_property
from fastapi import Depends, HTTPException
from pydantic import BaseModel, ConfigDict, Field, SecretStr
from sqlalchemy import select

from .album_groups import lock_album_library
from .models import Library, RemoteSource, ScanJob, uid
from .providers import NavidromeAdapter
from .scan_failures import ScanFailureCode, ScanHTTPFailure


def source_url(value):
    try:
        parsed = urlsplit(value.strip())
        if (parsed.scheme not in {'https', 'http'} or not parsed.hostname or
                parsed.username is not None or parsed.password is not None or
                parsed.query or parsed.fragment or '\\' in value or
                any(ord(c) < 32 for c in value)):
            raise ValueError()
        port = parsed.port
        host = parsed.hostname.lower()
        if ':' in host:
            host = '[' + host + ']'
        netloc = host + (':' + str(port) if port and port != (443 if parsed.scheme == 'https' else 80) else '')
        return urlunsplit((parsed.scheme, netloc, parsed.path.rstrip('/'), '', ''))
    except ValueError:
        raise ValueError('서버 주소에는 http(s) 주소와 설치 경로만 입력하세요. 계정·쿼리는 넣지 마세요.') from None


class SourceInput(BaseModel):
    model_config = ConfigDict(extra='forbid')
    name: str = Field(min_length=1, max_length=200)
    url: str = Field(min_length=1, max_length=2000)
    username: str = Field(min_length=1, max_length=200)
    password: SecretStr = Field(exclude=True)
    allow_http: bool = False


class SourceUpdate(BaseModel):
    model_config = ConfigDict(extra='forbid')
    name: str = Field(min_length=1, max_length=200)
    enabled: bool
    password: SecretStr | None = Field(default=None, exclude=True)


class RemoteSources:
    def __init__(self, factory, secret):
        self.factory = factory
        # The installation's high-entropy Core secret is already required for
        # restoration of tickets. Domain-separate the credential encryption key.
        key = hashlib.sha256(b'music-core:source-credentials:v1\0' + secret.encode()).digest()
        # SHA-256 produces the same valid 32-byte Fernet key at startup.
        self._cipher_key = base64.urlsafe_b64encode(key)
        self.transport = None

    @cached_property
    def cipher(self):
        from cryptography.fernet import Fernet
        return Fernet(self._cipher_key)

    def seal(self, library_id, password):
        if not 1 <= len(password) <= 4096:
            raise ValueError('비밀번호 길이를 확인하세요.')
        return self.cipher.encrypt(json.dumps([library_id, password]).encode()).decode()

    def adapter(self, source):
        if not source.enabled:
            raise ScanHTTPFailure(ScanFailureCode.SOURCE_CHANGED, 409, '이 음악 저장소의 연결이 꺼져 있습니다.')
        from cryptography.fernet import InvalidToken
        try:
            library_id, password = json.loads(self.cipher.decrypt(source.credential.encode()))
            if library_id != source.library_id:
                raise ValueError()
        except (InvalidToken, ValueError, TypeError):
            raise ScanHTTPFailure(ScanFailureCode.AUTHENTICATION, 409, '저장소 비밀번호를 다시 입력하세요. Core 암호화 키가 바뀌었습니다.') from None
        return NavidromeAdapter(source.url, source.username, password, transport=self.transport)

    def scan(self, factory, library_id, progress=None, retry_fence=None):
        from .remote_scan import scan_remote
        return scan_remote(self, factory, library_id, progress, retry_fence)

    def scan_library(self, factory, library_id, progress=None, retry_fence=None):
        from .scanner import scan
        with factory() as db:
            remote = db.get(RemoteSource, library_id)
        scanner = self.scan if remote else scan
        if retry_fence is None:
            return scanner(factory, library_id, progress)
        return scanner(factory, library_id, progress, retry_fence=retry_fence)


def install_routes(app, sources, admin, session, scans):
    from fastapi.exceptions import RequestValidationError
    from fastapi.exception_handlers import request_validation_exception_handler
    from fastapi.responses import JSONResponse

    @app.exception_handler(RequestValidationError)
    async def invalid(request, error):
        if request.url.path.startswith(('/api/sources', '/api/source-playlists/', '/api/imports/')):
            # Pydantic's default error includes the submitted body, which can
            # contain credentials even for a missing unrelated field.
            return JSONResponse(status_code=422, content={'detail': '저장소 설정 항목과 입력 형식을 확인하세요.'})
        return await request_validation_exception_handler(request, error)

    @app.get('/api/sources')
    def listing(_=Depends(admin), db=Depends(session)):
        return [{'id': s.library_id, 'kind': s.kind, 'name': l.name, 'url': s.url,
                 'username': s.username, 'enabled': s.enabled, 'status': l.status,
                 'last_scan': l.last_scan, 'scan_report': l.scan_report}
                for s, l in db.execute(select(RemoteSource, Library).join(Library))]

    @app.post('/api/sources/navidrome', status_code=201)
    def add(body: SourceInput, _=Depends(admin), db=Depends(session)):
        url = source_url(body.url)
        if url.startswith('http:') and not body.allow_http:
            raise HTTPException(400, 'HTTP 연결을 사용하려면 암호화되지 않은 연결 허용을 선택하세요.')
        name, username = body.name.strip(), body.username.strip()
        if not name or not username:
            raise HTTPException(400, '저장소 이름과 계정을 입력하세요.')
        if db.scalar(select(RemoteSource).where(RemoteSource.url == url, RemoteSource.username == username)):
            raise HTTPException(409, '같은 서버와 계정이 이미 등록됐습니다.')
        library_id = uid()
        source = RemoteSource(library_id=library_id, url=url, username=username, enabled=True,
            credential=sources.seal(library_id, body.password.get_secret_value()))
        # Verify read access before committing any persistent source or empty library.
        provider = sources.adapter(source)
        provider.call('ping', deadline=time.monotonic() + 15)
        provider.call('search3', {'query': '', 'songCount': 1, 'albumCount': 0, 'artistCount': 0},
                      deadline=time.monotonic() + 15)
        db.add(Library(id=library_id, name=name, root='navidrome:' + library_id,
                       root_identity=library_id))
        db.flush()
        db.add(source)
        db.commit()
        return {'id': library_id, 'job': scans.submit(library_id)}

    @app.put('/api/sources/{library_id}')
    def change(library_id: str, body: SourceUpdate, _=Depends(admin), db=Depends(session)):
        def read_source():
            source = db.get(RemoteSource, library_id)
            if source is None:
                raise HTTPException(404, '저장소를 찾을 수 없습니다.')
            if db.scalar(select(ScanJob.id).where(ScanJob.library_id == library_id,
                    ScanJob.status.in_(['queued', 'running']))):
                raise HTTPException(409, '목록 갱신이 끝난 뒤 연결 설정을 변경하세요.')
            return source

        name = body.name.strip()
        if not name:
            raise HTTPException(400, '저장소 이름을 입력하세요.')
        source = read_source()
        generation = source.generation
        credential = source.credential
        if body.password is not None:
            credential = sources.seal(library_id, body.password.get_secret_value())
        proposed = RemoteSource(library_id=library_id, kind=source.kind, url=source.url,
                                username=source.username, credential=credential, enabled=body.enabled)
        db.rollback()
        if body.enabled:
            sources.adapter(proposed).call('ping', deadline=time.monotonic() + 15)
        if not lock_album_library(db, library_id):
            raise HTTPException(404, '저장소를 찾을 수 없습니다.')
        source = read_source()
        if source.generation != generation:
            raise HTTPException(409, '저장소 설정이 변경됐습니다. 다시 시도해 주세요.')
        source.credential = credential
        source.enabled = body.enabled
        source.generation += 1
        db.get(Library, library_id).name = name
        db.commit()
        return {'id': library_id, 'enabled': source.enabled}
