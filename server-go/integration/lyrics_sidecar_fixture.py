"""Generate encoding/filename goldens with the production sidecar reader."""
import base64
import hashlib
import json
from pathlib import Path
import tempfile

from core.lyrics import lyrics_for

text = '[00:01.00]한글 힣 🎵 <>&\u2028tail'
cases = [
    ('utf8', text.encode()), ('utf8_bom', text.encode('utf-8-sig')),
    ('utf16_le', b'\xff\xfe' + text.encode('utf-16-le')),
    ('utf16_be', b'\xfe\xff' + text.encode('utf-16-be')),
    ('cp949', '[00:01]한글 힣'.encode('cp949')),
    ('cp949_uhc', b'\x81\x41'), ('empty', b''),
    ('invalid_byte', b'\x80'), ('invalid_cp949', b'\x81\x00'),
    ('utf16_odd', b'\xff\xfeA'), ('utf16_unpaired', b'\xff\xfe\x00\xd8'),
    ('utf16_valid_replacement_character', b'\xff\xfe\xfd\xff'),
    ('plain', b'plain\r\nnext\x00'),
    ('max_bytes', b'x' * 262144), ('over_bytes', b'x' * 262145),
]
output = []
with tempfile.TemporaryDirectory(prefix='musiccore-lyrics-golden-') as temporary:
    root = Path(temporary)
    for i, (name, data) in enumerate(cases):
        directory = root / str(i)
        directory.mkdir()
        path = directory / 'synthetic.mp3'
        path.write_bytes(b'WXYZ')
        path.with_suffix('.lrc').write_bytes(data)
        document = lyrics_for(path)
        wire = json.dumps(document, ensure_ascii=False, separators=(',', ':'))
        output.append({'name': name, 'data': base64.b64encode(data).decode(),
                       'wire': wire, 'sha256': hashlib.sha256(wire.encode()).hexdigest()})
names = {name: str(Path(name).with_suffix('.lrc')) for name in
         ('a.mp3', '.a', '..a', '.a.mp3', 'a.', 'a..mp3', '...a.mp3', 'a', 'a.b.c')}
destination = Path(__file__).resolve().parents[1] / 'lyrics_sidecar_fixture.json'
destination.write_text(json.dumps({'cases': output, 'names': names}, ensure_ascii=False, separators=(',', ':')) + '\n', encoding='utf-8')
print(json.dumps({'encoding_cases': len(output), 'filename_cases': len(names)}))
