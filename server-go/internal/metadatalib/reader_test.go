package metadatalib

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

type readerAtFunc func([]byte, int64) (int, error)

func (f readerAtFunc) ReadAt(p []byte, off int64) (int, error) { return f(p, off) }

func pcmWAV() []byte {
	const sampleRate, channels, bits = 44100, 2, 16
	const dataSize = sampleRate * channels * bits / 8
	wav := make([]byte, 44+dataSize)
	copy(wav, "RIFF")
	binary.LittleEndian.PutUint32(wav[4:], uint32(len(wav)-8))
	copy(wav[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(wav[16:], 16)
	binary.LittleEndian.PutUint16(wav[20:], 1)
	binary.LittleEndian.PutUint16(wav[22:], channels)
	binary.LittleEndian.PutUint32(wav[24:], sampleRate)
	binary.LittleEndian.PutUint32(wav[28:], dataSize)
	binary.LittleEndian.PutUint16(wav[32:], channels*bits/8)
	binary.LittleEndian.PutUint16(wav[34:], bits)
	copy(wav[36:], "data")
	binary.LittleEndian.PutUint32(wav[40:], dataSize)
	return wav
}

// Keep the expensive embedded module compilation shared, and all uses serial:
// Engine deliberately owns only one active stream.
func TestEmbeddedReaderBoundaries(t *testing.T) {
	// Exercise a rebuilt module with the same IO/cancellation/memory contracts,
	// without replacing the module embedded in the source or deployment.
	if path := os.Getenv("MUSIC_GO_METADATA_TEST_WASM"); path != "" {
		module, err := os.ReadFile(path)
		if err != nil {
			t.Fatal("rebuilt metadata module could not be read")
		}
		original := wasm
		wasm = module
		t.Cleanup(func() { wasm = original })
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	engine, err := New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	wav := pcmWAV()
	probe := func(t *testing.T, source io.ReaderAt, size int64, hint string) (Properties, error) {
		t.Helper()
		probeCtx, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		properties, probeErr := engine.Probe(probeCtx, source, size, hint)
		if engine.stream != nil {
			t.Fatal("Probe retained the active stream")
		}
		return properties, probeErr
	}
	checkWAV := func(t *testing.T) {
		t.Helper()
		properties, probeErr := probe(t, bytes.NewReader(wav), int64(len(wav)), "fixture.wav")
		if probeErr != nil {
			t.Fatal(probeErr)
		}
		if properties.DurationMS != 1000 || properties.Channels != 2 || properties.SampleRate != 44100 || properties.BitDepth != 16 || properties.Bitrate != 1411 {
			t.Fatalf("unexpected PCM properties: %+v", properties)
		}
	}

	t.Run("normal WAV preserves file descriptor offset", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fixture.wav")
		if err := os.WriteFile(path, wav, 0600); err != nil {
			t.Fatal(err)
		}
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if _, err := file.Seek(17, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		properties, err := probe(t, file, int64(len(wav)), "fixture.wav")
		if err != nil || properties.DurationMS != 1000 || properties.Channels != 2 || properties.SampleRate != 44100 || properties.BitDepth != 16 {
			t.Fatalf("WAV probe: %+v, %v", properties, err)
		}
		position, err := file.Seek(0, io.SeekCurrent)
		if err != nil || position != 17 {
			t.Fatalf("descriptor position = %d, %v; want 17", position, err)
		}
	})

	t.Run("invalid MP3 fails then fresh module succeeds", func(t *testing.T) {
		invalid := []byte("this is not an MPEG audio stream")
		properties, err := probe(t, bytes.NewReader(invalid), int64(len(invalid)), "invalid.mp3")
		if !errors.Is(err, ErrInvalid) || properties != (Properties{}) {
			t.Fatalf("invalid MP3 returned %+v, %v", properties, err)
		}
		checkWAV(t)
	})

	t.Run("cancel before probe does not read", func(t *testing.T) {
		probeCtx, stop := context.WithCancel(ctx)
		stop()
		calls := 0
		reader := readerAtFunc(func(p []byte, off int64) (int, error) {
			calls++
			return bytes.NewReader(wav).ReadAt(p, off)
		})
		properties, err := engine.Probe(probeCtx, reader, int64(len(wav)), "fixture.wav")
		if !errors.Is(err, context.Canceled) || properties != (Properties{}) || calls != 0 {
			t.Fatalf("cancel before probe: %+v, %v, reads=%d", properties, err, calls)
		}
		checkWAV(t)
	})

	t.Run("cancel during real WASM probe then retry", func(t *testing.T) {
		probeCtx, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		calls := 0
		reader := readerAtFunc(func(p []byte, off int64) (int, error) {
			calls++
			stop()
			return bytes.NewReader(wav).ReadAt(p, off)
		})
		properties, err := engine.Probe(probeCtx, reader, int64(len(wav)), "fixture.wav")
		if !errors.Is(err, context.Canceled) || properties != (Properties{}) || calls == 0 {
			t.Fatalf("cancel during probe: %+v, %v, reads=%d", properties, err, calls)
		}
		if engine.stream != nil {
			t.Fatal("canceled probe retained its stream")
		}
		checkWAV(t)
	})

	t.Run("partial read with IO error is propagated then retry", func(t *testing.T) {
		failure := errors.New("injected source read failure")
		calls := 0
		reader := readerAtFunc(func(p []byte, off int64) (int, error) {
			calls++
			n, _ := bytes.NewReader(wav).ReadAt(p, off)
			return n, failure
		})
		properties, err := probe(t, reader, int64(len(wav)), "fixture.wav")
		if !errors.Is(err, failure) || properties != (Properties{}) || calls == 0 {
			t.Fatalf("IO failure: %+v, %v, reads=%d", properties, err, calls)
		}
		checkWAV(t)
	})

	newModule := func(t *testing.T) api.Module {
		t.Helper()
		module, err := engine.runtime.InstantiateModule(ctx, engine.compiled, wazero.NewModuleConfig().WithName("").WithStartFunctions("_initialize"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { module.Close(context.Background()) })
		return module
	}

	t.Run("embedded module cannot grow or allocate beyond linear memory cap", func(t *testing.T) {
		module := newModule(t)
		memory := module.Memory()
		before, ok := memory.Grow(0)
		if !ok || before > MemoryPages {
			t.Fatalf("initial pages = %d, ok=%v", before, ok)
		}
		if _, ok := memory.Grow(MemoryPages - before + 1); ok {
			t.Fatal("embedded module memory grew beyond configured cap")
		}
		if after, _ := memory.Grow(0); after != before {
			t.Fatalf("failed growth changed pages from %d to %d", before, after)
		}
		mallocCtx, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		ptr, err := call(mallocCtx, module, "malloc", uint64(MemoryPages)*65536+1)
		if err == nil && ptr != 0 {
			t.Fatalf("oversized guest allocation succeeded at %d", ptr)
		}
		if pages, _ := memory.Grow(0); pages > MemoryPages {
			t.Fatalf("guest allocation exceeded linear memory cap: %d pages", pages)
		}
		checkWAV(t)
	})

	t.Run("malformed IO counts and destination are rejected", func(t *testing.T) {
		module := newModule(t)
		for _, count := range []int{-1, 5} {
			engine.stream = &stream{ctx: ctx, source: readerAtFunc(func([]byte, int64) (int, error) { return count, nil })}
			if n := engine.read(ctx, module, 1, 0, 4); n != 0 || !errors.Is(engine.stream.err, ErrInvalid) {
				t.Fatalf("source count %d returned %d, %v", count, n, engine.stream.err)
			}
		}
		engine.stream = &stream{ctx: ctx, source: bytes.NewReader([]byte{1})}
		if n := engine.read(ctx, module, 1, math.MaxUint32, 1); n != 0 || !errors.Is(engine.stream.err, ErrInvalid) {
			t.Fatalf("invalid memory destination returned %d, %v", n, engine.stream.err)
		}
		engine.stream = nil
	})

	t.Run("read and operation budgets stop repeated work", func(t *testing.T) {
		module := newModule(t)
		calls := 0
		reader := readerAtFunc(func(p []byte, _ int64) (int, error) { calls++; return len(p), nil })
		engine.stream = &stream{ctx: ctx, source: reader}
		for i := 0; i < ReadLimit/len(engine.stream.buffer); i++ {
			if n := engine.read(ctx, module, 1, 0, 32768); n != 32768 {
				t.Fatalf("read %d stopped before byte budget: %d, %v", i, n, engine.stream.err)
			}
			if engine.seek(ctx, 1, 0, io.SeekStart) != 0 {
				t.Fatal(engine.stream.err)
			}
		}
		if n := engine.read(ctx, module, 1, 0, 1); n != 0 || !errors.Is(engine.stream.err, ErrBudget) || calls != ReadLimit/32768 {
			t.Fatalf("byte budget: count=%d, reads=%d, err=%v", n, calls, engine.stream.err)
		}
		engine.stream = &stream{ctx: ctx, source: reader}
		for i := 0; i < 65536; i++ {
			if position := engine.tell(ctx, 1); position != 0 {
				t.Fatalf("operation %d stopped early: %d", i, position)
			}
		}
		if position := engine.tell(ctx, 1); position != -1 || !errors.Is(engine.stream.err, ErrBudget) {
			t.Fatalf("operation budget: position=%d, err=%v", position, engine.stream.err)
		}
		engine.stream = nil
	})

	t.Run("seek rejects overflow underflow and invalid origins", func(t *testing.T) {
		for _, test := range []struct {
			name                   string
			position, size, offset int64
			whence                 int32
		}{
			{"current overflow", math.MaxInt64, 0, 1, io.SeekCurrent},
			{"end overflow", 0, math.MaxInt64, 1, io.SeekEnd},
			{"negative position", 0, 0, -1, io.SeekStart},
			{"minimum offset", 0, 0, math.MinInt64, io.SeekCurrent},
			{"invalid origin", 0, 0, 0, 99},
		} {
			t.Run(test.name, func(t *testing.T) {
				engine.stream = &stream{ctx: ctx, position: test.position, size: test.size}
				if result := engine.seek(ctx, 1, test.offset, test.whence); result != -1 || !errors.Is(engine.stream.err, ErrInvalid) || engine.stream.position != test.position {
					t.Fatalf("seek returned %d, position=%d, err=%v", result, engine.stream.position, engine.stream.err)
				}
			})
		}
		engine.stream = &stream{ctx: ctx, size: 100}
		if engine.seek(ctx, 1, -10, io.SeekEnd) != 0 || engine.tell(ctx, 1) != 90 {
			t.Fatal("valid end-relative seek failed")
		}
		engine.stream = nil
	})
}
