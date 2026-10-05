"""Generate public, synthetic expectations from the actual Python property."""
import argparse
import json
from pathlib import Path

from fastapi import HTTPException

from core.remote_media import RemoteMedia


def build():
    known = ["FLAC", "MP3", "WAV", "OGG", "OPUS", "M4A", "MP4", "AIF", "AIFF", "APE", "WV", "AAC"]
    values = known + [codec.lower() for codec in known]
    values += ["", " flac", "FLAC ", "FLAC\n", "FLAC\x00", "ＦＬＡＣ", "FLAС", "ALAC", "WMA", "DSF", "DFF", "PCM", "audio/flac"]
    cases = []
    for index, codec in enumerate(values):
        case = {"name": f"codec_{index:02d}", "codec": codec}
        try:
            case.update(status=200, demuxer=RemoteMedia(None, "synthetic", "revision", 0, codec).demuxer)
        except HTTPException as error:
            case.update(status=error.status_code, detail=error.detail)
        cases.append(case)
    return {"cases": cases}


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--out", type=Path, default=Path(__file__).resolve().parents[1] / "remote_demuxer_fixture.json")
    args = parser.parse_args()
    data = build()
    args.out.write_text(json.dumps(data, ensure_ascii=True, separators=(",", ":")) + "\n", encoding="utf-8")
    print(json.dumps({"cases": len(data["cases"])}))


if __name__ == "__main__":
    main()
