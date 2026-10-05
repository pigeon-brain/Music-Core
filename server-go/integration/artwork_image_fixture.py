"""Actual Pillow/Core original headers and renderer observations, synthetic only."""
import base64
import gzip
import hashlib
from io import BytesIO
import json
from pathlib import Path
import struct
import warnings
from unittest.mock import patch
import zlib

from PIL import Image, ImageFile, __version__ as pillow_version
from core.artwork import OriginalArtworkError, image_type, original_artwork, resize_artwork


headers, resizes = [], []


def encoded(format, mode="RGB", width=16, height=8, **options):
    image = Image.new(mode, (width, height), 73 if mode == "L" else (30, 120, 210, 160) if mode in ("RGBA", "CMYK") else (30, 120, 210))
    with BytesIO() as output:
        image.save(output, format=format, **options)
        result = output.getvalue()
    image.close()
    return result


def collect(name, data, *, supplied_mime=None, append_bytes=0):
    actual = data + b"\0" * append_bytes
    mime = image_type(actual)
    art = (actual, supplied_mime if supplied_mime is not None else mime)
    case = {"name": name, "data": base64.b64encode(data).decode(), "append_bytes": append_bytes,
            "bytes": len(actual), "sha256": hashlib.sha256(actual).hexdigest(), "image_type": mime,
            "supplied_mime": art[1]}
    pixel_calls = []

    def no_pixels(*_args, **_kwargs):
        pixel_calls.append(True)
        raise AssertionError("original validation must never decode pixels")

    with patch.object(Image.Image, "load", side_effect=no_pixels), patch.object(ImageFile.ImageFile, "load", side_effect=no_pixels):
        try:
            result = original_artwork(art)
            case.update(status=200, preserved_object=result is art,
                        preserved_bytes=result[0] is actual, output_mime=result[1])
        except OriginalArtworkError as error:
            case.update(status=error.status_code, message=str(error))
        except (IndexError, TypeError, struct.error) as error:
            case["python_error"] = type(error).__name__
        assert not pixel_calls
    case["pixel_decodes"] = len(pixel_calls)
    headers.append(case)


def jpeg_frame(data):
    for i in range(2, len(data) - 1):
        if data[i] == 255 and data[i + 1] in (0xC0, 0xC1, 0xC2):
            return i
    raise AssertionError("synthetic JPEG has no frame")


def jpeg_dimensions(data, width, height):
    result = bytearray(data)
    i = jpeg_frame(data)
    result[i + 5:i + 9] = struct.pack(">HH", height, width)
    return bytes(result)


def png_ihdr(data, *, width=16, height=8, change=None, extra=b""):
    body = bytearray(data[16:29])
    body[:8] = struct.pack(">II", width, height)
    if change:
        body[change[0]] = change[1]
    body.extend(extra)
    chunk = b"IHDR" + body
    return data[:8] + struct.pack(">I", len(body)) + chunk + struct.pack(">I", zlib.crc32(chunk)) + data[33:]


jpeg = encoded("JPEG")
png = encoded("PNG")
webp = encoded("WEBP")
lossless = encoded("WEBP", mode="RGBA", lossless=True)
for name, data in (("jpeg_rgb", jpeg), ("jpeg_gray", encoded("JPEG", mode="L")),
                   ("jpeg_cmyk", encoded("JPEG", mode="CMYK")), ("jpeg_progressive", encoded("JPEG", progressive=True)),
                   ("png_rgb", png), ("png_rgba", encoded("PNG", mode="RGBA")), ("png_gray", encoded("PNG", mode="L")),
                   ("webp_lossy", webp), ("webp_lossless_alpha", lossless)):
    collect(name, data)
collect("mime_is_not_rewritten", jpeg, supplied_mime="image/png")
collect("mime_unknown_is_preserved", jpeg, supplied_mime="synthetic/mime")
for name, data in (("empty", b""), ("random", b"synthetic"), ("jpeg_signature_only", b"\xff\xd8\xff"),
                   ("png_signature_only", png[:8]), ("webp_signature_only", b"RIFF\0\0\0\0WEBP"),
                   ("gif_unsupported", encoded("GIF")), ("bmp_unsupported", encoded("BMP")),
                   ("riff_nonwebp", b"RIFF\0\0\0\0WAVE")):
    collect(name, data)
for format, data in (("jpeg", jpeg), ("png", png), ("webp", webp)):
    collect(format + "_exact_32MiB", data, append_bytes=32 * 1024 * 1024 - len(data))
    collect(format + "_above_32MiB", data, append_bytes=32 * 1024 * 1024 + 1 - len(data))
    for remove in (1, 2, 8, len(data) // 2):
        collect(format + "_truncated_" + str(remove), data[:-remove])
for width, height in ((5000, 4000), (5000, 4001), (1, 1), (0, 8), (16, 0), (65535, 65535)):
    collect(f"jpeg_dimension_{width}x{height}", jpeg_dimensions(jpeg, width, height))
    collect(f"png_dimension_{width}x{height}", png_ihdr(png, width=width, height=height))
frame = jpeg_frame(jpeg)
sos = jpeg.index(b"\xff\xda")
collect("jpeg_sof_without_sos", jpeg[:sos])
collect("jpeg_sos_header_without_pixels", jpeg[:sos + 2 + int.from_bytes(jpeg[sos + 2:sos + 4], "big")])
collect("jpeg_no_eoi", jpeg[:-2])
for marker in (0xC1, 0xC3, 0xC5, 0xC6, 0xC7, 0xC9, 0xCA, 0xCB, 0xCD, 0xCE, 0xCF):
    data = bytearray(jpeg); data[frame + 1] = marker
    collect("jpeg_frame_marker_" + hex(marker), bytes(data))
for bits in (0, 12, 16):
    data = bytearray(jpeg); data[frame + 4] = bits
    collect("jpeg_precision_" + str(bits), bytes(data))
for layers in (0, 2, 5):
    data = bytearray(jpeg); data[frame + 9] = layers
    collect("jpeg_layers_" + str(layers), bytes(data))
collect("jpeg_junk_between_markers", jpeg[:2] + b"junk" + jpeg[2:])
collect("jpeg_bad_segment_length", jpeg[:4] + b"\xff\xff" + jpeg[6:])
def jpeg_quantization(payload):
    data = bytearray(jpeg); data[frame + 1] = 0xC3
    position = data.index(b"\xff\xdb")
    length = int.from_bytes(data[position + 2:position + 4], "big")
    return bytes(data[:position]) + b"\xff\xdb" + struct.pack(">H", len(payload) + 2) + payload + bytes(data[position + 2 + length:])

for name, payload in (("empty", b""), ("short", bytes(64)),
                      ("wide_short", b"\x10" + bytes(64)), ("wide", b"\x10" + bytes(128)),
                      ("unusual_id", b"\x0f" + bytes(64))):
    collect("jpeg_legacy_quantization_" + name, jpeg_quantization(payload))

def png_chunk(kind, payload):
    return struct.pack(">I", len(payload)) + kind + payload + struct.pack(">I", zlib.crc32(kind + payload))

def png_before_pixels(*chunks):
    return png[:33] + b"".join(chunks) + png[33:]

for name, kind, payload in (
    ("ztxt_bad_method", b"zTXt", b"key\0\1" + zlib.compress(b"text")),
    ("ztxt_bad_zlib", b"zTXt", b"key\0\0bad"),
    ("ztxt_no_separator", b"zTXt", b"key"),
    ("ztxt_exact_limit", b"zTXt", b"key\0\0" + zlib.compress(b"x" * 1048576)),
    ("ztxt_above_limit", b"zTXt", b"key\0\0" + zlib.compress(b"x" * 1048577)),
    ("iccp_bad_method", b"iCCP", b"profile\0\1" + zlib.compress(b"profile")),
    ("iccp_bad_zlib", b"iCCP", b"profile\0\0bad"),
    ("iccp_exact_limit", b"iCCP", b"profile\0\0" + zlib.compress(b"x" * 1048576)),
    ("iccp_above_limit", b"iCCP", b"profile\0\0" + zlib.compress(b"x" * 1048577)),
    ("itxt_unicode", b"iTXt", b"key\0\0\0ko\0\0" + "가😀".encode()),
    ("itxt_bad_utf8_ignored", b"iTXt", b"key\0\0\0\0\0\xff"),
    ("itxt_bad_method_ignored", b"iTXt", b"key\0\1\1\0\0text"),
    ("itxt_above_limit", b"iTXt", b"key\0\1\0\0\0" + zlib.compress(b"x" * 1048577)),
    ("actl_short", b"acTL", bytes(7)),
    ("actl_zero_frames", b"acTL", bytes(8)),
    ("fctl_short", b"fcTL", bytes(25)),
    ("fctl_first_sequence_one", b"fcTL", struct.pack(">IIIIIHHBB", 1, 16, 8, 0, 0, 1, 100, 0, 0)),
    ("fctl_frame_outside", b"fcTL", struct.pack(">IIIIIHHBB", 0, 16, 8, 1, 0, 1, 100, 0, 0)),
    ("fctl_unknown_flags_allowed", b"fcTL", struct.pack(">IIIIIHHBB", 0, 16, 8, 0, 0, 1, 100, 255, 255)),
):
    with warnings.catch_warnings():
        warnings.simplefilter("ignore")
        collect("png_" + name, png_before_pixels(png_chunk(kind, payload)))
fctl = struct.pack(">IIIIIHHBB", 0, 16, 8, 0, 0, 1, 100, 0, 0)
collect("png_fctl_repeated_sequence", png_before_pixels(png_chunk(b"fcTL", fctl), png_chunk(b"fcTL", fctl)))
collect("png_fdat_header_without_pixels", png[:33] + png_chunk(b"fcTL", fctl) + struct.pack(">I", 100) + b"fdAT" + struct.pack(">I", 1))
collect("png_fdat_short", png_before_pixels(png_chunk(b"fdAT", bytes(3))))
collect("png_fdat_wrong_sequence", png_before_pixels(png_chunk(b"fcTL", fctl), png_chunk(b"fdAT", struct.pack(">I", 2))))
collect("png_ihdr_without_idat", png[:33])
collect("png_second_ihdr_controls_size", png[:33] + png_ihdr(png, width=5000, height=4001)[8:])
idat = png.index(b"IDAT")
collect("png_idat_header_without_pixels", png[:idat + 4])
collect("png_idat_corrupt_body_allowed", png[:idat + 4] + b"garbage")
data = bytearray(png); data[29] ^= 1
collect("png_bad_ihdr_crc", bytes(data))
collect("png_ihdr_extra_byte", png_ihdr(png, extra=b"x"))
for index, value in ((8, 7), (9, 7), (10, 1), (11, 1), (12, 2)):
    collect(f"png_ihdr_field_{index}_{value}", png_ihdr(png, change=(index, value)))
collect("png_iend_before_idat", png[:33] + b"\0\0\0\0IEND")
for byte in (0, 1, 4, 8, 12, 20):
    data = bytearray(webp); data[byte] ^= 0xFF
    collect("webp_changed_header_byte_" + str(byte), bytes(data))
collect("webp_trailing_junk", webp + b"trailing")
data = bytearray(webp); data[4:8] = struct.pack("<I", len(webp) + 100)
collect("webp_riff_size_exceeds_data", bytes(data))
data = bytearray(webp); data[4:8] = struct.pack("<I", 4)
collect("webp_riff_size_too_small", bytes(data))
vp8x = b"VP8X" + struct.pack("<I", 10) + bytes(10)
collect("webp_vp8x_without_image", b"RIFF" + struct.pack("<I", len(vp8x) + 4) + b"WEBP" + vp8x)
image1, image2 = Image.new("RGB", (16, 8), "red"), Image.new("RGB", (16, 8), "blue")
with BytesIO() as output:
    image1.save(output, format="WEBP", save_all=True, append_images=[image2], duration=100, loop=0)
    animated = output.getvalue()
image1.close(); image2.close()
collect("webp_animated", animated)
collect("webp_animated_truncated", animated[:-8])
data = bytearray(animated)
anmf = data.index(b"ANMF")
data[anmf + 8:anmf + 11] = (100).to_bytes(3, "little")
collect("webp_animated_frame_outside_canvas", bytes(data))
image1, image2 = Image.new("RGBA", (16, 8), (220, 25, 25, 128)), Image.new("RGBA", (16, 8), (25, 25, 220, 128))
with BytesIO() as output:
    image1.save(output, format="WEBP", save_all=True, append_images=[image2], duration=100, loop=0)
    collect("webp_animated_lossy_alpha", output.getvalue())
image1.close(); image2.close()
for position, label in ((20, "flags"), (28, "canvas"), (64, "frame_header")):
    if position < len(animated):
        data = bytearray(animated); data[position] ^= 0x80
        collect("webp_animated_bad_" + label, bytes(data))
vp8x = b"VP8X" + struct.pack("<I", 10) + bytes(4) + bytes((15, 0, 0, 7, 0, 0))
for name, body in (("webp_vp8x_bad_coded_header", b"VP8 " + struct.pack("<I", 10) + bytes(10)),
                   ("webp_vp8x_no_coded_payload", b"VP8 " + struct.pack("<I", 0))):
    chunks = vp8x + body
    collect(name, b"RIFF" + struct.pack("<I", len(chunks) + 4) + b"WEBP" + chunks)


def resized(name, data, size):
    case = {"name": name, "data": base64.b64encode(data).decode(), "size": size}
    result = resize_artwork((data, image_type(data)), size)
    if result is None:
        case["none"] = True
    else:
        with Image.open(BytesIO(result[0])) as image:
            image.load()
            case.update(mime=result[1], width=image.width, height=image.height,
                        output_sha256=hashlib.sha256(result[0]).hexdigest(), format=image.format)
    resizes.append(case)


for size in (384, 960):
    resized("small_jpeg_" + str(size), jpeg, size)
    resized("small_png_" + str(size), png, size)
    resized("small_webp_" + str(size), lossless, size)
    resized("oversized_png_" + str(size), png_ihdr(png, width=5000, height=4001), size)
    resized("oversized_jpeg_header_" + str(size), jpeg_dimensions(jpeg, 20001, 8000), size)
for orientation in range(1, 9):
    exif = Image.Exif(); exif[274] = orientation
    oriented = encoded("JPEG", width=40, height=20, exif=exif)
    resized("jpeg_exif_" + str(orientation), oriented, 384)
# A valid grayscale 160MP JPEG exercises draft before pixel allocation. The
# one source image is generated and closed once; thumbnail decoding is reduced.
large_jpeg = encoded("JPEG", mode="L", width=20000, height=8000)
for size in (384, 960):
    resized("jpeg_valid_160MP_" + str(size), large_jpeg, size)

output = {"pillow_version": pillow_version, "headers": headers, "resize_observations": resizes}
raw = (json.dumps(output, ensure_ascii=False, separators=(",", ":")) + "\n").encode()
Path(__file__).resolve().parents[1].joinpath("artwork_image_fixture.json.gz").write_bytes(gzip.compress(raw, compresslevel=9, mtime=0))
print(json.dumps({"header_cases": len(headers), "resize_observations": len(resizes), "fixture_bytes": len(raw),
                  "legacy_exceptions": sum("python_error" in case for case in headers)}))
