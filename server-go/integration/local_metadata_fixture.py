"""Create real synthetic audio and the current core.scanner.extract oracle.

Use an empty, disposable directory; no library, database or network is read.
The JSON stores text/technical metadata and digests, never audio/cover bytes.
Run with the repository Python environment, for example:
  python server-go/integration/local_metadata_fixture.py --directory output/local-metadata-corpus --ffmpeg /path/to/ffmpeg
Import generate(Path(...), ffmpeg=...) to regenerate files for another reader.
FFmpeg and Mutagen versions are recorded; hashes are version specific.
"""
import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import shutil
import struct
import subprocess
import sys
from types import SimpleNamespace
from unittest.mock import patch
import wave
import zlib

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT))

import mutagen
from mutagen import id3
from mutagen.apev2 import APEBinaryValue, APETextValue
from mutagen.flac import Picture
from mutagen.mp4 import AtomDataType, MP4Cover, MP4FreeForm
from core.scanner import extract, text_values


def corrected_normalized(path, audio, raw, has_art):
    """Real Core extractor over recovered Mutagen arrays; never calls Go."""
    exposed = dict(raw)
    aliases = {
        'MUSICBRAINZ_TRACKID': 'musicbrainz_trackid', 'MusicBrainz Track Id': 'musicbrainz_trackid',
        'MUSICBRAINZ_ALBUMID': 'musicbrainz_albumid', 'MusicBrainz Album Id': 'musicbrainz_albumid',
        'ISRC': 'isrc', 'REPLAYGAIN_TRACK_GAIN': 'replaygain_track_gain',
        'REPLAYGAIN_ALBUM_GAIN': 'replaygain_album_gain',
    }
    for key, canonical in aliases.items():
        values = raw.get('----:com.apple.iTunes:' + key)
        if values is not None and canonical not in exposed:
            exposed[canonical] = values
    info = SimpleNamespace(length=audio.info.length, **{
        key: getattr(audio.info, key, None)
        for key in ('sample_rate', 'bits_per_sample', 'channels', 'bitrate')})
    if path.suffix.lower() == '.opus':
        info.sample_rate = 48000
    if path.suffix.lower() == '.wv':
        # Actual compressed blocks exclude text/image tags. Duration is from
        # Mutagen, rather than TagLib's rounded native bitrate.
        total = 0
        with path.open('rb') as source:
            while True:
                header = source.read(32)
                if len(header) != 32 or header[:4] != b'wvpk':
                    break
                size = struct.unpack_from('<I', header, 4)[0] + 8
                if size < 32:
                    raise ValueError('invalid synthetic WavPack block')
                total += size
                source.seek(size - 32, 1)
        info.bitrate = int(total * 8 / info.length) if info.length else 0
    with patch('core.scanner.mutagen.File', return_value=SimpleNamespace(info=info, tags=exposed, pictures=[])):
        tags, _ = extract(path)
    tags['has_embedded_art'] = has_art
    return tags


FORMATS = [
    ('flac', 'flac', ['-c:a', 'flac']),
    ('mp3', 'libmp3lame', ['-c:a', 'libmp3lame', '-b:a', '128k']),
    ('m4a', 'alac', ['-c:a', 'alac']),
    ('mp4', 'aac', ['-c:a', 'aac', '-b:a', '96k']),
    ('ogg', 'libvorbis', ['-c:a', 'libvorbis', '-q:a', '4']),
    ('opus', 'libopus', ['-c:a', 'libopus', '-b:a', '64k', '-vbr', 'off']),
    ('wav', 'pcm_s16le', ['-c:a', 'pcm_s16le']),
    ('aif', 'pcm_s16be', ['-c:a', 'pcm_s16be', '-f', 'aiff']),
    ('aiff', 'pcm_s16be', ['-c:a', 'pcm_s16be']),
    ('ape', 'ape', ['-c:a', 'ape']),
    ('wv', 'wavpack', ['-c:a', 'wavpack']),
]
TEXT = {
    'title': ['Synthetic 곡 🎵'], 'album': ['Synthetic Album'],
    'artist': ['First 아티스트', 'Second 🎻'],
    'albumartist': ['Album First', 'Album Second'],
    'artists': ['First 아티스트', 'Second 🎻', 'Third'],
    'genre': ['Rock', 'Jazz'], 'composer': ['Composer One', 'Composer Two'],
    'label': ['Synthetic Label', 'Second Label'], 'date': ['1998-07-21'],
    'tracknumber': ['3/12'], 'discnumber': ['2/4'], 'bpm': ['123.5'],
    'musicbrainz_trackid': ['11111111-1111-4111-8111-111111111111', '22222222-2222-4222-8222-222222222222'],
    'musicbrainz_albumid': ['33333333-3333-4333-8333-333333333333'],
    'isrc': ['USAAA2600001', 'USAAA2600002'],
    'replaygain_track_gain': ['-7.25 dB'], 'replaygain_album_gain': ['-6.00 dB'],
}
# Includes supplementary-plane characters: limits count Unicode characters,
# rather than UTF-8 bytes or UTF-16 code units.
LONG_TEXT = '가🎵é' * 2800 + 'END'


def command(arguments):
    result = subprocess.run(arguments, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                            stderr=subprocess.PIPE, timeout=30, check=False)
    if result.returncode:
        raise RuntimeError('synthetic encoder failed: ' + result.stderr.decode('utf-8', errors='replace')[-1000:])
    return result.stdout


def find_ffmpeg():
    configured = os.environ.get('MUSICCORE_FIXTURE_FFMPEG')
    if configured:
        return configured
    return shutil.which('ffmpeg')


def cover_png():
    def chunk(kind, data):
        return struct.pack('>I', len(data)) + kind + data + struct.pack('>I', zlib.crc32(kind + data))
    return (b'\x89PNG\r\n\x1a\n' + chunk(b'IHDR', struct.pack('>IIBBBBB', 2, 2, 8, 2, 0, 0, 0))
            + chunk(b'IDAT', zlib.compress(b'\0\xff\0\0\0\xff\0' * 2)) + chunk(b'IEND', b''))


def tag_audio(path, *, cover=False, long_text=False, id3_version=4):
    audio = mutagen.File(path)
    if audio.tags is None:
        audio.add_tags()
    audio.tags.clear()
    extension = path.suffix[1:]
    if extension in ('mp3', 'wav', 'aif', 'aiff'):
        frames = {'title': id3.TIT2, 'album': id3.TALB, 'artist': id3.TPE1,
                  'albumartist': id3.TPE2, 'genre': id3.TCON, 'composer': id3.TCOM,
                  'label': id3.TPUB, 'date': id3.TDRC, 'tracknumber': id3.TRCK,
                  'discnumber': id3.TPOS, 'bpm': id3.TBPM, 'isrc': id3.TSRC}
        descriptions = {'artists': 'ARTISTS', 'musicbrainz_trackid': 'MusicBrainz Track Id',
                        'musicbrainz_albumid': 'MusicBrainz Album Id'}
        for key, values in TEXT.items():
            if key in frames:
                audio.tags.add(frames[key](encoding=3, text=values))
            else:
                audio.tags.add(id3.TXXX(encoding=3, desc=descriptions.get(key, key), text=values))
        if long_text:
            audio.tags.add(id3.TXXX(encoding=3, desc='LONG_UNICODE', text=[LONG_TEXT, 'short second value']))
        if cover:
            audio.tags.add(id3.APIC(encoding=3, mime='image/png', type=3, desc='Synthetic front', data=cover_png()))
        audio.save(v2_version=id3_version, v23_sep=None)
        return
    if extension in ('m4a', 'mp4'):
        atoms = {'title': '©nam', 'album': '©alb', 'artist': '©ART', 'albumartist': 'aART',
                 'genre': '©gen', 'composer': '©wrt', 'date': '©day'}
        for key, values in TEXT.items():
            if key in atoms:
                audio[atoms[key]] = values
            elif key not in ('tracknumber', 'discnumber', 'bpm'):
                audio['----:com.apple.iTunes:' + key.upper()] = [MP4FreeForm(value.encode('utf-8') + b'\0', dataformat=AtomDataType.UTF8) for value in values]
        audio['trkn'], audio['disk'], audio['tmpo'] = [(3, 12)], [(2, 4)], [123]
        audio['----:com.apple.iTunes:INVALID_BINARY'] = [MP4FreeForm(b'\xff\xfe\x80', dataformat=AtomDataType.IMPLICIT)]
        audio['----:com.apple.iTunes:MIXED_BINARY'] = [MP4FreeForm('valid 한글\0'.encode(), dataformat=AtomDataType.UTF8), MP4FreeForm(b'\xff', dataformat=AtomDataType.IMPLICIT)]
        if long_text:
            audio['----:com.apple.iTunes:LONG_UNICODE'] = [MP4FreeForm(LONG_TEXT.encode(), dataformat=AtomDataType.UTF8), MP4FreeForm(b'short second value', dataformat=AtomDataType.UTF8)]
        if cover:
            audio['covr'] = [MP4Cover(cover_png(), imageformat=MP4Cover.FORMAT_PNG)]
    else:
        for key, values in TEXT.items():
            audio[key] = values
        if long_text:
            audio['LONG_UNICODE'] = [LONG_TEXT, 'short second value']
        if cover:
            picture = Picture()
            picture.data, picture.type, picture.mime = cover_png(), 3, 'image/png'
            picture.width, picture.height, picture.depth = 2, 2, 24
            if extension == 'flac':
                audio.add_picture(picture)
            elif extension in ('ogg', 'opus'):
                audio['metadata_block_picture'] = [base64.b64encode(picture.write()).decode('ascii')]
            else:
                audio['Cover Art (Front)'] = APEBinaryValue(b'synthetic.png\0' + cover_png())
    audio.save()


def record(path, format, options, features):
    row = {'name': path.stem, 'filename': 'synthetic-album/' + path.name, 'format': format,
           'options': options, 'features': features, 'status': 'ok',
           'sha256': hashlib.sha256(path.read_bytes()).hexdigest(), 'size': path.stat().st_size,
           'tags': None, 'raw': None, 'error_class': None}
    try:
        row['tags'], row['raw'] = extract(path)
        audio = mutagen.File(path)
        # Keep the actual Core oracle unchanged. Recover values from Mutagen's
        # real APE sequence separately to demonstrate the current text_values
        # omission, rather than inventing expected tags in a Go test.
        corrected = dict(row['raw'])
        for key, value in (audio.tags or {}).items():
            if (isinstance(value, APETextValue) and
                    not str(key).upper().startswith('APIC') and
                    str(key).lower() not in {'covr', 'metadata_block_picture'}):
                values = text_values(list(value))
                if values:
                    corrected[str(key)] = values
        row['corrected_raw'] = corrected
        row['corrected_has_embedded_art'] = bool(
            row['tags']['has_embedded_art'] or any(
                str(key).lower() == 'metadata_block_picture' or
                (isinstance(value, APEBinaryValue) and str(key).lower().startswith('cover art ('))
                for key, value in (audio.tags or {}).items()))
        row['corrected_tags'] = corrected_normalized(path, audio, corrected, row['corrected_has_embedded_art'])
    except Exception as error:
        row['status'], row['error_class'] = 'error', type(error).__name__
    return row


def generate(directory: Path, ffmpeg=None):
    """Return manifest rows, leaving only owned synthetic files for parity runs.

    Refuse a populated directory so reruns cannot overwrite existing music.
    Unavailable encoders have no filename/hash/tags and status=unavailable.
    """
    directory = Path(directory).resolve()
    directory.mkdir(parents=True, exist_ok=True)
    if any(directory.iterdir()):
        raise ValueError('synthetic corpus directory must be empty')
    ffmpeg = ffmpeg or find_ffmpeg()
    encoders = set()
    if ffmpeg:
        lines = command([ffmpeg, '-hide_banner', '-encoders']).decode('utf-8', errors='replace').splitlines()
        encoders = {fields[1] for line in lines if len(fields := line.split()) > 1 and fields[0].startswith('A')}
    # APE text currently falls back to the parent name in scanner.extract.
    # Keep that name fixed even when the caller's temporary path changes.
    directory = directory / 'synthetic-album'
    directory.mkdir()
    source = directory / '_synthetic_source.wav'
    with wave.open(str(source), 'wb') as audio:
        audio.setparams((2, 2, 48000, 0, 'NONE', 'not compressed'))
        # Deterministic integer triangle waves, 0.5 seconds, stereo PCM16.
        audio.writeframes(b''.join(struct.pack('<hh', ((i % 109) * 240 - 12960), ((i % 173) * 150 - 12900)) for i in range(24000)))
    rows, encoded = [], {}
    try:
        for extension, encoder, options in FORMATS:
            if encoder not in encoders and extension != 'wav':
                rows.append({'name': 'unavailable-' + extension, 'filename': None, 'format': extension,
                             'options': options, 'features': [], 'status': 'unavailable', 'sha256': None,
                             'size': None, 'tags': None, 'raw': None, 'error_class': None,
                             'reason': 'FFmpeg encoder unavailable: ' + encoder})
                continue
            base = directory / ('tagged.' + extension)
            if extension == 'wav':
                shutil.copyfile(source, base)
            else:
                command([ffmpeg, '-nostdin', '-v', 'error', '-y', '-i', str(source), '-fflags', '+bitexact',
                         '-map', '0:a:0', '-map_metadata', '-1', '-flags:a', '+bitexact', '-threads', '1', *options, str(base)])
            encoded[extension] = base
            tag_audio(base)
            features = ['multiple_artist', 'multiple_artists', 'mbid', 'date', 'label', 'bpm', 'isrc', 'replaygain']
            if extension in ('m4a', 'mp4'):
                features += ['utf8_freeform', 'invalid_binary', 'mixed_binary', 'track_disc_pairs']
            rows.append(record(base, extension, options, features))
            covered = directory / ('covered.' + extension)
            shutil.copyfile(base, covered)
            tag_audio(covered, cover=True)
            rows.append(record(covered, extension, options, features + ['embedded_cover_without_raw_payload']))
        for extension in ('mp3', 'm4a', 'flac', 'wv'):
            if extension in encoded:
                path = directory / ('unicode-limit.' + extension)
                shutil.copyfile(encoded[extension], path)
                tag_audio(path, long_text=True)
                rows.append(record(path, extension, [], ['unicode_8192_character_limit', 'multiple_values']))
        if 'mp3' in encoded:
            path = directory / 'id3-v23-date.mp3'
            shutil.copyfile(encoded['mp3'], path)
            tag_audio(path, id3_version=3)
            rows.append(record(path, 'mp3', ['ID3v2.3', 'v23_sep=None'], ['id3_date', 'multiple_values']))
        for name, payload in [('invalid.mp3', b'synthetic invalid audio\0' * 10), ('empty.mp4', b'')]:
            path = directory / name
            path.write_bytes(payload)
            rows.append(record(path, path.suffix[1:], [], ['invalid_audio']))
    finally:
        source.unlink()
    return rows


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--directory', required=True, type=Path)
    parser.add_argument('--ffmpeg')
    parser.add_argument('--output', type=Path, default=ROOT / 'server-go/local_metadata_fixture.json')
    arguments = parser.parse_args()
    ffmpeg = arguments.ffmpeg or find_ffmpeg()
    rows = generate(arguments.directory, ffmpeg)
    manifest = {'schema_version': 1, 'oracle': 'core.scanner.extract', 'mutagen': mutagen.version_string,
                'ffmpeg': command([ffmpeg, '-version']).decode('utf-8', errors='replace').splitlines()[0] if ffmpeg else None,
                'units': {'duration': 'seconds rounded to 3 decimal places', 'bitrate': 'bits per second or null',
                          'sample_rate': 'Hz or null', 'bit_depth': 'bits per sample or null'},
                'unicode_input_characters': len(LONG_TEXT), 'cases': rows}
    arguments.output.write_text(json.dumps(manifest, ensure_ascii=False, sort_keys=True, indent=2) + '\n', encoding='utf-8')
    print(json.dumps({'cases': len(rows), 'covered_formats': sorted({row['format'] for row in rows if row['status'] == 'ok'}),
                      'unavailable': [row['format'] for row in rows if row['status'] == 'unavailable'],
                      'errors': [row['name'] for row in rows if row['status'] == 'error']}, ensure_ascii=False))


if __name__ == '__main__':
    main()
