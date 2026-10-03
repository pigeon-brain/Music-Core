"""Create a local synthetic library and start Core; never scans arbitrary user folders."""
import os
import secrets
import sys
import wave
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
os.chdir(ROOT)


def main():
    import uvicorn
    from core.server import CoreServer
    from mutagen.wave import WAVE
    from mutagen.id3 import TIT2, TPE1, TALB, TCON, TDRC
    from sqlalchemy import select
    from core.api import create_app
    from core.models import Library
    from core.scanner import root_identity, scan
    from core.settings import Settings

    local = ROOT / ".local"
    music = local / "demo-music"
    music.mkdir(parents=True, exist_ok=True)
    token_file = local / "dev-token.txt"
    if not token_file.exists():
        token_file.write_text(secrets.token_urlsafe(32), encoding="utf-8")
    token = token_file.read_text().strip()
    tracks = [("달빛 산책", "소리의 숲", "밤의 작은 기록", "Ambient", "2024"),
              ("Blue Hour", "Core Ensemble", "Quiet Corners", "Jazz", "2022"),
              ("도시의 아침", "소리의 숲", "일상의 조각", "Electronic", "2025"),
              ("Warm Paper", "Core Ensemble", "Quiet Corners", "Jazz", "2022"),
              ("비 오는 창가", "시연 음악", "밤의 작은 기록", "Ambient", "2023")]
    for i, (title, artist, album, genre, year) in enumerate(tracks):
        path = music / f"{i+1:02d}.wav"
        if path.exists():
            continue
        with wave.open(str(path), "wb") as handle:
            handle.setparams((1, 2, 8000, 0, "NONE", "not compressed"))
            handle.writeframes(b"\0\0" * 8000 * 10)
        audio = WAVE(path)
        audio.add_tags()
        for tag in [TIT2(encoding=3, text=title), TPE1(encoding=3, text=artist),
                    TALB(encoding=3, text=album), TCON(encoding=3, text=genre), TDRC(encoding=3, text=year)]:
            audio.tags.add(tag)
        audio.save()
    settings = Settings(f"sqlite:///{local / 'dev.db'}", token, [music],
                        local_origins=["http://127.0.0.1:8780", "http://localhost:8780"])
    if (config := local / "trusted-access.json").exists():
        settings.load_trusted_access(config)
    app = create_app(settings)
    with app.state.factory() as db:
        library = db.scalar(select(Library).where(Library.root == str(music)))
        if library is None:
            library = Library(name="시연용 라이브러리 · 무음", root=str(music), root_identity=root_identity(music))
            db.add(library)
            db.commit()
        library_id = library.id
    scan(app.state.factory, library_id)
    print("Local controller: http://127.0.0.1:8780 · Main PC automatic access enabled", flush=True)
    CoreServer(uvicorn.Config(app, host="127.0.0.1", port=8780, access_log=False, proxy_headers=False),
               playback_events=app.state.playback.events).run()


if __name__ == "__main__":
    main()
