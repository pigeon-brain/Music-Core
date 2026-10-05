"""Encode synthetic audio, then record actual Mutagen and FFprobe measurements.

No library, database, URL or user media is read. Temporary audio is removed.
The JSON contains synthetic encoded bytes so a standalone Go test binary can
repeat the exact same measurements without Python or an encoder.
"""
import argparse
import base64
import hashlib
import json
import math
from pathlib import Path
import random
import shutil
import struct
import subprocess
import tempfile
import wave
import zlib

import mutagen
from mutagen.id3 import APIC
from mutagen.flac import Picture
from mutagen.mp4 import MP4Cover


def command(arguments):
    result = subprocess.run(arguments, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                            stderr=subprocess.DEVNULL, timeout=30, check=False)
    if result.returncode:
        raise RuntimeError('synthetic encoder/probe failed')
    return result.stdout


def cover_png():
    def chunk(kind, data):
        return struct.pack('>I', len(data))+kind+data+struct.pack('>I', zlib.crc32(kind+data))
    rng = random.Random(179)
    pixels = b''.join(b'\0'+rng.randbytes(256*3) for _ in range(256))
    return b'\x89PNG\r\n\x1a\n'+chunk(b'IHDR', struct.pack('>IIBBBBB', 256, 256, 8, 2, 0, 0, 0))+chunk(b'IDAT', zlib.compress(pixels))+chunk(b'IEND', b'')


def generate(ffmpeg, ffprobe):
    fixtures = []
    with tempfile.TemporaryDirectory(prefix='musiccore-synthetic-bitrate-') as temporary:
        directory = Path(temporary)
        source = directory/'synthetic.wav'
        with wave.open(str(source), 'wb') as audio:
            audio.setparams((2, 2, 48000, 0, 'NONE', 'not compressed'))
            frames = bytearray()
            for index in range(48000*3):
                at = index/48000
                amplitude = 16000 if int(at*4) % 3 else 1000
                sample = int(amplitude*(math.sin(at*2*math.pi*440)+0.35*math.sin(at*2*math.pi*1661))/1.35)
                frames.extend(struct.pack('<hh', sample, sample))
            audio.writeframes(frames)
        cases = [
            ('mp3-cbr', 'mp3', ['-c:a', 'libmp3lame', '-b:a', '128k']),
            ('mp3-vbr', 'mp3', ['-c:a', 'libmp3lame', '-q:a', '2']),
            ('mp3-no-xing', 'mp3', ['-c:a', 'libmp3lame', '-b:a', '96k', '-write_xing', '0']),
            ('aac-m4a', 'm4a', ['-c:a', 'aac', '-b:a', '96k']),
            ('aac-mp4', 'mp4', ['-c:a', 'aac', '-q:a', '2']),
            ('alac-m4a', 'm4a', ['-c:a', 'alac']),
            ('vorbis-vbr', 'ogg', ['-c:a', 'libvorbis', '-q:a', '4']),
            ('opus-vbr', 'opus', ['-c:a', 'libopus', '-b:a', '64k', '-vbr', 'on']),
            ('opus-cbr', 'opus', ['-c:a', 'libopus', '-b:a', '96k', '-vbr', 'off']),
        ]

        def record(name, path, covered=False):
            data = path.read_bytes()
            try:
                audio = mutagen.File(path)
                bitrate = int(getattr(getattr(audio, 'info', None), 'bitrate', 0))
            except (mutagen.MutagenError, OSError, ValueError):
                bitrate = 0
            probe = subprocess.run([ffprobe, '-v', 'quiet', '-select_streams', 'a:0', '-show_entries',
                                    'stream=codec_name,bit_rate:format=format_name', '-of', 'json', str(path)],
                                   stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                                   timeout=10, check=False)
            parsed = json.loads(probe.stdout or b'{}')
            streams = parsed.get('streams', [])
            fixtures.append({'name': name, 'extension': path.suffix, 'bitrate': bitrate,
                             'ffprobe': parsed, 'ffprobe_valid': probe.returncode == 0 and bool(streams),
                             'covered': covered, 'sha256': hashlib.sha256(data).hexdigest(),
                             'bytes_b64': base64.b64encode(data).decode('ascii')})

        for name, extension, options in cases:
            output = directory/(name+'.'+extension)
            command([ffmpeg, '-nostdin', '-v', 'error', '-y', '-i', str(source), '-map', '0:a:0', '-map_metadata', '-1', *options, str(output)])
            record(name, output)
            covered = directory/(name+'-cover.'+extension)
            shutil.copyfile(output, covered)
            audio = mutagen.File(covered)
            png = cover_png()
            if extension == 'mp3':
                if audio.tags is None:
                    audio.add_tags()
                audio.tags.add(APIC(mime='image/png', type=3, desc='Synthetic fixture', data=png))
            elif extension in ('m4a', 'mp4'):
                audio['covr'] = [MP4Cover(png, imageformat=MP4Cover.FORMAT_PNG)]
            else:
                picture = Picture()
                picture.data, picture.type, picture.mime = png, 3, 'image/png'
                picture.width, picture.height, picture.depth = 256, 256, 24
                audio['metadata_block_picture'] = [base64.b64encode(picture.write()).decode('ascii')]
            audio.save()
            record(name+'-cover', covered, True)
        invalid = directory/'invalid.mp3'
        invalid.write_bytes(b'synthetic invalid audio\0'*10)
        record('invalid-audio', invalid)
        empty = directory/'empty.mp4'
        empty.write_bytes(b'')
        record('empty-container', empty)
    return fixtures


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--ffmpeg', default='ffmpeg')
    parser.add_argument('--ffprobe', default='ffprobe')
    parser.add_argument('--output', type=Path, default=Path(__file__).resolve().parents[1]/'playback_bitrate_fixture.json')
    arguments = parser.parse_args()
    fixtures = generate(arguments.ffmpeg, arguments.ffprobe)
    result = {'mutagen': mutagen.version_string, 'ffmpeg': command([arguments.ffmpeg, '-version']).decode().splitlines()[0], 'cases': fixtures}
    arguments.output.write_text(json.dumps(result, separators=(',', ':'))+'\n', encoding='utf-8')
    differences = [{'name': item['name'], 'mutagen': item['bitrate'], 'ffprobe_stream': item['ffprobe'].get('streams', [{}])[0].get('bit_rate')}
                   for item in fixtures if item['ffprobe'].get('streams') and int(item['ffprobe']['streams'][0].get('bit_rate', '0')) != item['bitrate']]
    print(json.dumps({'cases': len(fixtures), 'covered': sum(item['covered'] for item in fixtures),
                      'mutagen': mutagen.version_string, 'raw_ffprobe_differences': differences}))


if __name__ == '__main__':
    main()
