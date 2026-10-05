"""Generate synthetic embedded-tag files and actual core.lyrics/Mutagen goldens.

The output directory must be disposable. No real audio or remote source is read.
Run with FFmpeg on Linux for the complete encoded-container corpus; --without-ffmpeg
provides the same ID3/APE contract cases locally using synthetic stream headers.
"""
import argparse
import hashlib
import json
from pathlib import Path
import shutil
import struct
import subprocess
import sys
import zlib

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT))
import mutagen
from mutagen.id3 import ID3, USLT, SYLT, APIC, Encoding
from mutagen.apev2 import APEv2
from core import lyrics


def syncsafe(value):
    return bytes((value >> shift) & 127 for shift in (21, 14, 7, 0))


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--directory', required=True, type=Path)
    parser.add_argument('--out', required=True, type=Path)
    parser.add_argument('--ffmpeg', default='ffmpeg')
    parser.add_argument('--without-ffmpeg', action='store_true')
    args = parser.parse_args()
    directory = args.directory.resolve()
    directory.mkdir(parents=True, exist_ok=True)
    if any(directory.iterdir()):
        raise SystemExit('synthetic corpus directory must be empty')
    rows = []
    # Valid MPEG frames, sufficient for Mutagen's audio-header validation. These
    # are parser fixtures rather than a claim about perceptual audio decoding.
    mpeg = (b'\xff\xfb\x90\x64' + bytes(413)) * 16

    def record(path, family, legacy=False):
        info = path.stat()
        result = lyrics._read(str(path), info.st_size, info.st_mtime_ns, None, None, None)
        encoded = json.dumps(result, ensure_ascii=False, sort_keys=True, separators=(',', ':'))
        if legacy and not result['text']:
            raise AssertionError('legacy boundary must contain actual Mutagen lyrics')
        rows.append({'name': path.stem, 'file': path.name, 'family': family, 'legacy': legacy,
                     'expected': result, 'sha256': hashlib.sha256(encoded.encode()).hexdigest()})

    def mp3(name, frames, version=4):
        path = directory / (name + '.mp3')
        path.write_bytes(mpeg)
        tags = ID3()
        for frame in frames:
            tags.add(frame)
        tags.save(path, v2_version=version, padding=lambda _: 0)
        record(path, 'ID3')

    for encoding, text in [(Encoding.LATIN1, 'caf\u00e9\nsecond'),
                           (Encoding.UTF16, '[00:01.25]\ud55c\uae00 \U0001f3b5'),
                           (Encoding.UTF16BE, '\ub178\ub798\n\u65e5\u672c'),
                           (Encoding.UTF8, '[00:03]\U0001f642\n[00:01]first')]:
        mp3('id3_encoding_' + str(int(encoding)), [USLT(encoding=encoding, lang='eng', desc='', text=text)])
    for version in (3, 4):
        mp3('sylt_v' + str(version), [SYLT(encoding=1 if version == 3 else 3, lang='eng', format=2,
             type=1, desc='', text=[('late', 3000), ('zero', 0), ('same-a', 1), ('same-b', 1)]),
             USLT(encoding=3, lang='eng', desc='', text='must not win')], version)
    mp3('sylt_frame_timing_ignored', [SYLT(encoding=3, lang='eng', format=1, type=1, desc='', text=[('ignored', 3)]), USLT(encoding=3, lang='eng', desc='', text='fallback')])
    mp3('sylt_empty_line', [SYLT(encoding=3, lang='eng', format=2, type=1, desc='', text=[('', 0)])])
    mp3('sylt_limits', [SYLT(encoding=3, lang='eng', format=2, type=1, desc='', text=[('\U0001f642' * 9000, 99)] * 40)])
    mp3('sylt_5000', [SYLT(encoding=3, lang='eng', format=2, type=1, desc='', text=[('x', i) for i in range(5010)])])
    mp3('uslt_key_order', [USLT(encoding=3, lang='zho', desc='z', text='later'), USLT(encoding=3, lang='eng', desc='A', text='first')])
    mp3('uslt_empty_then_next', [USLT(encoding=3, lang='eng', desc='a', text='  '), USLT(encoding=3, lang='eng', desc='b', text='second')])
    mp3('uslt_nul', [USLT(encoding=3, lang='eng', desc='', text='before\0after')])
    mp3('id3_large_artwork', [APIC(encoding=3, mime='image/jpeg', type=3, desc='synthetic', data=b'x' * (5 << 20)), USLT(encoding=3, lang='eng', desc='', text='after artwork')])

    def raw_id3(name, body, version=4, flags=0):
        path = directory / (name + '.mp3')
        path.write_bytes(b'ID3' + bytes((version, 0, flags)) + syncsafe(len(body)) + body + mpeg)
        record(path, 'ID3 raw')

    def frame(key, payload, version=4, flags=0):
        size = syncsafe(len(payload)) if version == 4 else struct.pack('>I', len(payload))
        return key.encode() + size + struct.pack('>H', flags) + payload

    payload = b'\x03eng\0[00:01.25]compressed \xed\x95\x9c\xea\xb8\x80'
    for version in (3, 4):
        raw_id3('id3_compressed_v' + str(version), frame('USLT', struct.pack('>I', len(payload)) + zlib.compress(payload), version, 0x80 if version == 3 else 0x09), version)
    payload = b'\x00eng\0latin \xff\xe1 bytes'
    escaped = payload.replace(b'\xff', b'\xff\0')
    raw_id3('id3_unsync_v4', frame('USLT', escaped, flags=2))
    raw = frame('USLT', payload, 3)
    raw_id3('id3_unsync_v3', raw.replace(b'\xff', b'\xff\0'), 3, 128)
    raw_id3('id3_invalid_utf8', frame('USLT', b'\x03eng\0bad\xff'))
    raw_id3('id3_utf16_missing_bom', frame('USLT', b'\x01eng\0\0' + 'fallback'.encode('utf-16-le')))
    raw_id3('id3_utf16_odd_termination', frame('USLT', b'\x01eng\xff\xfe\0\0\xff\xfeh\0i\0\0'))
    raw_id3('id3_duplicate_hashkey', frame('USLT', b'\x03eng\0first') + frame('USLT', b'\x03eng\0last'))
    raw_id3('id3_sylt_source_order', frame('SYLT', b'\x03eng\x02\x01z\0first\0' + struct.pack('>I', 10)) + frame('SYLT', b'\x03eng\x02\x01a\0second\0' + struct.pack('>I', 20)))
    payload22 = b'\x00eng\0version two'
    raw_id3('id3_v22', b'ULT' + len(payload22).to_bytes(3, 'big') + payload22, 2)
    # Non-syncsafe v2.4 sizes: a naive reader stops in the picture's zeros.
    path = directory / 'id3_integer_size_legacy.mp3'
    raw = frame('APIC', bytes(256), 3) + frame('USLT', b'\x03eng\0actual lyrics', 3)
    path.write_bytes(b'ID3\x04\0\0' + syncsafe(len(raw)) + raw + mpeg)
    record(path, 'ID3 legacy boundary', legacy=True)

    # A tiny synthetic Monkey's Audio header is accepted by Mutagen's actual
    # container parser; no Monkey's Audio encoder is assumed to be installed.
    ape_header = b'MAC ' + struct.pack('<H', 3990) + bytes(50) + struct.pack('<IIIHHI', 73728, 4410, 1, 16, 2, 44100)
    for name, pairs in [('ape_plain', [('Lyrics', 'plain\ntext')]),
                        ('ape_nul_values', [('Lyrics', 'one\0two')]),
                        ('ape_alias_order', [('UnsyncedLyrics', 'later'), ('SyncedLyrics', '[00:02]also later'), ('Lyrics', '[00:01]first')]),
                        ('ape_artwork', [('Cover Art (Front)', b'cover\0' + b'x' * (5 << 20)), ('Lyrics', 'after cover')])]:
        path = directory / (name + '.ape')
        path.write_bytes(ape_header)
        tags = APEv2()
        for key, value in pairs:
            tags[key] = value
        tags.save(path)
        record(path, 'APEv2 synthetic header')
    path = directory / 'ape_lyrics3_tail_legacy.ape'
    shutil.copyfile(directory / 'ape_plain.ape', path)
    block = b'LYRICSBEGINhello'
    with path.open('ab') as stream:
        stream.write(block + f'{len(block):06d}'.encode() + b'LYRICS200' + b'TAG' + bytes(125))
    record(path, 'APEv2 legacy boundary', legacy=True)

    if not args.without_ffmpeg:
        codecs = {'flac': 'flac', 'ogg': 'libvorbis', 'opus': 'libopus', 'm4a': 'aac',
                  'mp4': 'aac', 'wav': 'pcm_s16le', 'aif': 'pcm_s16be', 'aiff': 'pcm_s16be', 'wv': 'wavpack', 'mp3': 'libmp3lame'}
        for extension, codec in codecs.items():
            base = directory / ('encoded_empty.' + extension)
            command = [args.ffmpeg, '-hide_banner', '-loglevel', 'error', '-nostdin', '-f', 'lavfi', '-i', 'sine=frequency=440:sample_rate=44100:duration=0.15', '-map_metadata', '-1', '-c:a', codec, '-y', str(base)]
            subprocess.run(command, check=True, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, timeout=30)
            record(base, 'FFmpeg ' + extension)
            path = directory / ('encoded_lyrics.' + extension)
            shutil.copyfile(base, path)
            audio = mutagen.File(path)
            if audio.tags is None:
                audio.add_tags()
            if extension in {'wav', 'aif', 'aiff', 'mp3'}:
                audio.tags.add(USLT(encoding=3, lang='eng', desc='', text='[00:02]\ud55c\uae00\n[00:01]first'))
            elif extension in {'m4a', 'mp4'}:
                audio.tags['\xa9lyr'] = ['[00:02]second', '[00:01]first']
            else:
                audio.tags['UnsyncedLyrics'] = ['later'] if extension != 'wv' else 'later'
                audio.tags['SyncedLyrics'] = ['[00:03]later'] if extension != 'wv' else '[00:03]later'
                audio.tags['Lyrics'] = ['[00:02]\ud55c\uae00', '[00:01]first'] if extension != 'wv' else '[00:02]\ud55c\uae00\0[00:01]first'
            audio.save()
            record(path, 'FFmpeg ' + extension)
            if extension in {'flac', 'ogg', 'opus'}:
                large = directory / ('encoded_large_cover.' + extension)
                shutil.copyfile(path, large)
                audio = mutagen.File(large)
                audio.tags['metadata_block_picture'] = ['A' * (5 << 20)]
                audio.save()
                record(large, 'FFmpeg ' + extension)
    output = {'mutagen_version': mutagen.version_string, 'ffmpeg': not args.without_ffmpeg,
              'directory': str(directory), 'cases': rows}
    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_text(json.dumps(output, ensure_ascii=False, separators=(',', ':')), encoding='utf-8')
    print(json.dumps({'cases': len(rows), 'ffmpeg': output['ffmpeg']}))


if __name__ == '__main__':
    main()
