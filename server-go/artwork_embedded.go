package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"sort"
	"strings"
	"unicode/utf8"
)

// Raw image payloads use the original artwork byte ceiling. Structured tag
// values (including transformed ID3 and base64 text) have a separate budget.
const artworkEmbeddedPayloadLimit = int64(artworkOriginalMaxBytes)
const artworkEmbeddedValueLimit int64 = 12 << 20
const artworkEmbeddedReadLimit int64 = 64 << 20

var errEmbeddedArtworkTooLarge = &coreHTTPError{413, "내장 원본 사진은 32MiB까지 지원합니다."}

type artworkEmbeddedCandidate struct {
	front bool
	size  int64
	mime  string
	load  func() ([]byte, error)
}

type artworkEmbeddedSelection struct {
	pictures []artworkEmbeddedCandidate
	comments []artworkEmbeddedCandidate
	covers   []artworkEmbeddedCandidate
}

func artworkEmbeddedMIME(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte{255, 216, 255}):
		return "image/jpeg"
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "image/webp"
	}
	return ""
}

func artworkEmbeddedReader(ctx context.Context, r io.ReaderAt, size int64) *lyricsEmbeddedReader {
	return &lyricsEmbeddedReader{ctx: ctx, r: r, size: size, valueLimit: artworkEmbeddedValueLimit, byteLimit: artworkEmbeddedReadLimit}
}

// The descriptor remains owned by the caller. Only the selected raster's
// original bytes leave this reader; decoding and image validation are separate.
func artworkEmbedded(ctx context.Context, file *os.File) ([]byte, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	info, err := file.Stat()
	if err != nil {
		return nil, "", nil
	}
	if !info.Mode().IsRegular() {
		return nil, "", errMediaLegacy
	}
	r := artworkEmbeddedReader(ctx, file, info.Size())
	if r.size < 4 {
		return nil, "", nil
	}
	h, err := r.read(0, min(r.size, 32))
	if err != nil {
		return nil, "", err
	}
	selection := &artworkEmbeddedSelection{}
	switch {
	case bytes.HasPrefix(h, []byte("ID3")):
		end, e := artworkEmbeddedID3(r, 0, r.size, selection)
		err = e
		if err == nil && end+4 <= r.size {
			next, e := r.read(end, 4)
			if e != nil {
				err = e
			} else if string(next) == "fLaC" {
				selection = &artworkEmbeddedSelection{}
				err = artworkEmbeddedFLAC(r, end, selection)
			}
		}
	case bytes.HasPrefix(h, []byte("fLaC")):
		err = artworkEmbeddedFLAC(r, 0, selection)
	case bytes.HasPrefix(h, []byte("OggS")):
		var packet *lyricsEmbeddedReader
		var start int64
		var framing bool
		packet, start, framing, err = r.oggCommentPacket()
		if err == nil {
			_, err = artworkEmbeddedVorbis(packet, start, packet.size, framing, true, selection)
		}
	case len(h) >= 12 && string(h[4:8]) == "ftyp":
		err = artworkEmbeddedMP4(r, 0, r.size, 0, "", selection)
	case len(h) >= 12 && string(h[:4]) == "RIFF" && string(h[8:12]) == "WAVE":
		err = artworkEmbeddedChunked(r, false, selection)
	case len(h) >= 12 && string(h[:4]) == "FORM" && (string(h[8:12]) == "AIFF" || string(h[8:12]) == "AIFC"):
		err = artworkEmbeddedChunked(r, true, selection)
	case len(h) >= 28 && string(h[:4]) == "DSD ":
		offset := binary.LittleEndian.Uint64(h[20:28])
		if offset != 0 {
			if offset > uint64(r.size) {
				err = errLyricsEmbeddedMalformed
			} else {
				_, err = artworkEmbeddedID3(r, int64(offset), r.size, selection)
			}
		}
	case bytes.HasPrefix(h, []byte("MAC ")) || bytes.HasPrefix(h, []byte("wvpk")) || bytes.HasPrefix(h, []byte("APETAGEX")):
		err = artworkEmbeddedAPE(r, selection)
	}
	if err != nil {
		return artworkEmbeddedFailure(err)
	}
	selection.pictures = append(selection.pictures, selection.comments...)
	sort.SliceStable(selection.pictures, func(i, j int) bool { return selection.pictures[i].front && !selection.pictures[j].front })
	oversized := false
	for _, candidate := range append(selection.pictures, selection.covers...) {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		if candidate.mime == "" {
			continue
		}
		if candidate.size > artworkEmbeddedPayloadLimit {
			oversized = true
			continue
		}
		data, err := candidate.load()
		if err != nil {
			return artworkEmbeddedFailure(err)
		}
		return data, candidate.mime, nil
	}
	if oversized {
		return nil, "", errEmbeddedArtworkTooLarge
	}
	return nil, "", nil
}

func artworkEmbeddedFailure(err error) ([]byte, string, error) {
	if errors.Is(err, errLyricsEmbeddedMalformed) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, "", nil
	}
	var pathError *os.PathError
	if errors.As(err, &pathError) {
		return nil, "", nil
	}
	return nil, "", err
}

func artworkEmbeddedRaw(r *lyricsEmbeddedReader, pos, size int64, front bool) (artworkEmbeddedCandidate, error) {
	c := artworkEmbeddedCandidate{front: front, size: size}
	if size < 0 || pos < 0 || pos > r.size || size > r.size-pos {
		return c, errLyricsEmbeddedMalformed
	}
	prefix, err := r.read(pos, min(size, 12))
	if err != nil {
		return c, err
	}
	c.mime = artworkEmbeddedMIME(prefix)
	if c.mime != "" && size <= artworkEmbeddedPayloadLimit {
		c.load = func() ([]byte, error) { return artworkReadRaster(r, pos, size) }
	}
	return c, nil
}

// Read a previously inspected raw image in chunks under the same cumulative
// reader budget. Never raise the structured tag's single-value allocation cap.
func artworkReadRaster(r *lyricsEmbeddedReader, pos, size int64) ([]byte, error) {
	if r.readBytes+size > r.byteLimit {
		return nil, errLyricsEmbeddedBudget
	}
	data := make([]byte, int(size))
	for offset := int64(0); offset < size; {
		if err := r.ctx.Err(); err != nil {
			return nil, err
		}
		if r.operations >= 65536 {
			return nil, errLyricsEmbeddedBudget
		}
		end := min(offset+(64<<10), size)
		r.operations++
		r.readBytes += end - offset
		if _, err := r.r.ReadAt(data[offset:end], pos+offset); err != nil {
			return nil, err
		}
		offset = end
	}
	return data, nil
}

// Picture structures are validated before selection, including those that will
// be skipped. Their data extent is recorded without retaining image bytes.
func artworkEmbeddedPicture(r *lyricsEmbeddedReader, pos, end int64) (artworkEmbeddedCandidate, int64, error) {
	start := pos
	read := func(n int64) ([]byte, error) {
		if n > end-pos {
			return nil, errLyricsEmbeddedMalformed
		}
		b, err := r.read(pos, n)
		pos += n
		return b, err
	}
	h, err := read(8)
	if err != nil {
		return artworkEmbeddedCandidate{}, 0, err
	}
	front := binary.BigEndian.Uint32(h[:4]) == 3
	n := int64(binary.BigEndian.Uint32(h[4:]))
	if n > end-pos {
		return artworkEmbeddedCandidate{}, 0, errLyricsEmbeddedMalformed
	}
	pos += n
	h, err = read(4)
	if err != nil {
		return artworkEmbeddedCandidate{}, 0, err
	}
	n = int64(binary.BigEndian.Uint32(h))
	if n > end-pos {
		return artworkEmbeddedCandidate{}, 0, errLyricsEmbeddedMalformed
	}
	pos += n
	h, err = read(20)
	if err != nil {
		return artworkEmbeddedCandidate{}, 0, err
	}
	n = int64(binary.BigEndian.Uint32(h[16:]))
	if n > end-pos {
		return artworkEmbeddedCandidate{}, 0, errLyricsEmbeddedMalformed
	}
	c, err := artworkEmbeddedRaw(r, pos, n, front)
	return c, pos + n - start, err
}

func artworkEmbeddedFLAC(r *lyricsEmbeddedReader, start int64, s *artworkEmbeddedSelection) error {
	pos := start + 4
	commentsSeen := false
	for {
		h, err := r.read(pos, 4)
		if err != nil {
			return err
		}
		n := int64(h[1])<<16 | int64(h[2])<<8 | int64(h[3])
		pos += 4
		switch h[0] & 127 {
		case 6:
			// Mutagen distrusts the 24-bit Picture block length and consumes
			// the structure's own lengths, including old overflowing blocks.
			c, used, err := artworkEmbeddedPicture(r, pos, r.size)
			if err != nil {
				return err
			}
			s.pictures = append(s.pictures, c)
			pos += used
		case 4:
			end, err := artworkEmbeddedVorbis(r, pos, r.size, false, !commentsSeen, s)
			if err != nil {
				return err
			}
			pos = end
			commentsSeen = true
		default:
			if n > r.size-pos {
				return errLyricsEmbeddedMalformed
			}
			pos += n
		}
		if h[0]&128 != 0 {
			return nil
		}
	}
}

// binascii's default non-strict decoder ignores ASCII non-alphabet bytes and
// excess padding. Non-ASCII text and incomplete groups remain errors.
func artworkEmbeddedBase64(input []byte) ([]byte, error) {
	// Python converts the complete string to ASCII before decoding, including
	// bytes after terminal padding that the decoder itself would ignore.
	for _, b := range input {
		if b >= 128 {
			return nil, errLyricsEmbeddedMalformed
		}
	}
	out := make([]byte, 0, len(input)/4*3)
	var bits uint32
	phase, padding := 0, 0
	for _, b := range input {
		if b == '=' {
			if phase >= 2 {
				padding++
				if phase+padding >= 4 {
					return out, nil
				}
			}
			continue
		}
		value := -1
		switch {
		case b >= 'A' && b <= 'Z':
			value = int(b - 'A')
		case b >= 'a' && b <= 'z':
			value = int(b-'a') + 26
		case b >= '0' && b <= '9':
			value = int(b-'0') + 52
		case b == '+':
			value = 62
		case b == '/':
			value = 63
		}
		if value < 0 {
			continue
		}
		padding = 0
		bits = bits<<6 | uint32(value)
		phase++
		switch phase {
		case 2:
			out = append(out, byte(bits>>4))
		case 3:
			out = append(out, byte(bits>>2))
		case 4:
			out = append(out, byte(bits))
			phase = 0
			bits = 0
		}
	}
	if phase != 0 {
		return nil, errLyricsEmbeddedMalformed
	}
	return out, nil
}

func artworkEmbeddedCommentPicture(r *lyricsEmbeddedReader, pos, size int64, s *artworkEmbeddedSelection) error {
	// A valid base64 value is ASCII, so its Python character length equals its
	// byte length. Non-ASCII values within the byte ceiling fail decoding below.
	if size > artworkEmbeddedValueLimit {
		// The Python limit counts decoded Unicode characters, not UTF-8 bytes.
		// Count incrementally: a multi-byte value can be below the character
		// limit and must then fail the ASCII-only base64 contract.
		var pending []byte
		var count int64
		for offset := int64(0); offset < size; {
			n := min(int64(64<<10), size-offset)
			b, err := r.read(pos+offset, n)
			if err != nil {
				return err
			}
			offset += n
			b = append(pending, b...)
			take := len(b)
			if offset < size {
				for i := max(0, len(b)-3); i < len(b); i++ {
					if !utf8.FullRune(b[i:]) {
						take = i
						break
					}
				}
			}
			count += int64(utf8.RuneCountInString(lyricsEmbeddedUTF8(b[:take])))
			pending = append([]byte{}, b[take:]...)
			if count > artworkEmbeddedValueLimit {
				return nil
			}
		}
		return errLyricsEmbeddedMalformed
	}
	decode := func() ([]byte, error) {
		raw, err := r.read(pos, size)
		if err != nil {
			return nil, err
		}
		return artworkEmbeddedBase64(raw)
	}
	data, err := decode()
	if err != nil {
		return err
	}
	memory := artworkEmbeddedReader(r.ctx, bytes.NewReader(data), int64(len(data)))
	c, used, err := artworkEmbeddedPicture(memory, 0, memory.size)
	if err != nil {
		return err
	}
	dataOffset := used - c.size
	if c.mime != "" && c.size <= artworkEmbeddedPayloadLimit {
		length := c.size
		c.load = func() ([]byte, error) {
			b, err := decode()
			if err != nil {
				return nil, err
			}
			if dataOffset+length > int64(len(b)) {
				return nil, errLyricsEmbeddedMalformed
			}
			return b[dataOffset : dataOffset+length], nil
		}
	}
	s.comments = append(s.comments, c)
	return nil
}

func artworkEmbeddedVorbis(r *lyricsEmbeddedReader, pos, end int64, framing, collect bool, s *artworkEmbeddedSelection) (int64, error) {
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
		return 0, err
	}
	if n > end-pos {
		return 0, errLyricsEmbeddedMalformed
	}
	pos += n
	count, err := uint32le()
	if err != nil {
		return 0, err
	}
	if count > 65536 {
		return 0, errLyricsEmbeddedBudget
	}
	for i := int64(0); i < count; i++ {
		n, err = uint32le()
		if err != nil {
			return 0, err
		}
		if n > end-pos {
			return 0, errLyricsEmbeddedMalformed
		}
		prefix, err := r.read(pos, min(n, 24))
		if err != nil {
			return 0, err
		}
		at := bytes.IndexByte(prefix, '=')
		if collect && at >= 0 && strings.EqualFold(string(prefix[:at]), "metadata_block_picture") {
			if err := artworkEmbeddedCommentPicture(r, pos+int64(at)+1, n-int64(at)-1, s); err != nil {
				return 0, err
			}
		}
		pos += n
	}
	if framing {
		b, err := r.read(pos, 1)
		if err != nil {
			return 0, err
		}
		if b[0]&1 == 0 {
			return 0, errLyricsEmbeddedMalformed
		}
		pos++
	}
	return pos, nil
}

func artworkEmbeddedTerm(r *lyricsEmbeddedReader, pos, end int64, step int) ([]byte, int64, error) {
	var out []byte
	for pos < end {
		n := min(end-pos, 4096)
		b, err := r.read(pos, n)
		if err != nil {
			return nil, 0, err
		}
		for i := 0; i+step <= len(b); i += step {
			if b[i] == 0 && (step == 1 || b[i+1] == 0) {
				out = append(out, b[:i+step]...)
				return out, pos + int64(i+step), nil
			}
		}
		out = append(out, b...)
		pos += n
		if len(out) > lyricsEmbeddedValueLimit {
			return nil, 0, errLyricsEmbeddedBudget
		}
	}
	return out, pos, nil
}

func artworkEmbeddedAPIC(r *lyricsEmbeddedReader, pos, end int64, pic bool) (artworkEmbeddedCandidate, error) {
	start := pos
	minimum := int64(1)
	if pic {
		minimum = 5
	}
	b, err := r.read(pos, minimum)
	if err != nil || minimum > end-pos {
		if err == nil {
			err = errLyricsEmbeddedMalformed
		}
		return artworkEmbeddedCandidate{}, err
	}
	encoding := b[0]
	pos += minimum
	var kind byte
	if pic {
		kind = b[4]
	} else {
		_, next, err := artworkEmbeddedTerm(r, pos, end, 1)
		if err != nil {
			return artworkEmbeddedCandidate{}, err
		}
		pos = next
		if pos >= end {
			return artworkEmbeddedCandidate{}, errLyricsEmbeddedMalformed
		}
		b, err = r.read(pos, 1)
		if err != nil {
			return artworkEmbeddedCandidate{}, err
		}
		kind = b[0]
		pos++
	}
	step := 1
	if encoding == 1 || encoding == 2 {
		step = 2
	}
	desc, next, err := artworkEmbeddedTerm(r, pos, end, step)
	if err != nil {
		return artworkEmbeddedCandidate{}, err
	}
	if _, _, err = lyricsID3Text(desc, encoding, false); err != nil {
		return artworkEmbeddedCandidate{}, err
	}
	if next < start || next > end {
		return artworkEmbeddedCandidate{}, errLyricsEmbeddedMalformed
	}
	return artworkEmbeddedRaw(r, next, end-next, kind == 3)
}

func artworkEmbeddedID3(r *lyricsEmbeddedReader, start, end int64, s *artworkEmbeddedSelection) (int64, error) {
	h, err := r.read(start, 10)
	if err != nil {
		return 0, err
	}
	if string(h[:3]) != "ID3" {
		return 0, errLyricsEmbeddedMalformed
	}
	version, tagFlags := h[3], h[5]
	if version < 2 || version > 4 || version == 2 && tagFlags&64 != 0 {
		return 0, errMediaLegacy
	}
	size, ok := lyricsSynchsafe(h[6:10])
	if !ok || size > end-start-10 {
		return 0, errLyricsEmbeddedMalformed
	}
	pos, limit := start+10, start+10+size
	next := limit
	if version == 4 && tagFlags&16 != 0 {
		next += 10
	}
	if version < 4 && tagFlags&128 != 0 {
		b, err := r.read(pos, size)
		if err != nil {
			return 0, err
		}
		b = lyricsUnsync(b)
		r = artworkEmbeddedReader(r.ctx, bytes.NewReader(b), int64(len(b)))
		pos, limit = 0, r.size
		tagFlags &^= 128
	}
	if version >= 3 && tagFlags&64 != 0 {
		b, err := r.read(pos, 4)
		if err != nil {
			return 0, err
		}
		n := int64(binary.BigEndian.Uint32(b)) + 4
		if version == 4 {
			n, ok = lyricsSynchsafe(b)
			if !ok {
				return 0, errLyricsEmbeddedMalformed
			}
		}
		if n < 4 || n > limit-pos {
			return 0, errLyricsEmbeddedMalformed
		}
		pos += n
	}
	headerSize := int64(10)
	if version == 2 {
		headerSize = 6
	}
	var integerEnds []int64
	for pos+headerSize <= limit {
		h, err := r.read(pos, headerSize)
		if err != nil {
			return 0, err
		}
		if h[0] == 0 {
			for _, alt := range integerEnds {
				if alt+10 > limit {
					continue
				}
				b, err := r.read(alt, 10)
				if err != nil {
					return 0, err
				}
				valid := true
				for _, v := range b[:4] {
					if !(v >= 'A' && v <= 'Z' || v >= '0' && v <= '9') {
						valid = false
					}
				}
				n := int64(binary.BigEndian.Uint32(b[4:8]))
				if valid && n > 0 && n <= limit-alt-10 {
					return 0, errMediaLegacy
				}
			}
			break
		}
		key := string(h[:4])
		flags := uint16(0)
		var n int64
		if version == 2 {
			key = string(h[:3])
			n = int64(h[3])<<16 | int64(h[4])<<8 | int64(h[5])
		} else {
			n = int64(binary.BigEndian.Uint32(h[4:8]))
			flags = binary.BigEndian.Uint16(h[8:])
			if version == 4 {
				ordinary := n
				n, ok = lyricsSynchsafe(h[4:8])
				if !ok {
					return 0, errMediaLegacy
				}
				if ordinary != n && ordinary <= limit-pos-headerSize {
					integerEnds = append(integerEnds, pos+headerSize+ordinary)
				}
			}
		}
		pos += headerSize
		if n > limit-pos {
			return 0, errLyricsEmbeddedMalformed
		}
		if n > 0 && (key == "APIC" || key == "PIC") {
			framePos, frameSize := pos, n
			pic := key == "PIC"
			transformed := version == 3 && flags&0xc0 != 0 || version == 4 && (flags&15 != 0 || tagFlags&128 != 0)
			var c artworkEmbeddedCandidate
			if !transformed {
				c, err = artworkEmbeddedAPIC(r, pos, pos+n, pic)
			} else {
				load := func() ([]byte, error) {
					b, err := r.read(framePos, frameSize)
					if err != nil {
						return nil, err
					}
					return lyricsID3PayloadLimit(b, version, tagFlags, flags, artworkEmbeddedValueLimit)
				}
				b, e := load()
				err = e
				if err == nil {
					memory := artworkEmbeddedReader(r.ctx, bytes.NewReader(b), int64(len(b)))
					c, err = artworkEmbeddedAPIC(memory, 0, memory.size, pic)
					if err == nil && c.mime != "" {
						offset, length := int64(len(b))-c.size, c.size
						c.load = func() ([]byte, error) {
							data, err := load()
							if err != nil {
								return nil, err
							}
							if offset+length > int64(len(data)) {
								return nil, errLyricsEmbeddedMalformed
							}
							return data[offset : offset+length], nil
						}
					}
				}
			}
			if err != nil && !errors.Is(err, errLyricsEmbeddedMalformed) {
				return 0, err
			}
			if err == nil {
				s.pictures = append(s.pictures, c)
			}
		}
		pos += n
	}
	return next, nil
}

func artworkEmbeddedChunked(r *lyricsEmbeddedReader, aiff bool, s *artworkEmbeddedSelection) error {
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
			_, err = artworkEmbeddedID3(r, pos, pos+int64(n), s)
			return err
		}
		pos += int64(n) + int64(n&1)
	}
	return nil
}

func artworkEmbeddedMP4(r *lyricsEmbeddedReader, pos, end int64, depth int, parent string, s *artworkEmbeddedSelection) error {
	if depth > 8 {
		return errLyricsEmbeddedBudget
	}
	for pos+8 <= end {
		h, err := r.read(pos, 8)
		if err != nil {
			return err
		}
		size := int64(binary.BigEndian.Uint32(h[:4]))
		header := int64(8)
		key := string(h[4:])
		if size == 1 {
			b, err := r.read(pos+8, 8)
			if err != nil {
				return err
			}
			n := binary.BigEndian.Uint64(b)
			if n > uint64(end-pos) {
				return errLyricsEmbeddedMalformed
			}
			size = int64(n)
			header = 16
		} else if size == 0 {
			size = end - pos
		}
		if size < header || size > end-pos {
			return errLyricsEmbeddedMalformed
		}
		start, limit := pos+header, pos+size
		if key == "moov" && parent == "" || key == "udta" && parent == "moov" || key == "meta" && (parent == "udta" || parent == "moov") || key == "ilst" && parent == "meta" || key == "covr" && parent == "ilst" {
			if key == "meta" {
				start += 4
			}
			if start > limit {
				return errLyricsEmbeddedMalformed
			}
			if err = artworkEmbeddedMP4(r, start, limit, depth+1, key, s); err != nil {
				return err
			}
		} else if parent == "covr" {
			if key == "data" {
				if limit-start < 8 {
					return errLyricsEmbeddedMalformed
				}
				c, err := artworkEmbeddedRaw(r, start+8, limit-start-8, false)
				if err != nil {
					return err
				}
				s.covers = append(s.covers, c)
			} else if key != "name" {
				return errLyricsEmbeddedMalformed
			}
		}
		pos = limit
	}
	return nil
}

func artworkEmbeddedAPE(r *lyricsEmbeddedReader, s *artworkEmbeddedSelection) error {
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
	// APE's ordinary "Cover Art (Front)" is intentionally not an embedded_art
	// candidate. Only its optional metadata_block_picture text follows that API.
	for i := int64(0); i < count && pos < end; i++ {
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
		key := strings.ToLower(string(prefix[:at]))
		pos += int64(at) + 1
		if n > end-pos || kind == 3 {
			return errLyricsEmbeddedMalformed
		}
		if key == "metadata_block_picture" {
			if kind != 0 {
				return errMediaLegacy
			}
			raw, err := r.read(pos, n)
			if err != nil {
				return err
			}
			offset := int64(0)
			for _, value := range bytes.Split(raw, []byte{0}) {
				if err = artworkEmbeddedCommentPicture(r, pos+offset, int64(len(value)), s); err != nil {
					return err
				}
				offset += int64(len(value)) + 1
			}
		}
		pos += n
	}
	return nil
}
