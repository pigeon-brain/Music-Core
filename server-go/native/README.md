# Native artwork worker candidate

This helper uses FFmpeg's public decoder, swscale and `libwebp` encoder APIs.
It is owned by `artworkNativeRenderer` and is **not enabled in the catalog pilot
or deployed operating server**. It does not require Python or cgo at runtime.

## Build

The verified target is Linux amd64 with FFmpeg 7.1.5, libavcodec61,
libavutil59 and libswscale8. Use a separate build environment with matching
development headers and a C compiler:

```sh
cc -O2 -Wall -Wextra -fPIE -pie artwork_worker.c -o artwork-worker \
  $(pkg-config --cflags --libs libavcodec libavutil libswscale)
```

The FFmpeg build must provide MJPEG, PNG and WebP decoders and the `libwebp`
encoder. Link against system shared libraries. FFmpeg licensing depends on
the build; no FFmpeg library binary or upstream source is bundled here.
Windows/Android helper packaging and operating activation remain unverified.

## Ownership and framing

The Go owner starts at most two helpers lazily, serializes requests to each,
and kills/waits after 32 requests or five idle seconds. Request cancellation,
owner shutdown and invalid framing discard the helper and its pipe state.
`newNativeArtworkRuntime` binds this owner to cache runtime shutdown so both
active exchanges and idle helpers are closed before shutdown returns.
There is no cross-request decoder or encoder context reuse. The input and
output carry raster bytes only: no URLs, file paths, credentials or disk cache.

Request: thirteen unsigned 32-bit big-endian values, then the encoded input:

| Index | Value |
|---|---|
| 0–1 | `0x4d434152` (`MCAR`), protocol version `1` |
| 2 | Source byte length: 1 through 32MiB |
| 3–4 | Codec: JPEG=1, PNG=2, WebP=3; JPEG lowres 0 through 3 |
| 5–7 | Pre-orientation target width/height (1 through 960), EXIF orientation (1 through 8) |
| 8–12 | First-frame canvas width/height (both zero for ordinary images), frame x/y offset, canvas alpha flag |

Response: status and byte length, both unsigned 32-bit big-endian, then bytes.
Status 0 means unreadable pixels and requires zero length. Status 1 is a WebP
of 1 through 8MiB. Status 2 requests a JPEG decoder retry with no lowres;
the Go owner permits this only when the original is at most 20MP.
Status 3 is a fatal infrastructure/encoder failure: the Go owner discards the
helper and returns an error, without treating it as a missing image or retrying
the full-size decoder.

The shared Go boundary validates raster headers, 160MP JPEG/20MP other source
limits, post-draft 20MP, orientation and animated WebP first-frame metadata.
The native decoder additionally checks actual frame dimensions before buffer
allocation. `av_new_packet` supplies FFmpeg's required zero padding.
The decoder's `max_pixels` allows FFmpeg's internal aligned-width allocation
check; the exact logical 20MP gate remains in `limited_buffer`. It does not
raise the accepted source or decoded image size.
Resizing uses Lanczos; WebP quality82/compression3 matches the existing policy.

The 96MiB weighted admission budget and per-allocation bound are not exact
RSS/USS ceilings. Encoder allocations remain in the helper and are reclaimed
when it exits. The measurement and 48-image contract gates are documented in
[the artwork report](../../docs/go-artwork.ko.md).

With the built helper and a **disposable** PostgreSQL database whose name starts
with `musiccore_go_probe_`, the shared real TCP contract can be run with:

```sh
MUSIC_GO_ARTWORK_NATIVE_WORKER=/absolute/path/artwork-worker \
MUSIC_GO_REMOTE_MEDIA_TEST_DSN="$DISPOSABLE_DSN" \
go test -run '^TestArtwork(NativeHTTPPostgres|HTTPPostgres)$' -v
```

`TestArtworkHTTPMeasurement` additionally requires an explicit writable
`MUSIC_GO_ARTWORK_HTTP_MEASUREMENT` destination. It compares CLI/native Go HTTP
over synthetic data and disables SSD hits; it does not benchmark Python HTTP,
operating databases or whole-server memory. The caller owns database removal.
