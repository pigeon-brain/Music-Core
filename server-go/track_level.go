package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	trackLevelTimeout    = 20 * time.Second
	trackLevelMaxBytes   = 1 << 30
	trackLevelMaxJobs    = 2
	trackLevelCacheSize  = 256
	trackLevelTargetLUFS = -18
)

var (
	trackLevelBusy         = &coreHTTPError{503, "음량 분석이 사용 중입니다. 잠시 후 다시 시도하세요."}
	trackLevelUnavailable  = &coreHTTPError{503, "곡의 음량을 분석할 수 없습니다."}
	trackLevelUnmeasurable = &coreHTTPError{422, "이 곡의 음량을 측정할 수 없습니다."}
	trackLevelChanged      = &coreHTTPError{409, "음원 연결 또는 원본이 변경됐습니다. 다시 스캔하세요."}
	trackLevelTimedOut     = &coreHTTPError{504, "곡 음량 분석 시간이 초과됐습니다."}
)

type trackLevelMeasurement struct {
	multiplier float64
	file       os.FileInfo
}

type trackLevelFlight struct {
	done       chan struct{}
	multiplier float64
	err        error
}

type trackLevelRuntime struct {
	mu      sync.Mutex
	cached  map[mediaAsset]trackLevelMeasurement
	flights map[mediaAsset]*trackLevelFlight
}

func (s *server) readTrackLevelAsset(parent context.Context, authorization, id string) (mediaAsset, error) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return mediaAsset{}, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, authorization)
	if err != nil {
		return mediaAsset{}, err
	}
	asset, err := readMediaAsset(ctx, tx, id)
	if err != nil {
		var failure *mediaFailure
		if errors.As(err, &failure) {
			err = &coreHTTPError{failure.status, failure.message}
		}
		return mediaAsset{}, err
	}
	if !hasLibrary(actor.Libraries, asset.Library) {
		return mediaAsset{}, &coreHTTPError{404, "곡을 찾을 수 없습니다."}
	}
	if err := validateTrackLevelAsset(asset); err != nil {
		return mediaAsset{}, err
	}
	return asset, tx.Commit(ctx)
}

func validateTrackLevelAsset(asset mediaAsset) error {
	if asset.Remote || !transcodeSupported {
		return trackLevelUnmeasurable
	}
	if asset.Status != "available" || asset.LibraryStatus == "unavailable" || asset.LibraryStatus == "not_scanned" || asset.Revision == "" {
		return trackLevelChanged
	}
	size, err := strconv.ParseInt(asset.Size, 10, 64)
	if err != nil || size <= 0 {
		return trackLevelUnmeasurable
	}
	if size > trackLevelMaxBytes {
		return &coreHTTPError{413, "음량 분석 파일 크기 한도를 초과했습니다."}
	}
	return nil
}

func (s *server) trackLevelBinary() string {
	if s.playback != nil && s.playback.transcode != nil {
		return s.playback.transcode.config.Binary
	}
	return "ffmpeg"
}

func (r *trackLevelRuntime) start(asset mediaAsset, binary string) *trackLevelFlight {
	if r.flights == nil {
		r.flights = make(map[mediaAsset]*trackLevelFlight)
	}
	flight := &trackLevelFlight{done: make(chan struct{})}
	r.flights[asset] = flight
	go r.run(asset, binary, r.cached[asset], flight)
	return flight
}

// Preparation shares the real measurement and leaves a worker available for playback.
func (r *trackLevelRuntime) warm(asset mediaAsset, binary string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, cached := r.cached[asset]; cached || r.flights[asset] != nil {
		return true
	}
	if len(r.flights) >= trackLevelMaxJobs-1 {
		return false
	}
	r.start(asset, binary)
	return true
}

func (r *trackLevelRuntime) get(ctx context.Context, asset mediaAsset, binary string) (float64, error) {
	r.mu.Lock()
	flight := r.flights[asset]
	if flight == nil {
		if len(r.flights) >= trackLevelMaxJobs {
			r.mu.Unlock()
			return 0, trackLevelBusy
		}
		flight = r.start(asset, binary)
	}
	r.mu.Unlock()
	select {
	case <-ctx.Done():
		return 0, trackLevelTimedOut
	case <-flight.done:
		return flight.multiplier, flight.err
	}
}

func (r *trackLevelRuntime) run(asset mediaAsset, binary string, cached trackLevelMeasurement, flight *trackLevelFlight) {
	// A kernel filesystem wait may outlive the caller's deadline. The flight
	// retains its slot until the actual read stops, including original reopen.
	ctx, cancel := context.WithTimeout(context.Background(), trackLevelTimeout)
	defer cancel()
	measurement, err := measureTrackLevel(ctx, asset, binary, cached)
	r.mu.Lock()
	defer r.mu.Unlock()
	if ctx.Err() != nil {
		err = trackLevelTimedOut
	}
	if err == nil {
		if r.cached == nil {
			r.cached = make(map[mediaAsset]trackLevelMeasurement)
		}
		if _, exists := r.cached[asset]; !exists && len(r.cached) >= trackLevelCacheSize {
			for key := range r.cached {
				delete(r.cached, key)
				break
			}
		}
		r.cached[asset] = measurement
	} else {
		delete(r.cached, asset)
	}
	flight.multiplier, flight.err = measurement.multiplier, err
	delete(r.flights, asset)
	close(flight.done)
}

func trackLevelFile(asset mediaAsset) (*os.File, os.FileInfo, error) {
	file, err := openOriginal(asset.Root, asset.Identity, asset.Relative, asset.Size, asset.Mtime)
	if err != nil {
		if errors.Is(err, errOriginalUnsupported) {
			return nil, nil, trackLevelUnmeasurable
		}
		if errors.Is(err, errOriginalChanged) || errors.Is(err, errOriginalUnavailable) {
			return nil, nil, trackLevelChanged
		}
		return nil, nil, trackLevelUnavailable
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, nil, trackLevelChanged
	}
	return file, info, nil
}

func sameTrackLevelFile(before, after os.FileInfo) bool {
	return os.SameFile(before, after) && before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())
}

func measureTrackLevel(ctx context.Context, asset mediaAsset, binary string, cached trackLevelMeasurement) (trackLevelMeasurement, error) {
	file, before, err := trackLevelFile(asset)
	if err != nil {
		return trackLevelMeasurement{}, err
	}
	defer file.Close()
	if err := ctx.Err(); err != nil {
		return trackLevelMeasurement{}, err
	}
	if cached.file != nil && sameTrackLevelFile(cached.file, before) {
		return cached, nil
	}
	multiplier, err := probeTrackLevel(ctx, binary, file)
	if err != nil {
		return trackLevelMeasurement{}, err
	}
	fresh, after, err := trackLevelFile(asset)
	if err != nil {
		return trackLevelMeasurement{}, err
	}
	fresh.Close()
	if !sameTrackLevelFile(before, after) {
		return trackLevelMeasurement{}, trackLevelChanged
	}
	return trackLevelMeasurement{multiplier, after}, nil
}

type trackLevelLog struct{ bytes.Buffer }

func (output *trackLevelLog) Write(data []byte) (int, error) {
	if output.Len()+len(data) > 64<<10 {
		return 0, trackLevelUnmeasurable
	}
	return output.Buffer.Write(data)
}

var integratedTrackLevel = regexp.MustCompile(`(?m)^\[Parsed_ebur128_[0-9]+ @ 0x[0-9a-fA-F]+\] Summary:\r?\n\r?\n[[:blank:]]*Integrated loudness:\r?\n[[:blank:]]*I:[[:blank:]]+(-?[0-9]+(?:\.[0-9]+)?)[[:blank:]]+LUFS[[:blank:]]*\r?$`)

func trackLevelMultiplier(log []byte) (float64, error) {
	summaries := integratedTrackLevel.FindAllSubmatch(log, 2)
	if len(summaries) != 1 {
		return 0, trackLevelUnmeasurable
	}
	lufs, err := strconv.ParseFloat(string(summaries[0][1]), 64)
	if err != nil || math.IsNaN(lufs) || math.IsInf(lufs, 0) || lufs <= -70 || lufs > 20 {
		return 0, trackLevelUnmeasurable
	}
	return math.Min(1, math.Pow(10, (trackLevelTargetLUFS-lufs)/20)), nil
}

func probeTrackLevel(ctx context.Context, executable string, file *os.File) (float64, error) {
	value, log, err := runTrackLevel(ctx, executable, file, nil)
	if err == nil || ctx.Err() != nil || !regexp.MustCompile(`(?m)overread: 1[ \t]*\r?$`).Match(log) {
		return value, err
	}
	coverage, ok := trackLevelFLACCoverage(file)
	if !ok {
		return 0, err
	}
	if _, seekErr := file.Seek(0, io.SeekStart); seekErr != nil {
		return 0, trackLevelUnmeasurable
	}
	value, _, err = runTrackLevel(ctx, executable, file, &coverage)
	if err != nil {
		return 0, err
	}
	if !coverage.complete() {
		return 0, trackLevelUnmeasurable
	}
	return value, nil
}

// Recovery compares decoded mono PCM samples to the native FLAC STREAMINFO.
// Both 50ms and 0.05% loss ceilings must hold. No partial loudness on larger loss.
type trackLevelCoverage struct {
	expected, decoded uint64
	rate              uint32
}

func trackLevelFLACCoverage(file *os.File) (trackLevelCoverage, bool) {
	var h [42]byte
	if _, err := file.ReadAt(h[:], 0); err != nil || string(h[:4]) != "fLaC" || h[4]&127 != 0 || h[5] != 0 || h[6] != 0 || h[7] != 34 {
		return trackLevelCoverage{}, false
	}
	packed := binary.BigEndian.Uint64(h[18:26])
	rate := uint32(packed >> 44)
	samples := packed & ((1 << 36) - 1)
	if rate < 8000 || rate > 384000 || samples == 0 {
		return trackLevelCoverage{}, false
	}
	return trackLevelCoverage{expected: samples, rate: rate}, true
}
func (c *trackLevelCoverage) Write(data []byte) (int, error) {
	c.decoded += uint64(len(data))
	if c.decoded > c.expected*2 {
		return 0, trackLevelUnmeasurable
	}
	return len(data), nil
}
func (c *trackLevelCoverage) complete() bool {
	if c.expected == 0 || c.rate == 0 || c.decoded%2 != 0 || c.decoded/2 > c.expected {
		return false
	}
	missing := c.expected - c.decoded/2
	return missing*2000 <= c.expected && missing*1000 <= uint64(c.rate)*50
}
func runTrackLevel(ctx context.Context, binary string, file *os.File, coverage *trackLevelCoverage) (float64, []byte, error) {
	args := []string{"-nostdin", "-hide_banner", "-nostats", "-loglevel", "info",
		"-xerror", "-err_detect", "explode", "-max_alloc", "33554432", "-threads", "1", "-filter_threads", "1",
		"-protocol_whitelist", "file,fd,pipe", "-format_whitelist", "mp3,flac,wav,ogg,mov,aac,aiff,matroska,ape,asf,dsf,tta,wv,mpegts",
		"-probesize", "1048576", "-analyzeduration", "2000000", "-i", transcodeInputSource,
		"-map", "0:a:0", "-vn", "-sn", "-dn", "-af", "ebur128=framelog=verbose", "-f", "null", "-"}
	if coverage != nil {
		filtered := make([]string, 0, len(args))
		for i := 0; i < len(args); i++ {
			if args[i] == "-xerror" {
				continue
			}
			if args[i] == "-err_detect" {
				i++
				continue
			}
			filtered = append(filtered, args[i])
		}
		args = append(filtered[:len(filtered)-3], "-ar", strconv.FormatUint(uint64(coverage.rate), 10), "-ac", "1", "-c:a", "pcm_s16le", "-f", "s16le", "-")
	}
	command := exec.CommandContext(ctx, binary, args...)
	transcodeProcess(command, file)
	command.WaitDelay = time.Second
	var output trackLevelLog
	command.Stderr = &output
	command.Stdout = io.Discard
	if coverage != nil {
		command.Stdout = coverage
	}
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return 0, output.Bytes(), trackLevelTimedOut
		}
		var startErr *exec.Error
		if errors.As(err, &startErr) || errors.Is(err, os.ErrNotExist) {
			return 0, output.Bytes(), trackLevelUnavailable
		}
		return 0, output.Bytes(), trackLevelUnmeasurable
	}
	value, err := trackLevelMultiplier(output.Bytes())
	return value, output.Bytes(), err
}

func (s *server) serveTrackLevel(w http.ResponseWriter, r *http.Request) bool {
	if s.upstream != nil || r.Method != http.MethodGet {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if len(parts) != 4 || parts[0] != "api" || parts[1] != "assets" || parts[2] == "" || parts[3] != "track-level" {
		return false
	}
	auth, id := r.Header.Get("Authorization"), parts[2]
	asset, err := s.readTrackLevelAsset(r.Context(), auth, id)
	if err != nil {
		writeCoreFailure(w, r, err, trackLevelUnavailable.Message)
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), trackLevelTimeout)
	defer cancel()
	multiplier, err := s.trackLevels.get(ctx, asset, s.trackLevelBinary())
	if err == nil {
		var current mediaAsset
		current, err = s.readTrackLevelAsset(r.Context(), auth, id)
		if err == nil && current != asset {
			err = trackLevelChanged
		}
	}
	if err != nil {
		writeCoreFailure(w, r, err, trackLevelUnavailable.Message)
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(struct {
		Multiplier float64 `json:"multiplier"`
	}{multiplier})
	return true
}
