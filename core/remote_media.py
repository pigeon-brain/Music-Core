"""Credential-free client URLs and bounded original-byte forwarding."""
import asyncio
import re
import shutil
from dataclasses import dataclass

from fastapi import HTTPException
from starlette.responses import Response, StreamingResponse

HEADERS = {'Cache-Control': 'private, no-store', 'Referrer-Policy': 'no-referrer', 'X-Content-Type-Options': 'nosniff'}


@dataclass(repr=False)
class RemoteMedia:
    adapter: object
    external_id: str
    revision: str
    size: int
    codec: str

    @property
    def demuxer(self):
        formats = {'FLAC': 'flac', 'MP3': 'mp3', 'WAV': 'wav', 'OGG': 'ogg',
                   'OPUS': 'ogg', 'M4A': 'mov', 'MP4': 'mov', 'AIF': 'aiff',
                   'AIFF': 'aiff', 'APE': 'ape', 'WV': 'wv', 'AAC': 'aac'}
        if self.codec not in formats:
            raise HTTPException(422, '이 원격 음원 형식의 변환은 지원하지 않습니다. 원본 전송을 선택하세요.')
        return formats[self.codec]

    async def materialize(self, path, limit):
        # Containers with tail indexes need seeking. Only the requested track
        # is spooled, with a cap, disk reserve, and unconditional caller cleanup.
        if self.size and self.size > limit:
            raise OSError('Remote input exceeds temporary storage budget')
        class Writer:
            def __init__(self):
                self.file = path.open('xb')
                self.size = 0
            def write(self, data):
                self.size += len(data)
                if self.size > limit or shutil.disk_usage(path.parent).free < 128 * 1024 * 1024:
                    raise OSError('Remote input storage budget')
                self.file.write(data)
            async def drain(self):
                pass
            def close(self):
                self.file.close()
            async def wait_closed(self):
                pass
        await self.feed(Writer())

    def validate(self, response, requested_range=None):
        if response.status_code == 416:
            raise HTTPException(416, '원본의 요청 범위를 벗어났습니다.')
        if response.status_code not in {200, 206}:
            raise HTTPException(502, '원격 음악 서버가 원본을 보내지 못했습니다. 연결과 계정 권한을 확인하세요.')
        mime = response.headers.get('content-type', '').split(';')[0].lower()
        if not (mime.startswith('audio/') or mime in {'application/octet-stream', 'application/ogg'}):
            raise HTTPException(502, '원격 서버가 음원 대신 오류 응답을 보냈습니다.')
        if response.headers.get('content-encoding', 'identity') != 'identity':
            raise HTTPException(502, '원본 스트림의 전송 인코딩이 예상과 다릅니다.')
        length = response.headers.get('content-length')
        if length is not None and (not length.isdigit() or int(length) > 16 * 1024**3):
            raise HTTPException(502, '원격 음원 크기 응답이 올바르지 않습니다.')
        if response.status_code == 206:
            match = re.fullmatch(r'bytes (\d+)-(\d+)/(\d+)', response.headers.get('content-range', ''))
            if not requested_range or not match:
                raise HTTPException(502, '원격 서버의 부분 전송 응답이 올바르지 않습니다.')
            start, end, total = map(int, match.groups())
            if end < start or end >= total or (self.size and self.size != total) or (length and int(length) != end-start+1):
                raise HTTPException(409, '원격 원본 크기가 바뀌었습니다. 저장소 목록을 갱신하세요.')
            requested = re.fullmatch(r'bytes=(\d*)-(\d*)', requested_range)
            lo, hi = requested.groups()
            expected_start = int(lo) if lo else max(0, total-int(hi))
            expected_end = min(int(hi), total-1) if lo and hi else total-1
            if (start, end) != (expected_start, expected_end):
                raise HTTPException(502, '원격 서버가 다른 바이트 범위를 반환했습니다.')
        elif self.size and length is not None and int(length) != self.size:
            raise HTTPException(409, '원격 원본 크기가 바뀌었습니다. 저장소 목록을 갱신하세요.')

    def response(self):
        import httpx
        source = self

        class OriginalResponse(Response):
            async def __call__(self, scope, receive, send):
                headers = dict(scope['headers'])
                range_value = headers.get(b'range', b'').decode('ascii', errors='replace')
                upstream_headers = {'Accept-Encoding': 'identity'}
                if range_value:
                    if len(range_value) > 100 or not re.fullmatch(r'bytes=(?:\d+-\d*|-\d+)', range_value):
                        raise HTTPException(416, '단일 바이트 범위만 요청할 수 있습니다.')
                    upstream_headers['Range'] = range_value
                try:
                    async with httpx.AsyncClient(timeout=httpx.Timeout(30, connect=5), follow_redirects=False,
                            transport=source.adapter.transport) as client:
                        async with client.stream('POST', source.adapter.url + '/rest/stream.view',
                                data=source.adapter._parameters({'id': source.external_id, 'format': 'raw'}),
                                headers=upstream_headers) as remote:
                            source.validate(remote, range_value)
                            forwarded = {**HEADERS, **{k: remote.headers[k] for k in
                                ('content-type', 'content-length', 'content-range', 'accept-ranges') if k in remote.headers}}
                            if scope['method'] == 'HEAD':
                                await Response(status_code=remote.status_code, headers=forwarded)(scope, receive, send)
                                return
                            async def chunks():
                                received = 0
                                expected = int(remote.headers['content-length']) if 'content-length' in remote.headers else None
                                if expected is None:
                                    if remote.status_code == 206:
                                        bounds = re.fullmatch(r'bytes (\d+)-(\d+)/(\d+)', remote.headers['content-range'])
                                        expected = int(bounds[2])-int(bounds[1])+1
                                    else:
                                        expected = source.size or None
                                async for chunk in remote.aiter_raw():
                                    received += len(chunk)
                                    if received > (expected if expected is not None else source.size or 16 * 1024**3):
                                        raise OSError('Remote original exceeded its size')
                                    yield chunk
                                if expected is not None and received != expected:
                                    raise OSError('Remote original was truncated')
                            await StreamingResponse(chunks(), status_code=remote.status_code,
                                headers=forwarded)(scope, receive, send)
                except httpx.HTTPError:
                    # No upstream URL, token, exception or error body reaches a client.
                    raise HTTPException(502, '원격 음악 서버와 통신하지 못했습니다.') from None
        return OriginalResponse()

    async def feed(self, writer):
        """Feed FFmpeg via stdin, keeping credentials out of command arguments."""
        import httpx
        try:
            async with httpx.AsyncClient(timeout=httpx.Timeout(30, connect=5), follow_redirects=False,
                    transport=self.adapter.transport) as client:
                async with client.stream('POST', self.adapter.url + '/rest/stream.view',
                        data=self.adapter._parameters({'id': self.external_id, 'format': 'raw'}),
                        headers={'Accept-Encoding': 'identity'}) as remote:
                    self.validate(remote)
                    received = 0
                    async for chunk in remote.aiter_raw():
                        received += len(chunk)
                        if received > (self.size or 16 * 1024**3):
                            raise OSError('Remote original exceeded its size')
                        writer.write(chunk)
                        await writer.drain()
                    if self.size and received != self.size:
                        raise OSError('Remote original was truncated')
        finally:
            writer.close()
            try:
                await writer.wait_closed()
            except (BrokenPipeError, ConnectionResetError):
                pass
