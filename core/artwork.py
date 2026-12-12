"""Read embedded raster artwork without changing music files."""
import base64
from io import BytesIO
import warnings
from pathlib import Path
from contextlib import contextmanager
from threading import Condition

import mutagen
from mutagen.flac import Picture

from . import artwork_large_jpeg


class DecodeBudget:
    """Weight concurrent Pillow jobs by pixels; allow a large image alone.

    Estimates two RGBA copies plus thumbnail workspace. This is admission
    control, not a claim that Pillow/native process RAM has a hard byte limit.
    """
    def __init__(self, limit=96 * 1024 * 1024):
        self.limit = limit
        self.used = 0
        self.condition = Condition()

    @contextmanager
    def reserve(self, estimate):
        weight = min(self.limit, estimate)
        with self.condition:
            self.condition.wait_for(lambda: self.used + weight <= self.limit)
            self.used += weight
        try:
            yield
        finally:
            with self.condition:
                self.used -= weight
                self.condition.notify_all()


decode_budget = DecodeBudget()
ORIGINAL_ARTWORK_MAX_BYTES = 32 * 1024 * 1024
EMBEDDED_ARTWORK_METADATA_MAX_BYTES = 12 * 1024 * 1024


def image_type(data):
    if data.startswith(b'\xff\xd8\xff'):
        return 'image/jpeg'
    if data.startswith(b'\x89PNG\r\n\x1a\n'):
        return 'image/png'
    if data.startswith(b'RIFF') and data[8:12] == b'WEBP':
        return 'image/webp'
    return None


class OriginalArtworkError(ValueError):
    def __init__(self, status_code, message):
        super().__init__(message)
        self.status_code = status_code


def original_artwork(art):
    """Check raster headers without decoding or changing the original bytes."""
    from PIL import Image, UnidentifiedImageError
    if len(art[0]) > ORIGINAL_ARTWORK_MAX_BYTES:
        raise OriginalArtworkError(413, '원본 사진은 32MiB까지 지원합니다.')
    try:
        with warnings.catch_warnings():
            warnings.simplefilter('ignore', Image.DecompressionBombWarning)
            with Image.open(BytesIO(art[0]), formats=['JPEG', 'PNG', 'WEBP']) as image:
                if image.format not in {'JPEG', 'PNG', 'WEBP'}:
                    raise ValueError('Unsupported raster format')
                if image.width * image.height > 20_000_000:
                    if image.format != 'JPEG' or not artwork_large_jpeg.supported(art[0], *image.size):
                        raise OriginalArtworkError(413, '원본 사진은 2천만 픽셀까지 지원합니다.')
                    if not artwork_large_jpeg.linux_worker():
                        raise OriginalArtworkError(415, '이 플랫폼에서는 고해상도 JPEG를 지원하지 않습니다.')
                    if not artwork_large_jpeg.process_limit():
                        raise OriginalArtworkError(503, '고해상도 JPEG 검증을 사용할 수 없습니다.')
    except Image.DecompressionBombError:
        raise OriginalArtworkError(413, '원본 사진은 2천만 픽셀까지 지원합니다.') from None
    except OriginalArtworkError:
        raise
    except (OSError, ValueError, UnidentifiedImageError):
        raise OriginalArtworkError(422, '원본 사진을 읽을 수 없습니다.') from None
    return art


def embedded_art(path: str, mtime_ns: int, size: int):
    # Stat values invalidate the bounded cache after file replacement. The API
    # checks permission and resolves the mounted path before every cache lookup.
    try:
        # Mutagen allocates an ID3 tag as one block. Bound it before parsing,
        # while leaving room for non-image fields around a supported picture.
        with Path(path).open('rb') as file:
            header = file.read(10)
        if len(header) == 10 and header[:3] == b'ID3' and all(octet < 128 for octet in header[6:10]):
            tag_size = sum(value << shift for value, shift in zip(header[6:10], (21, 14, 7, 0)))
            if tag_size > ORIGINAL_ARTWORK_MAX_BYTES + EMBEDDED_ARTWORK_METADATA_MAX_BYTES:
                raise OriginalArtworkError(413, '내장 사진의 메타데이터 크기 한도를 초과했습니다.')
        audio = mutagen.File(path)
        if audio is None:
            return None
        pictures = list(getattr(audio, 'pictures', []))
        tags = audio.tags or {}
        pictures.extend(value for key, value in tags.items() if str(key).upper().startswith('APIC'))
        for value in tags.get('metadata_block_picture', []):
            if len(value) <= EMBEDDED_ARTWORK_METADATA_MAX_BYTES:
                pictures.append(Picture(base64.b64decode(value)))
        pictures.sort(key=lambda p: getattr(p, 'type', 0) != 3)
        candidates = [p.data for p in pictures] + list(tags.get('covr', []))
        oversized = False
        for data in candidates:
            data = bytes(data)
            mime = image_type(data)
            if not mime:
                continue
            if len(data) <= ORIGINAL_ARTWORK_MAX_BYTES:
                return data, mime
            oversized = True
        if oversized:
            raise OriginalArtworkError(413, '내장 원본 사진은 32MiB까지 지원합니다.')
    except OriginalArtworkError:
        raise
    except (OSError, ValueError, mutagen.MutagenError):
        pass
    return None


def folder_image(path: str, mtime_ns: int, size: int):
    try:
        if size > 32 * 1024 * 1024:
            return None
        with Path(path).open('rb') as image:
            data = image.read(32 * 1024 * 1024 + 1)
        mime = image_type(data)
        return (data, mime) if mime and len(data) <= 32 * 1024 * 1024 else None
    except OSError:
        return None


def artwork_for(path: Path, renderer=None):
    stat = path.stat()
    embedded_error = None
    try:
        embedded = embedded_art(str(path), stat.st_mtime_ns, stat.st_size)
    except OriginalArtworkError as error:
        embedded, embedded_error = None, error
    # The caller has already resolved this audio path and rejected symlink
    # parents. Look only beside the track; never walk into parent directories.
    names = [stem + suffix for stem in ('front', 'cover', 'folder') for suffix in ('.jpg', '.jpeg', '.png', '.webp')]
    try:
        candidates = {p.name.casefold(): p for p in path.parent.iterdir() if p.name.casefold() in names}
        if not candidates and embedded_error is None:
            return embedded
        embedded_resolution = artwork_resolution(embedded)
        for name in names:
            image = candidates.get(name)
            if image is None or image.is_symlink() or not image.is_file() or image.resolve().parent != path.parent:
                continue
            info = image.stat()
            result = folder_image(str(image), info.st_mtime_ns, info.st_size)
            resolution = artwork_resolution(result)
            if resolution <= embedded_resolution:
                continue
            if large_artwork(result) and not (renderer or resize_artwork)(result, 960):
                continue
            return result
    except OSError:
        pass
    if embedded_error is not None:
        raise embedded_error
    return embedded


def artwork_resolution(art):
    if art is None:
        return 0
    from PIL import Image, UnidentifiedImageError
    try:
        with warnings.catch_warnings():
            warnings.simplefilter('ignore', Image.DecompressionBombWarning)
            with Image.open(BytesIO(art[0]), formats=['JPEG', 'PNG', 'WEBP']) as image:
                if image.width * image.height <= 20_000_000 or (
                        image.format == 'JPEG' and artwork_large_jpeg.process_limit()
                        and artwork_large_jpeg.supported(art[0], *image.size)):
                    return min(image.size)
    except (OSError, ValueError, UnidentifiedImageError, Image.DecompressionBombError):
        pass
    return 0


def large_artwork(art):
    if art is None or image_type(art[0]) != 'image/jpeg':
        return False
    from PIL import Image
    try:
        with warnings.catch_warnings():
            warnings.simplefilter('ignore', Image.DecompressionBombWarning)
            with Image.open(BytesIO(art[0]), formats=['JPEG']) as image:
                return image.width * image.height > 20_000_000
    except (OSError, ValueError, Image.DecompressionBombError):
        return False


def resize_artwork(art, size):
    if art is None:
        return None
    # The HTTP process normally delegates decoding to its recyclable worker.
    from PIL import Image, ImageOps, UnidentifiedImageError
    try:
        with warnings.catch_warnings():
            # JPEG draft reduces dimensions in the decoder before pixel allocation.
            # Bound its header dimensions explicitly; other formats retain 20 MP.
            warnings.simplefilter('ignore', Image.DecompressionBombWarning)
            with Image.open(BytesIO(art[0])) as image:
                if image.width * image.height > (160_000_000 if image.format == 'JPEG' else 20_000_000):
                    return None
                if (image.format == 'JPEG' and image.width * image.height > 20_000_000
                        and artwork_large_jpeg.supported(art[0], *image.size)):
                    with decode_budget.reserve(decode_budget.limit):
                        return artwork_large_jpeg.render(art[0], *image.size, size, image.getexif().get(274, 1))
                image.draft('RGB', (size, size))
                if image.width * image.height > 20_000_000:
                    return None
                estimate = image.width * image.height * 8 + size * size * 12
                with decode_budget.reserve(estimate):
                    # Pillow thumbnail performs decoder draft/reduce before
                    # resize. Transpose only the small result, in place; the
                    # default exif_transpose copies even unrotated originals.
                    image.thumbnail((size, size), Image.Resampling.LANCZOS)
                    ImageOps.exif_transpose(image, in_place=True)
                    with BytesIO() as buffer:
                        image.save(buffer, format='WEBP', quality=82, method=3)
                        return buffer.getvalue(), 'image/webp'
    except (OSError, ValueError, UnidentifiedImageError, Image.DecompressionBombError, Image.DecompressionBombWarning):
        return None


_default_thumbnails = None
def thumbnail_for(path: Path, size: int):
    global _default_thumbnails
    if _default_thumbnails is None:
        from .thumbnail_cache import ThumbnailCache
        _default_thumbnails = ThumbnailCache()
    return _default_thumbnails.get(path, size)
