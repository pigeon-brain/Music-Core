// Package metadatalib hosts the pinned TagLib WASM property ABI. It does not
// expose tag writes, mount a filesystem, or silently convert WASM/IO errors
// into empty properties. Run it in the separately owned metadata worker.
package metadatalib

import (
	"context"
	_ "embed"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"strings"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

//go:embed taglib.wasm
var wasm []byte

var ErrInvalid = errors.New("invalid audio properties")
var ErrBudget = errors.New("audio property read budget exceeded")

const MemoryPages = 1024 // 64MiB WASM linear memory; not process RSS.
const ReadLimit = 64 << 20

type Properties struct {
	DurationMS                     int64
	Channels, SampleRate, BitDepth int
	Bitrate                        int64 // Native integer kbps; container corrections are separate.
	Format                         string
}

// Engine is serial: one worker owns one engine and one active stream.
type Engine struct {
	runtime  wazero.Runtime
	compiled wazero.CompiledModule
	stream   *stream
}

type stream struct {
	ctx                   context.Context
	source                io.ReaderAt
	size, position, bytes int64
	operations            int
	err                   error
	buffer                [32768]byte
}

func (s *stream) check() bool {
	if s.err != nil {
		return false
	}
	if err := s.ctx.Err(); err != nil {
		s.err = err
		return false
	}
	s.operations++
	if s.operations > 65536 {
		s.err = ErrBudget
		return false
	}
	return true
}

func New(ctx context.Context) (*Engine, error) {
	// Workers retire after a small batch. Interpreting the module avoids
	// recompiling it to native code every time a worker is replaced.
	config := wazero.NewRuntimeConfigInterpreter().WithMemoryLimitPages(MemoryPages).WithCloseOnContextDone(true)
	e := &Engine{runtime: wazero.NewRuntimeWithConfig(ctx, config)}
	ok := false
	defer func() {
		if !ok {
			e.Close()
		}
	}()
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, e.runtime); err != nil {
		return nil, err
	}
	_, err := e.runtime.NewHostModuleBuilder("env").
		NewFunctionBuilder().WithFunc(func(int32) int32 { panic("TagLib allocation failure") }).Export("__cxa_allocate_exception").
		NewFunctionBuilder().WithFunc(func(int32, int32, int32) { panic("TagLib exception") }).Export("__cxa_throw").Instantiate(ctx)
	if err != nil {
		return nil, err
	}
	_, err = e.runtime.NewHostModuleBuilder("go_io").
		NewFunctionBuilder().WithFunc(e.read).Export("stream_read").
		NewFunctionBuilder().WithFunc(e.seek).Export("stream_seek").
		NewFunctionBuilder().WithFunc(e.tell).Export("stream_tell").
		NewFunctionBuilder().WithFunc(e.length).Export("stream_length").Instantiate(ctx)
	if err != nil {
		return nil, err
	}
	e.compiled, err = e.runtime.CompileModule(ctx, wasm)
	if err != nil {
		return nil, err
	}
	ok = true
	return e, nil
}

func (e *Engine) Close() error { return e.runtime.Close(context.Background()) }

func (e *Engine) read(_ context.Context, m api.Module, id, ptr, length uint32) uint32 {
	s := e.stream
	if id != 1 || s == nil || !s.check() {
		return 0
	}
	n := min(int(length), len(s.buffer))
	if s.bytes+int64(n) > ReadLimit {
		s.err = ErrBudget
		return 0
	}
	count, err := s.source.ReadAt(s.buffer[:n], s.position)
	if err != nil && !errors.Is(err, io.EOF) {
		s.err = err
	}
	if count < 0 || count > n {
		s.err = ErrInvalid
		return 0
	}
	if count > 0 && !m.Memory().Write(ptr, s.buffer[:count]) {
		s.err = ErrInvalid
		return 0
	}
	s.position += int64(count)
	s.bytes += int64(count)
	return uint32(count)
}

func (e *Engine) seek(_ context.Context, id uint32, offset int64, whence int32) int32 {
	s := e.stream
	if id != 1 || s == nil || !s.check() {
		return -1
	}
	var base int64
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		base = s.position
	case io.SeekEnd:
		base = s.size
	default:
		s.err = ErrInvalid
		return -1
	}
	if offset > 0 && base > math.MaxInt64-offset || offset < 0 && base < math.MinInt64-offset || base+offset < 0 {
		s.err = ErrInvalid
		return -1
	}
	s.position = base + offset
	return 0
}
func (e *Engine) tell(_ context.Context, id uint32) int64 {
	if id != 1 || e.stream == nil || !e.stream.check() {
		return -1
	}
	return e.stream.position
}
func (e *Engine) length(_ context.Context, id uint32) int64 {
	if id != 1 || e.stream == nil || !e.stream.check() {
		return -1
	}
	return e.stream.size
}

func call(ctx context.Context, m api.Module, name string, args ...uint64) (uint64, error) {
	f := m.ExportedFunction(name)
	if f == nil {
		return 0, ErrInvalid
	}
	values, err := f.Call(ctx, args...)
	if err != nil {
		return 0, err
	}
	if len(values) == 0 {
		return 0, nil
	}
	return values[0], nil
}

func (e *Engine) Probe(ctx context.Context, source io.ReaderAt, size int64, hint string) (result Properties, err error) {
	if size < 0 || len(hint) > 64 || strings.ContainsRune(hint, 0) {
		return result, ErrInvalid
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	e.stream = &stream{ctx: ctx, source: source, size: size}
	defer func() {
		if recover() != nil {
			err = ErrInvalid
		}
		if e.stream.err != nil {
			err = e.stream.err
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		e.stream = nil
		if err != nil {
			result = Properties{}
		}
	}()
	m, err := e.runtime.InstantiateModule(ctx, e.compiled, wazero.NewModuleConfig().WithName("").WithStartFunctions("_initialize"))
	if err != nil {
		return result, err
	}
	defer m.Close(context.Background())
	ptr, err := call(ctx, m, "malloc", uint64(len(hint)+1))
	if err != nil {
		return result, err
	}
	if ptr == 0 || ptr > math.MaxUint32 || !m.Memory().Write(uint32(ptr), append([]byte(hint), 0)) {
		return result, ErrInvalid
	}
	opened, err := call(ctx, m, "taglib_stream_open", 1, ptr, 1)
	if err != nil {
		return result, err
	}
	if opened == 0 || opened > math.MaxUint32 {
		return result, ErrInvalid
	}
	data, ok := m.Memory().Read(uint32(opened), 5)
	if !ok {
		return result, ErrInvalid
	}
	handle := binary.LittleEndian.Uint32(data[:4])
	if handle == 0 || data[4] == 0 {
		return result, ErrInvalid
	}
	// Module close releases its entire C++ heap even when file-close traps.
	defer func() {
		_, closeErr := call(ctx, m, "taglib_file_close", uint64(handle))
		if err == nil && closeErr != nil {
			err = closeErr
		}
	}()
	properties, err := call(ctx, m, "taglib_handle_properties", uint64(handle))
	if err != nil {
		return result, err
	}
	if properties == 0 || properties > math.MaxUint32 {
		return result, ErrInvalid
	}
	data, ok = m.Memory().Read(uint32(properties), 28)
	if !ok {
		return result, ErrInvalid
	}
	result.DurationMS = int64(binary.LittleEndian.Uint32(data))
	result.Channels = int(binary.LittleEndian.Uint32(data[4:]))
	result.SampleRate = int(binary.LittleEndian.Uint32(data[8:]))
	result.Bitrate = int64(binary.LittleEndian.Uint32(data[12:]))
	result.BitDepth = int(binary.LittleEndian.Uint32(data[16:]))
	codec := binary.LittleEndian.Uint32(data[24:])
	if codec != 0 {
		for i := uint32(0); i < 128; i++ {
			if codec > math.MaxUint32-i {
				return result, ErrInvalid
			}
			b, ok := m.Memory().Read(codec+i, 1)
			if !ok {
				return result, ErrInvalid
			}
			if b[0] == 0 {
				break
			}
			result.Format += string(b)
			if i == 127 {
				return result, ErrInvalid
			}
		}
	}
	if result.Channels <= 0 || result.SampleRate <= 0 {
		return result, ErrInvalid
	}
	return result, nil
}
