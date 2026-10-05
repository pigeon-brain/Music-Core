"""Synthetic Mutagen artwork-selection oracle; never reads a user's music."""
import argparse
import base64
import hashlib
from io import BytesIO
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
from mutagen.id3 import ID3, APIC
from mutagen.flac import Picture
from mutagen.apev2 import APEv2
from mutagen.mp4 import MP4Cover
from PIL import Image
from core.artwork import embedded_art


def main():
    p = argparse.ArgumentParser()
    p.add_argument('--directory', type=Path, required=True)
    p.add_argument('--out', type=Path, required=True)
    p.add_argument('--ffmpeg', default='ffmpeg')
    p.add_argument('--without-ffmpeg', action='store_true')
    args = p.parse_args()
    directory = args.directory.resolve()
    directory.mkdir(parents=True, exist_ok=True)
    if any(directory.iterdir()):
        raise SystemExit('synthetic corpus directory must be empty')
    rows = []

    def raster(format, color):
        out = BytesIO()
        Image.new('RGB', (3, 2), color).save(out, format)
        return out.getvalue()
    png, jpg, webp = raster('PNG', 'red'), raster('JPEG', 'green'), raster('WEBP', 'blue')

    def record(path, family, legacy=False):
        info = path.stat()
        result = embedded_art(str(path), info.st_mtime_ns, info.st_size)
        if legacy and result is None:
            raise AssertionError('legacy fixture must contain Python artwork')
        rows.append(dict(name=path.stem, file=path.name, family=family, legacy=legacy,
                         mime=result[1] if result else None,
                         size=len(result[0]) if result else 0,
                         sha256=hashlib.sha256(result[0]).hexdigest() if result else None))

    mpeg = (b'\xff\xfb\x90\x64' + bytes(413)) * 16
    syncsafe = lambda n: bytes((n >> shift) & 127 for shift in (21, 14, 7, 0))

    def frame(payload, version=4, flags=0, key=b'APIC'):
        size = syncsafe(len(payload)) if version == 4 else struct.pack('>I', len(payload))
        return key + size + struct.pack('>H', flags) + payload

    def apic(data, kind=3, desc=b'', mime=b'image/jpeg'):
        return b'\x03' + mime + b'\0' + bytes([kind]) + desc + b'\0' + data

    def raw_id3(name, body, version=4, flags=0, legacy=False):
        path = directory / (name + '.mp3')
        path.write_bytes(b'ID3' + bytes([version, 0, flags]) + syncsafe(len(body)) + body + mpeg)
        record(path, 'ID3', legacy)

    for name, data in [('png', png), ('jpeg', jpg), ('webp', webp), ('magic_only', b'\xff\xd8\xff'), ('unsupported', b'GIF89a fake')]:
        raw_id3('id3_' + name, frame(apic(data, mime=b'intentionally/wrong')))
    raw_id3('id3_front_priority', frame(apic(png, 4, b'back')) + frame(apic(jpg, 3, b'front')))
    raw_id3('id3_front_stable', frame(apic(png, 3, b'first')) + frame(apic(jpg, 3, b'second')))
    raw_id3('id3_duplicate_description', frame(apic(png)) + frame(apic(jpg)))
    raw_id3('id3_invalid_front_fallback', frame(apic(b'GIF89a', 3)) + frame(apic(webp, 4)))
    raw_id3('id3_exact_limit', frame(apic(b'\xff\xd8\xff' + bytes((8 << 20) - 3))))
    raw_id3('id3_oversize_front_fallback', frame(apic(b'\xff\xd8\xff' + bytes((8 << 20) - 2), 3)) + frame(apic(png, 4)))
    raw_id3('id3_unrelated_large_binary', frame(b'owner\0' + bytes(13 << 20), key=b'PRIV') + frame(apic(png)))
    raw_id3('id3_malformed_apic_then_valid', frame(b'\xffbad') + frame(apic(webp)))
    for version in (3, 4):
        payload = apic(png)
        raw_id3('id3_compressed_v' + str(version), frame(struct.pack('>I', len(payload)) + zlib.compress(payload), version, 0x80 if version == 3 else 9), version)
    payload = apic(jpg)
    raw_id3('id3_unsync_v4', frame(payload.replace(b'\xff', b'\xff\0'), flags=2))
    body = frame(payload, 3)
    raw_id3('id3_unsync_v3', body.replace(b'\xff', b'\xff\0'), 3, 128)
    payload = b'\x00PNG\x03\0' + png
    raw_id3('id3_v22_picture', b'PIC' + len(payload).to_bytes(3, 'big') + payload, 2)
    raw_id3('id3_integer_size_legacy', frame(bytes(256), 3, key=b'TXXX') + frame(apic(png), 3), legacy=True)
    for encoding in (0, 1, 2, 3):
        path = directory / ('id3_encoding_' + str(encoding) + '.mp3')
        path.write_bytes(mpeg)
        tags = ID3()
        tags.add(APIC(encoding=encoding, mime='image/jpeg', type=3,
                      desc='caf\u00e9' if encoding == 0 else '\ud55c\uae00 \U0001f642', data=png))
        tags.save(path, padding=lambda _: 0)
        record(path, 'ID3')

    def picture(data, kind=3):
        value = Picture()
        value.type, value.mime, value.desc = kind, 'wrong/mime', 'synthetic'
        value.width, value.height, value.depth, value.data = 3, 2, 24, data
        return value

    def block(kind, body, last=False):
        return bytes([kind | (128 if last else 0)]) + len(body).to_bytes(3, 'big') + body

    # Mutagen's real FLAC parser accepts a stream-info-only synthetic stream;
    # FFmpeg below additionally proves actual encoded audio/container handling.
    streaminfo = bytes(10) + ((44100 << 44) | (1 << 41) | (15 << 36) | 4410).to_bytes(8, 'big') + bytes(16)
    def vorbis(values):
        body = struct.pack('<II', 0, len(values))
        for value in values:
            raw = b'metadata_block_picture=' + value
            body += struct.pack('<I', len(raw)) + raw
        return body

    def flac(name, blocks):
        path = directory / (name + '.flac')
        path.write_bytes(b'fLaC' + block(0, streaminfo) + b''.join(block(kind, body, index == len(blocks) - 1) for index, (kind, body) in enumerate(blocks)))
        record(path, 'FLAC synthetic header')

    flac('flac_front_priority', [(6, picture(png, 4).write()), (6, picture(jpg, 3).write())])
    flac('flac_stable_front', [(6, picture(png).write()), (6, picture(jpg).write())])
    flac('flac_pictures_before_comments', [(4, vorbis([base64.b64encode(picture(jpg).write())])), (6, picture(png).write())])
    flac('flac_comments_front_priority', [(6, picture(png, 4).write()), (4, vorbis([base64.b64encode(picture(jpg).write())]))])
    flac('flac_bad_picture_cancels_valid', [(6, picture(png).write()), (4, vorbis([b'not-base64!']))])
    flac('flac_malformed_decoded_picture', [(6, picture(png).write()), (4, vorbis([base64.b64encode(b'too short')]))])
    flac('flac_bad_later_comment', [(4, vorbis([base64.b64encode(picture(png).write()), b'AAA']))])
    flac('flac_base64_ignored_ascii', [(4, vorbis([b'!!!' + base64.b64encode(picture(webp).write()) + b'\n====garbage']))])
    flac('flac_oversized_ascii_value', [(6, picture(png).write()), (4, vorbis([b'A' * ((12 << 20) + 1)]))])
    flac('flac_unicode_byte_limit', [(6, picture(png).write()), (4, vorbis(['\u00e9'.encode() * ((6 << 20) + 1)]))])
    flac('flac_second_comment_block_ignored', [(4, vorbis([base64.b64encode(picture(png).write())])), (4, vorbis([b'AAA']))])
    flac('flac_oversize_front_fallback', [(6, picture(b'\xff\xd8\xff' + bytes((8 << 20) - 2)).write()), (6, picture(webp, 4).write())])
    path = directory / 'flac_wrong_outer_picture_length.flac'
    body = picture(png).write()
    path.write_bytes(b'fLaC' + block(0, streaminfo) + b'\x86\0\0\x01' + body)
    record(path, 'FLAC synthetic header')

    ape_header = b'MAC ' + struct.pack('<H', 3990) + bytes(50) + struct.pack('<IIIHHI', 73728, 4410, 1, 16, 2, 44100)
    for name, values in [('ape_cover_not_selected', {'Cover Art (Front)': b'front.png\0' + png}),
                         ('ape_base64_picture', {'metadata_block_picture': base64.b64encode(picture(png).write()).decode()})]:
        path = directory / (name + '.ape')
        path.write_bytes(ape_header)
        tags = APEv2()
        for key, value in values.items():
            tags[key] = value
        tags.save(path)
        record(path, 'APEv2 synthetic header')

    if not args.without_ffmpeg:
        codecs = {'flac': 'flac', 'ogg': 'libvorbis', 'opus': 'libopus', 'm4a': 'aac', 'mp4': 'aac',
                  'wav': 'pcm_s16le', 'aif': 'pcm_s16be', 'aiff': 'pcm_s16be', 'wv': 'wavpack', 'mp3': 'libmp3lame'}
        for extension, codec in codecs.items():
            base = directory / ('encoded_empty.' + extension)
            subprocess.run([args.ffmpeg, '-hide_banner', '-loglevel', 'error', '-nostdin', '-f', 'lavfi', '-i', 'sine=frequency=440:sample_rate=44100:duration=0.15', '-map_metadata', '-1', '-c:a', codec, '-y', str(base)], check=True, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, timeout=30)
            record(base, 'FFmpeg ' + extension)
            path = directory / ('encoded_art.' + extension)
            shutil.copyfile(base, path)
            audio = mutagen.File(path)
            if audio.tags is None:
                audio.add_tags()
            if extension in {'wav', 'aif', 'aiff', 'mp3'}:
                audio.tags.add(APIC(encoding=3, mime='wrong/mime', type=4, desc='back', data=png))
                audio.tags.add(APIC(encoding=3, mime='wrong/mime', type=3, desc='front', data=webp))
            elif extension in {'m4a', 'mp4'}:
                audio.tags['covr'] = [MP4Cover(b'GIF89a', imageformat=MP4Cover.FORMAT_JPEG), MP4Cover(webp, imageformat=MP4Cover.FORMAT_JPEG), MP4Cover(jpg)]
            elif extension == 'flac':
                audio.add_picture(picture(png, 4))
                audio.add_picture(picture(webp, 3))
            else:
                values = [base64.b64encode(picture(png, 4).write()).decode(), base64.b64encode(picture(webp).write()).decode()]
                audio.tags['metadata_block_picture'] = values if extension != 'wv' else '\0'.join(values)
            audio.save()
            record(path, 'FFmpeg ' + extension)
            if extension in {'ogg', 'opus'}:
                path2 = directory / ('encoded_large_first_picture.' + extension)
                shutil.copyfile(path, path2)
                audio = mutagen.File(path2)
                audio.tags['metadata_block_picture'] = [base64.b64encode(picture(b'\xff\xd8\xff' + bytes((8 << 20) - 2)).write()).decode(), base64.b64encode(picture(jpg, 4).write()).decode()]
                audio.save()
                record(path2, 'FFmpeg ' + extension)
                path3 = directory / ('encoded_exact_limit_picture.' + extension)
                shutil.copyfile(path, path3)
                audio = mutagen.File(path3)
                audio.tags['metadata_block_picture'] = [base64.b64encode(picture(b'\xff\xd8\xff' + bytes((8 << 20) - 3)).write()).decode()]
                audio.save()
                record(path3, 'FFmpeg ' + extension)
    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_text(json.dumps(dict(directory=str(directory), mutagen_version=mutagen.version_string, ffmpeg=not args.without_ffmpeg, cases=rows), separators=(',', ':')), encoding='utf-8')
    print(json.dumps(dict(cases=len(rows), legacy=sum(row['legacy'] for row in rows), ffmpeg=not args.without_ffmpeg)))


if __name__ == '__main__':
    main()
