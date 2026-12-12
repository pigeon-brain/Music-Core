package main

// Reviewed against the installed Mutagen 1.48.1 primary sources: flac.py
// StreamInfo/FLAC.load, mp3.MPEGInfo/MPEGFrame and mp3._util.XingHeader,
// mp4.MP4Info, oggvorbis/oggopus, wave.WaveStreamInfo, aiff.AIFFInfo,
// and wavpack.WavPackInfo. TagLib integer kbps and truncated milliseconds
// cannot reproduce these header values. Readers below skip media payloads
// using ReadAt and the existing playback reader's byte/operation budgets.
import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
)

var (
	errScanLocalTechnical            = errors.New("invalid local audio technical header")
	errScanLocalTechnicalUnsupported = errors.New("unsupported local audio technical format")
)

func scanLocalTechnical(ctx context.Context, file scanLocalFile, p scanLocalProperties) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if file.File == nil {
		return nil, errScanLocalTechnical
	}
	if err := checkOriginalFile(file.File, file.Size, file.MtimeNS); err != nil {
		return nil, err
	}
	info, err := file.File.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || p.DurationMS < 0 || p.Channels <= 0 || p.SampleRate <= 0 || p.BitDepth < 0 || p.Bitrate < 0 {
		return nil, errScanLocalTechnical
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(file.Relative), "."))
	if ext == "" {
		ext = strings.ToLower(p.Format)
	}
	r := &playbackBitrateReader{ctx: ctx, file: scanLocalReaderAt{ctx, file.File}, size: info.Size()}
	seconds, rate := float64(p.DurationMS)/1000, float64(p.Bitrate)*1000
	switch ext {
	case "flac":
		seconds, rate, err = scanTechnicalFLAC(r, &p)
	case "mp3":
		seconds, err = scanTechnicalMP3(r)
		if err == nil {
			rate, err = playbackBitrateHeader(ctx, file.File, "mp3")
		}
	case "ogg", "opus":
		seconds, err = scanTechnicalOgg(r, &p)
		if err == nil {
			rate, err = playbackBitrateHeader(ctx, file.File, "ogg")
		}
	case "m4a", "mp4":
		seconds, err = scanTechnicalMP4(r)
		if err == nil {
			rate, err = playbackBitrateHeader(ctx, file.File, "mov")
		}
	case "wav", "aif", "aiff":
		seconds, err = scanTechnicalPCM(r, ext, &p)
		if err == nil {
			rate = float64(p.SampleRate) * float64(p.Channels) * float64(p.BitDepth)
		}
	case "wv":
		seconds, rate, err = scanTechnicalWV(r, &p)
	default:
		return nil, fmt.Errorf("%w: %s", errScanLocalTechnicalUnsupported, ext)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", errScanLocalTechnical, ext, err)
	}
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 0 || math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 || rate >= float64(math.MaxInt64) || p.Channels <= 0 || p.SampleRate <= 0 {
		return nil, errScanLocalTechnical
	}
	if err := checkOriginalFile(file.File, file.Size, file.MtimeNS); err != nil {
		return nil, err
	}
	var depth any
	if p.BitDepth > 0 {
		depth = p.BitDepth
	}
	return map[string]any{"duration": math.RoundToEven(seconds*1000) / 1000, "bitrate": int64(rate), "sample_rate": p.SampleRate, "bit_depth": depth, "channels": p.Channels, "codec": strings.ToUpper(ext)}, nil
}

func scanTechnicalFLAC(r *playbackBitrateReader, p *scanLocalProperties) (float64, float64, error) {
	h, err := r.read(0, 4)
	start := int64(0)
	if err == nil && string(h[:3]) == "ID3" {
		tag, err := r.read(0, 10)
		if err != nil {
			return 0, 0, err
		}
		for _, b := range tag[6:10] {
			if b&128 != 0 {
				return 0, 0, errScanLocalTechnical
			}
			start = start<<7 | int64(b)
		}
		start += 10
		h, err = r.read(start, 4)
	}
	if err != nil || string(h) != "fLaC" {
		return 0, 0, errScanLocalTechnical
	}
	offset, seconds, found := start+4, float64(0), false
	for {
		h, err := r.read(offset, 4)
		if err != nil {
			return 0, 0, err
		}
		length := int64(h[1])<<16 | int64(h[2])<<8 | int64(h[3])
		if length > r.size-offset-4 {
			return 0, 0, errScanLocalTechnical
		}
		if !found {
			if h[0]&127 != 0 || length != 34 {
				return 0, 0, errScanLocalTechnical
			}
			d, err := r.read(offset+4, 34)
			if err != nil {
				return 0, 0, err
			}
			packed := binary.BigEndian.Uint64(d[10:18])
			p.SampleRate, p.Channels, p.BitDepth = int(packed>>44), int(packed>>41&7)+1, int(packed>>36&31)+1
			if p.SampleRate <= 0 {
				return 0, 0, errScanLocalTechnical
			}
			seconds, found = float64(packed&((1<<36)-1))/float64(p.SampleRate), true
		}
		offset += 4 + length
		if h[0]&128 != 0 {
			break
		}
	}
	rate := float64(0)
	if seconds > 0 {
		rate = math.Trunc(float64(r.size-offset) * 8 / seconds)
	}
	return seconds, rate, nil
}

func scanTechnicalMP3(r *playbackBitrateReader) (float64, error) {
	offset := int64(0)
	for tags := 0; tags < 128; tags++ {
		h, err := r.read(offset, 10)
		if err != nil {
			return 0, err
		}
		if string(h[:3]) != "ID3" {
			break
		}
		length := int64(0)
		for _, b := range h[6:10] {
			if b&128 != 0 {
				return 0, errScanLocalTechnical
			}
			length = length<<7 | int64(b)
		}
		offset += 10 + length
	}
	d, err := r.read(offset, int(min(r.size-offset, 1<<20)))
	if err != nil {
		return 0, err
	}
	fallback, syncs := float64(-1), 0
	for start := 0; start+4 <= len(d); start++ {
		if d[start] != 255 || d[start+1]&0xe0 != 0xe0 {
			continue
		}
		syncs++
		if syncs >= 1500 {
			break
		}
		position, count, first := start, 0, float64(0)
		for count < 4 && position+4 <= len(d) {
			frame, valid := playbackMPEG(d[position:])
			if !valid {
				break
			}
			absolute := offset + int64(position)
			_, vbr := r.mpegRate(absolute, frame)
			length, err := scanTechnicalMPEGLength(r, absolute, frame)
			if err != nil {
				return 0, err
			}
			if count == 0 {
				first = length
			}
			if vbr {
				return length, nil
			}
			position += frame.length
			count++
		}
		if count >= 4 {
			return first, nil
		}
		if count >= 2 && fallback < 0 {
			fallback = first
		}
	}
	if fallback >= 0 {
		return fallback, nil
	}
	return 0, errScanLocalTechnical
}

func scanTechnicalMPEGLength(r *playbackBitrateReader, offset int64, frame playbackMPEGFrame) (float64, error) {
	x, err := r.read(offset+int64(frame.offset), min(frame.length-frame.offset, 160))
	if err == nil && len(x) >= 8 && (string(x[:4]) == "Xing" || string(x[:4]) == "Info") {
		flags, pos := binary.BigEndian.Uint32(x[4:8]), 8
		samples := float64(-1)
		if flags&1 != 0 {
			if len(x) < pos+4 {
				return 0, errScanLocalTechnical
			}
			samples = float64(binary.BigEndian.Uint32(x[pos:pos+4])) * float64(frame.samples)
			pos += 4
		}
		if flags&2 != 0 {
			pos += 4
		}
		if flags&4 != 0 {
			pos += 100
		}
		if flags&8 != 0 {
			pos += 4
		}
		// Only genuine supported LAME extended headers contain valid delay and
		// padding. Lavc's superficially similar extension is not a LAME tag.
		if samples >= 0 {
			if len(x) >= pos+36 && (strings.HasPrefix(string(x[pos:]), "LAME") || strings.HasPrefix(string(x[pos:]), "L3.99")) {
				v := strings.TrimLeft(string(x[pos:pos+9]), "LAME")
				if len(v) == 0 {
					return samples / float64(frame.rate), nil
				}
				major, e1 := strconv.Atoi(v[:1])
				rest := strings.TrimLeft(v[1:], ".")
				digits := 0
				for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
					digits++
				}
				minor, e2 := strconv.Atoi(rest[:digits])
				if e1 == nil && e2 == nil && (major > 3 || major == 3 && minor >= 90) && x[pos+9]>>4 == 0 {
					delay := int(x[pos+21])<<4 | int(x[pos+22])>>4
					padding := int(x[pos+22]&15)<<8 | int(x[pos+23])
					samples = math.Max(0, samples-float64(delay+padding))
				}
			}
			return samples / float64(frame.rate), nil
		}
	}
	v, err := r.read(offset+36, 18)
	if err == nil && string(v[:4]) == "VBRI" && binary.BigEndian.Uint16(v[4:6]) == 1 {
		return float64(binary.BigEndian.Uint32(v[14:18])) * float64(frame.samples) / float64(frame.rate), nil
	}
	return float64(r.size-offset) * 8 / float64(frame.bitrate), nil
}

func scanTechnicalOgg(r *playbackBitrateReader, p *scanLocalProperties) (float64, error) {
	offset, found, opus, serial, preSkip, last := int64(0), false, false, uint32(0), int64(0), int64(-1)
	for offset < r.size {
		h, err := r.read(offset, 27)
		if err != nil || string(h[:4]) != "OggS" || h[4] != 0 {
			return 0, errScanLocalTechnical
		}
		laces, err := r.read(offset+27, int(h[26]))
		if err != nil {
			return 0, err
		}
		length := 0
		for _, b := range laces {
			length += int(b)
		}
		payload := offset + 27 + int64(len(laces))
		end := payload + int64(length)
		if end > r.size {
			return 0, errScanLocalTechnical
		}
		current := binary.LittleEndian.Uint32(h[14:18])
		if !found && h[5]&2 != 0 {
			d, err := r.read(payload, min(length, 32))
			if err != nil {
				return 0, err
			}
			if len(d) >= 19 && string(d[:8]) == "OpusHead" && d[8]>>4 == 0 {
				found, opus, serial, preSkip = true, true, current, int64(binary.LittleEndian.Uint16(d[10:12]))
				p.Channels, p.SampleRate = int(d[9]), 48000
			} else if len(d) >= 16 && string(d[:7]) == "\x01vorbis" {
				found, serial = true, current
				p.Channels, p.SampleRate = int(d[11]), int(binary.LittleEndian.Uint32(d[12:16]))
			}
		}
		if found && current == serial && h[5]&4 != 0 {
			last = int64(binary.LittleEndian.Uint64(h[6:14]))
		}
		offset = end
	}
	if !found || p.SampleRate <= 0 || last < preSkip {
		return 0, errScanLocalTechnical
	}
	if opus {
		return float64(last-preSkip) / 48000, nil
	}
	return float64(last) / float64(p.SampleRate), nil
}

func scanTechnicalMP4(r *playbackBitrateReader) (float64, error) {
	moov, err := r.atom(playbackBitrateAtom{data: 0, end: r.size}, "moov")
	if err != nil {
		return 0, err
	}
	tracks, err := r.atoms(moov.data, moov.end)
	if err != nil {
		return 0, err
	}
	for _, track := range tracks {
		if track.name != "trak" {
			continue
		}
		media, err := r.atom(track, "mdia")
		if err != nil {
			continue
		}
		handler, err := r.atom(media, "hdlr")
		if err != nil {
			continue
		}
		h, err := r.read(handler.data, 12)
		if err != nil {
			return 0, err
		}
		if string(h[8:12]) != "soun" {
			continue
		}
		mdhd, err := r.atom(media, "mdhd")
		if err != nil {
			return 0, err
		}
		h, err = r.read(mdhd.data, int(min(mdhd.end-mdhd.data, 32)))
		if err != nil {
			return 0, err
		}
		var rate uint32
		var duration uint64
		if len(h) >= 20 && h[0] == 0 {
			rate = binary.BigEndian.Uint32(h[12:16])
			duration = uint64(binary.BigEndian.Uint32(h[16:20]))
		} else if len(h) >= 32 && h[0] == 1 {
			rate = binary.BigEndian.Uint32(h[20:24])
			duration = binary.BigEndian.Uint64(h[24:32])
		} else {
			return 0, errScanLocalTechnical
		}
		if rate == 0 {
			return 0, errScanLocalTechnical
		}
		return float64(duration) / float64(rate), nil
	}
	return 0, errScanLocalTechnical
}

func scanTechnicalPCM(r *playbackBitrateReader, ext string, p *scanLocalProperties) (float64, error) {
	h, err := r.read(0, 12)
	if err != nil {
		return 0, err
	}
	wav := ext == "wav"
	if wav && (string(h[:4]) != "RIFF" || string(h[8:12]) != "WAVE") || !wav && (string(h[:4]) != "FORM" || (string(h[8:12]) != "AIFF" && string(h[8:12]) != "AIFC")) {
		return 0, errScanLocalTechnical
	}
	aifc := string(h[8:12]) == "AIFC"
	order := binary.ByteOrder(binary.BigEndian)
	if wav {
		order = binary.LittleEndian
	}
	end := int64(order.Uint32(h[4:8])) + 8
	if end > r.size || end < 12 {
		return 0, errScanLocalTechnical
	}
	var dataSize int64
	var align int
	found, dataFound := false, false
	for offset := int64(12); offset+8 <= end; {
		h, err := r.read(offset, 8)
		if err != nil {
			return 0, err
		}
		length := int64(order.Uint32(h[4:8]))
		if length > end-offset-8 {
			return 0, errScanLocalTechnical
		}
		if wav && string(h[:4]) == "fmt " {
			d, err := r.read(offset+8, int(min(length, 40)))
			if err != nil || len(d) < 16 {
				return 0, errScanLocalTechnical
			}
			format := order.Uint16(d[:2])
			if format == 65534 {
				if len(d) < 40 {
					return 0, errScanLocalTechnical
				}
				format = order.Uint16(d[24:26])
			}
			if format != 1 && format != 3 {
				return 0, errScanLocalTechnicalUnsupported
			}
			p.Channels, p.SampleRate, p.BitDepth = int(order.Uint16(d[2:4])), int(order.Uint32(d[4:8])), int(order.Uint16(d[14:16]))
			align = int(order.Uint16(d[12:14]))
			found = true
		} else if wav && string(h[:4]) == "data" {
			dataSize, dataFound = length, true
		} else if !wav && string(h[:4]) == "COMM" {
			d, err := r.read(offset+8, int(min(length, 22)))
			if err != nil || len(d) < 18 {
				return 0, errScanLocalTechnical
			}
			if aifc && len(d) < 22 {
				return 0, errScanLocalTechnical
			}
			p.Channels, p.BitDepth = int(order.Uint16(d[:2])), int(order.Uint16(d[6:8]))
			exponent := int(order.Uint16(d[8:10]))
			if exponent&0x8000 != 0 || exponent == 0x7fff {
				return 0, errScanLocalTechnical
			}
			frequency := math.Ldexp(float64(order.Uint64(d[10:18])), exponent-16383-63)
			if frequency <= 0 || frequency > math.MaxInt32 {
				return 0, errScanLocalTechnical
			}
			p.SampleRate = int(frequency)
			if aifc && string(d[18:22]) != "NONE" && string(d[18:22]) != "sowt" {
				return 0, errScanLocalTechnicalUnsupported
			}
			return float64(order.Uint32(d[2:6])) / float64(p.SampleRate), nil
		}
		offset += 8 + length + (length & 1)
	}
	if !wav || !found || !dataFound || align <= 0 || p.SampleRate <= 0 {
		return 0, errScanLocalTechnical
	}
	return float64(dataSize) / float64(align) / float64(p.SampleRate), nil
}

func scanTechnicalWV(r *playbackBitrateReader, p *scanLocalProperties) (float64, float64, error) {
	var samples uint64
	var declared uint32
	var audioSize int64
	for offset := int64(0); offset+32 <= r.size; {
		h, err := r.read(offset, 32)
		if err != nil {
			return 0, 0, err
		}
		if string(h[:4]) != "wvpk" {
			break
		}
		length := int64(binary.LittleEndian.Uint32(h[4:8])) + 8
		if length < 32 || length > r.size-offset {
			return 0, 0, errScanLocalTechnical
		}
		if offset == 0 {
			declared = binary.LittleEndian.Uint32(h[12:16])
			if binary.LittleEndian.Uint32(h[16:20]) != 0 {
				return 0, 0, errScanLocalTechnicalUnsupported
			}
		}
		// Multichannel streams have several blocks for one sample interval;
		// the final block flag marks the interval once.
		if binary.LittleEndian.Uint32(h[24:28])&0x1000 != 0 {
			samples += uint64(binary.LittleEndian.Uint32(h[20:24]))
		}
		audioSize += length
		offset += length
	}
	if audioSize == 0 {
		return 0, 0, errScanLocalTechnical
	}
	if declared != math.MaxUint32 {
		samples = uint64(declared)
	}
	seconds := float64(samples) / float64(p.SampleRate)
	rate := float64(0)
	if seconds > 0 {
		rate = math.Trunc(float64(audioSize) * 8 / seconds)
	}
	return seconds, rate, nil
}
