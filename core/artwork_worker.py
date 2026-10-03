"""Small recyclable Pillow process. Only bounded raster bytes cross the pipe."""
import struct
import sys

MAX_IMAGE = 8 * 1024 * 1024
MAX_SOURCE = 32 * 1024 * 1024


def read_exact(stream, size):
    result = bytearray()
    while len(result) < size:
        chunk = stream.read(size - len(result))
        if not chunk:
            raise EOFError('Artwork worker closed')
        result.extend(chunk)
    return bytes(result)


def main():
    from .artwork import resize_artwork
    reader, writer = sys.stdin.buffer, sys.stdout.buffer
    while True:
        try:
            length, size = struct.unpack('!II', read_exact(reader, 8))
        except EOFError:
            return
        if not 0 < length <= MAX_SOURCE or not 0 < size <= 2048:
            return
        art = resize_artwork((read_exact(reader, length), ''), size)
        data = art[0] if art else b''
        if len(data) > MAX_IMAGE:
            data = b''
        writer.write(struct.pack('!I', len(data)))
        writer.write(data)
        writer.flush()


if __name__ == '__main__':
    main()
