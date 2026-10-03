import wave
from pathlib import Path

import pytest
from fastapi.testclient import TestClient
from mutagen.id3 import TALB, TCON, TIT2, TPE1
from mutagen.wave import WAVE

from core.api import create_app
from core.settings import Settings


def make_song(path: Path, title="夜の音", artist="Aimer", album="Evening", genre="Anime"):
    path.parent.mkdir(parents=True, exist_ok=True)
    with wave.open(str(path), "wb") as output:
        output.setnchannels(1)
        output.setsampwidth(2)
        output.setframerate(8000)
        output.writeframes(b"\x00\x00" * 800)
    audio = WAVE(path)
    audio.add_tags()
    for frame in [TIT2(encoding=3, text=title), TPE1(encoding=3, text=artist), TALB(encoding=3, text=album), TCON(encoding=3, text=genre)]:
        audio.tags.add(frame)
    audio.save()


@pytest.fixture
def environment(tmp_path):
    music = tmp_path / "music"
    music.mkdir()
    app = create_app(Settings(f"sqlite:///{(tmp_path / 'test.db').as_posix()}", "owner-secret-token-for-tests", [music],
                             artwork_cache_dir=str(tmp_path/'artwork'), artwork_precache=False))
    with TestClient(app) as client:
        client.headers["Authorization"] = "Bearer owner-secret-token-for-tests"
        library = client.post("/api/libraries", json={"name": "NAS", "path": str(music)}).json()["id"]
        yield client, music, library, app
    app.state.engine.dispose()
