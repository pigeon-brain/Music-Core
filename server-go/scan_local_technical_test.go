package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func scanTechnicalTestFile(t *testing.T, ext string, data []byte) scanLocalFile {
	t.Helper()
	path := filepath.Join(t.TempDir(), "audio."+ext)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	size, mtime := scanLocalStat(info)
	return scanLocalFile{Relative: "audio." + ext, Size: size, MtimeNS: mtime, File: f}
}

func scanTechnicalTestFLAC(samples uint64, payload int) []byte {
	d := make([]byte, 42+payload)
	copy(d, "fLaC")
	d[4], d[7] = 128, 34
	binary.BigEndian.PutUint64(d[18:26], uint64(48000)<<44|1<<41|15<<36|samples)
	return d
}

func TestLocalTechnicalHeaderAccuracyAndReadOnly(t *testing.T) {
	data := scanTechnicalTestFLAC(24031, 50181)
	file := scanTechnicalTestFile(t, "flac", data)
	if _, err := file.File.Seek(17, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	got, err := scanLocalTechnical(context.Background(), file, scanLocalProperties{DurationMS: 500, Channels: 2, SampleRate: 48000, BitDepth: 16, Bitrate: 803})
	if err != nil {
		t.Fatal(err)
	}
	if got["duration"] != 0.501 || got["bitrate"] != int64(801860) || got["codec"] != "FLAC" {
		t.Fatalf("header values: %v", got)
	}
	position, err := file.File.Seek(0, io.SeekCurrent)
	if err != nil || position != 17 {
		t.Fatal("descriptor position changed")
	}
	read := make([]byte, len(data))
	if _, err := file.File.ReadAt(read, 0); err != nil || sha256.Sum256(read) != sha256.Sum256(data) {
		t.Fatal("source changed")
	}
}

func TestLocalTechnicalMP3LAMEAndUnknownDepth(t *testing.T) {
	d := make([]byte, 23*384)
	for offset := 0; offset < len(d); offset += 384 {
		copy(d[offset:], []byte{255, 251, 148, 0})
	}
	x := d[36:196]
	copy(x, "Info")
	binary.BigEndian.PutUint32(x[4:8], 3)
	binary.BigEndian.PutUint32(x[8:12], 22)
	binary.BigEndian.PutUint32(x[12:16], uint32(len(d)))
	copy(x[16:], "LAME3.100")
	x[37], x[38], x[39] = 36, 3, 0 // 576 delay + 768 padding.
	file := scanTechnicalTestFile(t, "mp3", d)
	got, err := scanLocalTechnical(context.Background(), file, scanLocalProperties{DurationMS: 528, Channels: 2, SampleRate: 48000, Bitrate: 134})
	if err != nil || got["duration"] != 0.5 || got["bitrate"] != int64(128000) || got["bit_depth"] != nil {
		t.Fatalf("LAME correction: %v, %v", got, err)
	}
}

func TestLocalTechnicalPCMUsesExactFrames(t *testing.T) {
	d := make([]byte, 44+4003*4)
	copy(d, "RIFF")
	binary.LittleEndian.PutUint32(d[4:8], uint32(len(d)-8))
	copy(d[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(d[16:20], 16)
	binary.LittleEndian.PutUint16(d[20:22], 1)
	binary.LittleEndian.PutUint16(d[22:24], 2)
	binary.LittleEndian.PutUint32(d[24:28], 44100)
	binary.LittleEndian.PutUint32(d[28:32], 176400)
	binary.LittleEndian.PutUint16(d[32:34], 4)
	binary.LittleEndian.PutUint16(d[34:36], 16)
	copy(d[36:], "data")
	binary.LittleEndian.PutUint32(d[40:44], uint32(len(d)-44))
	file := scanTechnicalTestFile(t, "wav", d)
	got, err := scanLocalTechnical(context.Background(), file, scanLocalProperties{DurationMS: 90, Channels: 2, SampleRate: 44100, BitDepth: 16, Bitrate: 1411})
	if err != nil || got["duration"] != 0.091 || got["bitrate"] != int64(1411200) {
		t.Fatalf("PCM exact duration/rate: %v %v", got, err)
	}
}

func TestLocalTechnicalRejectsCorruptionChangesAndCancellation(t *testing.T) {
	p := scanLocalProperties{Channels: 2, SampleRate: 48000}
	file := scanTechnicalTestFile(t, "mp3", bytes.Repeat([]byte("broken "), 80))
	if _, err := scanLocalTechnical(context.Background(), file, p); !errors.Is(err, errScanLocalTechnical) {
		t.Fatalf("corrupt audio accepted: %v", err)
	}
	if _, err := scanLocalTechnical(context.Background(), file, scanLocalProperties{}); !errors.Is(err, errScanLocalTechnical) {
		t.Fatalf("empty properties accepted: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := scanLocalTechnical(ctx, file, p); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
	file.Size = "99999"
	if _, err := scanLocalTechnical(context.Background(), file, p); !errors.Is(err, errOriginalChanged) {
		t.Fatalf("changed file accepted: %v", err)
	}
	file = scanTechnicalTestFile(t, "ape", bytes.Repeat([]byte("MAC "), 80))
	if _, err := scanLocalTechnical(context.Background(), file, p); !errors.Is(err, errScanLocalTechnicalUnsupported) {
		t.Fatalf("unverified format accepted: %v", err)
	}
}

func TestLocalTechnicalBudgetsSkipFLACPayload(t *testing.T) {
	d := scanTechnicalTestFLAC(24000, 0)
	d[4] = 0
	d = append(d, 132, 0x30, 0, 0)
	d = append(d, make([]byte, 3<<20)...)
	d = append(d, make([]byte, 50181)...)
	r := &playbackBitrateReader{ctx: context.Background(), file: bytes.NewReader(d), size: int64(len(d))}
	p := scanLocalProperties{}
	_, rate, err := scanTechnicalFLAC(r, &p)
	if err != nil || rate != 802896 || r.readBytes != 46 {
		t.Fatalf("payload skip/bounds: %v %v bytes=%d", rate, err, r.readBytes)
	}
	r = &playbackBitrateReader{ctx: context.Background(), file: bytes.NewReader(d), size: int64(len(d)), reads: 65536}
	if _, _, err := scanTechnicalFLAC(r, &p); err == nil {
		t.Fatal("read-operation budget ignored")
	}
}

// This reads the same generated real audio that supplied the Python fixture,
// using native properties captured by the root's TagLib comparison. It is
// opt-in so standard package tests never require user music or native tooling.
func TestLocalTechnicalRealCorpus(t *testing.T) {
	root := os.Getenv("MUSIC_CORE_LOCAL_METADATA_CORPUS")
	if root == "" {
		t.Skip("synthetic real-audio corpus directory not supplied")
	}
	propertiesData, err := os.ReadFile(filepath.Join("..", "output", "local-taglib-parity-raw.json"))
	if err != nil {
		t.Fatal(err)
	}
	var native []struct {
		Filename   string `json:"filename"`
		Properties struct {
			Length                              int64
			Channels, SampleRate, BitsPerSample int
			Bitrate                             int64
		} `json:"properties"`
	}
	if err := json.Unmarshal(propertiesData, &native); err != nil {
		t.Fatal(err)
	}
	props := map[string]scanLocalProperties{}
	for _, item := range native {
		p := item.Properties
		props[item.Filename] = scanLocalProperties{DurationMS: p.Length / 1000000, Channels: p.Channels, SampleRate: p.SampleRate, BitDepth: p.BitsPerSample, Bitrate: p.Bitrate}
	}
	fixtureData, err := os.ReadFile("local_metadata_fixture.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []struct {
			Filename, Format, Status string
			Tags                     map[string]any
		} `json:"cases"`
	}
	if err := json.Unmarshal(fixtureData, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, item := range fixture.Cases {
		if item.Status == "unavailable" {
			continue
		}
		t.Run(item.Filename, func(t *testing.T) {
			f, err := os.Open(filepath.Join(root, filepath.FromSlash(item.Filename)))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			info, err := f.Stat()
			if err != nil {
				t.Fatal(err)
			}
			size, mtime := scanLocalStat(info)
			got, err := scanLocalTechnical(context.Background(), scanLocalFile{Relative: item.Filename, Size: size, MtimeNS: mtime, File: f}, props[item.Filename])
			if item.Status == "error" {
				if err == nil {
					t.Fatal("oracle error accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{"duration", "bitrate", "bit_depth", "channels", "sample_rate", "codec"} {
				if item.Format == "wv" && key == "bitrate" {
					if got[key].(int64) <= 0 {
						t.Fatal("WV actual bitrate omitted")
					}
					continue
				}
				if item.Format == "opus" && key == "sample_rate" {
					if got[key] != 48000 {
						t.Fatal("Opus decoder sample rate omitted")
					}
					continue
				}
				g, _ := json.Marshal(got[key])
				want, _ := json.Marshal(item.Tags[key])
				if !bytes.Equal(g, want) {
					t.Errorf("%s got=%s want=%s", key, g, want)
				}
			}
		})
	}
}
