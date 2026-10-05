"""Read-only embedded lyrics and same-name sidecars. No online lyric scraping."""
import re
from functools import lru_cache
from pathlib import Path

import mutagen

MAX_TEXT = 256 * 1024
STAMP = re.compile(r'\[(\d{1,3}):(\d{2})(?:[.:](\d{1,3}))?\]')


def parse(text, source):
    text = text[:MAX_TEXT].replace('\x00', '')
    offsets = re.findall(r'\[offset:([+-]?\d+)\]', text, flags=re.I)
    offset = int(offsets[-1]) / 1000 if offsets else 0
    lines = []
    plain = []
    remaining = MAX_TEXT
    for line in text.splitlines():
        stamps = list(STAMP.finditer(line))
        content = STAMP.sub('', line).strip()
        if re.fullmatch(r'\[(?:ar|al|ti|by|offset|re|ve|length):.*\]', content, re.I):
            continue
        if stamps:
            for stamp in stamps:
                if len(lines) >= 5000 or remaining <= 0:
                    break
                minutes, seconds, fraction = stamp.groups()
                if int(seconds) < 60:
                    bounded = content[:remaining]
                    lines.append({'time': max(0, int(minutes) * 60 + int(seconds) + float('0.' + (fraction or '0')) + offset), 'text': bounded})
                    remaining -= len(bounded) + 1
        elif content:
            plain.append(content)
    lines.sort(key=lambda line: line['time'])
    return {'source': source, 'synced': bool(lines), 'lines': lines,
            'text': '\n'.join(line['text'] for line in lines) if lines else '\n'.join(plain)}


@lru_cache(maxsize=32)
def _read(filename, size, modified, sidecar, side_size, side_modified):
    if sidecar:
        data = Path(sidecar).read_bytes()
        if len(data) <= MAX_TEXT:
            encodings = ['utf-16'] if data.startswith((b'\xff\xfe', b'\xfe\xff')) else ['utf-8-sig', 'cp949']
            for encoding in encodings:
                try:
                    result = parse(data.decode(encoding), 'sidecar')
                    if result['text']:
                        return result
                    break
                except UnicodeError:
                    continue
    try:
        audio = mutagen.File(filename)
        tags = audio.tags if audio else None
        if tags:
            # ID3 SYLT format 2 is milliseconds; MPEG-frame timing is unsupported.
            for frame in tags.values():
                if getattr(frame, 'FrameID', None) == 'SYLT' and getattr(frame, 'format', None) == 2:
                    lines, remaining = [], MAX_TEXT
                    for text, stamp in frame.text[:5000]:
                        if remaining <= 0:
                            break
                        bounded = str(text)[:min(8192, remaining)]
                        lines.append({'time': max(0, stamp / 1000), 'text': bounded})
                        remaining -= len(bounded) + 1
                    lines.sort(key=lambda line: line['time'])
                    if lines:
                        return {'source': 'embedded', 'synced': True, 'lines': lines, 'text': '\n'.join(line['text'] for line in lines)[:MAX_TEXT]}
            # Vorbis keys() is a set: multiple lyric keys otherwise depend on
            # the process hash seed. Choose deterministically without rewriting tags.
            for key, value in sorted(tags.items(), key=lambda item: str(item[0]).casefold()):
                if str(key).upper().startswith('USLT') or str(key).casefold() in {'lyrics', 'unsyncedlyrics', '©lyr', 'syncedlyrics'}:
                    value = getattr(value, 'text', value)
                    text = '\n'.join(str(v) for v in value) if isinstance(value, (list, tuple)) else str(value)
                    result = parse(text, 'embedded')
                    if result['text']:
                        return result
    except (OSError, ValueError, mutagen.MutagenError):
        pass
    return {'source': None, 'synced': False, 'lines': [], 'text': ''}


def lyrics_for(path):
    # Caller resolves and authorizes the audio path before every cache lookup.
    sidecar = None
    for extension in ['.lrc', '.txt']:
        candidate = path.with_suffix(extension)
        if (candidate.is_file() and not candidate.is_symlink()
                and candidate.resolve().parent == path.parent and candidate.stat().st_size <= MAX_TEXT):
            sidecar = candidate
            break
    info = path.stat()
    side_info = sidecar.stat() if sidecar else None
    return _read(str(path), info.st_size, info.st_mtime_ns, str(sidecar) if sidecar else None,
                 side_info.st_size if side_info else None, side_info.st_mtime_ns if side_info else None)
