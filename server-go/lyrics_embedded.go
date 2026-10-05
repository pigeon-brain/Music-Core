package main

// This reader only visits lyric metadata. Artwork and audio extents are skipped;
// offsets always refer to the already authorized descriptor supplied by the caller.
import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"sort"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/cases"
)

var errLyricsEmbeddedBudget = errors.New("embedded lyrics metadata budget exceeded")
var errLyricsEmbeddedMalformed = errors.New("invalid embedded lyrics metadata")

const lyricsEmbeddedReadLimit = 16 << 20
const lyricsEmbeddedValueLimit = 2 << 20

type lyricsEmbeddedReader struct {
	ctx        context.Context
	r          io.ReaderAt
	size       int64
	readBytes  int64
	operations int
	// Zero keeps the original lyric budgets; artwork opts into its own limits.
	valueLimit int64
	byteLimit  int64
}

func (r *lyricsEmbeddedReader) read(offset, size int64) ([]byte, error) {
	if err := r.ctx.Err(); err != nil {
		return nil, err
	}
	if size < 0 || offset < 0 || offset > r.size || size > r.size-offset {
		return nil, errLyricsEmbeddedMalformed
	}
	valueLimit, byteLimit := r.valueLimit, r.byteLimit
	if valueLimit == 0 {
		valueLimit = lyricsEmbeddedValueLimit
	}
	if byteLimit == 0 {
		byteLimit = lyricsEmbeddedReadLimit
	}
	if size > valueLimit || r.readBytes+size > byteLimit || r.operations >= 65536 {
		return nil, errLyricsEmbeddedBudget
	}
	r.readBytes += size
	r.operations++
	b := make([]byte, int(size))
	_, err := r.r.ReadAt(b, offset)
	return b, err
}

type lyricsEmbeddedCandidate struct {
	key, text string
	parts     []string
	lines     []lyricsTimedLine
}
type lyricsEmbeddedTags struct {
	values    []lyricsEmbeddedCandidate
	positions map[string]int
}

func (t *lyricsEmbeddedTags) put(c lyricsEmbeddedCandidate, appendValue bool) {
	if t.positions == nil {
		t.positions = map[string]int{}
	}
	if i, ok := t.positions[c.key]; ok {
		if appendValue {
			t.values[i].parts = append(t.values[i].parts, c.text)
		} else {
			t.values[i] = c
		}
		return
	}
	t.positions[c.key] = len(t.values)
	if appendValue {
		c.parts = []string{c.text}
		c.text = ""
	}
	t.values = append(t.values, c)
}

func lyricsEmbeddedKey(key string) bool {
	k := cases.Fold().String(key)
	return strings.HasPrefix(strings.ToUpper(key), "USLT") || k == "lyrics" || k == "unsyncedlyrics" || k == "syncedlyrics" || k == "©lyr"
}

// Python's UTF-8 replacement consumes one invalid sequence, not an arbitrary
// run of invalid bytes (bytes.ToValidUTF8 would merge such runs).
func lyricsEmbeddedUTF8(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var out strings.Builder
	for len(b) > 0 {
		if b[0] < 128 {
			out.WriteByte(b[0])
			b = b[1:]
			continue
		}
		n := 0
		switch {
		case b[0] >= 0xc2 && b[0] <= 0xdf:
			n = 2
		case b[0] >= 0xe0 && b[0] <= 0xef:
			n = 3
		case b[0] >= 0xf0 && b[0] <= 0xf4:
			n = 4
		}
		if n == 0 {
			out.WriteRune(utf8.RuneError)
			b = b[1:]
			continue
		}
		valid := 1
		for valid < n && valid < len(b) {
			v := b[valid]
			if v < 128 || v > 191 {
				break
			}
			if valid == 1 && (b[0] == 0xe0 && v < 0xa0 || b[0] == 0xed && v >= 0xa0 || b[0] == 0xf0 && v < 0x90 || b[0] == 0xf4 && v >= 0x90) {
				break
			}
			valid++
		}
		if valid == n {
			out.Write(b[:n])
		} else {
			out.WriteRune(utf8.RuneError)
		}
		b = b[valid:]
	}
	return out.String()
}

func (t *lyricsEmbeddedTags) document() (map[string]any, error) {
	for _, c := range t.values {
		if len(c.lines) != 0 {
			lines := lyricsSorted(c.lines)
			texts := make([]string, len(lines))
			for i, line := range lines {
				texts[i] = line.(map[string]any)["text"].(string)
			}
			return map[string]any{"source": "embedded", "synced": true, "lines": lines, "text": lyricsBound(strings.Join(texts, "\n"), lyricsMaxText)}, nil
		}
	}
	// Mutagen Vorbis keys originate in a set. Both implementations deliberately
	// use casefold order so aliases do not change selection across process seeds.
	sort.SliceStable(t.values, func(i, j int) bool {
		return cases.Fold().String(t.values[i].key) < cases.Fold().String(t.values[j].key)
	})
	for _, c := range t.values {
		if !lyricsEmbeddedKey(c.key) {
			continue
		}
		text := c.text
		if c.parts != nil {
			text = strings.Join(c.parts, "\n")
		}
		doc, err := parseLyrics(text, "embedded")
		if err != nil {
			return nil, err
		}
		if doc["text"] != "" {
			return doc, nil
		}
	}
	return emptyLyricsDocument(), nil
}

func lyricsEmbedded(ctx context.Context, file *os.File) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		return emptyLyricsDocument(), nil
	}
	if !info.Mode().IsRegular() {
		return nil, errMediaLegacy
	}
	r := &lyricsEmbeddedReader{ctx: ctx, r: file, size: info.Size()}
	tags := &lyricsEmbeddedTags{}
	if r.size < 4 {
		return emptyLyricsDocument(), nil
	}
	header, err := r.read(0, min(r.size, 32))
	if err != nil {
		return nil, err
	}
	switch {
	case bytes.HasPrefix(header, []byte("ID3")):
		end, e := r.id3(0, r.size, tags)
		err = e
		// FLAC may have a prepended ID3 tag; its own Vorbis comments win.
		if e == nil && end+4 <= r.size {
			next, e := r.read(end, 4)
			if e == nil && string(next) == "fLaC" {
				tags = &lyricsEmbeddedTags{}
				err = r.flac(end, tags)
			}
		}
	case bytes.HasPrefix(header, []byte("fLaC")):
		err = r.flac(0, tags)
	case bytes.HasPrefix(header, []byte("OggS")):
		err = r.ogg(tags)
	case len(header) >= 12 && string(header[4:8]) == "ftyp":
		err = r.mp4(0, r.size, 0, "", tags)
	case len(header) >= 12 && string(header[:4]) == "RIFF" && string(header[8:12]) == "WAVE":
		err = r.chunked(false, tags)
	case len(header) >= 12 && string(header[:4]) == "FORM" && (string(header[8:12]) == "AIFF" || string(header[8:12]) == "AIFC"):
		err = r.chunked(true, tags)
	case len(header) >= 28 && string(header[:4]) == "DSD ":
		offset := binary.LittleEndian.Uint64(header[20:28])
		if offset != 0 {
			if offset > uint64(r.size) {
				err = errLyricsEmbeddedMalformed
			} else {
				_, err = r.id3(int64(offset), r.size, tags)
			}
		}
	case bytes.HasPrefix(header, []byte("MAC ")) || bytes.HasPrefix(header, []byte("wvpk")) || bytes.HasPrefix(header, []byte("APETAGEX")):
		err = r.ape(tags)
	case header[0] == 0xff && header[1]&0xe0 == 0xe0: // Untagged MPEG audio.
	default:
		return emptyLyricsDocument(), nil
	}
	if err != nil {
		if errors.Is(err, errLyricsEmbeddedMalformed) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return emptyLyricsDocument(), nil
		}
		return nil, err
	}
	return tags.document()
}

func lyricsSynchsafe(b []byte) (int64, bool) {
	var n int64
	for _, v := range b {
		if v&128 != 0 {
			return 0, false
		}
		n = n<<7 | int64(v)
	}
	return n, true
}

func lyricsUnsync(b []byte) []byte {
	// Invalid unsynchronization is ignored by Mutagen, preserving original bytes.
	for i := 0; i+1 < len(b); i++ {
		if b[i] == 255 && b[i+1] != 0 && b[i+1] >= 224 {
			return b
		}
	}
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		out = append(out, b[i])
		if b[i] == 255 && i+1 < len(b) && b[i+1] == 0 {
			i++
		}
	}
	return out
}

func (r *lyricsEmbeddedReader) id3(start, end int64, tags *lyricsEmbeddedTags) (int64, error) {
	h, err := r.read(start, 10)
	if err != nil {
		return 0, err
	}
	if string(h[:3]) != "ID3" {
		return 0, errLyricsEmbeddedMalformed
	}
	version := h[3]
	if version < 2 || version > 4 {
		return 0, errMediaLegacy
	}
	size, ok := lyricsSynchsafe(h[6:10])
	if !ok || size > end-start-10 {
		return 0, errLyricsEmbeddedMalformed
	}
	limit := start + 10 + size
	next := limit
	if version == 4 && h[5]&16 != 0 {
		next += 10
	}
	pos := start + 10
	if version == 2 && h[5]&64 != 0 {
		return 0, errMediaLegacy
	}
	if version < 4 && h[5]&128 != 0 {
		b, e := r.read(pos, size)
		if e != nil {
			return 0, e
		}
		b = lyricsUnsync(b)
		local := &lyricsEmbeddedReader{ctx: r.ctx, r: bytes.NewReader(b), size: int64(len(b))}
		return next, local.id3Frames(0, int64(len(b)), version, h[5]&^128, tags)
	}
	return next, r.id3Frames(pos, limit, version, h[5], tags)
}

func (r *lyricsEmbeddedReader) id3Frames(pos, end int64, version, tagFlags byte, tags *lyricsEmbeddedTags) error {
	if version >= 3 && tagFlags&64 != 0 {
		b, err := r.read(pos, 4)
		if err != nil {
			return err
		}
		n := int64(binary.BigEndian.Uint32(b))
		if version == 4 {
			var ok bool
			n, ok = lyricsSynchsafe(b)
			if !ok {
				return errLyricsEmbeddedMalformed
			}
		} else {
			n += 4
		}
		if n < 4 || n > end-pos {
			return errLyricsEmbeddedMalformed
		}
		pos += n
	}
	headerSize := int64(10)
	var integerEnds []int64
	if version == 2 {
		headerSize = 6
	}
	for pos+headerSize <= end {
		h, err := r.read(pos, headerSize)
		if err != nil {
			return err
		}
		if h[0] == 0 {
			// Some old writers put ordinary integers in v2.4 size fields. A
			// syncsafe walk can then stop inside zero-filled artwork and miss
			// a later lyric frame. Do not turn that ambiguity into "no lyrics".
			for _, alternative := range integerEnds {
				if alternative+10 > end {
					continue
				}
				next, err := r.read(alternative, 10)
				if err != nil {
					return err
				}
				valid := true
				for _, c := range next[:4] {
					if !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
						valid = false
						break
					}
				}
				size := int64(binary.BigEndian.Uint32(next[4:8]))
				if valid && size > 0 && size <= end-alternative-10 {
					return errMediaLegacy
				}
			}
			break
		}
		for _, c := range h[:4] {
			if c < 'A' || c > 'Z' {
				if c < '0' || c > '9' {
					if version == 4 {
						return errMediaLegacy
					}
					if version == 3 {
						return errLyricsEmbeddedMalformed
					}
				}
			}
		}
		key := string(h[:4])
		var size int64
		var flags uint16
		if version == 2 {
			key = string(h[:3])
			size = int64(h[3])<<16 | int64(h[4])<<8 | int64(h[5])
		} else {
			flags = binary.BigEndian.Uint16(h[8:10])
			size = int64(binary.BigEndian.Uint32(h[4:8]))
			if version == 4 {
				integerSize := size
				var ok bool
				size, ok = lyricsSynchsafe(h[4:8])
				if !ok {
					return errMediaLegacy
				}
				if integerSize != size && integerSize <= end-pos-headerSize {
					integerEnds = append(integerEnds, pos+headerSize+integerSize)
				}
			}
		}
		pos += headerSize
		if size > end-pos {
			return errLyricsEmbeddedMalformed
		}
		if key == "ULT" {
			key = "USLT"
		}
		if key == "SLT" {
			key = "SYLT"
		}
		if size > 0 && (key == "USLT" || key == "SYLT") {
			b, e := r.read(pos, size)
			if e != nil {
				return e
			}
			b, e = lyricsID3Payload(b, version, tagFlags, flags)
			if e != nil && !errors.Is(e, errLyricsEmbeddedMalformed) {
				return e
			}
			if e == nil {
				c, e := lyricsID3Frame(key, b)
				if e == nil {
					tags.put(c, false)
				} else if !errors.Is(e, errLyricsEmbeddedMalformed) {
					return e
				}
			}
		}
		pos += size
	}
	return nil
}

func lyricsID3Payload(b []byte, version, tagFlags byte, flags uint16) ([]byte, error) {
	return lyricsID3PayloadLimit(b, version, tagFlags, flags, lyricsEmbeddedValueLimit)
}

func lyricsID3PayloadLimit(b []byte, version, tagFlags byte, flags uint16, limit int64) ([]byte, error) {
	compressed := version == 3 && flags&128 != 0 || version == 4 && flags&8 != 0
	if version == 3 && flags&64 != 0 || version == 4 && flags&4 != 0 {
		return nil, errMediaLegacy
	}
	var prefix []byte
	if compressed || version == 4 && flags&1 != 0 {
		if len(b) < 4 {
			return nil, errLyricsEmbeddedMalformed
		}
		prefix = b[:4]
		b = b[4:]
	}
	if version == 4 && (flags&2 != 0 || tagFlags&128 != 0) {
		b = lyricsUnsync(b)
	}
	if compressed {
		inflate := func(raw []byte) ([]byte, error) {
			z, err := zlib.NewReader(bytes.NewReader(raw))
			if err != nil {
				return nil, errLyricsEmbeddedMalformed
			}
			defer z.Close()
			out, err := io.ReadAll(io.LimitReader(z, limit+1))
			if int64(len(out)) > limit {
				return nil, errLyricsEmbeddedBudget
			}
			if err != nil {
				return nil, errLyricsEmbeddedMalformed
			}
			return out, nil
		}
		out, err := inflate(b)
		if err != nil && version == 4 && errors.Is(err, errLyricsEmbeddedMalformed) {
			out, err = inflate(append(append([]byte{}, prefix...), b...))
		}
		return out, err
	}
	return b, nil
}

func lyricsID3Text(b []byte, encoding byte, strict bool) (string, []byte, error) {
	decode := func(raw []byte, addZero, addBOM bool) (string, []byte, error) {
		if addZero {
			raw = append(append([]byte{}, raw...), 0)
		}
		if addBOM {
			raw = append([]byte{255, 254}, raw...)
		}
		step := 1
		if encoding == 1 || encoding == 2 {
			step = 2
		}
		end := len(raw)
		terminated := false
		for i := 0; i+step <= len(raw); i += step {
			if raw[i] == 0 && (step == 1 || raw[i+1] == 0) {
				end = i
				terminated = true
				break
			}
		}
		if strict && !terminated {
			return "", nil, errLyricsEmbeddedMalformed
		}
		text := raw[:end]
		rest := raw[end:]
		if terminated {
			rest = rest[step:]
		}
		switch encoding {
		case 0:
			var sb strings.Builder
			for _, c := range text {
				sb.WriteRune(rune(c))
			}
			return sb.String(), rest, nil
		case 3:
			if !utf8.Valid(text) {
				return "", nil, errLyricsEmbeddedMalformed
			}
			return string(text), rest, nil
		case 1, 2:
			var order binary.ByteOrder = binary.BigEndian
			if encoding == 1 {
				if len(text) == 0 {
					return "", rest, nil
				}
				if len(text) < 2 {
					return "", nil, errLyricsEmbeddedMalformed
				}
				if text[0] == 255 && text[1] == 254 {
					order = binary.LittleEndian
				} else if text[0] != 254 || text[1] != 255 {
					return "", nil, errLyricsEmbeddedMalformed
				}
				text = text[2:]
			}
			if len(text)%2 != 0 {
				return "", nil, errLyricsEmbeddedMalformed
			}
			var sb strings.Builder
			for i := 0; i < len(text); i += 2 {
				u := order.Uint16(text[i : i+2])
				if u >= 0xd800 && u <= 0xdbff {
					if i+4 > len(text) {
						return "", nil, errLyricsEmbeddedMalformed
					}
					v := order.Uint16(text[i+2 : i+4])
					if v < 0xdc00 || v > 0xdfff {
						return "", nil, errLyricsEmbeddedMalformed
					}
					sb.WriteRune(utf16.DecodeRune(rune(u), rune(v)))
					i += 2
				} else if u >= 0xdc00 && u <= 0xdfff {
					return "", nil, errLyricsEmbeddedMalformed
				} else {
					sb.WriteRune(rune(u))
				}
			}
			return sb.String(), rest, nil
		}
		return "", nil, errLyricsEmbeddedMalformed
	}
	text, rest, err := decode(b, false, false)
	if err == nil || strict {
		return text, rest, err
	}
	if encoding == 1 || encoding == 2 {
		text, rest, err = decode(b, true, false)
	}
	if err != nil && encoding == 1 {
		text, rest, err = decode(b, false, true)
		if err != nil {
			text, rest, err = decode(b, true, true)
		}
	}
	return text, rest, err
}

func lyricsID3Frame(key string, b []byte) (lyricsEmbeddedCandidate, error) {
	c := lyricsEmbeddedCandidate{}
	minimum := 4
	if key == "SYLT" {
		minimum = 6
	}
	if len(b) < minimum {
		return c, errLyricsEmbeddedMalformed
	}
	encoding := b[0]
	lang := string(b[1:4])
	description, rest, err := lyricsID3Text(b[minimum:], encoding, false)
	if err != nil {
		return c, err
	}
	c.key = key + ":" + description + ":" + lang
	if key == "USLT" {
		c.text, _, err = lyricsID3Text(rest, encoding, false)
		return c, err
	}
	if b[4] != 2 {
		return c, nil
	}
	remaining, count := lyricsMaxText, 0
	for len(rest) > 0 {
		text, left, err := lyricsID3Text(rest, encoding, true)
		if err != nil || len(left) < 4 {
			return c, errLyricsEmbeddedMalformed
		}
		stamp := binary.BigEndian.Uint32(left[:4])
		rest = left[4:]
		if count < 5000 && remaining > 0 {
			text = lyricsBound(text, min(8192, remaining))
			value, _ := lyricsTime(float64(stamp) / 1000)
			c.lines = append(c.lines, lyricsTimedLine{time: float64(stamp) / 1000, value: map[string]any{"time": value, "text": text}})
			remaining -= lyricsLength(text) + 1
		}
		count++
		if count > 65536 {
			return c, errLyricsEmbeddedBudget
		}
	}
	return c, nil
}

func (r *lyricsEmbeddedReader) chunked(aiff bool, tags *lyricsEmbeddedTags) error {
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
			_, err = r.id3(pos, pos+int64(n), tags)
			return err
		}
		pos += int64(n) + int64(n&1)
	}
	return nil
}

func (r *lyricsEmbeddedReader) flac(start int64, tags *lyricsEmbeddedTags) error {
	pos := start + 4
	for {
		h, err := r.read(pos, 4)
		if err != nil {
			return err
		}
		n := int64(h[1])<<16 | int64(h[2])<<8 | int64(h[3])
		pos += 4
		if n > r.size-pos {
			return errLyricsEmbeddedMalformed
		}
		if h[0]&127 == 4 {
			if err = r.vorbis(pos, pos+n, false, tags); err != nil {
				return err
			}
		}
		pos += n
		if h[0]&128 != 0 {
			return nil
		}
	}
}

func (r *lyricsEmbeddedReader) vorbis(pos, end int64, framing bool, tags *lyricsEmbeddedTags) error {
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
	pos += n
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
		prefix, err := r.read(pos, min(n, 256))
		if err != nil {
			return err
		}
		at := bytes.IndexByte(prefix, '=')
		if at >= 0 {
			key := strings.ToLower(string(prefix[:at]))
			if lyricsEmbeddedKey(key) {
				b, err := r.read(pos+int64(at)+1, n-int64(at)-1)
				if err != nil {
					return err
				}
				text := lyricsEmbeddedUTF8(b)
				tags.put(lyricsEmbeddedCandidate{key: key, text: text}, true)
			}
		} else if n > 256 && bytes.HasPrefix(bytes.ToLower(prefix), []byte("uslt")) {
			return errMediaLegacy
		}
		pos += n
	}
	if framing {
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

type lyricsEmbeddedExtent struct{ virtual, offset, size int64 }
type lyricsEmbeddedPacket struct {
	source  *lyricsEmbeddedReader
	extents []lyricsEmbeddedExtent
}

func (p *lyricsEmbeddedPacket) ReadAt(out []byte, offset int64) (int, error) {
	total := 0
	start := sort.Search(len(p.extents), func(i int) bool {
		return p.extents[i].virtual+p.extents[i].size > offset
	})
	blockLimit := int64(1 << 20)
	if p.source.valueLimit > 0 {
		blockLimit = min(blockLimit, p.source.valueLimit)
	}
	for start < len(p.extents) {
		e := p.extents[start]
		if offset < e.virtual {
			return total, io.ErrUnexpectedEOF
		}
		physical := e.offset + offset - e.virtual
		remaining := min(int64(len(out)-total), blockLimit)
		n := min(remaining, e.size-(offset-e.virtual))
		// Consecutive laces in one Ogg page are a single physical extent.
		// Coalesce them without crossing page headers or either read budget.
		for next := start + 1; next < len(p.extents) && n < remaining; next++ {
			candidate := p.extents[next]
			if candidate.virtual != offset+n || candidate.offset != physical+n {
				break
			}
			n += min(candidate.size, remaining-n)
		}
		b, err := p.source.read(physical, n)
		if err != nil {
			return total, err
		}
		copy(out[total:], b)
		total += len(b)
		offset += n
		if total == len(out) {
			return total, nil
		}
		for start < len(p.extents) && offset >= p.extents[start].virtual+p.extents[start].size {
			start++
		}
	}
	return total, io.EOF
}

func (r *lyricsEmbeddedReader) ogg(tags *lyricsEmbeddedTags) error {
	packet, start, framing, err := r.oggCommentPacket()
	if err != nil {
		return err
	}
	return packet.vorbis(start, packet.size, framing, tags)
}

func (r *lyricsEmbeddedReader) oggCommentPacket() (*lyricsEmbeddedReader, int64, bool, error) {
	pos, packetSize := int64(0), int64(0)
	packetIndex := 0
	codec := ""
	var serial uint32
	packet := &lyricsEmbeddedPacket{source: r}
	for pos+27 <= r.size {
		h, err := r.read(pos, 27)
		if err != nil {
			return nil, 0, false, err
		}
		if string(h[:4]) != "OggS" || h[4] != 0 {
			return nil, 0, false, errLyricsEmbeddedMalformed
		}
		if pos == 0 {
			serial = binary.LittleEndian.Uint32(h[14:18])
		}
		if binary.LittleEndian.Uint32(h[14:18]) != serial {
			return nil, 0, false, errMediaLegacy
		}
		laces, err := r.read(pos+27, int64(h[26]))
		if err != nil {
			return nil, 0, false, err
		}
		pos += 27 + int64(h[26])
		for _, n := range laces {
			if int64(n) > r.size-pos {
				return nil, 0, false, errLyricsEmbeddedMalformed
			}
			packet.extents = append(packet.extents, lyricsEmbeddedExtent{virtual: packetSize, offset: pos, size: int64(n)})
			packetSize += int64(n)
			pos += int64(n)
			if len(packet.extents) > 65536 {
				return nil, 0, false, errLyricsEmbeddedBudget
			}
			if n == 255 {
				continue
			}
			pr := &lyricsEmbeddedReader{ctx: r.ctx, r: packet, size: packetSize, valueLimit: r.valueLimit, byteLimit: r.byteLimit}
			signature, err := pr.read(0, min(packetSize, 8))
			if err != nil {
				return nil, 0, false, err
			}
			if packetIndex == 0 {
				if bytes.HasPrefix(signature, []byte("\x01vorbis")) {
					codec = "vorbis"
				} else if string(signature) == "OpusHead" {
					codec = "opus"
				} else {
					return nil, 0, false, errMediaLegacy
				}
			} else if packetIndex == 1 {
				if codec == "vorbis" && bytes.HasPrefix(signature, []byte("\x03vorbis")) {
					return pr, 7, true, nil
				}
				if codec == "opus" && string(signature) == "OpusTags" {
					return pr, 8, false, nil
				}
				return nil, 0, false, errLyricsEmbeddedMalformed
			}
			packetIndex++
			packetSize = 0
			packet = &lyricsEmbeddedPacket{source: r}
		}
	}
	return nil, 0, false, errLyricsEmbeddedMalformed
}

func (r *lyricsEmbeddedReader) mp4(pos, end int64, depth int, parent string, tags *lyricsEmbeddedTags) error {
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
		key := string(h[4:8])
		if size == 1 {
			b, err := r.read(pos+8, 8)
			if err != nil {
				return err
			}
			u := binary.BigEndian.Uint64(b)
			if u > uint64(end-pos) {
				return errLyricsEmbeddedMalformed
			}
			size = int64(u)
			header = 16
		} else if size == 0 {
			size = end - pos
		}
		if size < header || size > end-pos {
			return errLyricsEmbeddedMalformed
		}
		start := pos + header
		limit := pos + size
		if key == "moov" && parent == "" || key == "udta" && parent == "moov" || key == "meta" && (parent == "udta" || parent == "moov") || key == "ilst" && parent == "meta" || key == "\xa9lyr" && parent == "ilst" {
			if key == "meta" {
				start += 4
			}
			if start > limit {
				return errLyricsEmbeddedMalformed
			}
			if err = r.mp4(start, limit, depth+1, key, tags); err != nil {
				return err
			}
		} else if parent == "\xa9lyr" {
			if key != "data" || limit-start < 8 {
				return errLyricsEmbeddedMalformed
			}
			b, err := r.read(start, limit-start)
			if err != nil {
				return err
			}
			kind := binary.BigEndian.Uint32(b[:4])
			if kind != 0 && kind != 1 {
				return errMediaLegacy
			}
			if !utf8.Valid(b[8:]) {
				return errLyricsEmbeddedMalformed
			}
			tags.put(lyricsEmbeddedCandidate{key: "©lyr", text: string(b[8:])}, true)
		}
		pos = limit
	}
	return nil
}

func (r *lyricsEmbeddedReader) ape(tags *lyricsEmbeddedTags) error {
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
			if r.size >= 143 {
				suffix, err := r.read(r.size-137, 9)
				if err != nil {
					return err
				}
				// Mutagen additionally walks past Lyrics3v2 before the ID3v1
				// suffix. That legacy footer layout is explicitly delegated.
				if string(suffix) == "LYRICS200" {
					return errMediaLegacy
				}
			}
			footer -= 128
			h, err = r.read(footer, 32)
			if err != nil {
				return err
			}
		}
	}
	if string(h[:8]) != "APETAGEX" {
		h, err = r.read(0, 32)
		if err != nil {
			return err
		}
		if string(h[:8]) == "APETAGEX" {
			return errMediaLegacy
		}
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
	for i := int64(0); i < count && pos < end; i++ {
		if pos+8 > end {
			return errLyricsEmbeddedMalformed
		}
		b, err := r.read(pos, 8)
		if err != nil {
			return err
		}
		n := int64(binary.LittleEndian.Uint32(b[:4]))
		kind := (binary.LittleEndian.Uint32(b[4:8]) & 6) >> 1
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
		pos += int64(at) + 1
		if n > end-pos || kind == 3 {
			return errLyricsEmbeddedMalformed
		}
		if lyricsEmbeddedKey(key) {
			if kind == 1 {
				return errMediaLegacy
			}
			text, err := r.read(pos, n)
			if err != nil {
				return err
			}
			if !utf8.Valid(text) {
				return errLyricsEmbeddedMalformed
			}
			tags.put(lyricsEmbeddedCandidate{key: strings.ToLower(key), text: string(text)}, false)
		}
		pos += n
	}
	return nil
}
