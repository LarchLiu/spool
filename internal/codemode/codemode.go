// Package codemode runs an isolated JavaScript function with a JSON-only host API.
package codemode

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

// MaxCallBytes 是单次 JSON 桥接参数或响应的编码字节上限，宿主能力可据此分页。
const MaxCallBytes = 256 << 10

const (
	memoryPages = 512 // 32 MiB of WASM linear memory, including the QuickJS heap.
	guestTime   = 2 * time.Second
	maxSource   = 64 << 10
	maxMessage  = MaxCallBytes
	maxResult   = 512 << 10
	maxName     = 128
	maxCalls    = 16
)

// Keep these in sync with enum status in guest/guest.c.
const (
	guestDone = iota + 1
	guestFailed
	guestCall
	guestUnsettled
	guestCallLimit
	guestResultLimit
)

//go:embed guest/quickjs.wasm
var guest []byte

// GuestSHA256 标识实际嵌入的解释器，供隔离测试收据记录执行环境。
func GuestSHA256() [sha256.Size]byte { return sha256.Sum256(guest) }

// 区分脚本本身失败、宿主中断和执行预算耗尽，不依赖可由脚本控制的错误文本。
var (
	ErrJavaScript = errors.New("JavaScript")
	ErrTimeLimit  = errors.New("JavaScript execution time limit exceeded")
)

type guestEngine struct {
	runtime  wazero.Runtime
	compiled wazero.CompiledModule
}

// Instances never share guest state. Keep just the compiled program and its
// stateless WASI imports for the lifetime of the process.
var loadGuest = sync.OnceValues(func() (guestEngine, error) {
	ctx := context.Background()
	// The interpreter has a bounded Wasm call stack and avoids generating
	// executable machine code on any of Spool's target platforms.
	runtime := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter().
		WithMemoryLimitPages(memoryPages).
		WithCloseOnContextDone(true))
	compiled, err := runtime.CompileModule(ctx, guest)
	if err != nil {
		_ = runtime.Close(ctx)
		return guestEngine{}, fmt.Errorf("compile JavaScript guest: %w", err)
	}
	if err = prepareWASI(ctx, runtime, compiled); err != nil {
		_ = runtime.Close(ctx)
		return guestEngine{}, err
	}
	return guestEngine{runtime, compiled}, nil
})

func prepareWASI(ctx context.Context, runtime wazero.Runtime, compiled wazero.CompiledModule) error {
	if len(compiled.ImportedMemories()) != 0 {
		return errors.New("JavaScript guest must not import memory")
	}
	// Permit libc's simulated clock/random source and discarded stdio only.
	// Reject unexpected imports before instantiation, including after a rebuild.
	for _, fn := range compiled.ImportedFunctions() {
		module, name, _ := fn.Import()
		if module == wasi_snapshot_preview1.ModuleName {
			switch name {
			case "clock_time_get", "random_get", "fd_close", "fd_seek", "fd_write":
				continue
			}
		}
		return fmt.Errorf("unexpected JavaScript guest import %s.%s", module, name)
	}
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, runtime); err != nil {
		return fmt.Errorf("initialize JavaScript WASI: %w", err)
	}
	return nil
}

// Execute runs code as the body of a strict async function with one parameter,
// api. Use `await api.call(name, args)` to invoke a caller-authorized operation;
// omitted args become {}. Calls are dispatched serially in queue order while
// the function is pending. The function's return value is JSON-stringified;
// undefined becomes null. Errors from call reject its JavaScript promise.
// A nil call permits computation without invoking any host operation.
//
// Each run is limited to 32 MiB of Wasm linear memory (including a 16 MiB
// QuickJS heap), a 256 KiB QuickJS stack, and two seconds of cumulative guest
// wall time. At most 16 api.call attempts are allowed.
// 源码上限仍为 64 KiB；每次调用的参数或响应上限为 256 KiB，最终 JSON 上限为 512 KiB。
// No filesystem, environment, network, process or module loader is available.
//
// Time spent in the trusted callback does not use guest time. The callback
// receives ctx and must honor its cancellation. The caller controls
// authorization, deadlines and limits on concurrent (including suspended) runs.
func Execute(ctx context.Context, code string, call func(context.Context, string, json.RawMessage) (any, error)) (json.RawMessage, error) {
	return execute(ctx, code, call, guestTime)
}

func execute(ctx context.Context, code string, call func(context.Context, string, json.RawMessage) (any, error), timeLimit time.Duration) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(code) > maxSource {
		return nil, errors.New("JavaScript source exceeds 64 KiB")
	}
	if !utf8.ValidString(code) {
		return nil, errors.New("JavaScript source must be UTF-8")
	}
	engine, err := loadGuest()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// The guest gets no mounts, environment, arguments, inherited streams,
	// system clock or host entropy. Anonymous instances allow concurrent runs.
	module, err := engine.runtime.InstantiateModule(ctx, engine.compiled, wazero.NewModuleConfig().
		WithName("").WithStartFunctions("_initialize"))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("initialize JavaScript guest: %w", err)
	}
	defer module.Close(context.Background())

	budget := guestBudget{ctx, timeLimit}
	ptr, err := budget.run(module.ExportedFunction("codemode_buffer"))
	if err != nil {
		return nil, err
	}
	buffer := uint32(ptr)
	memory := module.Memory()
	source := "\"use strict\";\n" + code
	if !memory.WriteString(buffer, source) {
		return nil, errors.New("invalid JavaScript source buffer")
	}
	result, err := budget.run(module.ExportedFunction("codemode_start"), uint64(len(source)))
	for calls := 0; ; calls++ {
		if err != nil {
			return nil, err
		}
		size, status := uint32(result), uint32(result>>32)
		switch status {
		case guestDone:
			data, ok := readFrame(memory, buffer, size, maxResult)
			if !ok || !utf8.Valid(data) || !json.Valid(data) {
				return nil, errors.New("invalid JSON result from JavaScript guest")
			}
			return append(json.RawMessage(nil), data...), nil
		case guestFailed:
			data, ok := readFrame(memory, buffer, size, maxMessage)
			if !ok {
				return nil, errors.New("invalid error from JavaScript guest")
			}
			return nil, fmt.Errorf("%w: %s", ErrJavaScript, strings.ToValidUTF8(string(data), "�"))
		case guestUnsettled:
			return nil, errors.New("JavaScript finished with an unresolved promise")
		case guestCallLimit:
			return nil, errors.New("JavaScript api.call limit exceeded")
		case guestResultLimit:
			return nil, errors.New("JavaScript result exceeds 512 KiB")
		case guestCall:
			if calls >= maxCalls {
				return nil, errors.New("JavaScript api.call limit exceeded")
			}
			data, ok := readFrame(memory, buffer, size, 4+maxName+maxMessage)
			if !ok {
				return nil, errors.New("invalid call frame from JavaScript guest")
			}
			name, args, err := decodeCall(data)
			if err != nil {
				return nil, err
			}
			response, rejected, err := invoke(ctx, call, name, args)
			if err != nil {
				return nil, err
			}
			if !memory.Write(buffer, response) {
				return nil, errors.New("invalid JavaScript response buffer")
			}
			result, err = budget.run(module.ExportedFunction("codemode_resume"), uint64(len(response)), rejected)
			if err != nil {
				return nil, err
			}
		default:
			return nil, errors.New("invalid status from JavaScript guest")
		}
	}
}

func readFrame(memory api.Memory, offset, size, limit uint32) ([]byte, bool) {
	if size > limit {
		return nil, false
	}
	return memory.Read(offset, size)
}

func decodeCall(data []byte) (string, json.RawMessage, error) {
	if len(data) >= 4 {
		size := int(binary.LittleEndian.Uint32(data))
		if size > 0 && size <= maxName && 4+size < len(data) {
			name, args := string(data[4:4+size]), data[4+size:]
			if utf8.ValidString(name) && !strings.ContainsRune(name, 0) && len(args) <= maxMessage && utf8.Valid(args) && json.Valid(args) {
				// The callback may keep args after returning. Never hand it a
				// view of the shared guest buffer.
				return name, append(json.RawMessage(nil), args...), nil
			}
		}
	}
	return "", nil, errors.New("invalid api.call request from JavaScript guest")
}

func invoke(ctx context.Context, call func(context.Context, string, json.RawMessage) (any, error), name string, args json.RawMessage) ([]byte, uint64, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if call == nil {
		return []byte("api.call is unavailable"), 1, nil
	}
	value, err := call(ctx, name, args)
	if ctx.Err() != nil {
		return nil, 0, ctx.Err()
	}
	if err != nil {
		message := err.Error()
		if len(message) > maxMessage {
			return []byte("api.call failed (error exceeds 256 KiB)"), 1, nil
		}
		return []byte(message), 1, nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return []byte("api.call result must be JSON-serializable"), 1, nil
	}
	if len(data) > maxMessage {
		return []byte("api.call result exceeds 256 KiB"), 1, nil
	}
	return data, 0, nil
}

type guestBudget struct {
	ctx       context.Context
	remaining time.Duration
}

func (budget *guestBudget) run(fn api.Function, args ...uint64) (uint64, error) {
	if err := budget.ctx.Err(); err != nil {
		return 0, err
	}
	if budget.remaining <= 0 {
		return 0, ErrTimeLimit
	}
	start := time.Now()
	ctx, cancel := context.WithDeadline(budget.ctx, start.Add(budget.remaining))
	values, err := fn.Call(ctx, args...)
	stepErr := ctx.Err()
	cancel()
	budget.remaining -= time.Since(start)
	if err := budget.ctx.Err(); err != nil {
		return 0, err
	}
	if stepErr == context.DeadlineExceeded || budget.remaining <= 0 {
		return 0, ErrTimeLimit
	}
	if err != nil {
		return 0, fmt.Errorf("JavaScript guest failed: %w", err)
	}
	return values[0], nil
}
