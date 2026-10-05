package main

// Semantics checked against the installed Mutagen 1.48.1 MP4Tags parsers and
// core.scanner.text_values. This reader uses only the caller's ReaderAt and
// shares the existing bounded metadata reader; audio and cover bytes are skipped.
import (
	"encoding/binary"
	"strconv"
	"strings"
	"unicode/utf8"
)

func scanLocalRawMP4(r *lyricsEmbeddedReader, pos, end int64, depth int, parent string, tags *scanLocalRawTags) error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if depth > 8 {
		return errLyricsEmbeddedBudget
	}
	if pos < 0 || end < pos || end > r.size {
		return errLyricsEmbeddedMalformed
	}
	// Mutagen selects the first child at each step of moov/udta/meta/ilst.
	visited := false
	for end-pos >= 8 {
		h, err := r.read(pos, 8)
		if err != nil {
			return err
		}
		size, header := int64(binary.BigEndian.Uint32(h)), int64(8)
		key := string(h[4:8])
		if size == 1 {
			if end-pos < 16 {
				return errLyricsEmbeddedMalformed
			}
			x, err := r.read(pos+8, 8)
			if err != nil {
				return err
			}
			n := binary.BigEndian.Uint64(x)
			if n > uint64(end-pos) {
				return errLyricsEmbeddedMalformed
			}
			size, header = int64(n), 16
		} else if size == 0 {
			if parent != "" {
				return errLyricsEmbeddedMalformed
			}
			size = end - pos
		}
		if size < header || size > end-pos {
			return errLyricsEmbeddedMalformed
		}
		start, limit := pos+header, pos+size
		container := key == "moov" && parent == "" || key == "udta" && parent == "moov" || key == "meta" && parent == "udta" || key == "ilst" && parent == "meta"
		if container && !visited {
			visited = true
			if key == "meta" {
				if limit-start < 4 {
					return errLyricsEmbeddedMalformed
				}
				start += 4
			}
			if err = scanLocalRawMP4(r, start, limit, depth+1, key, tags); err != nil {
				return err
			}
		} else if parent == "ilst" {
			switch key {
			case "covr":
				// scanner.extract omits cover values but counts the tag's presence.
				tags.hasArt = true
			case "trkn", "disk":
				// Mutagen exposes tuples; scanner.text_values excludes these values.
				// In particular, inventing a "track/total" raw string breaks parity.
			default:
				b, err := r.read(start, limit-start)
				if err != nil {
					return err
				}
				if err = scanLocalRawMP4Tag(r, key, b, tags); err != nil {
					return err
				}
			}
		}
		pos = limit
	}
	if pos != end && parent != "" {
		return errLyricsEmbeddedMalformed
	}
	return r.ctx.Err()
}

// MP4 atom names (including mean/name freeform components) use Latin-1 keys in
// Mutagen. Text payloads use strict UTF-8 instead.
func scanLocalMP4Key(b []byte) string {
	var s strings.Builder
	for _, v := range b {
		s.WriteRune(rune(v))
	}
	return s.String()
}

func scanLocalRawMP4Tag(r *lyricsEmbeddedReader, name string, b []byte, tags *scanLocalRawTags) error {
	key := scanLocalMP4Key([]byte(name))
	freeform := name == "----"
	if freeform {
		parts := [2]string{}
		for i, atom := range []string{"mean", "name"} {
			if len(b) < 12 {
				return errLyricsEmbeddedMalformed
			}
			n := int64(binary.BigEndian.Uint32(b))
			if n < 12 || n > int64(len(b)) || string(b[4:8]) != atom {
				return errLyricsEmbeddedMalformed
			}
			parts[i] = scanLocalMP4Key(b[12:n])
			b = b[n:]
		}
		key += ":" + parts[0] + ":" + parts[1]
	}
	var values []string
	valid := true
	for count := 0; len(b) != 0; count++ {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		if count >= 65536 {
			return errLyricsEmbeddedBudget
		}
		if len(b) < 16 {
			return errLyricsEmbeddedMalformed
		}
		n := int64(binary.BigEndian.Uint32(b))
		if n < 16 || n > int64(len(b)) || string(b[4:8]) != "data" {
			return errLyricsEmbeddedMalformed
		}
		version, flags := b[8], binary.BigEndian.Uint32(b[8:12])&0xffffff
		data := b[16:n]
		b = b[n:]
		if freeform {
			// scanner.text_values decodes bytes independently of MP4 dataformat,
			// so binary-labelled valid UTF-8 remains text, including C0 controls.
			if utf8.Valid(data) {
				values = append(values, strings.TrimRight(string(data), "\x00"))
			}
			continue
		}
		switch name {
		case "cpil", "pgap", "pcst":
			if !valid {
				continue
			}
			if len(data) != 1 {
				valid = false
				continue
			}
			// Mutagen __parse_bool overwrites instead of appending values.
			v := "False"
			if data[0] != 0 {
				v = "True"
			}
			values = []string{v}
		case "plID", "cnID", "geID", "atID", "sfID", "cmID", "akID", "tvsn", "tves", "tmpo", "\xa9mvi", "\xa9mvc", "shwm", "stik", "hdvd", "rtng":
			if version != 0 || flags != 0 && flags != 21 || len(data) != 1 && len(data) != 2 && len(data) != 3 && len(data) != 4 && len(data) != 8 {
				valid = false
				continue
			}
			value := int64(int8(data[0]))
			for _, v := range data[1:] {
				value = value<<8 | int64(v)
			}
			values = append(values, strconv.FormatInt(value, 10))
		case "gnre":
			if len(data) != 2 {
				valid = false
				continue
			}
			genre, ok := scanLocalID3Genre(int(int16(binary.BigEndian.Uint16(data))) - 1)
			if !ok {
				valid = false
				continue
			}
			key = "©gen"
			values = append(values, genre)
		default:
			implicit := false
			switch name {
			case "purl", "egid", "\xa9nam", "\xa9alb", "\xa9ART", "aART", "\xa9wrt", "\xa9day", "\xa9cmt", "desc", "purd", "\xa9grp", "\xa9gen", "\xa9lyr", "catg", "keyw", "\xa9too", "cprt", "soal", "soaa", "soar", "sonm", "soco", "sosn", "tvsh":
				implicit = true
			}
			if flags != 1 && !(implicit && flags == 0) || !utf8.Valid(data) {
				valid = false
				continue
			}
			values = append(values, string(data))
		}
	}
	boolean := name == "cpil" || name == "pgap" || name == "pcst"
	if !valid && !boolean || len(values) == 0 {
		return nil
	}
	if strings.HasPrefix(strings.ToUpper(key), "APIC") {
		tags.hasArt = true
		return nil
	}
	if boolean {
		// A duplicate bool atom replaces the previous scalar.
		delete(tags.values, key)
	}
	return tags.put(key, values)
}
