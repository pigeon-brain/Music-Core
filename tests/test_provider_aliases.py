import hashlib
from urllib.parse import parse_qs

import httpx
import pytest
from sqlalchemy import select

from conftest import make_song
from core.models import FileAsset, ProviderMapping, ProviderUserState
from core.providers import NavidromeAdapter
from core.sync import INSTANCE, source_path_key, sync_state


def test_real_paths_require_explicit_provider_root(environment):
    client, root, library, app = environment
    make_song(root / 'album/one.wav')
    client.post(f'/api/libraries/{library}/scan')

    class Source:
        def songs(self):
            return iter([{'id': 'real', 'path': '/music/album/one.wav', 'userRating': 5}])

    with app.state.factory() as db:
        assert sync_state(db, Source(), library, 'owner')['ambiguous'] == 1
        result = sync_state(db, Source(), library, 'owner', provider_root='/music')
        assert result['mapped'] == result['states_updated'] == 1
    assert source_path_key('/music-other/album/one.wav', '/music') is None
    assert source_path_key('/music/../other/one.wav', '/music') is None
    assert source_path_key('/music', '/music') is None
    assert source_path_key('', '/music') is None
    assert source_path_key('album/one.wav', '/music') == 'album/one.wav'


def test_aliases_require_original_bytes_and_preserve_conflicting_state(environment):
    client, root, library, app = environment
    make_song(root / "one.wav")
    client.post(f"/api/libraries/{library}/scan")
    songs = [{"id": value, "path": "one.wav", "userRating": 4, "playCount": 7} for value in ("a", "b")]
    checked = []

    class Source:
        def songs(self):
            return iter(songs)

        def original_matches(self, song_id, size, digest):
            checked.append(song_id)
            return size == str((root / "one.wav").stat().st_size) and digest == hashlib.sha256((root / "one.wav").read_bytes()).hexdigest()

    with app.state.factory() as db:
        assert sync_state(db, Source(), library, "owner")["ambiguous"] == 2
        assert checked == []
        result = sync_state(db, Source(), library, "owner", verify_duplicate_paths=True)
        assert result["mapped"] == result["verified_aliases"] == 2
        assert checked == ["a", "b"]
        mappings = list(db.scalars(select(ProviderMapping)))
        assert len(mappings) == 2 and len({m.asset_id for m in mappings}) == 1
        assert {m.method for m in mappings} == {"verified_original_alias"}
        state = db.get(ProviderUserState, (INSTANCE, "owner", mappings[0].asset_id))
        assert state.values["navidrome_play_count"] == 7
        songs[1]["userRating"] = 1
        result = sync_state(db, Source(), library, "owner")
        assert result["state_conflicts"] == 2 and result["states_updated"] == 0
        db.refresh(state)
        assert state.values["rating"] == 4


def test_mismatched_aliases_never_create_partial_mapping(environment):
    client, root, library, app = environment
    make_song(root / "one.wav")
    client.post(f"/api/libraries/{library}/scan")

    class Source:
        def songs(self):
            return iter([{"id": "a", "path": "one.wav"}, {"id": "b", "path": "one.wav"}])

        def original_matches(self, song_id, size, digest):
            return song_id == "a"

    with app.state.factory() as db:
        result = sync_state(db, Source(), library, "owner", verify_duplicate_paths=True)
        assert result["mapped"] == result["states_updated"] == 0
        assert result["content_mismatches"] == result["ambiguous"] == 2
        assert list(db.scalars(select(ProviderMapping))) == []
        assert list(db.scalars(select(ProviderUserState))) == []


@pytest.mark.parametrize("body,headers,expected", [
    (b"original", {"content-type": "audio/flac"}, True),
    (b"differnt", {"content-type": "audio/flac"}, False),
    (b"short", {}, False),
    (b"original-too-long", {}, False),
    (b"original", {"content-type": "text/xml"}, False),
])
def test_download_checks_original_size_hash_and_error_responses(body, headers, expected):
    requests = []

    def response(request):
        requests.append(request)
        return httpx.Response(200, content=body, headers=headers)

    adapter = NavidromeAdapter("http://provider.test", "listener", "private-password", httpx.MockTransport(response))
    assert adapter.original_matches("song", 8, hashlib.sha256(b"original").hexdigest()) is expected
    assert len(requests) == 1 and requests[0].url.path == "/rest/download.view"
    assert "private-password" not in str(requests[0].url)
    data = parse_qs(requests[0].content.decode())
    assert data["id"] == ["song"] and "p" not in data and "t" in data


def test_download_never_follows_redirect_or_exposes_authenticated_url():
    requests = []

    def response(request):
        requests.append(request)
        return httpx.Response(302, headers={"location": "http://other.test/"})

    adapter = NavidromeAdapter("http://provider.test", "listener", "private-password", httpx.MockTransport(response))
    with pytest.raises(ValueError, match="HTTPStatusError") as failure:
        adapter.original_matches("song", 8, hashlib.sha256(b"original").hexdigest())
    assert len(requests) == 1 and "provider.test" not in str(failure.value)
