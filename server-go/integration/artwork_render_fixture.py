"""Actual Pillow thumbnails and decoded pixels for the isolated Go renderer."""
import base64
import gzip
import hashlib
from io import BytesIO
import json
from pathlib import Path
import struct
import warnings

from PIL import Image, ImageDraw
from core.artwork import image_type, resize_artwork


cases = []


def encode(format, width=80, height=40, mode="RGB", orientation=None, **options):
    image = Image.new(mode, (width, height), 73 if mode == "L" else (0, 0, 0, 0) if mode == "RGBA" else "black")
    if mode != "L":
        draw = ImageDraw.Draw(image)
        alpha = (160,) if mode == "RGBA" else ()
        for box, color in (((0, 0, width // 2 - 1, height // 2 - 1), (220, 25, 25)),
                           ((width // 2, 0, width - 1, height // 2 - 1), (25, 220, 25)),
                           ((0, height // 2, width // 2 - 1, height - 1), (25, 25, 220)),
                           ((width // 2, height // 2, width - 1, height - 1), (220, 220, 25))):
            draw.rectangle(box, fill=color + alpha)
    if orientation is not None:
        exif = Image.Exif(); exif[274] = orientation
        options["exif"] = exif
    with BytesIO() as output:
        image.save(output, format=format, **options)
        result = output.getvalue()
    image.close()
    return result


def collect(name, data, size):
    case = {"name": name, "data": base64.b64encode(data).decode(), "size": size,
            "input_sha256": hashlib.sha256(data).hexdigest()}
    try:
        with warnings.catch_warnings():
            warnings.simplefilter("ignore", Image.DecompressionBombWarning)
            with Image.open(BytesIO(data)) as original:
                case["orientation"] = original.getexif().get(274, 1)
    except (OSError, ValueError):
        case["orientation"] = 1
    result = resize_artwork((data, image_type(data)), size)
    if result is None:
        case["none"] = True
    else:
        with Image.open(BytesIO(result[0])) as decoded:
            decoded.load()
            rgba = decoded.convert("RGBA")
            case.update(width=decoded.width, height=decoded.height, mime=result[1],
                        pixels=base64.b64encode(rgba.tobytes()).decode(),
                        output_webp=base64.b64encode(result[0]).decode())
            rgba.close()
    cases.append(case)


def animated_canvas(alpha, offset, background):
    mode = "RGBA" if alpha else "RGB"
    first = Image.new(mode, (20, 12), (220, 25, 25, 128) if alpha else (220, 25, 25))
    second = Image.new(mode, (20, 12), (25, 25, 220, 128) if alpha else (25, 25, 220))
    with BytesIO() as output:
        first.save(output, format="WEBP", save_all=True, append_images=[second], duration=100,
                   loop=0, background=background, lossless=True)
        data = bytearray(output.getvalue())
    first.close(); second.close()
    position = 12
    while position + 8 <= len(data):
        kind = bytes(data[position:position + 4]); length = int.from_bytes(data[position + 4:position + 8], "little")
        payload = position + 8
        if kind == b"VP8X":
            data[payload + 4:payload + 10] = bytes((63, 0, 0, 47, 0, 0))
        if kind == b"ANMF":
            data[payload:payload + 6] = offset[0].to_bytes(3, "little") + offset[1].to_bytes(3, "little")
        position += 8 + length + (length & 1)
    return bytes(data)


for format, mode in (("JPEG", "RGB"), ("PNG", "RGB"), ("PNG", "RGBA"), ("WEBP", "RGB"), ("WEBP", "RGBA")):
    for size in (384, 960):
        collect(format.lower() + "_" + mode + "_" + str(size), encode(format, width=1024, height=512, mode=mode), size)
for orientation in range(1, 9):
    for format in ("JPEG", "PNG", "WEBP"):
        collect(format.lower() + "_exif_" + str(orientation), encode(format, orientation=orientation), 384)
for alpha in (False, True):
    for offset in ((0, 0), (5, 6)):
        for background in ((0, 0, 0, 0), (40, 180, 80, 255)):
            collect(f"animated_alpha{alpha}_offset{offset}_bg{background}", animated_canvas(alpha, offset, background), 384)
collect("progressive_jpeg", encode("JPEG", width=4000, height=2000, progressive=True), 384)
collect("png_alignment_20MP", encode("PNG", width=5001, height=3999), 384)
large = encode("JPEG", width=20000, height=8000, mode="L")
for size in (384, 960):
    collect("jpeg_160MP_" + str(size), large, size)
collect("invalid_input", b"synthetic", 384)
collect("valid_png_no_pixels", encode("PNG")[:41], 384)
raw = (json.dumps({"cases": cases}, ensure_ascii=False, separators=(",", ":")) + "\n").encode()
Path(__file__).resolve().parents[1].joinpath("artwork_render_fixture.json.gz").write_bytes(gzip.compress(raw, compresslevel=9, mtime=0))
print(json.dumps({"cases": len(cases), "accepted": sum(not c.get("none") for c in cases), "uncompressed_bytes": len(raw)}))
