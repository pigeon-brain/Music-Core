"""Provider capabilities stay outside catalog identity and controller models."""
import hashlib
import secrets
import math
import json
import time
from typing import Protocol



class LibraryProvider(Protocol):
    def probe(self) -> dict: ...


class RecommendationProvider(Protocol):
    def candidates(self, recording_id: str, limit: int) -> list: ...


class MediaSource(Protocol):
    def resolve(self, asset_id: str) -> object: ...


class PlaybackTransport(Protocol):
    def reported_state(self, endpoint_id: str) -> dict: ...


class NavidromeAdapter:
    def __init__(self, url, username, password, transport=None):
        self.url, self.username, self.password = url.rstrip("/"), username, password
        self.transport = transport
        self._sonic_supported = False

    def _parameters(self, parameters=None):
        salt = secrets.token_hex(12)
        return {"u": self.username, "t": hashlib.md5((self.password + salt).encode()).hexdigest(),
                "s": salt, "v": "1.16.1", "c": "MusicCore", "f": "json", **(parameters or {})}

    def call(self, method, parameters=None, *, deadline=None, cancelled=None):
        import httpx
        try:
            remaining = deadline-time.monotonic() if deadline is not None else 15
            if remaining<=0 or (cancelled and cancelled()):raise ValueError('추천 요청 대기 시간이 끝났습니다.')
            timeout=httpx.Timeout(min(5,remaining),connect=min(3,remaining)) if deadline is not None else 15
            with httpx.Client(timeout=timeout, follow_redirects=False, transport=self.transport) as client:
                if deadline is None:
                    response = client.post(f"{self.url}/rest/{method}.view", data=self._parameters(parameters))
                    response.raise_for_status()
                    root = response.json()["subsonic-response"]
                else:
                    # Socket timeouts alone allow a slowly trickling response to run indefinitely.
                    data=bytearray()
                    with client.stream('POST',f'{self.url}/rest/{method}.view',data=self._parameters(parameters)) as response:
                        response.raise_for_status()
                        for chunk in response.iter_bytes():
                            if time.monotonic()>=deadline or (cancelled and cancelled()):raise ValueError('추천 요청 대기 시간이 끝났습니다.')
                            if len(data)+len(chunk)>8*1024*1024:raise ValueError('추천 응답 크기 한도를 초과했습니다.')
                            data.extend(chunk)
                    root=json.loads(data)['subsonic-response']
                if not isinstance(root,dict):raise ValueError('Navidrome 응답 형식이 올바르지 않습니다.')
                if root.get("status") != "ok":
                    raise ValueError(f"Navidrome API 오류 ({root.get('error', {}).get('code', 'unknown')})")
                return root
        except (httpx.HTTPError, KeyError, TypeError, json.JSONDecodeError, UnicodeDecodeError) as error:
            raise ValueError(f"Navidrome 연결 실패 ({type(error).__name__})") from None

    def original_matches(self, song_id, size, digest):
        """Compare original bytes without saving a download or changing source state."""
        import httpx
        expected = int(size)
        if expected <= 0:
            return False
        try:
            with httpx.Client(timeout=60, follow_redirects=False, transport=self.transport) as client:
                with client.stream("POST", f"{self.url}/rest/download.view",
                                   data=self._parameters({"id": song_id}),
                                   headers={"Accept-Encoding": "identity"}) as response:
                    response.raise_for_status()
                    content_type = response.headers.get("content-type", "").lower()
                    if "xml" in content_type or "json" in content_type:
                        return False
                    length = response.headers.get("content-length")
                    if length is not None and length != str(expected):
                        return False
                    total, actual = 0, hashlib.sha256()
                    for chunk in response.iter_bytes(chunk_size=1024 * 1024):
                        total += len(chunk)
                        if total > expected:
                            return False
                        actual.update(chunk)
                    return total == expected and secrets.compare_digest(actual.hexdigest(), digest)
        except httpx.HTTPError as error:
            raise ValueError(f"Navidrome 원본 검증 실패 ({type(error).__name__})") from None

    def probe(self):
        ping = self.call("ping")
        playlists = self.call("getPlaylists").get("playlists", {}).get("playlist", [])
        return {"connected": True, "server_version": ping.get("serverVersion"),
                "api_version": ping.get("version"), "playlist_count": len(playlists),
                "checked": ["ping", "getPlaylists"], "writes_performed": False}

    def songs(self, *, deadline=None, max_songs=1000000):
        seen = set()
        for offset in range(0, 1000000, 500):
            songs = self.call("search3", {"query": "", "songCount": 500, "songOffset": offset,
                                         "albumCount": 0, "artistCount": 0}, **({'deadline': deadline} if deadline else {})).get("searchResult3", {}).get("song", [])
            if not songs:
                return
            for song in songs:
                if len(seen) >= max_songs:
                    raise ValueError('한 번에 가져올 수 있는 곡 수를 초과했습니다.')
                if song["id"] in seen:
                    raise ValueError("Navidrome 검색 결과가 반복됐습니다. 이번 동기화를 취소합니다.")
                seen.add(song["id"])
                yield song
        raise ValueError("한 번에 가져올 수 있는 곡 수를 초과했습니다.")

    def playlists(self, *, deadline=None):
        return self.call("getPlaylists", deadline=deadline).get("playlists", {}).get("playlist", [])

    def playlist(self, playlist_id, *, deadline=None):
        return self.call("getPlaylist", {"id": playlist_id}, deadline=deadline).get("playlist", {})

    def sonic_candidates(self, song_id, limit=200, *, deadline=None, cancelled=None):
        deadline=deadline if deadline is not None else time.monotonic()+20
        if not self._sonic_supported:
            extensions=self.call('getOpenSubsonicExtensions',deadline=deadline,cancelled=cancelled).get('openSubsonicExtensions', [])
            if not isinstance(extensions,list) or not any(isinstance(item,dict) and item.get('name')=='sonicSimilarity' and isinstance(item.get('versions'),list) and 1 in item['versions'] for item in extensions):
                raise ValueError('Navidrome의 sonicSimilarity 확장이 활성화되지 않았습니다.')
            self._sonic_supported=True
        result=self.call('getSonicSimilarTracks', {'id':song_id,'count':max(1,min(limit,1000))},deadline=deadline,cancelled=cancelled)
        rows=result.get('sonicMatch')
        if not isinstance(rows,list):
            raise ValueError('음향 추천 응답 형식이 올바르지 않습니다.')
        candidates=[]
        for row in rows[:1000]:
            if not isinstance(row,dict):continue
            entry=row.get('entry');score=row.get('similarity')
            if (not isinstance(entry,dict) or not isinstance(entry.get('id'),str) or
                isinstance(score,bool) or not isinstance(score,(int,float)) or not math.isfinite(score) or not 0<=score<=1):continue
            candidates.append({'external_id':entry['id'],'similarity':score})
        return candidates
