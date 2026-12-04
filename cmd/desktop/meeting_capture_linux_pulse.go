//go:build linux && (amd64 || arm64)

package main

import (
	"fmt"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

const (
	linuxPulseContextNoAutospawn = 0x0001
	linuxPulseContextReady       = 4
	linuxPulseStreamReady        = 2
	linuxPulseStreamStartCorked  = 0x0001
	linuxPulseStreamDontMove     = 0x0200
	linuxPulseStreamAdjust       = 0x2000
	linuxPulseOperationRunning   = 0
	linuxPulseFormatS16LE        = 3
	linuxPulseInvalidIndex       = ^uint32(0)
)

// Public libpulse C ABI types. C enums/ints are 32-bit, size_t and opaque
// handles are pointer-sized, and pa_channel_map and pa_cvolume hold 32 entries.
type linuxPulseSampleSpec struct {
	format   int32
	rate     uint32
	channels uint8
}

type linuxPulseSourceInfo struct {
	name        *byte
	index       uint32
	description *byte
	sampleSpec  linuxPulseSampleSpec
	channelMap  struct {
		channels  uint8
		positions [32]int32
	}
	ownerModule uint32
	volume      struct {
		channels uint8
		values   [32]uint32
	}
	mute            int32
	monitorSink     uint32
	monitorSinkName *byte
	// Remaining fields are not used.
}

type linuxPulseBufferAttr struct {
	maxLength, targetLength, prebuf, minreq, fragSize uint32
}

type linuxMeetingPulseAPI struct {
	mainloopNew       func() uintptr
	mainloopFree      func(uintptr)
	mainloopGetAPI    func(uintptr) uintptr
	mainloopIterate   func(uintptr, int32, *int32) int32
	contextNew        func(uintptr, string) uintptr
	contextUnref      func(uintptr)
	contextConnect    func(uintptr, string, uint32, uintptr) int32
	contextDisconnect func(uintptr)
	contextState      func(uintptr) int32
	contextErrno      func(uintptr) int32
	contextSourceInfo func(uintptr, string, uintptr, uintptr) uintptr
	strerror          func(int32) string
	streamNew         func(uintptr, string, *linuxPulseSampleSpec, uintptr) uintptr
	streamUnref       func(uintptr)
	streamConnect     func(uintptr, string, *linuxPulseBufferAttr, uint32) int32
	streamState       func(uintptr) int32
	streamDeviceIndex func(uintptr) uint32
	streamDeviceName  func(uintptr) string
	streamSetMoved    func(uintptr, uintptr, uintptr)
	streamCork        func(uintptr, int32, uintptr, uintptr) uintptr
	streamPeek        func(uintptr, *unsafe.Pointer, *uintptr) int32
	streamDrop        func(uintptr) int32
	operationState    func(uintptr) int32
	operationUnref    func(uintptr)

	sourceCallback, movedCallback, corkCallback uintptr
}

// Load lazily on first recording, with an ordinary error for an absent library
// or ABI symbol. Keep the one successfully loaded library and callback set for
// the process: purego callback slots cannot be freed or safely reused per mic.
var loadLinuxMeetingPulse = sync.OnceValues(func() (*linuxMeetingPulseAPI, error) {
	handle, err := purego.Dlopen("libpulse.so.0", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, fmt.Errorf("Linux microphone requires libpulse.so.0: %w", err)
	}
	a := new(linuxMeetingPulseAPI)
	for _, symbol := range []struct {
		name string
		fn   any
	}{
		{"pa_mainloop_new", &a.mainloopNew},
		{"pa_mainloop_free", &a.mainloopFree},
		{"pa_mainloop_get_api", &a.mainloopGetAPI},
		{"pa_mainloop_iterate", &a.mainloopIterate},
		{"pa_context_new", &a.contextNew},
		{"pa_context_unref", &a.contextUnref},
		{"pa_context_connect", &a.contextConnect},
		{"pa_context_disconnect", &a.contextDisconnect},
		{"pa_context_get_state", &a.contextState},
		{"pa_context_errno", &a.contextErrno},
		{"pa_context_get_source_info_by_name", &a.contextSourceInfo},
		{"pa_strerror", &a.strerror},
		{"pa_stream_new", &a.streamNew},
		{"pa_stream_unref", &a.streamUnref},
		{"pa_stream_connect_record", &a.streamConnect},
		{"pa_stream_get_state", &a.streamState},
		{"pa_stream_get_device_index", &a.streamDeviceIndex},
		{"pa_stream_get_device_name", &a.streamDeviceName},
		{"pa_stream_set_moved_callback", &a.streamSetMoved},
		{"pa_stream_cork", &a.streamCork},
		{"pa_stream_peek", &a.streamPeek},
		{"pa_stream_drop", &a.streamDrop},
		{"pa_operation_get_state", &a.operationState},
		{"pa_operation_unref", &a.operationUnref},
	} {
		addr, err := purego.Dlsym(handle, symbol.name)
		if err != nil {
			_ = purego.Dlclose(handle)
			return nil, fmt.Errorf("incompatible Linux microphone library (%s): %w", symbol.name, err)
		}
		purego.RegisterFunc(symbol.fn, addr)
	}
	a.sourceCallback = purego.NewCallback(linuxMeetingPulseSource)
	a.movedCallback = purego.NewCallback(linuxMeetingPulseMoved)
	a.corkCallback = purego.NewCallback(linuxMeetingPulseCork)
	return a, nil
})

// The context handle is a unique token until the context is freed. This avoids
// storing Go pointers in C. Libpulse invokes these callbacks synchronously on
// the sole Go owner of the ordinary mainloop (not on a Pulse worker thread).
var linuxMeetingPulseOwners sync.Map

func linuxMeetingPulseSource(ctx uintptr, info *linuxPulseSourceInfo, end int32, _ uintptr) {
	if v, ok := linuxMeetingPulseOwners.Load(ctx); ok && info != nil && end == 0 {
		c := v.(*linuxMeetingPulseConn)
		c.sourceName = unix.BytePtrToString(info.name)
		c.sourceIndex = info.index
		c.sourceMonitor = info.monitorSink != linuxPulseInvalidIndex || info.monitorSinkName != nil
	}
}

func linuxMeetingPulseMoved(_ uintptr, ctx uintptr) {
	if v, ok := linuxMeetingPulseOwners.Load(ctx); ok {
		v.(*linuxMeetingPulseConn).moved = true
	}
}

func linuxMeetingPulseCork(_ uintptr, success int32, ctx uintptr) {
	if v, ok := linuxMeetingPulseOwners.Load(ctx); ok {
		v.(*linuxMeetingPulseConn).uncorked = success != 0
	}
}
