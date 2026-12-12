package main

// TagLib's raw bridge collapses some ID3 values and omits MP4 freeform bytes.
// This bounded supplement reads original textual metadata from the same pinned
// descriptor. Audio/cover payloads are skipped; technical validation is separate.
import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"
)

const scanLocalRawOutputLimit = 4 << 20

func scanLocalRawPictureKey(key string) bool {
	return strings.HasPrefix(strings.ToUpper(key), "APIC") || strings.EqualFold(key, "covr") || strings.EqualFold(key, "metadata_block_picture")
}

type scanLocalRawTags struct {
	values map[string][]string
	hasArt bool
	bytes  int
	count  int
}

func (tags *scanLocalRawTags) put(key string, values []string) error {
	if key == "" || !utf8.ValidString(key) {
		return errLyricsEmbeddedMalformed
	}
	if len(values) == 0 {
		return nil
	}
	if tags.values == nil {
		tags.values = map[string][]string{}
	}
	if _, exists := tags.values[key]; !exists {
		tags.bytes += len(key) + 32
	}
	for _, value := range values {
		if !utf8.ValidString(value) {
			return errLyricsEmbeddedMalformed
		}
		// Clone truncations so an 8192-character value cannot keep an entire
		// multi-megabyte decoded frame alive through its backing string.
		end, characters := len(value), 0
		for offset := range value {
			if characters == 8192 {
				end = offset
				break
			}
			characters++
		}
		value = strings.Clone(value[:end])
		tags.bytes += len(value) + 24
		tags.count++
		if tags.bytes > scanLocalRawOutputLimit || tags.count > 65536 {
			return errLyricsEmbeddedBudget
		}
		tags.values[key] = append(tags.values[key], value)
	}
	return nil
}

func scanReadLocalRaw(ctx context.Context, file scanLocalFile) (*scanLocalRawTags, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := checkOriginalFile(file.File, file.Size, file.MtimeNS); err != nil {
		return nil, err
	}
	info, err := file.File.Stat()
	if err != nil {
		return nil, err
	}
	tags, err := scanLocalRawDescriptor(ctx, file.File, info.Size())
	if err != nil {
		return nil, err
	}
	if err := checkOriginalFile(file.File, file.Size, file.MtimeNS); err != nil {
		return nil, err
	}
	return tags, nil
}

func scanLocalRawDescriptor(ctx context.Context, file *os.File, size int64) (*scanLocalRawTags, error) {
	r := &lyricsEmbeddedReader{ctx: ctx, r: scanLocalReaderAt{ctx, file}, size: size}
	tags := &scanLocalRawTags{values: map[string][]string{}}
	if size < 4 {
		return nil, errLyricsEmbeddedMalformed
	}
	h, err := r.read(0, min(size, 12))
	if err != nil {
		return nil, err
	}
	switch {
	case bytes.HasPrefix(h, []byte("ID3")):
		var end int64
		end, err = scanLocalRawID3(r, 0, size, tags)
		if err == nil && end+4 <= size {
			var next []byte
			next, err = r.read(end, 4)
			if err == nil && string(next) == "fLaC" {
				tags = &scanLocalRawTags{values: map[string][]string{}}
				err = scanLocalRawFLAC(r, end, tags)
			}
		}
	case bytes.HasPrefix(h, []byte("fLaC")):
		err = scanLocalRawFLAC(r, 0, tags)
	case bytes.HasPrefix(h, []byte("OggS")):
		var packet *lyricsEmbeddedReader
		var start int64
		var framing bool
		packet, start, framing, err = r.oggCommentPacket()
		if err == nil {
			err = scanLocalRawVorbis(packet, start, packet.size, framing, tags)
		}
	case len(h) >= 12 && string(h[4:8]) == "ftyp":
		err = scanLocalRawMP4(r, 0, size, 0, "", tags)
	case len(h) >= 12 && string(h[:4]) == "RIFF" && string(h[8:12]) == "WAVE":
		err = scanLocalRawChunked(r, false, tags)
	case len(h) >= 12 && string(h[:4]) == "FORM" && (string(h[8:12]) == "AIFF" || string(h[8:12]) == "AIFC"):
		err = scanLocalRawChunked(r, true, tags)
	case bytes.HasPrefix(h, []byte("MAC ")) || bytes.HasPrefix(h, []byte("wvpk")):
		err = scanLocalRawAPE(r, tags)
	case h[0] == 0xff && h[1]&0xe0 == 0xe0:
		// An untagged MPEG stream still needs the separate audio probe.
		err = scanLocalRawID3v1(r, tags)
	default:
		return nil, errLyricsEmbeddedMalformed
	}
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return tags, nil
}

func scanLocalRawChunked(r *lyricsEmbeddedReader, aiff bool, tags *scanLocalRawTags) error {
	pos := int64(12)
	for pos+8 <= r.size {
		h, err := r.read(pos, 8)
		if err != nil {
			return err
		}
		var n uint32
		if aiff {
			n = binary.BigEndian.Uint32(h[4:])
		} else {
			n = binary.LittleEndian.Uint32(h[4:])
		}
		pos += 8
		if int64(n) > r.size-pos {
			return errLyricsEmbeddedMalformed
		}
		if string(h[:4]) == "ID3 " || !aiff && string(h[:4]) == "id3 " {
			_, err = scanLocalRawID3(r, pos, pos+int64(n), tags)
			return err
		}
		pos += int64(n) + int64(n&1)
	}
	return nil
}

func scanLocalRawFLAC(r *lyricsEmbeddedReader, start int64, tags *scanLocalRawTags) error {
	for pos := start + 4; ; {
		h, err := r.read(pos, 4)
		if err != nil {
			return err
		}
		n := int64(h[1])<<16 | int64(h[2])<<8 | int64(h[3])
		pos += 4
		if n > r.size-pos {
			return errLyricsEmbeddedMalformed
		}
		switch h[0] & 127 {
		case 4:
			if err := scanLocalRawVorbis(r, pos, pos+n, false, tags); err != nil {
				return err
			}
		case 6:
			tags.hasArt = true
		}
		pos += n
		if h[0]&128 != 0 {
			return nil
		}
	}
}

// Mutagen 1.48.1 _vorbis.py: case-insensitive keys, ordered multiple values,
// replacement decoding, unknownN for entries lacking '=', ASCII key validation.
func scanLocalRawVorbis(r *lyricsEmbeddedReader, pos, end int64, framing bool, tags *scanLocalRawTags) error {
	uint32le := func() (int64, error) {
		if pos+4 > end {
			return 0, errLyricsEmbeddedMalformed
		}
		b, err := r.read(pos, 4)
		pos += 4
		if err != nil {
			return 0, err
		}
		return int64(binary.LittleEndian.Uint32(b)), nil
	}
	n, err := uint32le()
	if err != nil {
		return err
	}
	if n > end-pos {
		return errLyricsEmbeddedMalformed
	}
	pos += n // Vendor is not an indexed tag.
	count, err := uint32le()
	if err != nil {
		return err
	}
	if count > 65536 {
		return errLyricsEmbeddedBudget
	}
	for i := int64(0); i < count; i++ {
		n, err = uint32le()
		if err != nil {
			return err
		}
		if n > end-pos {
			return errLyricsEmbeddedMalformed
		}
		// Avoid reading potentially huge embedded base64 images into text RAM.
		prefix, err := r.read(pos, min(n, 256))
		if err != nil {
			return err
		}
		at := bytes.IndexByte(prefix, '=')
		if at >= 0 && scanLocalRawPictureKey(string(prefix[:at])) {
			tags.hasArt = true
			pos += n
			continue
		}
		b, err := r.read(pos, n)
		if err != nil {
			return err
		}
		text := lyricsEmbeddedUTF8(b)
		key, value, found := strings.Cut(text, "=")
		if !found {
			key, value = fmt.Sprintf("unknown%d", i), text
		}
		valid := len(key) > 0
		for _, c := range key {
			if c < 32 || c > 125 || c == '=' {
				valid = false
			}
		}
		if valid && scanLocalRawPictureKey(key) {
			tags.hasArt = true
		} else if valid {
			if err := tags.put(strings.ToLower(key), []string{value}); err != nil {
				return err
			}
		}
		pos += n
	}
	if framing {
		if pos >= end {
			return errLyricsEmbeddedMalformed
		}
		b, err := r.read(pos, 1)
		if err != nil {
			return err
		}
		if b[0]&1 == 0 {
			return errLyricsEmbeddedMalformed
		}
	}
	return nil
}

// APETextValue is currently omitted by Python's text_values. Read it here
// instead of perpetuating that loss. This deliberate correction is measured
// separately from exact Mutagen compatibility; binary values stay out of raw.
func scanLocalRawAPE(r *lyricsEmbeddedReader, tags *scanLocalRawTags) error {
	footer := r.size - 32
	if footer < 0 {
		return nil
	}
	h, err := r.read(footer, 32)
	if err != nil {
		return err
	}
	if string(h[:8]) != "APETAGEX" && r.size >= 160 {
		id, err := r.read(r.size-128, 3)
		if err != nil {
			return err
		}
		if string(id) == "TAG" {
			suffix, err := r.read(r.size-137, 9)
			if err != nil {
				return err
			}
			if string(suffix) == "LYRICS200" {
				return errMediaLegacy
			}
			footer -= 128
			h, err = r.read(footer, 32)
			if err != nil {
				return err
			}
		}
	}
	if string(h[:8]) != "APETAGEX" {
		return nil
	}
	size := int64(binary.LittleEndian.Uint32(h[12:16]))
	count := int64(binary.LittleEndian.Uint32(h[16:20]))
	if size < 32 || size > footer+32 {
		return errLyricsEmbeddedMalformed
	}
	if count > 65536 {
		return errLyricsEmbeddedBudget
	}
	pos, end := footer+32-size, footer
	keys, covers := map[string]string{}, map[string]bool{}
	for i := int64(0); i < count; i++ {
		if pos+8 > end {
			return errLyricsEmbeddedMalformed
		}
		b, err := r.read(pos, 8)
		if err != nil {
			return err
		}
		n := int64(binary.LittleEndian.Uint32(b[:4]))
		kind := (binary.LittleEndian.Uint32(b[4:]) & 6) >> 1
		pos += 8
		prefix, err := r.read(pos, min(end-pos, 256))
		if err != nil {
			return err
		}
		at := bytes.IndexByte(prefix, 0)
		if at < 0 {
			return errLyricsEmbeddedMalformed
		}
		key := string(prefix[:at])
		if len(key) < 2 || len(key) > 255 || key == "OggS" || key == "TAG" || key == "ID3" || key == "MP+" {
			return errLyricsEmbeddedMalformed
		}
		for _, c := range key {
			if c < 32 || c > 126 {
				return errLyricsEmbeddedMalformed
			}
		}
		pos += int64(at) + 1
		if n > end-pos || kind == 3 {
			return errLyricsEmbeddedMalformed
		}
		lower := strings.ToLower(key)
		if previous, found := keys[lower]; found {
			delete(tags.values, previous)
		}
		keys[lower] = key
		covers[lower] = scanLocalRawPictureKey(key) || kind == 1 && strings.HasPrefix(lower, "cover art (")
		if kind == 0 {
			if scanLocalRawPictureKey(key) {
				// Presence is recorded separately, not as base64 raw text.
			} else {
				text, err := r.read(pos, n)
				if err != nil {
					return err
				}
				if !utf8.Valid(text) {
					return errLyricsEmbeddedMalformed
				}
				if err := tags.put(key, strings.Split(string(text), "\x00")); err != nil {
					return err
				}
			}
		}
		pos += n
	}
	for _, present := range covers {
		tags.hasArt = tags.hasArt || present
	}
	return nil
}
