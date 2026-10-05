"""Actual Python remote pipe/spooled-FD command, using synthetic values only."""
import json
from pathlib import Path

from fastapi import HTTPException
from core.remote_media import RemoteMedia
from core.transcode import command


profiles = [
    {"codec": "mp3", "kbps": 192, "sample_rate": 44100, "channels": 2},
    {"codec": "flac", "sample_rate": 22050, "bit_depth": 16},
    {"codec": "flac", "sample_rate": 48000, "bit_depth": 24},
]
codecs = ["FLAC", "MP3", "WAV", "OGG", "OPUS", "M4A", "MP4", "AIF", "AIFF", "APE", "WV", "AAC"]
cases = []
for codec in codecs:
    remote = RemoteMedia(None, "synthetic-track", "synthetic-revision", 1, codec)
    for piped in (True, False):
        for profile in profiles:
            for start in (0.0, 0.125, 42.75):
                source = "pipe:0" if piped else "/proc/self/fd/3"
                expected = command("synthetic-ffmpeg", remote if piped else source, profile, start,
                                   None if piped else remote.demuxer)
                cases.append({"codec": codec, "piped": piped, "source": source,
                              "profile": profile, "start": start, "expected": expected})
for codec in ("", "http", "wav"):
    remote = RemoteMedia(None, "synthetic-track", "synthetic-revision", 1, codec)
    try:
        command("synthetic-ffmpeg", remote, profiles[0], 0.0)
    except HTTPException as error:
        cases.append({"codec": codec, "piped": True, "source": "pipe:0", "profile": profiles[0], "start": 0.0,
                      "error": {"status": error.status_code, "message": error.detail}})
path = Path(__file__).resolve().parents[1] / "transcode_remote_fixture.json"
path.write_text(json.dumps({"cases": cases}, ensure_ascii=False, separators=(",", ":")) + "\n", encoding="utf-8")
print(json.dumps({"command_cases": len(cases), "input_codecs": len(codecs)}))
