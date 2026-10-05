package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

//go:embed transcode_remote_fixture.json
var transcodeRemoteFixtureJSON []byte

func TestTranscodeRemoteActualPythonCommand(t *testing.T) {
	var fixture struct {
		Cases []struct {
			Codec    string         `json:"codec"`
			Piped    bool           `json:"piped"`
			Source   string         `json:"source"`
			Profile  map[string]any `json:"profile"`
			Start    float64        `json:"start"`
			Expected []string       `json:"expected"`
			Error    *struct {
				Status  int    `json:"status"`
				Message string `json:"message"`
			} `json:"error"`
		} `json:"cases"`
	}
	decoder := json.NewDecoder(bytes.NewReader(transcodeRemoteFixtureJSON))
	decoder.UseNumber()
	if decoder.Decode(&fixture) != nil {
		t.Fatal("synthetic remote transcode fixture decode")
	}
	for i, test := range fixture.Cases {
		command, err := transcodeRemoteCommand("synthetic-ffmpeg", test.Source, test.Codec, test.Profile, test.Start, test.Piped)
		if test.Error != nil {
			var failure *coreHTTPError
			if errors.As(err, &failure) {
				if failure.Status != test.Error.Status || failure.Message != test.Error.Message {
					t.Fatal("unsupported remote demuxer contract differs")
				}
			} else {
				remoteMediaAssertFailure(t, err, test.Error.Status, test.Error.Message)
			}
		} else if err != nil || !reflect.DeepEqual(command, test.Expected) {
			t.Fatalf("remote Python FFmpeg command differs at synthetic case %d: error type=%T", i, err)
		}
	}
}

func transcodeRemoteTools(t *testing.T) (string, string) {
	t.Helper()
	if !transcodeSupported {
		t.Skip("remote producer/spool checked descriptor requires Linux")
	}
	ffmpeg := os.Getenv("MUSIC_GO_TRANSCODE_TEST_FFMPEG")
	if ffmpeg == "" {
		ffmpeg = "ffmpeg"
	}
	ffprobe := os.Getenv("MUSIC_GO_TRANSCODE_TEST_FFPROBE")
	if ffprobe == "" {
		ffprobe = "ffprobe"
	}
	binary, err := exec.LookPath(ffmpeg)
	if err != nil {
		t.Skip("actual remote FFmpeg gate requires FFmpeg")
	}
	probe, err := exec.LookPath(ffprobe)
	if err != nil {
		t.Skip("actual remote FFmpeg gate requires ffprobe")
	}
	return binary, probe
}

func transcodeRemoteService(t *testing.T, binary string) *transcoder {
	t.Helper()
	service, err := newTranscoder(transcodeConfig{Directory: filepath.Join(t.TempDir(), "cache"), Binary: binary, CacheBytes: 32 << 20, MaxJobs: 2})
	if err != nil {
		t.Fatal("synthetic remote transcode service setup")
	}
	// Inspect production argv while keeping the actual FFmpeg child process.
	factory := service.command
	service.command = func(ctx context.Context, executable string, args ...string) *exec.Cmd {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, remoteMediaSyntheticPassword) || strings.Contains(joined, remoteMediaSyntheticUser) || strings.Contains(joined, remoteMediaSyntheticID) || strings.Contains(joined, "http://") || strings.Contains(joined, "https://") {
			t.Error("remote credentials/provider URL entered encoder arguments")
		}
		return factory(ctx, executable, args...)
	}
	t.Cleanup(func() { _ = service.close() })
	return service
}

func transcodeRemoteInput(t *testing.T, binary, codec, mode string) []byte {
	t.Helper()
	folder := t.TempDir()
	wav := filepath.Join(folder, "synthetic.wav")
	transcodeWriteWAV(t, wav)
	path := wav
	if codec != "WAV" {
		ext, encoder := "", []string{}
		switch codec {
		case "FLAC":
			ext, encoder = ".flac", []string{"-c:a", "flac"}
		case "MP3":
			ext, encoder = ".mp3", []string{"-c:a", "libmp3lame", "-b:a", "192k"}
		case "OGG":
			ext, encoder = ".ogg", []string{"-c:a", "libvorbis"}
		case "AAC":
			ext, encoder = ".aac", []string{"-c:a", "aac", "-f", "adts"}
		case "M4A":
			ext, encoder = ".m4a", []string{"-c:a", "aac"}
			if mode == "faststart" {
				encoder = append(encoder, "-movflags", "+faststart")
			}
		default:
			t.Fatal("unsupported synthetic input fixture codec")
		}
		path = filepath.Join(folder, "synthetic"+ext)
		args := append([]string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-i", wav}, encoder...)
		args = append(args, path)
		ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
		err := cmd.Run()
		stop()
		if err != nil {
			t.Fatal("actual FFmpeg could not generate the synthetic input")
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		t.Fatal("synthetic input read failed")
	}
	if codec == "M4A" {
		moov, mdat := bytes.Index(raw, []byte("moov")), bytes.Index(raw, []byte("mdat"))
		if moov < 0 || mdat < 0 || mode == "faststart" && moov > mdat || mode == "tail" && moov < mdat {
			t.Fatal("synthetic M4A did not contain the intended head/tail index layout")
		}
	}
	return raw
}

func transcodeRemoteProbe(t *testing.T, binary, probe, path string, profile map[string]any, start float64) {
	t.Helper()
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	cmd := exec.CommandContext(ctx, probe, "-v", "error", "-show_entries", "stream=codec_name,sample_rate,channels,bits_per_raw_sample:format=duration", "-of", "json", path)
	cmd.Stderr = io.Discard
	raw, err := cmd.Output()
	// Explicit JSON field tags keep the probe limited to synthetic technical
	// properties; neither artist tags nor process stderr are loaded or printed.
	var envelope struct {
		Streams []struct {
			Codec    string `json:"codec_name"`
			Rate     string `json:"sample_rate"`
			Channels int    `json:"channels"`
			Depth    string `json:"bits_per_raw_sample"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err != nil || json.Unmarshal(raw, &envelope) != nil || len(envelope.Streams) != 1 {
		t.Fatal("actual remote output could not be probed as one audio stream")
	}
	stream := envelope.Streams[0]
	t.Logf("synthetic output codec=%s rate=%s channels=%d depth=%s header_duration=%q", stream.Codec, stream.Rate, stream.Channels, stream.Depth, envelope.Format.Duration)
	rate, err := strconv.Atoi(stream.Rate)
	if err != nil || stream.Codec != profile["codec"] || rate != int(playbackInteger(profile["sample_rate"])) || stream.Channels != 2 {
		t.Fatal("remote encoded codec/rate/channels differs from the requested profile")
	}
	if profile["codec"] == "flac" && stream.Depth != strconv.FormatInt(playbackInteger(profile["bit_depth"]), 10) {
		t.Fatal("remote encoded FLAC depth differs from profile")
	}
	// A FLAC written to pipe:1 cannot seek back to update STREAMINFO's total
	// samples. Decode the actual cached bytes instead of requiring duration
	// metadata that an unseekable encoder output cannot reliably provide.
	decodeCtx, decodeStop := context.WithTimeout(context.Background(), 5*time.Second)
	defer decodeStop()
	decode := exec.CommandContext(decodeCtx, binary, "-nostdin", "-hide_banner", "-loglevel", "error", "-i", path, "-map", "0:a:0", "-vn", "-sn", "-dn", "-c:a", "pcm_s16le", "-f", "s16le", "pipe:1")
	decode.Stderr = io.Discard
	stdout, err := decode.StdoutPipe()
	if err != nil || decode.Start() != nil {
		t.Fatal("synthetic remote output PCM decoder could not start")
	}
	defer stdout.Close()
	frameBytes := stream.Channels * 2
	maximum := int64(3 * rate * frameBytes)
	pcm, readErr := io.ReadAll(io.LimitReader(stdout, maximum+1))
	if readErr != nil || int64(len(pcm)) > maximum {
		_ = decode.Process.Kill()
	}
	waitErr := decode.Wait()
	if readErr != nil || waitErr != nil || len(pcm) == 0 || int64(len(pcm)) > maximum || len(pcm)%frameBytes != 0 {
		t.Fatal("remote cached output could not be decoded into bounded complete PCM frames")
	}
	samples := len(pcm) / frameBytes
	expected := (2 - start) * float64(rate) // transcodeWriteWAV emits exactly 2s.
	// AAC input may retain at most two codec frames of encoder padding. MP3
	// output without Xing may retain two more. This stays below the 125ms
	// requested offset, so an encoder that ignores -ss still fails the gate.
	tolerance := 2 * 1024.0 / 44100
	if profile["codec"] == "mp3" {
		tolerance += 2 * 1152.0 / float64(rate)
	}
	allowedSamples := math.Ceil(tolerance*float64(rate)) + 2 // resampling rounding.
	t.Logf("synthetic decoded frames=%d duration=%.6f expected=%.6f tolerance=%.6f", samples, float64(samples)/float64(rate), 2-start, allowedSamples/float64(rate))
	if math.Abs(float64(samples)-expected) > allowedSamples {
		t.Fatal("remote decoded sample count does not retain the requested start offset and duration")
	}
}

func TestTranscodeRemoteActualFFmpegFormatsAndCache(t *testing.T) {
	binary, probe := transcodeRemoteTools(t)
	for _, test := range []struct{ codec, mode string }{{"WAV", "pipe"}, {"FLAC", "pipe"}, {"MP3", "pipe"}, {"OGG", "pipe"}, {"AAC", "pipe"}, {"M4A", "tail"}, {"M4A", "faststart"}} {
		t.Run(test.codec+"_"+test.mode, func(t *testing.T) {
			payload := transcodeRemoteInput(t, binary, test.codec, test.mode)
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				remoteMediaCheckRequest(t, r, "")
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
				_, _ = w.Write(payload)
			}))
			defer upstream.Close()
			source := remoteMediaTestSource(upstream, int64(len(payload)))
			source.codec = test.codec
			service := transcodeRemoteService(t, binary)
			profile := transcodeTestProfile()
			if test.codec == "M4A" {
				profile = map[string]any{"codec": "flac", "sample_rate": 22050, "bit_depth": 16}
			}
			job, err := service.acquireRemote(source, "synthetic-remote-revision", profile, 0.125)
			if err != nil {
				t.Fatalf("remote producer acquisition failed: %T", err)
			}
			shared, err := service.acquireRemote(source, "synthetic-remote-revision", profile, 0.125)
			if err != nil || shared != job {
				t.Fatal("remote same-key readers did not share the producer")
			}
			transcodeWait(t, job)
			if !job.complete || job.failed || job.size <= 0 {
				service.release(shared)
				service.release(job)
				t.Fatal("actual remote input did not produce a completed encode")
			}
			key := job.key
			service.release(shared)
			service.release(job)
			path := filepath.Join(service.config.Directory, key+".audio")
			transcodeRemoteProbe(t, binary, probe, path, profile, 0.125)
			cached, err := os.ReadFile(path)
			if err != nil || len(cached) == 0 {
				t.Fatal("completed remote cache read failed")
			}
			response := httptest.NewRecorder()
			if err := service.serveRemote(response, httptest.NewRequest("GET", "/synthetic-converted", nil), source, "synthetic-remote-revision", profile, 0.125); err != nil || response.Code != 200 || sha256.Sum256(response.Body.Bytes()) != sha256.Sum256(cached) {
				t.Fatal("cached remote full response bytes changed")
			}
			response = httptest.NewRecorder()
			request := httptest.NewRequest("GET", "/synthetic-converted", nil)
			request.Header.Set("Range", "bytes=0-15")
			if service.serveRemote(response, request, source, "synthetic-remote-revision", profile, 0.125) != nil || response.Code != 206 || response.Body.Len() != 16 || !bytes.Equal(response.Body.Bytes(), cached[:16]) {
				t.Fatal("cached remote Range did not use the completed output")
			}
			service.mu.Lock()
			started := service.started
			service.mu.Unlock()
			if started != 1 || calls.Load() != 1 {
				t.Fatal("shared/cache remote reads re-fetched or re-encoded the source")
			}
			if _, err := os.Stat(filepath.Join(service.config.Directory, key+".source")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("completed remote encode retained its input spool")
			}
		})
	}
}

func transcodeRemoteAssertNoPartial(t *testing.T, service *transcoder, key string) {
	t.Helper()
	for _, suffix := range []string{".source", ".ready", ".audio"} {
		if _, err := os.Stat(filepath.Join(service.config.Directory, key+suffix)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("failed/canceled remote producer retained cache/input artifacts")
		}
	}
}

func TestTranscodeRemoteFeederFailureCannotPublishReady(t *testing.T) {
	binary, _ := transcodeRemoteTools(t)
	payload := transcodeRemoteInput(t, binary, "WAV", "pipe")
	for _, invalidMIME := range []bool{false, true} {
		name := "complete_WAV_with_truncated_declared_length"
		if invalidMIME {
			name = "provider_error_document"
		}
		t.Run(name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				remoteMediaCheckRequest(t, r, "")
				w.Header().Set("Content-Type", "audio/wav")
				if invalidMIME {
					w.Header().Set("Content-Type", "application/json")
				}
				w.Header().Set("Content-Length", strconv.Itoa(len(payload)+1))
				_, _ = w.Write(payload)
			}))
			defer upstream.Close()
			source := remoteMediaTestSource(upstream, int64(len(payload)+1))
			source.codec = "WAV"
			service := transcodeRemoteService(t, binary)
			job, err := service.acquireRemote(source, "synthetic-invalid-feeder", transcodeTestProfile(), 0)
			if err != nil {
				t.Fatalf("synthetic invalid feeder acquisition failed: %T", err)
			}
			transcodeWait(t, job)
			if job.complete || !job.failed {
				service.release(job)
				t.Fatal("feeder failure published an otherwise decodable output as complete")
			}
			if _, err := os.Stat(filepath.Join(service.config.Directory, job.key+".ready")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("feeder failure created a ready marker")
			}
			service.release(job)
			transcodeRemoteAssertNoPartial(t, service, job.key)
		})
	}
}

func TestTranscodeRemoteCancellationWaitsForInputAndSpool(t *testing.T) {
	binary, _ := transcodeRemoteTools(t)
	for _, codec := range []string{"WAV", "M4A"} {
		for _, action := range []string{"last_reader", "remote_runtime_close", "owner_runtime_close"} {
			t.Run(codec+"_"+action, func(t *testing.T) {
				payload := transcodeRemoteInput(t, binary, codec, "tail")
				requested, canceled, abort := make(chan struct{}), make(chan struct{}), make(chan struct{})
				var abortOnce sync.Once
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					remoteMediaCheckRequest(t, r, "")
					w.Header().Set("Content-Type", "application/octet-stream")
					w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
					_, _ = w.Write(payload[:64])
					w.(http.Flusher).Flush()
					close(requested)
					select {
					case <-r.Context().Done():
						close(canceled)
					case <-abort:
					}
				}))
				defer func() { abortOnce.Do(func() { close(abort) }); upstream.Close() }()
				service := transcodeRemoteService(t, binary)
				runtime := newRemoteSourcesRuntime()
				defer runtime.close()
				source := remoteMediaTestSource(upstream, int64(len(payload)))
				source.codec, source.runtime, source.client = codec, runtime, runtime.client
				job, err := service.acquireRemote(source, "synthetic-canceled-remote", transcodeTestProfile(), 0)
				if err != nil {
					t.Fatalf("synthetic canceled producer acquisition failed: %T", err)
				}
				remoteMediaWaitSignal(t, requested)
				if codec == "M4A" {
					if _, err := os.Stat(filepath.Join(service.config.Directory, job.key+".source")); err != nil {
						t.Fatal("spooled input did not exist while its download was in progress")
					}
				}
				finished := make(chan struct{})
				go func() {
					if action == "last_reader" {
						service.release(job)
					} else {
						if action == "owner_runtime_close" {
							owner := &playbackRuntime{transcode: service, remote: runtime}
							if err := owner.close(); err != nil {
								t.Error("playback owner could not close the remote producer runtime")
							}
						} else {
							runtime.close()
						}
						<-job.done
						service.release(job)
					}
					close(finished)
				}()
				select {
				case <-finished:
				case <-time.After(5 * time.Second):
					abortOnce.Do(func() { close(abort) })
					t.Fatal("last reader/runtime close did not settle remote input and producer")
				}
				remoteMediaWaitSignal(t, canceled)
				if job.complete || !job.failed {
					t.Fatal("canceled remote conversion published a completed output")
				}
				transcodeRemoteAssertNoPartial(t, service, job.key)
			})
		}
	}
}
