"""Read embedded raster artwork without changing music files."""
import base64
from io import BytesIO
import warnings
from pathlib import Path
from contextlib import contextmanager
from threading import Condition

import mutagen
from mutagen.flac import Picture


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
    if len(art[0]) > 32 * 1024 * 1024:
        raise OriginalArtworkError(413, '원본 사진은 32MiB까지 지원합니다.')
    try:
        with warnings.catch_warnings():
            warnings.simplefilter('ignore', Image.DecompressionBombWarning)
            with Image.open(BytesIO(art[0]), formats=['JPEG', 'PNG', 'WEBP']) as image:
                if image.format not in {'JPEG', 'PNG', 'WEBP'}:
                    raise ValueError('Unsupported raster format')
                if image.width * image.height > 20_000_000:
                    raise OriginalArtworkError(413, '원본 사진은 2천만 픽셀까지 지원합니다.')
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
        audio = mutagen.File(path)
        if audio is None:
            return None
        pictures = list(getattr(audio, 'pictures', []))
        tags = audio.tags or {}
        pictures.extend(value for key, value in tags.items() if str(key).upper().startswith('APIC'))
        for value in tags.get('metadata_block_picture', []):
            if len(value) <= 12 * 1024 * 1024:
                pictures.append(Picture(base64.b64decode(value)))
        pictures.sort(key=lambda p: getattr(p, 'type', 0) != 3)
        candidates = [p.data for p in pictures] + list(tags.get('covr', []))
        for data in candidates:
            data = bytes(data)
            mime = image_type(data)
            if mime and len(data) <= 8 * 1024 * 1024:
                return data, mime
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


def artwork_for(path: Path):
    stat = path.stat()
    embedded = embedded_art(str(path), stat.st_mtime_ns, stat.st_size)
    if embedded:
        return embedded
    # The caller has already resolved this audio path and rejected symlink
    # parents. Look only beside the track; never walk into parent directories.
    names = [stem + suffix for stem in ('front', 'cover', 'folder') for suffix in ('.jpg', '.jpeg', '.png', '.webp')]
    try:
        candidates = {p.name.casefold(): p for p in path.parent.iterdir() if p.name.casefold() in names}
        for name in names:
            image = candidates.get(name)
            if image is None or image.is_symlink() or not image.is_file() or image.resolve().parent != path.parent:
                continue
            info = image.stat()
            result = folder_image(str(image), info.st_mtime_ns, info.st_size)
            if result:
                return result
    except OSError:
        pass
    return None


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
