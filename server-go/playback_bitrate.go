package main

import (
	"container/list"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	errPlaybackBitrateClosed = errors.New("playback bitrate service closed")
	errPlaybackBitrateProbe  = errors.New("unreadable codec bitrate header")
)

type playbackBitrateKey struct{ asset, hash string }
type playbackBitrateFlight struct {
	done  chan struct{}
	value float64
	err   error
}

// FIFO matches QualityService.bitrates: cache hits do not renew insertion order.
// The zero value works. Only two distinct source/probe jobs can run at once;
// callers for the same hash share an active job without opening another file.
type playbackBitrateCache struct {
	mu      sync.Mutex
	values  map[playbackBitrateKey]float64
	fifo    list.List
	flights map[playbackBitrateKey]*playbackBitrateFlight
	slots   chan struct{}
	ctx     context.Context
	cancel  context.CancelFunc
	closed  bool
	jobs    sync.WaitGroup
}

func (cache *playbackBitrateCache) initialize() {
	if cache.ctx == nil {
		cache.ctx, cache.cancel = context.WithCancel(context.Background())
		cache.values = make(map[playbackBitrateKey]float64)
		cache.flights = make(map[playbackBitrateKey]*playbackBitrateFlight)
		cache.slots = make(chan struct{}, 2)
	}
}

func (cache *playbackBitrateCache) close() {
	cache.mu.Lock()
	cache.initialize()
	cache.closed = true
	cache.cancel()
	cache.mu.Unlock()
	cache.jobs.Wait()
}

func (cache *playbackBitrateCache) load(ctx context.Context, key playbackBitrateKey, probe func(context.Context) (float64, error)) (float64, error) {
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		cache.mu.Lock()
		cache.initialize()
		if cache.closed {
			cache.mu.Unlock()
			return 0, errPlaybackBitrateClosed
		}
		if value, exists := cache.values[key]; exists {
			cache.mu.Unlock()
			return value, nil
		}
		shutdown, slots := cache.ctx, cache.slots
		if flight := cache.flights[key]; flight != nil {
			cache.mu.Unlock()
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-shutdown.Done():
				return 0, errPlaybackBitrateClosed
			case <-flight.done:
				return flight.value, flight.err
			}
		}
		cache.mu.Unlock()
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-shutdown.Done():
			return 0, errPlaybackBitrateClosed
		case slots <- struct{}{}:
		}
		cache.mu.Lock()
		_, cached := cache.values[key]
		if cache.closed || cached || cache.flights[key] != nil {
			cache.mu.Unlock()
			<-slots
			continue
		}
		flight := &playbackBitrateFlight{done: make(chan struct{})}
		cache.flights[key] = flight
		cache.jobs.Add(1)
		cache.mu.Unlock()
		work, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(shutdown, cancel)
		value, err := probe(work)
		stop()
		cancel()
		cache.mu.Lock()
		if cache.closed {
			value, err = 0, errPlaybackBitrateClosed
		} else if ctx.Err() != nil {
			value, err = 0, ctx.Err()
		}
		if err == nil {
			if len(cache.values) >= 1024 {
				oldest := cache.fifo.Front()
				delete(cache.values, oldest.Value.(playbackBitrateKey))
				cache.fifo.Remove(oldest)
			}
			cache.values[key] = value
			cache.fifo.PushBack(key)
		}
		flight.value, flight.err = value, err
		delete(cache.flights, key)
		close(flight.done)
		cache.mu.Unlock()
		<-slots
		cache.jobs.Done()
		return value, err
	}
}

func (cache *playbackBitrateCache) bitrate(ctx context.Context, tx pgx.Tx, assetID, hash string) (float64, error) {
	return cache.load(ctx, playbackBitrateKey{assetID, hash}, func(ctx context.Context) (float64, error) {
		asset, err := readMediaAsset(ctx, tx, assetID)
		if err != nil {
			var failure *mediaFailure
			if errors.As(err, &failure) {
				return 0, &coreHTTPError{failure.status, failure.message}
			}
			return 0, err
		}
		if asset.Remote || strings.HasPrefix(asset.Root, "navidrome:") {
			return 0, &coreHTTPError{409, "원격 저장소의 오프라인 원본 검증은 아직 지원하지 않습니다."}
		}
		if asset.Status != "available" || asset.LibraryStatus == "unavailable" || asset.LibraryStatus == "not_scanned" {
			return 0, &coreHTTPError{409, "음악 파일 연결을 확인하세요."}
		}
		if asset.Revision != hash {
			return 0, &coreHTTPError{409, "원본 버전이 바뀌었습니다. 스캔 후 곡을 다시 선택하세요."}
		}
		file, err := openOriginal(asset.Root, asset.Identity, asset.Relative, asset.Size, asset.Mtime)
		if errors.Is(err, errOriginalUnsupported) {
			return 0, errMediaLegacy
		}
		if errors.Is(err, errOriginalChanged) {
			return 0, &coreHTTPError{409, "원본이 변경됐습니다. 스캔 후 다운로드를 갱신하세요."}
		}
		if err != nil {
			return 0, &coreHTTPError{409, "원본 폴더 또는 파일에 접근할 수 없습니다. 다시 스캔하세요."}
		}
		defer file.Close()
		value, probeErr := playbackProbeBitrate(ctx, file)
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		if err := checkOriginalFile(file, asset.Size, asset.Mtime); err != nil {
			return 0, &coreHTTPError{409, "원본이 변경됐습니다. 스캔 후 다운로드를 갱신하세요."}
		}
		// A codec/read/timeout failure is cached as zero, matching Mutagen failure.
		// The quality policy alone decides whether its documented size fallback
		// applies. Resolve errors above never become a cached zero.
		if probeErr != nil {
			return 0, nil
		}
		return value, nil
	})
}

// Reviewed sources: Mutagen 1.48.1 mp3/__init__.py, mp4/_as_entry.py,
// oggvorbis.py, oggopus.py; FFmpeg n7.1.1 libavformat/mp3dec.c and mov.c.
// FFmpeg's reported bitrate is not interchangeable with those header values:
// Xing includes its header frame; MOV can replace esds.avgBitrate by a sample
// average. These bounded readers preserve the existing Python policy inputs.
type playbackBitrateReader struct {
	ctx             context.Context
	file            io.ReaderAt
	size, readBytes int64
	reads           int
}

func (reader *playbackBitrateReader) read(offset int64, size int) ([]byte, error) {
	if reader.ctx.Err() != nil || offset < 0 || size < 0 || size > 1<<20 || offset > reader.size-int64(size) || reader.readBytes+int64(size) > 4<<20 || reader.reads >= 65536 {
		return nil, errPlaybackBitrateProbe
	}
	reader.readBytes += int64(size)
	reader.reads++
	data := make([]byte, size)
	_, err := reader.file.ReadAt(data, offset)
	if err != nil {
		return nil, errPlaybackBitrateProbe
	}
	return data, nil
}
func playbackBitrateHeader(ctx context.Context, file *os.File, format string) (float64, error) {
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return 0, errPlaybackBitrateProbe
	}
	reader := &playbackBitrateReader{ctx: ctx, file: file, size: info.Size()}
	switch {
	case format == "mp3":
		return reader.mp3()
	case format == "ogg":
		return reader.ogg()
	case strings.Contains(","+format+",", ",mov,"):
		return reader.mp4()
	}
	return 0, errPlaybackBitrateProbe
}

type playbackMPEGFrame struct {
	bitrate, rate, length, samples, offset int
	version, mono                          bool
}

func playbackMPEG(data []byte) (playbackMPEGFrame, bool) {
	var frame playbackMPEGFrame
	if len(data) < 4 {
		return frame, false
	}
	header := binary.BigEndian.Uint32(data)
	version, layer, index, sample := (header>>19)&3, (header>>17)&3, (header>>12)&15, (header>>10)&3
	if header>>21 != 0x7ff || version == 1 || layer != 1 || index == 0 || index == 15 || sample == 3 {
		return frame, false
	}
	frame.version, frame.mono = version == 3, (header>>6)&3 == 3
	rates := []int{44100, 48000, 32000}
	frame.rate = rates[sample]
	bitrates := []int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}
	frame.samples, frame.offset = 1152, 36
	if frame.mono {
		frame.offset = 21
	}
	if !frame.version {
		frame.rate /= 2
		if version == 0 {
			frame.rate /= 2
		}
		bitrates = []int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160}
		frame.samples, frame.offset = 576, 21
		if frame.mono {
			frame.offset = 13
		}
	}
	frame.bitrate = bitrates[index] * 1000
	frame.length = frame.samples/8*frame.bitrate/frame.rate + int((header>>9)&1)
	return frame, true
}
func (reader *playbackBitrateReader) mpegRate(offset int64, frame playbackMPEGFrame) (float64, bool) {
	data, err := reader.read(offset+int64(frame.offset), 16)
	if err == nil && (string(data[:4]) == "Xing" || string(data[:4]) == "Info") {
		flags := binary.BigEndian.Uint32(data[4:8])
		if flags&3 == 3 {
			frames, size := binary.BigEndian.Uint32(data[8:12]), binary.BigEndian.Uint32(data[12:16])
			if frames > 0 {
				return math.RoundToEven(math.Max(0, float64(size)-float64(frame.length)) * 8 * float64(frame.rate) / float64(uint64(frames)*uint64(frame.samples))), true
			}
		}
		return float64(frame.bitrate), true
	}
	data, err = reader.read(offset+36, 18)
	if err == nil && string(data[:4]) == "VBRI" && binary.BigEndian.Uint16(data[4:6]) == 1 {
		size, frames := binary.BigEndian.Uint32(data[10:14]), binary.BigEndian.Uint32(data[14:18])
		if frames > 0 {
			return math.Trunc(float64(size) * 8 / (float64(uint64(frames)*uint64(frame.samples)) / float64(frame.rate))), true
		}
	}
	return float64(frame.bitrate), false
}
func (reader *playbackBitrateReader) mp3() (float64, error) {
	offset := int64(0)
	for tags := 0; tags < 128; tags++ {
		header, err := reader.read(offset, 10)
		if err != nil {
			return 0, err
		}
		if string(header[:3]) != "ID3" {
			break
		}
		size := int64(0)
		for _, value := range header[6:10] {
			if value&128 != 0 {
				return 0, errPlaybackBitrateProbe
			}
			size = size<<7 | int64(value)
		}
		offset += 10 + size
	}
	size := min(reader.size-offset, int64(1<<20))
	if size < 4 {
		return 0, errPlaybackBitrateProbe
	}
	data, err := reader.read(offset, int(size))
	if err != nil {
		return 0, err
	}
	var fallback float64
	syncs := 0
	for start := 0; start+4 <= len(data); start++ {
		if data[start] != 255 || data[start+1]&0xe0 != 0xe0 {
			continue
		}
		syncs++
		if syncs >= 1500 {
			break
		}
		position, count, first := start, 0, float64(0)
		for count < 4 && position+4 <= len(data) {
			frame, valid := playbackMPEG(data[position:])
			if !valid {
				break
			}
			rate, vbr := reader.mpegRate(offset+int64(position), frame)
			if count == 0 {
				first = rate
			}
			if vbr {
				return rate, nil
			}
			position += frame.length
			count++
		}
		if count >= 4 {
			return first, nil
		}
		if count >= 2 && fallback == 0 {
			fallback = first
		}
	}
	if fallback > 0 {
		return fallback, nil
	}
	return 0, errPlaybackBitrateProbe
}

func (reader *playbackBitrateReader) ogg() (float64, error) {
	offset, audioStart := int64(0), int64(-1)
	var serial uint32
	var preSkip uint16
	var granule int64 = -1
	codec := ""
	var vorbis float64
	tagsStarted := false
	for offset < reader.size {
		header, err := reader.read(offset, 27)
		if err != nil || string(header[:4]) != "OggS" || header[4] != 0 {
			return 0, errPlaybackBitrateProbe
		}
		laces, err := reader.read(offset+27, int(header[26]))
		if err != nil {
			return 0, err
		}
		payload := offset + 27 + int64(len(laces))
		length := 0
		for _, lace := range laces {
			length += int(lace)
		}
		end := payload + int64(length)
		if end > reader.size {
			return 0, errPlaybackBitrateProbe
		}
		prefix, err := reader.read(payload, min(length, 32))
		if err != nil {
			return 0, err
		}
		pageSerial := binary.LittleEndian.Uint32(header[14:18])
		if codec == "" && header[5]&2 != 0 {
			if len(prefix) >= 19 && string(prefix[:8]) == "OpusHead" && prefix[8]>>4 == 0 {
				codec, serial, preSkip = "opus", pageSerial, binary.LittleEndian.Uint16(prefix[10:12])
			} else if len(prefix) >= 28 && string(prefix[:7]) == "\x01vorbis" && binary.LittleEndian.Uint32(prefix[12:16]) > 0 {
				codec, serial = "vorbis", pageSerial
				maximum := max(0, int32(binary.LittleEndian.Uint32(prefix[16:20])))
				nominal := max(0, int32(binary.LittleEndian.Uint32(prefix[20:24])))
				minimum := max(0, int32(binary.LittleEndian.Uint32(prefix[24:28])))
				switch {
				case nominal == 0:
					vorbis = float64((int64(maximum) + int64(minimum)) / 2)
				case maximum > 0 && maximum < nominal:
					vorbis = float64(maximum)
				case minimum > nominal:
					vorbis = float64(minimum)
				default:
					vorbis = float64(nominal)
				}
			}
		} else if codec == "opus" && pageSerial == serial && audioStart < 0 {
			if len(prefix) >= 8 && string(prefix[:8]) == "OpusTags" {
				tagsStarted = true
			}
			if tagsStarted {
				for _, lace := range laces {
					if lace < 255 {
						audioStart = end
						break
					}
				}
			}
		}
		if codec != "" && pageSerial == serial && header[5]&4 != 0 {
			granule = int64(binary.LittleEndian.Uint64(header[6:14]))
		}
		offset = end
	}
	if codec == "vorbis" && granule >= 0 {
		return vorbis, nil
	}
	if codec == "opus" && audioStart >= 0 && granule >= int64(preSkip) {
		length := float64(granule-int64(preSkip)) / 48000
		if length == 0 {
			return 0, nil
		}
		return math.RoundToEven(float64(reader.size-audioStart) * 8 / length), nil
	}
	return 0, errPlaybackBitrateProbe
}

type playbackBitrateAtom struct {
	name      string
	data, end int64
}

func (reader *playbackBitrateReader) atoms(start, end int64) ([]playbackBitrateAtom, error) {
	var result []playbackBitrateAtom
	for start < end {
		header, err := reader.read(start, 8)
		if err != nil {
			return nil, err
		}
		size := int64(binary.BigEndian.Uint32(header[:4]))
		data := start + 8
		if size == 1 {
			extended, err := reader.read(data, 8)
			if err != nil {
				return nil, err
			}
			size = int64(binary.BigEndian.Uint64(extended))
			data += 8
		}
		if size == 0 {
			size = end - start
		}
		if size < data-start || size > end-start {
			return nil, errPlaybackBitrateProbe
		}
		result = append(result, playbackBitrateAtom{string(header[4:8]), data, start + size})
		start += size
	}
	return result, nil
}
func (reader *playbackBitrateReader) atom(parent playbackBitrateAtom, name string) (playbackBitrateAtom, error) {
	atoms, err := reader.atoms(parent.data, parent.end)
	if err != nil {
		return playbackBitrateAtom{}, err
	}
	for _, atom := range atoms {
		if atom.name == name {
			return atom, nil
		}
	}
	return playbackBitrateAtom{}, errPlaybackBitrateProbe
}
func playbackBitrateDescriptor(data []byte, tag byte) ([]byte, []byte, error) {
	if len(data) < 2 || data[0] != tag {
		return nil, nil, errPlaybackBitrateProbe
	}
	size, offset := 0, 1
	for i := 0; i < 4; i++ {
		if offset >= len(data) {
			return nil, nil, errPlaybackBitrateProbe
		}
		value := data[offset]
		offset++
		size = size<<7 | int(value&127)
		if value&128 == 0 {
			if size > len(data)-offset {
				return nil, nil, errPlaybackBitrateProbe
			}
			return data[offset : offset+size], data[offset+size:], nil
		}
	}
	return nil, nil, errPlaybackBitrateProbe
}
func playbackBitrateESDS(data []byte) (float64, error) {
	if len(data) < 4 || data[0] != 0 {
		return 0, errPlaybackBitrateProbe
	}
	es, _, err := playbackBitrateDescriptor(data[4:], 3)
	if err != nil || len(es) < 3 {
		return 0, errPlaybackBitrateProbe
	}
	offset := 3
	flags := es[2]
	if flags&128 != 0 {
		offset += 2
	}
	if flags&64 != 0 {
		if offset >= len(es) {
			return 0, errPlaybackBitrateProbe
		}
		offset += 1 + int(es[offset])
	}
	if flags&32 != 0 {
		offset += 2
	}
	if offset > len(es) {
		return 0, errPlaybackBitrateProbe
	}
	config, _, err := playbackBitrateDescriptor(es[offset:], 4)
	if err != nil || len(config) < 13 {
		return 0, errPlaybackBitrateProbe
	}
	return float64(binary.BigEndian.Uint32(config[9:13])), nil
}
func (reader *playbackBitrateReader) mp4() (float64, error) {
	moov, err := reader.atom(playbackBitrateAtom{data: 0, end: reader.size}, "moov")
	if err != nil {
		return 0, err
	}
	tracks, err := reader.atoms(moov.data, moov.end)
	if err != nil {
		return 0, err
	}
	for _, track := range tracks {
		if track.name != "trak" {
			continue
		}
		media, err := reader.atom(track, "mdia")
		if err != nil {
			continue
		}
		handler, err := reader.atom(media, "hdlr")
		if err != nil {
			continue
		}
		typeData, err := reader.read(handler.data, 12)
		if err != nil {
			return 0, err
		}
		if string(typeData[8:12]) != "soun" {
			continue
		}
		parent := media
		for _, name := range []string{"minf", "stbl", "stsd"} {
			parent, err = reader.atom(parent, name)
			if err != nil {
				return 0, err
			}
		}
		header, err := reader.read(parent.data, 8)
		if err != nil || header[0] != 0 {
			return 0, errPlaybackBitrateProbe
		}
		if binary.BigEndian.Uint32(header[4:8]) == 0 {
			return 0, nil
		}
		entries, err := reader.atoms(parent.data+8, parent.end)
		if err != nil || len(entries) == 0 {
			return 0, errPlaybackBitrateProbe
		}
		entry := entries[0]
		extra, err := reader.atoms(entry.data+28, entry.end)
		if err != nil || len(extra) == 0 {
			return 0, errPlaybackBitrateProbe
		}
		first := extra[0]
		data, err := reader.read(first.data, int(first.end-first.data))
		if err != nil {
			return 0, err
		}
		switch {
		case entry.name == "mp4a" && first.name == "esds":
			return playbackBitrateESDS(data)
		case entry.name == "alac" && first.name == "alac":
			if len(data) < 28 || data[0] != 0 || data[8] != 0 {
				return 0, errPlaybackBitrateProbe
			}
			return float64(binary.BigEndian.Uint32(data[20:24])), nil
		case entry.name == "ac-3" && first.name == "dac3":
			if len(data) < 3 {
				return 0, errPlaybackBitrateProbe
			}
			code := (uint32(data[0])<<16 | uint32(data[1])<<8 | uint32(data[2])) >> 5 & 31
			rates := []int{32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384, 448, 512, 576, 640}
			if int(code) < len(rates) {
				return float64(rates[code] * 1000), nil
			}
		}
		return 0, nil
	}
	return 0, errPlaybackBitrateProbe
}

const playbackBitrateTimeout = 5 * time.Second
