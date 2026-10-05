package main

// The raw scanner follows the installed Mutagen 1.48.1 text_values contract:
// text arrays are retained, picture payloads and frames without .text are skipped.
// This is an independent bounded reader; it never writes to the media descriptor.
import (
	"bytes"
	"encoding/binary"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

func scanLocalRawID3(r *lyricsEmbeddedReader, start, end int64, tags *scanLocalRawTags) (int64, error) {
	if start < 0 || end > r.size || end-start < 10 {
		return 0, errLyricsEmbeddedMalformed
	}
	h, err := r.read(start, 10)
	if err != nil {
		return 0, err
	}
	if string(h[:3]) != "ID3" {
		return 0, errLyricsEmbeddedMalformed
	}
	version := h[3]
	if version < 2 || version > 4 || h[4] != 0 {
		return 0, errMediaLegacy
	}
	if version == 4 && h[5]&15 != 0 || version == 3 && h[5]&31 != 0 || version == 2 && h[5]&63 != 0 {
		return 0, errLyricsEmbeddedMalformed
	}
	if version == 2 && h[5]&64 != 0 {
		return 0, errMediaLegacy // ID3v2.2 tag compression is unspecified.
	}
	size, ok := lyricsSynchsafe(h[6:10])
	if !ok || size > end-start-10 {
		return 0, errLyricsEmbeddedMalformed
	}
	next := start + 10 + size
	if version == 4 && h[5]&16 != 0 {
		// The existing descriptor readers treat the footer as following the body.
		if end-next < 10 {
			return 0, errLyricsEmbeddedMalformed
		}
		footer, e := r.read(next, 10)
		if e != nil {
			return 0, e
		}
		if string(footer[:3]) != "3DI" || !bytes.Equal(footer[3:], h[3:]) {
			return 0, errLyricsEmbeddedMalformed
		}
		next += 10
	}
	pos, limit := start+10, start+10+size
	if version < 4 && h[5]&128 != 0 {
		b, e := r.read(pos, size)
		if e != nil {
			return 0, e
		}
		b = lyricsUnsync(b)
		local := &lyricsEmbeddedReader{ctx: r.ctx, r: bytes.NewReader(b), size: int64(len(b)), valueLimit: r.valueLimit, byteLimit: r.byteLimit, readBytes: r.readBytes, operations: r.operations}
		err = scanLocalRawID3Frames(local, 0, local.size, version, h[5]&^128, tags)
		r.readBytes, r.operations = local.readBytes, local.operations
	} else {
		err = scanLocalRawID3Frames(r, pos, limit, version, h[5], tags)
	}
	if err == nil {
		yearKey := "TDRC"
		if version < 4 {
			yearKey = "TYER"
		}
		err = scanLocalRawID3ReadV1(r, tags, yearKey, next)
	}
	if err == nil {
		err = scanLocalRawID3Dates(tags)
	}
	return next, err
}

func scanLocalRawID3v1(r *lyricsEmbeddedReader, tags *scanLocalRawTags) error {
	if err := scanLocalRawID3ReadV1(r, tags, "TDRC", 0); err != nil {
		return err
	}
	return scanLocalRawID3Dates(tags)
}

func scanLocalRawID3ReadV1(r *lyricsEmbeddedReader, tags *scanLocalRawTags, yearKey string, minimumOffset int64) error {
	// Mutagen searches the final 131 bytes, accepting its old shortened year
	// fields (124..128 bytes) while excluding TAG inside an APE footer.
	if err := r.ctx.Err(); err != nil {
		return err
	}
	n := min(r.size-minimumOffset, int64(131))
	if n < 124 {
		return nil
	}
	b, err := r.read(r.size-n, n)
	if err != nil {
		return err
	}
	i := bytes.Index(b, []byte("TAG"))
	if i < 0 || bytes.Index(b, []byte("APETAGEX")) == i-3 {
		return nil
	}
	b = b[i:]
	if len(b) < 124 || len(b) > 128 {
		return nil
	}
	fix := func(raw []byte) string {
		if i := bytes.IndexByte(raw, 0); i >= 0 {
			raw = raw[:i]
		}
		// bytes.strip() uses ASCII whitespace before Latin-1 decoding.
		raw = bytes.Trim(raw, " \t\r\n\v\f")
		text, _, _ := lyricsID3Text(raw, 0, false)
		return text
	}
	put := func(key, value string) error {
		if value == "" || len(tags.values[key]) > 0 {
			return nil
		}
		return tags.put(key, []string{value})
	}
	for j, key := range []string{"TIT2", "TPE1", "TALB"} {
		if err := put(key, fix(b[3+j*30:33+j*30])); err != nil {
			return err
		}
	}
	yearLen := len(b) - 124
	year := fix(b[93 : 93+yearLen])
	if yearKey == "TDRC" {
		year = scanLocalRawID3Timestamp(year)
	}
	if err := put(yearKey, year); err != nil {
		return err
	}
	comment := b[93+yearLen : 123+yearLen]
	if comment[28] == 0 {
		if comment[29] != 0 {
			if err := put("TRCK", strconv.Itoa(int(comment[29]))); err != nil {
				return err
			}
		}
		comment = comment[:28]
	}
	if err := put("COMM:ID3v1 Comment:eng", fix(comment)); err != nil {
		return err
	}
	if genre := b[len(b)-1]; genre != 255 {
		return put("TCON", strconv.Itoa(int(genre)))
	}
	return nil
}

func scanLocalRawID3Frames(r *lyricsEmbeddedReader, pos, end int64, version, tagFlags byte, tags *scanLocalRawTags) error {
	if version >= 3 && tagFlags&64 != 0 {
		b, err := r.read(pos, 4)
		if err != nil {
			return err
		}
		// Mutagen accepts taggers that set the extended flag without a header.
		if !scanLocalRawID3Known(string(b)) {
			n := int64(binary.BigEndian.Uint32(b)) + 4
			if version == 4 {
				var ok bool
				n, ok = lyricsSynchsafe(b)
				if !ok {
					return errLyricsEmbeddedMalformed
				}
			}
			if n < 4 || n > end-pos {
				return errLyricsEmbeddedMalformed
			}
			pos += n
		}
	}
	headerSize := int64(10)
	if version == 2 {
		headerSize = 6
	}
	var alternativeEnds []int64
	for pos+headerSize <= end {
		h, err := r.read(pos, headerSize)
		if err != nil {
			return err
		}
		if h[0] == 0 {
			// v2.4 integer sizes can land inside artwork padding. Detect a later
			// valid integer frame instead of reporting a successful partial scan.
			for _, offset := range alternativeEnds {
				if offset+10 > end {
					continue
				}
				b, e := r.read(offset, 10)
				if e != nil {
					return e
				}
				if scanLocalRawID3ValidID(b[:4]) && int64(binary.BigEndian.Uint32(b[4:8])) <= end-offset-10 {
					return errMediaLegacy
				}
			}
			return scanLocalRawID3Padding(r, pos, end)
		}
		idLen := 4
		if version == 2 {
			idLen = 3
		}
		if !scanLocalRawID3ValidID(h[:idLen]) {
			if version == 4 {
				return errMediaLegacy
			}
			return errLyricsEmbeddedMalformed
		}
		key := string(h[:idLen])
		var size int64
		var flags uint16
		if version == 2 {
			size = int64(h[3])<<16 | int64(h[4])<<8 | int64(h[5])
			key = scanLocalRawID3v22[key]
			if key == "" {
				return errMediaLegacy
			}
		} else {
			size = int64(binary.BigEndian.Uint32(h[4:8]))
			flags = binary.BigEndian.Uint16(h[8:10])
			if version == 4 {
				integerSize := size
				var ok bool
				size, ok = lyricsSynchsafe(h[4:8])
				if !ok {
					return errMediaLegacy
				}
				if integerSize != size && integerSize <= end-pos-headerSize {
					alternativeEnds = append(alternativeEnds, pos+headerSize+integerSize)
				}
			}
		}
		pos += headerSize
		if size > end-pos {
			return errLyricsEmbeddedMalformed
		}
		if size == 0 {
			continue // Mutagen discards zero-size frames.
		}
		if key == "APIC" {
			tags.hasArt = true
		} else if scanLocalRawID3TextKey(key) {
			b, e := r.read(pos, size)
			if e != nil {
				return e
			}
			limit := r.valueLimit
			if limit == 0 {
				limit = lyricsEmbeddedValueLimit
			}
			b, e = lyricsID3PayloadLimit(b, version, tagFlags, flags, limit)
			if e != nil {
				return e
			}
			if e = r.ctx.Err(); e != nil {
				return e
			}
			if e = scanLocalRawID3Text(r, tags, key, b, version); e != nil {
				return e
			}
		} else if !scanLocalRawID3Known(key) {
			return errMediaLegacy
		}
		pos += size
	}
	return scanLocalRawID3Padding(r, pos, end)
}

func scanLocalRawID3ValidID(b []byte) bool {
	for _, c := range b {
		if !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func scanLocalRawID3Padding(r *lyricsEmbeddedReader, pos, end int64) error {
	for pos < end {
		b, err := r.read(pos, min(end-pos, 4096))
		if err != nil {
			return err
		}
		if len(bytes.Trim(b, "\x00")) != 0 {
			return errLyricsEmbeddedMalformed
		}
		pos += int64(len(b))
	}
	return nil
}

const scanLocalRawID3TextIDs = " TALB TBPM TCOM TCON TCOP TCMP TDAT TDEN TDES TKWD TCAT MVNM MVIN GRP1 TDOR TDLY TDRC TDRL TDTG TENC TEXT TFLT TGID TIME TIT1 TIT2 TIT3 TKEY TLAN TLEN TMED TMOO TOAL TOFN TOLY TOPE TORY TOWN TPE1 TPE2 TPE3 TPE4 TPOS TPRO TPUB TRCK TRDA TRSN TRSO TSIZ TSO2 TSOA TSOC TSOP TSOT TSRC TSSE TSST TYER TXXX COMM USLT USER "
const scanLocalRawID3OtherIDs = " APIC UFID WCOM WCOP WOAF WOAR WOAS WORS WPAY WPUB WXXX IPLS TIPL TMCL MCDI ETCO MLLT SYTC SYLT RVA2 RVAD EQU2 EQUA RVRB PCNT POPM GEOB RBUF AENC LINK POSS OWNE COMR ENCR GRID PRIV SIGN SEEK ASPI CHAP CTOC "

func scanLocalRawID3TextKey(key string) bool {
	return strings.Contains(scanLocalRawID3TextIDs, " "+key+" ")
}
func scanLocalRawID3Known(key string) bool {
	return scanLocalRawID3TextKey(key) || strings.Contains(scanLocalRawID3OtherIDs, " "+key+" ")
}

var scanLocalRawID3v22 = map[string]string{
	"TT1": "TIT1", "TT2": "TIT2", "TT3": "TIT3", "TP1": "TPE1", "TP2": "TPE2", "TP3": "TPE3", "TP4": "TPE4", "TCM": "TCOM", "TXT": "TEXT", "TLA": "TLAN", "TCO": "TCON", "TAL": "TALB", "TPA": "TPOS", "TRK": "TRCK", "TRC": "TSRC", "TYE": "TYER", "TDA": "TDAT", "TIM": "TIME", "TRD": "TRDA", "TMT": "TMED", "TFT": "TFLT", "TBP": "TBPM", "TCP": "TCMP", "TCR": "TCOP", "TPB": "TPUB", "TEN": "TENC", "TST": "TSOT", "TSA": "TSOA", "TS2": "TSO2", "TSP": "TSOP", "TSC": "TSOC", "TSS": "TSSE", "TOF": "TOFN", "TLE": "TLEN", "TSI": "TSIZ", "TDY": "TDLY", "TKE": "TKEY", "TOT": "TOAL", "TOA": "TOPE", "TOL": "TOLY", "TOR": "TORY", "TXX": "TXXX", "ULT": "USLT", "COM": "COMM", "PIC": "APIC", "SLT": "SYLT", "IPL": "IPLS", "UFI": "UFID", "WXX": "WXXX", "WAF": "WOAF", "WAR": "WOAR", "WAS": "WOAS", "WCM": "WCOM", "WCP": "WCOP", "WPB": "WPUB", "MCI": "MCDI", "ETC": "ETCO", "MLL": "MLLT", "STC": "SYTC", "RVA": "RVAD", "EQU": "EQUA", "REV": "RVRB", "CNT": "PCNT", "POP": "POPM", "GEO": "GEOB", "BUF": "RBUF", "CRA": "AENC", "LNK": "LINK",
}

func scanLocalRawID3ReadText(b []byte, encoding, version byte) (string, []byte, error) {
	text, rest, err := lyricsID3Text(b, encoding, false)
	if version < 4 && len(bytes.Trim(rest, "\x00")) == 0 {
		rest = nil
	}
	return text, rest, err
}

func scanLocalRawID3Text(r *lyricsEmbeddedReader, tags *scanLocalRawTags, key string, b []byte, version byte) error {
	if len(b) == 0 || b[0] > 3 {
		return errLyricsEmbeddedMalformed
	}
	encoding, rest := b[0], b[1:]
	base := key
	scalar := key == "USLT" || key == "USER"
	if key == "COMM" || scalar {
		if len(rest) < 3 {
			return errLyricsEmbeddedMalformed
		}
		for _, c := range rest[:3] {
			if c > 127 {
				return errLyricsEmbeddedMalformed
			}
		}
		lang := string(rest[:3])
		rest = rest[3:]
		if key == "USER" {
			key += ":" + lang
		} else {
			desc, tail, err := scanLocalRawID3ReadText(rest, encoding, version)
			if err != nil {
				return err
			}
			rest, key = tail, key+":"+desc+":"+lang
		}
	} else if key == "TXXX" {
		desc, tail, err := scanLocalRawID3ReadText(rest, encoding, version)
		if err != nil {
			return err
		}
		rest, key = tail, key+":"+desc
	}
	var values []string
	if scalar {
		text, _, err := scanLocalRawID3ReadText(rest, encoding, version)
		if err != nil {
			return err
		}
		values = []string{text}
	} else {
		for len(rest) > 0 {
			if len(values) >= 65536 {
				return errLyricsEmbeddedBudget
			}
			if len(values)%1024 == 0 {
				if err := r.ctx.Err(); err != nil {
					return err
				}
			}
			text, tail, err := scanLocalRawID3ReadText(rest, encoding, version)
			if err != nil {
				return err
			}
			if len(tail) >= len(rest) {
				return errLyricsEmbeddedMalformed
			}
			values, rest = append(values, text), tail
		}
	}
	if strings.Contains(" TDEN TDOR TDRC TDRL TDTG ", " "+base+" ") {
		for i, text := range values {
			if !scanLocalRawID3TimestampSupported(text) {
				return errMediaLegacy
			}
			values[i] = scanLocalRawID3Timestamp(text)
		}
	}
	if base == "TCON" {
		for _, text := range values {
			for _, c := range text {
				if c > 127 && unicode.Is(unicode.Nd, c) {
					return errMediaLegacy
				}
			}
		}
	}
	if len(values) == 0 {
		return nil
	}
	if !scalar {
		// Mutagen merges duplicate TextFrame values, retaining first-seen order.
		merged := append([]string{}, tags.values[key]...)
		seen := make(map[string]bool, len(merged)+len(values))
		for _, value := range merged {
			seen[value] = true
		}
		for _, value := range values {
			if !seen[value] {
				merged = append(merged, value)
				seen[value] = true
			}
		}
		// A single frame may contain repeated values; only frame conflicts merge.
		if len(tags.values[key]) != 0 {
			values = merged
		}
	}
	delete(tags.values, key)
	return tags.put(key, values)
}

var scanLocalRawID3TimestampSplit = regexp.MustCompile(`[-T:/.]|\s+`)
var scanLocalRawID3OldYear = regexp.MustCompile(`^[0-9]{4}(-[0-9]{2}-[0-9]{2})?$`)
var scanLocalRawID3FourDigits = regexp.MustCompile(`^[0-9]{4}$`)
var scanLocalRawID3Integer = regexp.MustCompile(`^[+-]?[0-9]+$`)

func scanLocalRawID3TimestampSupported(text string) bool {
	// Python accepts arbitrary integers and non-ASCII decimal digits. Fail
	// explicitly for those uncommon representations instead of dropping a date.
	for _, c := range text {
		if c == '_' || c > 127 && (unicode.Is(unicode.Nd, c) || unicode.IsSpace(c)) {
			return false
		}
	}
	parts := scanLocalRawID3TimestampSplit.Split(text, -1)
	for i, part := range parts {
		if i >= 6 {
			break
		}
		part = strings.TrimSpace(part)
		if _, err := strconv.ParseInt(part, 10, 64); err != nil && scanLocalRawID3Integer.MatchString(part) {
			return false
		}
	}
	return true
}

func scanLocalRawID3Timestamp(text string) string {
	parts := scanLocalRawID3TimestampSplit.Split(text+":::::", -1)
	separators := []string{"", "-", "-", " ", ":", ":"}
	var out strings.Builder
	for i := 0; i < 6 && i < len(parts); i++ {
		n, err := strconv.ParseInt(strings.TrimSpace(parts[i]), 10, 64)
		if err != nil {
			break
		}
		width := 2
		if i == 0 {
			width = 4
		}
		out.WriteString(separators[i])
		out.WriteString(fmt.Sprintf("%0*d", width, n))
	}
	return out.String()
}

func scanLocalRawID3Dates(tags *scanLocalRawTags) error {
	if genres := tags.values["TCON"]; len(genres) != 0 {
		delete(tags.values, "TCON")
		if err := tags.put("TCON", scanLocalRawID3Genres(genres)); err != nil {
			return err
		}
	}
	years, days, times := tags.values["TYER"], tags.values["TDAT"], tags.values["TIME"]
	var values []string
	for i, year := range years {
		if !scanLocalRawID3OldYear.MatchString(year) {
			continue
		}
		if i < len(days) && scanLocalRawID3FourDigits.MatchString(days[i]) {
			year = year[:4] + "-" + days[i][2:] + "-" + days[i][:2]
		}
		if len(year) > 4 && i < len(times) && scanLocalRawID3FourDigits.MatchString(times[i]) {
			year += " " + times[i][:2] + ":" + times[i][2:] + ":00"
		}
		values = append(values, year)
	}
	if len(values) > 0 && len(tags.values["TDRC"]) == 0 {
		if err := tags.put("TDRC", values); err != nil {
			return err
		}
	}
	if v := tags.values["TORY"]; len(v) > 0 && len(tags.values["TDOR"]) == 0 {
		if len(v) != 1 {
			return errMediaLegacy // Legacy TORY's joined representation is unusual.
		}
		if err := tags.put("TDOR", []string{scanLocalRawID3Timestamp(v[0])}); err != nil {
			return err
		}
	}
	for _, key := range []string{"TYER", "TDAT", "TIME", "TORY", "TRDA", "TSIZ"} {
		delete(tags.values, key)
	}
	return nil
}

// Names are the public ID3v1/Winamp genre index, not executable Mutagen code.
var scanLocalRawID3GenreNames = strings.Split("Blues|Classic Rock|Country|Dance|Disco|Funk|Grunge|Hip-Hop|Jazz|Metal|New Age|Oldies|Other|Pop|R&B|Rap|Reggae|Rock|Techno|Industrial|Alternative|Ska|Death Metal|Pranks|Soundtrack|Euro-Techno|Ambient|Trip-Hop|Vocal|Jazz+Funk|Fusion|Trance|Classical|Instrumental|Acid|House|Game|Sound Clip|Gospel|Noise|Alt. Rock|Bass|Soul|Punk|Space|Meditative|Instrumental Pop|Instrumental Rock|Ethnic|Gothic|Darkwave|Techno-Industrial|Electronic|Pop-Folk|Eurodance|Dream|Southern Rock|Comedy|Cult|Gangsta Rap|Top 40|Christian Rap|Pop/Funk|Jungle|Native American|Cabaret|New Wave|Psychedelic|Rave|Showtunes|Trailer|Lo-Fi|Tribal|Acid Punk|Acid Jazz|Polka|Retro|Musical|Rock & Roll|Hard Rock|Folk|Folk-Rock|National Folk|Swing|Fast-Fusion|Bebop|Latin|Revival|Celtic|Bluegrass|Avantgarde|Gothic Rock|Progressive Rock|Psychedelic Rock|Symphonic Rock|Slow Rock|Big Band|Chorus|Easy Listening|Acoustic|Humour|Speech|Chanson|Opera|Chamber Music|Sonata|Symphony|Booty Bass|Primus|Porn Groove|Satire|Slow Jam|Club|Tango|Samba|Folklore|Ballad|Power Ballad|Rhythmic Soul|Freestyle|Duet|Punk Rock|Drum Solo|A Cappella|Euro-House|Dance Hall|Goa|Drum & Bass|Club-House|Hardcore|Terror|Indie|BritPop|Afro-Punk|Polsk Punk|Beat|Christian Gangsta Rap|Heavy Metal|Black Metal|Crossover|Contemporary Christian|Christian Rock|Merengue|Salsa|Thrash Metal|Anime|JPop|Synthpop|Abstract|Art Rock|Baroque|Bhangra|Big Beat|Breakbeat|Chillout|Downtempo|Dub|EBM|Eclectic|Electro|Electroclash|Emo|Experimental|Garage|Global|IDM|Illbient|Industro-Goth|Jam Band|Krautrock|Leftfield|Lounge|Math Rock|New Romantic|Nu-Breakz|Post-Punk|Post-Rock|Psytrance|Shoegaze|Space Rock|Trop Rock|World Music|Neoclassical|Audiobook|Audio Theatre|Neue Deutsche Welle|Podcast|Indie Rock|G-Funk|Dubstep|Garage Rock|Psybient", "|")

var scanLocalRawID3GenreCode = regexp.MustCompile(`^\(([0-9]+|RX|CR)\)`)

func scanLocalRawID3GenreCodeName(code string) string {
	if code == "RX" {
		return "Remix"
	}
	if code == "CR" {
		return "Cover"
	}
	if n, err := strconv.Atoi(code); err == nil && n >= 0 && n < len(scanLocalRawID3GenreNames) {
		return scanLocalRawID3GenreNames[n]
	}
	return "Unknown"
}

// MP4 gnre uses this same standardized table after subtracting its 1-based index.
// Negative indexes reproduce Mutagen's Python list indexing for signed shorts.
func scanLocalID3Genre(index int) (string, bool) {
	if index < 0 {
		index += len(scanLocalRawID3GenreNames)
	}
	if index < 0 || index >= len(scanLocalRawID3GenreNames) {
		return "", false
	}
	return scanLocalRawID3GenreNames[index], true
}

func scanLocalRawID3Genres(values []string) []string {
	var genres []string
	for _, value := range values {
		if n, err := strconv.Atoi(value); err == nil && n >= 0 && n < 256 && strings.TrimLeft(value, "0123456789") == "" {
			genres = append(genres, scanLocalRawID3GenreCodeName(value))
			continue
		}
		if value == "RX" || value == "CR" {
			genres = append(genres, scanLocalRawID3GenreCodeName(value))
			continue
		}
		var local []string
		for {
			m := scanLocalRawID3GenreCode.FindStringSubmatch(value)
			if m == nil {
				break
			}
			local = append(local, scanLocalRawID3GenreCodeName(m[1]))
			value = value[len(m[0]):]
		}
		if strings.HasPrefix(value, "((") {
			value = value[1:]
		}
		if value != "" {
			found := false
			for _, prior := range local {
				found = found || prior == value
			}
			if !found {
				local = append(local, value)
			}
		}
		genres = append(genres, local...)
	}
	return genres
}
