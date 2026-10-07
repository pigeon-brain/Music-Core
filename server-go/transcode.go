package main

// Independently implemented for Music Core's checked-FD and Python contracts.
// Behavioral review: Navidrome be10f89c117925fabf10394b8d2962a370108b97,
// core/stream/media_streamer.go, core/ffmpeg/ffmpeg.go and
// utils/cache/file_caches.go/file_haunter.go. No source code was copied.
// In contrast to its optional estimated length/trace stderr and request-bound
// producer, this service never estimates lengths/logs stderr and cancels only
// after the final shared reader leaves. Remote inputs use authenticated raw
// feeds or bounded temporary checked FDs; credentials never enter FFmpeg argv.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type transcodeConfig struct {
	Directory, Binary string
	CacheBytes        int64
	MaxJobs           int
}
type transcodeJob struct {
	key              string
	size             int64
	readers          int
	complete, failed bool
	changed, done    chan struct{}
	cancel           context.CancelFunc
	file             *os.File
}
type transcodeCached struct {
	size int64
	at   time.Time
}
type transcoder struct {
	config    transcodeConfig
	mu        sync.Mutex
	jobs      map[string]*transcodeJob
	cached    map[string]transcodeCached
	directory *os.File
	used      int64
	closed    bool
	started   int
	wg        sync.WaitGroup
	// A process factory permits local child-process failure/cancellation tests.
	// Production always uses exec.CommandContext with the validated FFmpeg argv.
	command func(context.Context, string, ...string) *exec.Cmd
	free    func(*os.File) (uint64, error)
}

func newTranscoder(config transcodeConfig) (*transcoder, error) {
	if config.Directory == "" {
		config.Directory = ".local/transcodes"
	}
	if config.Binary == "" {
		config.Binary = "ffmpeg"
	}
	if config.CacheBytes == 0 {
		config.CacheBytes = 512 << 20
	}
	if config.MaxJobs == 0 {
		config.MaxJobs = 2
	}
	if config.CacheBytes < 16<<20 || config.CacheBytes > 64<<30 || config.MaxJobs < 1 || config.MaxJobs > 8 {
		return nil, errors.New("invalid transcode limits")
	}
	return &transcoder{config: config, jobs: map[string]*transcodeJob{}, cached: map[string]transcodeCached{}, command: exec.CommandContext, free: transcodeFree}, nil
}

// Go quality decisions use whole float64 values for channels/rate. Convert those
// internal representations to Python's normal integer profile. json.Number
// retains explicit JSON floats (including 2.0) without losing their cache identity.
func transcodeValue(value any) any {
	switch v := value.(type) {
	case int:
		return int64(v)
	case float64:
		if v == math.Trunc(v) && v >= math.MinInt64 && v < math.MaxInt64 {
			return int64(v)
		}
		return json.Number(strconv.FormatFloat(v, 'g', -1, 64))
	case map[string]any:
		out := map[string]any{}
		for k, v := range v {
			out[k] = transcodeValue(v)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, v := range v {
			out[i] = transcodeValue(v)
		}
		return out
	default:
		return value
	}
}

func transcodeFloat(value float64) string {
	raw, _ := pythonCompactJSON(json.Number(strconv.FormatFloat(value, 'e', -1, 64)))
	return raw
}

func transcodeCacheKey(revision string, profile map[string]any, start float64) (string, error) {
	if math.IsNaN(start) || math.IsInf(start, 0) {
		return "", os.ErrInvalid
	}
	raw, err := pythonCompactJSON(map[string]any{"revision": revision, "profile": transcodeValue(profile), "start": json.Number(transcodeFloat(start)), "encoder": "music-core-1"})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(digest[:]), nil
}

func transcodeArgument(value any) (string, error) {
	raw, err := pythonCompactJSON(transcodeValue(value))
	if err != nil {
		return "", err
	}
	return raw, nil
}

func transcodeValidate(profile map[string]any, start float64) error {
	bad := &coreHTTPError{422, "음원 변환 설정이 올바르지 않습니다."}
	if math.IsNaN(start) || math.IsInf(start, 0) || start < 0 {
		return bad
	}
	integer := func(key string, lo, hi float64) (float64, bool) {
		n, ok := playbackNumber(profile[key])
		return n, ok && n == math.Trunc(n) && n >= lo && n <= hi
	}
	if _, ok := integer("sample_rate", 8000, 768000); !ok {
		return bad
	}
	switch profile["codec"] {
	case "mp3":
		rate, _ := integer("sample_rate", 8000, 48000)
		allowedRate := false
		for _, r := range []int{8000, 11025, 12000, 16000, 22050, 24000, 32000, 44100, 48000} {
			allowedRate = allowedRate || rate == float64(r)
		}
		kbps, ok := integer("kbps", 64, 320)
		allowedBitrate := false
		for _, b := range []int{64, 96, 128, 160, 192, 256, 320} {
			allowedBitrate = allowedBitrate || kbps == float64(b)
		}
		if !allowedRate || !ok || !allowedBitrate || rate < 32000 && kbps > 160 {
			return bad
		}
		if _, ok := integer("channels", 1, 2); !ok {
			return bad
		}
	case "flac":
		depth, ok := integer("bit_depth", 16, 24)
		if !ok || depth != 16 && depth != 24 {
			return bad
		}
	default:
		return bad
	}
	return nil
}

func transcodeCommand(binary, source string, profile map[string]any, start float64) ([]string, error) {
	return transcodeCommandInput(binary, source, "", profile, start, false)
}

func transcodeRemoteCommand(binary, source, codec string, profile map[string]any, start float64, piped bool) ([]string, error) {
	format, err := (&remoteMedia{codec: codec}).demuxer()
	if err != nil {
		return nil, err
	}
	return transcodeCommandInput(binary, source, format, profile, start, piped)
}

func transcodeCommandInput(binary, source, format string, profile map[string]any, start float64, piped bool) ([]string, error) {
	if err := transcodeValidate(profile, start); err != nil {
		return nil, err
	}
	argument := func(key string) string { s, _ := transcodeArgument(profile[key]); return s }
	args := []string{binary, "-nostdin", "-hide_banner", "-loglevel", "error", "-threads", "1", "-protocol_whitelist", "file,pipe"}
	if source == "fd:" && !piped {
		args[len(args)-1] = "fd,pipe"
	}
	if piped {
		// Unseekable input decodes/discards up to the signed output offset.
		args = append(args, "-f", format, "-i", "pipe:0", "-ss", transcodeFloat(start))
	} else {
		args = append(args, "-ss", transcodeFloat(start))
		if format != "" {
			args = append(args, "-f", format)
		}
		if source == "fd:" {
			args = append(args, "-fd", "0")
		}
		args = append(args, "-i", source)
	}
	args = append(args, "-map", "0:a:0", "-vn", "-sn", "-dn", "-map_metadata", "-1", "-threads", "1")
	if profile["codec"] == "mp3" {
		args = append(args, "-c:a", "libmp3lame", "-b:a", argument("kbps")+"k", "-ar", argument("sample_rate"), "-ac", argument("channels"), "-write_xing", "0", "-id3v2_version", "0", "-f", "mp3")
	} else {
		depth, _ := playbackNumber(profile["bit_depth"])
		sample := "s16"
		if depth == 24 {
			sample = "s32"
		}
		args = append(args, "-c:a", "flac", "-compression_level", "3", "-ar", argument("sample_rate"), "-sample_fmt", sample, "-bits_per_raw_sample", argument("bit_depth"), "-f", "flac")
	}
	return append(args, "pipe:1"), nil
}

var transcodeFilename = regexp.MustCompile(`^([a-f0-9]{64})\.(audio|ready|source)$`)

func transcodeCacheFailure() error {
	return &coreHTTPError{503, "서버의 음원 변환 캐시를 사용할 수 없습니다."}
}
func transcodeEncoderFailure() error {
	return &coreHTTPError{502, "음원 변환에 실패했습니다. 원본 형식과 서버 설정을 확인하세요."}
}
func (t *transcoder) notify(j *transcodeJob) { close(j.changed); j.changed = make(chan struct{}) }

func (t *transcoder) validCache(key string) (*os.File, int64, error) {
	f, err := transcodeOpen(t.directory, key+".audio", os.O_RDONLY)
	if err != nil {
		return nil, 0, err
	}
	marker, err := transcodeOpen(t.directory, key+".ready", os.O_RDONLY)
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	raw, err := io.ReadAll(io.LimitReader(marker, 128))
	marker.Close()
	info, statErr := f.Stat()
	if err != nil || statErr != nil || info.Size() <= 0 || string(raw) != strconv.FormatInt(info.Size(), 10) {
		f.Close()
		return nil, 0, os.ErrInvalid
	}
	return f, info.Size(), nil
}

// Called with mu held. Only our exact key filenames are removed. Symlinks and
// nonregular/hardlinked cache entries are rejected, never opened/truncated.
func (t *transcoder) scan() error {
	entries, err := transcodeEntries(t.directory)
	if err != nil {
		return err
	}
	t.cached = map[string]transcodeCached{}
	t.used = 0
	for _, j := range t.jobs {
		t.used += j.size
	}
	for _, entry := range entries {
		parts := transcodeFilename.FindStringSubmatch(entry.Name())
		if parts == nil || t.jobs[parts[1]] != nil {
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		if parts[2] == "source" {
			candidate, err := transcodeOpen(t.directory, entry.Name(), os.O_RDONLY)
			if err != nil {
				continue
			} // Preserve hostile special files and hard links.
			candidate.Close()
			if err := transcodeUnlink(t.directory, entry.Name()); err != nil {
				return err
			}
			continue
		}
		if parts[2] != "audio" {
			continue
		}
		f, size, err := t.validCache(parts[1])
		if err != nil {
			// Preserve hostile special files; they cannot be adopted or replaced.
			candidate, openErr := transcodeOpen(t.directory, entry.Name(), os.O_RDONLY)
			if openErr != nil {
				continue
			}
			candidate.Close()
			if err := transcodeUnlink(t.directory, entry.Name()); err != nil {
				return err
			}
			continue
		}
		info, err := f.Stat()
		f.Close()
		if err != nil {
			return err
		}
		t.cached[parts[1]] = transcodeCached{size, info.ModTime()}
		t.used += size
	}
	return t.trim(0)
}

func (t *transcoder) trim(reserve int64) error {
	if t.used+reserve <= t.config.CacheBytes {
		return nil
	}
	keys := make([]string, 0, len(t.cached))
	for key := range t.cached {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return t.cached[keys[i]].at.Before(t.cached[keys[j]].at) })
	for _, key := range keys {
		if t.used+reserve <= t.config.CacheBytes {
			break
		}
		if err := transcodeUnlink(t.directory, key+".ready"); err != nil {
			return err
		}
		if err := transcodeUnlink(t.directory, key+".audio"); err != nil {
			return err
		}
		t.used -= t.cached[key].size
		delete(t.cached, key)
	}
	if t.used+reserve > t.config.CacheBytes {
		return os.ErrInvalid
	}
	return nil
}

type transcodeInput struct {
	file   *os.File
	remote *remoteMedia
}

func (t *transcoder) acquire(source *os.File, revision string, profile map[string]any, start float64) (*transcodeJob, error) {
	return t.acquireInput(transcodeInput{file: source}, revision, profile, start)
}

func (t *transcoder) acquireRemote(source *remoteMedia, revision string, profile map[string]any, start float64) (*transcodeJob, error) {
	return t.acquireInput(transcodeInput{remote: source}, revision, profile, start)
}

func (t *transcoder) acquireInput(input transcodeInput, revision string, profile map[string]any, start float64) (*transcodeJob, error) {
	if !transcodeSupported {
		return nil, &coreHTTPError{503, "이 플랫폼에서는 기본 음원 변환 서비스를 사용할 수 없습니다."}
	}
	if err := transcodeValidate(profile, start); err != nil {
		return nil, err
	}
	key, err := transcodeCacheKey(revision, profile, start)
	if err != nil {
		return nil, &coreHTTPError{422, "음원 변환 설정이 올바르지 않습니다."}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, &coreHTTPError{503, "음원 변환 서비스가 종료 중입니다."}
	}
	if j := t.jobs[key]; j != nil {
		j.readers++
		return j, nil
	}
	if t.directory == nil {
		t.directory, err = transcodeDirectory(t.config.Directory)
		if err != nil {
			return nil, transcodeCacheFailure()
		}
	}
	if err := t.scan(); err != nil {
		return nil, transcodeCacheFailure()
	}
	if f, size, cacheErr := t.validCache(key); cacheErr == nil {
		j := &transcodeJob{key: key, size: size, readers: 1, complete: true, changed: make(chan struct{}), done: make(chan struct{}), file: f}
		close(j.done)
		delete(t.cached, key)
		t.jobs[key] = j
		now := time.Now()
		_ = transcodeTouch(f, now)
		return j, nil
	}
	active := 0
	for _, j := range t.jobs {
		if !j.complete && !j.failed {
			active++
		}
	}
	if active >= t.config.MaxJobs {
		return nil, &coreHTTPError{429, "서버가 다른 음원을 변환 중입니다. 잠시 후 다시 재생하세요."}
	}
	binary, err := exec.LookPath(t.config.Binary)
	if err != nil {
		return nil, &coreHTTPError{503, "FFmpeg를 사용할 수 없습니다. 서버의 음원 변환 설정을 확인하세요."}
	}
	free, err := t.free(t.directory)
	if err != nil {
		return nil, transcodeCacheFailure()
	}
	if free < 128<<20 {
		return nil, &coreHTTPError{507, "서버의 음원 변환 공간이 부족합니다."}
	}
	// Open existing names without following links before unlinking a partial.
	for _, suffix := range []string{".audio", ".ready"} {
		f, openErr := transcodeOpen(t.directory, key+suffix, os.O_RDONLY)
		if openErr != nil && !errors.Is(openErr, os.ErrNotExist) {
			return nil, transcodeCacheFailure()
		}
		if f != nil {
			f.Close()
		}
		if err := transcodeUnlink(t.directory, key+suffix); err != nil {
			return nil, transcodeCacheFailure()
		}
	}
	if input.file == nil && input.remote == nil {
		return nil, transcodeEncoderFailure()
	}
	var before os.FileInfo
	if input.file != nil {
		input.file, err = transcodeSource(input.file)
		if err != nil {
			return nil, transcodeEncoderFailure()
		}
		before, err = input.file.Stat()
		if err != nil || !before.Mode().IsRegular() {
			input.file.Close()
			return nil, transcodeEncoderFailure()
		}
	}
	output, err := transcodeOpen(t.directory, key+".audio", os.O_CREATE|os.O_EXCL|os.O_RDWR)
	if err != nil {
		if input.file != nil {
			input.file.Close()
		}
		return nil, transcodeCacheFailure()
	}
	ctx, cancel := context.WithCancel(context.Background())
	j := &transcodeJob{key: key, readers: 1, changed: make(chan struct{}), done: make(chan struct{}), cancel: cancel, file: output}
	t.jobs[key] = j
	args, err := transcodeCommand(binary, transcodeInputSource, profile, start)
	if input.remote != nil {
		copy := *input.remote
		input.remote = &copy
		piped := copy.codec != "M4A" && copy.codec != "MP4" && copy.codec != "APE"
		args, err = transcodeRemoteCommand(binary, transcodeInputSource, copy.codec, profile, start, piped)
		if err != nil {
			err = transcodeEncoderFailure()
		} // Python producer rejects unsupported input before encoding.
	}
	if err != nil {
		cancel()
		if input.file != nil {
			input.file.Close()
		}
		output.Close()
		delete(t.jobs, key)
		transcodeUnlink(t.directory, key+".audio")
		return nil, err
	}
	t.wg.Add(1)
	go t.produce(ctx, j, input, before, args)
	return j, nil
}

func (t *transcoder) produce(ctx context.Context, j *transcodeJob, input transcodeInput, before os.FileInfo, args []string) {
	success := false
	spooled := false
	defer func() {
		if input.file != nil {
			input.file.Close()
		}
		if spooled {
			_ = transcodeUnlink(t.directory, j.key+".source")
		}
		j.cancel()
		t.mu.Lock()
		j.complete = success
		j.failed = !success
		t.notify(j)
		close(j.done)
		t.mu.Unlock()
		t.wg.Done()
	}()
	if input.remote != nil && (input.remote.codec == "M4A" || input.remote.codec == "MP4" || input.remote.codec == "APE") {
		spoolCtx, stop := context.WithTimeout(ctx, 180*time.Second)
		file, err := input.remote.materialize(spoolCtx, t.directory, j.key+".source", min(t.config.CacheBytes, 1<<30), t.free)
		stop()
		if err != nil {
			return
		}
		input.file, input.remote, spooled = file, nil, true
		// Windows reopens the writable spool as an independent read-only handle.
		// Linux pins a duplicate; FFmpeg opens /proc/self/fd/3 read-only.
		checked, err := transcodeSource(file)
		if err != nil {
			return
		}
		file.Close()
		input.file = checked
		before, err = checked.Stat()
		if err != nil || !before.Mode().IsRegular() {
			return
		}
	}
	ctx, stop := context.WithTimeout(ctx, 600*time.Second)
	defer stop()
	cmd := t.command(ctx, args[0], args[1:]...)
	transcodeProcess(cmd, input.file)
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	defer stdout.Close()
	var stdin io.WriteCloser
	if input.remote != nil {
		stdin, err = cmd.StdinPipe()
		if err != nil {
			return
		}
	}
	if err := cmd.Start(); err != nil {
		if stdin != nil {
			stdin.Close()
		}
		return
	}
	t.mu.Lock()
	t.started++
	t.mu.Unlock()
	waited := false
	var feeder chan error
	if input.remote != nil {
		done := make(chan error, 1)
		feeder = done
		go func() {
			err := input.remote.feed(ctx, stdin)
			if err != nil {
				stop()
			}
			done <- err
		}()
	}
	defer func() {
		stop()
		if stdin != nil {
			stdin.Close()
		}
		if !waited {
			_ = cmd.Wait()
		}
		if feeder != nil {
			<-feeder
		}
	}()
	buffer := make([]byte, 64<<10)
	for {
		n, readErr := stdout.Read(buffer)
		if n > 0 {
			t.mu.Lock()
			free, freeErr := t.free(t.directory)
			if freeErr != nil || free < 64<<20 || j.size+int64(n) > min(t.config.CacheBytes, 512<<20) || t.trim(int64(n)) != nil {
				t.mu.Unlock()
				return
			}
			written, writeErr := j.file.Write(buffer[:n])
			if writeErr != nil || written != n {
				t.mu.Unlock()
				return
			}
			j.size += int64(n)
			t.used += int64(n)
			t.notify(j)
			t.mu.Unlock()
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return
		}
	}
	err = cmd.Wait()
	waited = true
	if err != nil || ctx.Err() != nil {
		return
	}
	if feeder != nil {
		feedErr := <-feeder
		feeder = nil
		if feedErr != nil {
			return
		}
	} else {
		after, err := input.file.Stat()
		if err != nil || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
			return
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if j.size <= 0 || ctx.Err() != nil {
		return
	}
	if err := j.file.Sync(); err != nil {
		return
	}
	// Validate that the visible cache entry is still the producer's inode.
	visible, err := transcodeOpen(t.directory, j.key+".audio", os.O_RDONLY)
	if err != nil {
		return
	}
	a, ae := visible.Stat()
	visible.Close()
	b, be := j.file.Stat()
	if ae != nil || be != nil || !os.SameFile(a, b) || a.Size() != j.size {
		return
	}
	marker, err := transcodeOpen(t.directory, j.key+".ready", os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err != nil {
		return
	}
	_, writeErr := io.WriteString(marker, strconv.FormatInt(j.size, 10))
	syncErr := marker.Sync()
	closeErr := marker.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		_ = transcodeUnlink(t.directory, j.key+".ready")
		return
	}
	success = true
}

func (t *transcoder) release(j *transcodeJob) {
	t.mu.Lock()
	j.readers--
	if j.readers > 0 {
		t.mu.Unlock()
		return
	}
	// Keep the zero-reader job in the map until cancellation settles. A new
	// reader may attach during the wait; it sees the same failure, never a second
	// producer writing the same filename.
	if !j.complete && !j.failed {
		j.cancel()
	}
	t.mu.Unlock()
	<-j.done
	t.mu.Lock()
	defer t.mu.Unlock()
	if j.readers > 0 {
		return
	}
	delete(t.jobs, j.key)
	j.file.Close()
	if !j.complete {
		_ = transcodeUnlink(t.directory, j.key+".ready")
		_ = transcodeUnlink(t.directory, j.key+".audio")
	}
	_ = t.scan()
	if t.closed && len(t.jobs) == 0 && t.directory != nil {
		_ = t.directory.Close()
		t.directory = nil
	}
}

func (t *transcoder) close() error {
	t.mu.Lock()
	t.closed = true
	for _, j := range t.jobs {
		if j.cancel != nil && !j.complete && !j.failed {
			j.cancel()
		}
	}
	t.mu.Unlock()
	t.wg.Wait()
	t.mu.Lock()
	defer t.mu.Unlock()
	// Reader release owns live descriptors. close blocks producers; HTTP server
	// shutdown must drain handlers before its final close call.
	if len(t.jobs) == 0 && t.directory != nil {
		err := t.directory.Close()
		t.directory = nil
		return err
	}
	return nil
}

func (t *transcoder) serve(w http.ResponseWriter, r *http.Request, source *os.File, revision string, profile map[string]any, start float64) error {
	return t.serveInput(w, r, transcodeInput{file: source}, revision, profile, start)
}

func (t *transcoder) serveRemote(w http.ResponseWriter, r *http.Request, source *remoteMedia, revision string, profile map[string]any, start float64) error {
	return t.serveInput(w, r, transcodeInput{remote: source}, revision, profile, start)
}

func (t *transcoder) serveInput(w http.ResponseWriter, r *http.Request, input transcodeInput, revision string, profile map[string]any, start float64) error {
	j, err := t.acquireInput(input, revision, profile, start)
	if err != nil {
		var e *coreHTTPError
		if errors.As(err, &e) && e.Status == 429 {
			w.Header().Set("Retry-After", "2")
		}
		return err
	}
	defer t.release(j)
	for {
		t.mu.Lock()
		size, complete, failed, changed := j.size, j.complete, j.failed, j.changed
		t.mu.Unlock()
		if r.Context().Err() != nil {
			return nil
		}
		if failed {
			return transcodeEncoderFailure()
		}
		if size > 0 || complete {
			break
		}
		select {
		case <-r.Context().Done():
			return nil
		case <-changed:
		}
	}
	file, err := transcodeOpen(t.directory, j.key+".audio", os.O_RDONLY)
	if err != nil {
		return transcodeEncoderFailure()
	}
	defer file.Close()
	a, ae := file.Stat()
	b, be := j.file.Stat()
	if ae != nil || be != nil || !os.SameFile(a, b) {
		return transcodeEncoderFailure()
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	contentType := "audio/flac"
	if profile["codec"] == "mp3" {
		contentType = "audio/mpeg"
	}
	w.Header().Set("Content-Type", contentType)
	t.mu.Lock()
	complete := j.complete
	t.mu.Unlock()
	if complete {
		transcodeCompleted(w, r, file)
		return nil
	}
	w.Header().Set("Accept-Ranges", "none")
	w.Header().Del("Content-Length")
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(200)
		return nil
	}
	w.WriteHeader(200)
	_ = http.NewResponseController(w).Flush() // prevent net/http inventing a length for small streams
	buffer := make([]byte, 64<<10)
	offset := int64(0)
	for {
		t.mu.Lock()
		size, complete, failed, changed := j.size, j.complete, j.failed, j.changed
		t.mu.Unlock()
		if r.Context().Err() != nil {
			return nil
		}
		if failed {
			panic(http.ErrAbortHandler)
		}
		if offset < size {
			n, readErr := file.ReadAt(buffer[:min(int64(len(buffer)), size-offset)], offset)
			if n > 0 {
				if _, err := w.Write(buffer[:n]); err != nil {
					return nil
				}
				offset += int64(n)
				if err := http.NewResponseController(w).Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
					return nil
				}
			}
			if readErr != nil && readErr != io.EOF || n == 0 {
				panic(http.ErrAbortHandler)
			}
			continue
		}
		if complete {
			return nil
		}
		select {
		case <-r.Context().Done():
			return nil
		case <-changed:
		}
	}
}

func transcodeCompleted(w http.ResponseWriter, r *http.Request, file *os.File) {
	info, err := file.Stat()
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	w.Header().Set("ETag", originalETag(info))
	last := info.ModTime().UTC().Format(http.TimeFormat)
	w.Header().Set("Last-Modified", last)
	request := r.Clone(r.Context())
	request.Header = r.Header.Clone()
	for _, h := range []string{"If-Match", "If-None-Match", "If-Modified-Since", "If-Unmodified-Since"} {
		request.Header.Del(h)
	}
	ifRange, hasIfRange := request.Header["If-Range"]
	request.Header.Del("If-Range")
	rangeValue, hasRange := request.Header["Range"]
	if hasRange && (!hasIfRange || len(ifRange) > 0 && (ifRange[0] == last || ifRange[0] == w.Header().Get("ETag"))) {
		normalized, status, message := originalRanges(strings.Join(rangeValue, ","), info.Size())
		if status != 0 {
			for _, h := range []string{"Cache-Control", "Referrer-Policy", "X-Content-Type-Options", "ETag", "Last-Modified"} {
				w.Header().Del(h)
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Content-Length", strconv.Itoa(len(message)))
			if status == 416 {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", info.Size()))
			}
			w.WriteHeader(status)
			if r.Method != http.MethodHead {
				_, _ = io.WriteString(w, message)
			}
			return
		}
		if normalized == "" {
			request.Header.Del("Range")
		} else {
			request.Header.Set("Range", normalized)
		}
	} else {
		request.Header.Del("Range")
	}
	http.ServeContent(w, request, "", time.Time{}, file)
}
