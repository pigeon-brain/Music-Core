"""Bounded validation for original JPEGs beyond the legacy 20MP profile."""
import os
import shutil
import subprocess
import sys


def supported(data, width, height):
    if not (0 < width <= 13000 and 0 < height <= 13000
            and width * height <= 120_000_000
            and len(data) <= 32 << 20 and data.startswith(b'\xff\xd8\xff')):
        return False
    components = None
    pos = 2
    while pos + 4 <= len(data):
        if data[pos] != 0xff:
            return False
        while pos < len(data) and data[pos] == 0xff:
            pos += 1
        if pos + 3 > len(data):
            return False
        marker = data[pos]
        size = int.from_bytes(data[pos+1:pos+3], 'big')
        if not 2 <= size <= len(data) - pos - 1:
            return False
        payload = memoryview(data)[pos+3:pos+1+size]
        pos += 1 + size
        if marker == 0xc0:
            if (components is not None or len(payload) < 6 or payload[0] != 8
                    or int.from_bytes(payload[1:3], 'big') != height
                    or int.from_bytes(payload[3:5], 'big') != width):
                return False
            count = payload[5]
            if count not in (1, 3) or len(payload) != 6 + 3 * count:
                return False
            components = []
            blocks = 0
            for i in range(6, len(payload), 3):
                component, sample, quantization = payload[i:i+3]
                h, v = sample >> 4, sample & 15
                if component in components or not (1 <= h <= 2 and 1 <= v <= 2) or quantization > 3:
                    return False
                blocks += h * v
                components.append(component)
            if blocks > 10:
                return False
        elif marker == 0xda:
            if (not components or len(payload) != 4 + 2 * len(components)
                    or payload[0] != len(components) or bytes(payload[-3:]) != b'\x00\x3f\x00'):
                return False
            if any(payload[1+2*i] != component or payload[2+2*i] & 0xee
                   for i, component in enumerate(components)):
                return False
            start = pos
            while (pos := data.find(b'\xff', pos)) != -1:
                while pos < len(data) and data[pos] == 0xff:
                    pos += 1
                if pos == len(data):
                    return False
                marker = data[pos]
                if marker == 0xd9:
                    return pos > start + 1 and pos + 1 == len(data)
                if marker and not 0xd0 <= marker <= 0xd7:
                    return False
                pos += 1
            return False
        elif marker not in (0xc4, 0xdb, 0xdd, 0xfe) and not 0xe0 <= marker <= 0xef:
            return False
    return False


def linux_worker():
    return sys.platform == 'linux'


def process_limit():
    return shutil.which('prlimit') if linux_worker() else None


def render(data, width, height, size, orientation):
    limiter = process_limit()
    if not limiter:
        return None
    lowres = max((n for n in (1, 2, 3) if min(width, height) >> n >= size), default=0)
    if not lowres or ((width + (1 << lowres) - 1) >> lowres) * ((height + (1 << lowres) - 1) >> lowres) > 20_000_000:
        return None
    binary = os.environ.get('MUSIC_FFMPEG', 'ffmpeg')
    scaled_width = (width + (1 << lowres) - 1) >> lowres
    scaled_height = (height + (1 << lowres) - 1) >> lowres
    factor = min(1, size / max(scaled_width, scaled_height))
    dimensions = (max(1, round(scaled_width * factor)), max(1, round(scaled_height * factor)))
    filters = f'scale={dimensions[0]}:{dimensions[1]}:flags=lanczos,format=bgra'
    filters += {2: ',hflip', 3: ',hflip,vflip', 4: ',vflip', 5: ',transpose=clock,hflip',
                6: ',transpose=clock', 7: ',transpose=clock,vflip', 8: ',transpose=cclock'}.get(orientation, '')
    try:
        result = subprocess.run([
            limiter, '--as=536870912', '--cpu=8', '--', binary,
            '-hide_banner', '-loglevel', 'error', '-nostdin', '-threads', '1',
            '-filter_threads', '1', '-max_alloc', '536870912',
            '-protocol_whitelist', 'pipe', '-noautorotate', '-lowres', str(lowres),
            '-xerror', '-err_detect', 'explode', '-max_error_rate', '0',
            '-f', 'mjpeg', '-i', 'pipe:0', '-vf', filters, '-frames:v', '1',
            '-an', '-sn', '-dn', '-c:v', 'libwebp', '-quality', '82',
            '-compression_level', '3', '-pix_fmt', 'bgra', '-threads', '1',
            '-fs', str(8 << 20), '-f', 'webp', 'pipe:1',
        ], input=data, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
            timeout=12, check=False)
        if result.returncode == 0 and 12 < len(result.stdout) <= 8 << 20 and result.stdout[8:12] == b'WEBP':
            return result.stdout, 'image/webp'
    except (OSError, subprocess.TimeoutExpired):
        pass
    return None
