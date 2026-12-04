//go:build windows && (amd64 || arm64)

package main

import (
	"context"
	"errors"
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	windowsMeetingCaptureFlow   = 1          // EDataFlow.eCapture
	windowsMeetingDefaultRole   = 0          // ERole.eConsole (default recording, not communications)
	windowsMeetingSharedMode    = 0          // AUDCLNT_SHAREMODE_SHARED
	windowsMeetingBufferHNS     = 10_000_000 // 1 s，单位为 100 ns
	windowsMeetingQualitySRC    = 0x08000000
	windowsMeetingConvertPCM    = 0x80000000
	windowsMeetingDiscontinuity = 0x1
	windowsMeetingSilent        = 0x2
	windowsMeetingMaxFrames     = 2 * desktopMeetingRate
)

var (
	windowsMeetingCoCreateInstance = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")
	windowsMeetingEnumeratorClass  = windows.GUID{Data1: 0xbcde0395, Data2: 0xe52f, Data3: 0x467c, Data4: [8]byte{0x8e, 0x3d, 0xc4, 0x57, 0x92, 0x91, 0x69, 0x2e}}
	windowsMeetingEnumeratorIID    = windows.GUID{Data1: 0xa95664d2, Data2: 0x9614, Data3: 0x4f35, Data4: [8]byte{0xa7, 0x46, 0xde, 0x8d, 0xb6, 0x36, 0x17, 0xe6}}
	windowsMeetingAudioClientIID   = windows.GUID{Data1: 0x1cb9ad4c, Data2: 0xdbfa, Data3: 0x4c32, Data4: [8]byte{0xb1, 0x78, 0xc2, 0xf5, 0x68, 0xa7, 0x03, 0xb2}}
	windowsMeetingCaptureClientIID = windows.GUID{Data1: 0xc8adbd64, Data2: 0xe71e, Data3: 0x48a0, Data4: [8]byte{0xa4, 0xde, 0x18, 0x5c, 0x39, 0x5c, 0xd3, 0x17}}
)

// COM vtables in Windows SDK order; unnamed slots are not called.
type windowsMeetingIUnknown struct {
	_, _, release uintptr
}

type windowsMeetingEnumerator struct {
	vt *struct {
		windowsMeetingIUnknown
		_, getDefaultAudioEndpoint uintptr
	}
}

type windowsMeetingEndpoint struct {
	vt *struct {
		windowsMeetingIUnknown
		activate uintptr
	}
}

type windowsMeetingAudioClient struct {
	vt *struct {
		windowsMeetingIUnknown
		initialize, getBufferSize, _, _, _, _, _, start, stop, _, _, getService uintptr
	}
}

type windowsMeetingCaptureClient struct {
	vt *struct {
		windowsMeetingIUnknown
		getBuffer, releaseBuffer uintptr
	}
}

// WAVEFORMATEX member offsets match the native packed struct. The compiler's
// trailing padding is not read by Windows and cbSize declares no extra bytes.
type windowsMeetingWaveFormat struct {
	tag, channels     uint16
	rate, bytesPerSec uint32
	blockAlign, bits  uint16
	extraBytes        uint16
}

type windowsMeetingAudio struct {
	client  *windowsMeetingAudioClient
	capture *windowsMeetingCaptureClient
	frames  uint32
	seenPCM bool
}

func openWindowsMeetingAudio(ctx context.Context) (*windowsMeetingAudio, error) {
	var enumerator *windowsMeetingEnumerator
	hr, _, _ := windowsMeetingCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&windowsMeetingEnumeratorClass)), 0, windows.CLSCTX_INPROC_SERVER,
		uintptr(unsafe.Pointer(&windowsMeetingEnumeratorIID)), uintptr(unsafe.Pointer(&enumerator)))
	if err := windowsMeetingAudioResult("initialize the Windows audio device enumerator", uint32(hr)); err != nil {
		return nil, err
	}
	if enumerator == nil {
		return nil, errors.New("Windows did not provide an audio device enumerator")
	}
	defer windowsMeetingCOMCall(enumerator.vt.release, uintptr(unsafe.Pointer(enumerator)))
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var endpoint *windowsMeetingEndpoint
	hr32 := windowsMeetingCOMCall(enumerator.vt.getDefaultAudioEndpoint, uintptr(unsafe.Pointer(enumerator)),
		windowsMeetingCaptureFlow, windowsMeetingDefaultRole, uintptr(unsafe.Pointer(&endpoint)))
	if err := windowsMeetingAudioResult("find the default Windows microphone", hr32); err != nil {
		return nil, err
	}
	if endpoint == nil {
		return nil, errors.New("Windows did not provide a default microphone; select a default input device in Windows Sound settings")
	}
	defer windowsMeetingCOMCall(endpoint.vt.release, uintptr(unsafe.Pointer(endpoint)))
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var client *windowsMeetingAudioClient
	hr32 = windowsMeetingCOMCall(endpoint.vt.activate, uintptr(unsafe.Pointer(endpoint)),
		uintptr(unsafe.Pointer(&windowsMeetingAudioClientIID)), windows.CLSCTX_INPROC_SERVER, 0, uintptr(unsafe.Pointer(&client)))
	if err := windowsMeetingAudioResult("activate the default Windows microphone", hr32); err != nil {
		return nil, err
	}
	if client == nil {
		return nil, errors.New("Windows did not activate the default microphone")
	}
	audio := &windowsMeetingAudio{client: client}
	if err := audio.configure(ctx); err != nil {
		audio.close()
		return nil, err
	}
	return audio, nil
}

func (a *windowsMeetingAudio) configure(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// The shared-mode audio engine converts the selected microphone to the
	// recorder's format. Do not switch endpoints or start a loopback stream.
	format := windowsMeetingWaveFormat{tag: 1, channels: 1, rate: desktopMeetingRate,
		bytesPerSec: desktopMeetingRate * 2, blockAlign: 2, bits: 16}
	client := a.client
	// WASAPI 的共享事件模式要求时长和周期都为 0。使用定时轮询，
	// 让调度短暂延迟时仍能从较大的共享缓冲区取回完整音频。
	hr := windowsMeetingCOMCall(client.vt.initialize, uintptr(unsafe.Pointer(client)), windowsMeetingSharedMode,
		windowsMeetingQualitySRC|windowsMeetingConvertPCM, windowsMeetingBufferHNS, 0, uintptr(unsafe.Pointer(&format)), 0)
	if err := windowsMeetingAudioResult("configure the default Windows microphone", hr); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var frames uint32
	hr = windowsMeetingCOMCall(client.vt.getBufferSize, uintptr(unsafe.Pointer(client)), uintptr(unsafe.Pointer(&frames)))
	if err := windowsMeetingAudioResult("get the Windows microphone buffer size", hr); err != nil {
		return err
	}
	if frames == 0 || frames > windowsMeetingMaxFrames {
		return errors.New("the Windows microphone reported an invalid buffer size")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var capture *windowsMeetingCaptureClient
	hr = windowsMeetingCOMCall(client.vt.getService, uintptr(unsafe.Pointer(client)),
		uintptr(unsafe.Pointer(&windowsMeetingCaptureClientIID)), uintptr(unsafe.Pointer(&capture)))
	if err := windowsMeetingAudioResult("get the Windows microphone capture stream", hr); err != nil {
		return err
	}
	if capture == nil {
		return errors.New("Windows did not provide the microphone capture stream")
	}
	a.capture, a.frames = capture, frames
	return nil
}

func (a *windowsMeetingAudio) start() error {
	return windowsMeetingAudioResult("start the Windows microphone", windowsMeetingCOMCall(a.client.vt.start, uintptr(unsafe.Pointer(a.client))))
}

func (a *windowsMeetingAudio) stop() error {
	return windowsMeetingAudioResult("stop the Windows microphone", windowsMeetingCOMCall(a.client.vt.stop, uintptr(unsafe.Pointer(a.client))))
}

func (a *windowsMeetingAudio) close() {
	if a.capture != nil {
		windowsMeetingCOMCall(a.capture.vt.release, uintptr(unsafe.Pointer(a.capture)))
	}
	windowsMeetingCOMCall(a.client.vt.release, uintptr(unsafe.Pointer(a.client)))
}

// read copies one packet into Go-owned memory while WASAPI still owns the
// corresponding buffer. No native pointer is sent across the sample channel.
func (a *windowsMeetingAudio) read(limit uint32) ([]int16, error) {
	var data *int16
	var frames, flags uint32
	capture := a.capture
	hr := windowsMeetingCOMCall(capture.vt.getBuffer, uintptr(unsafe.Pointer(capture)),
		uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&frames)), uintptr(unsafe.Pointer(&flags)), 0, 0)
	if err := windowsMeetingAudioResult("read Windows microphone audio", hr); err != nil {
		return nil, err
	}
	if frames == 0 {
		return nil, nil
	}
	pcm, err := a.copyPacket(data, frames, flags, limit)
	// ReleaseBuffer(0) abandons a packet without consuming it. Use this when
	// the packet was rejected; the stream will stop rather than resuming reads.
	hr = windowsMeetingCOMCall(capture.vt.releaseBuffer, uintptr(unsafe.Pointer(capture)), uintptr(len(pcm)))
	if err == nil {
		err = windowsMeetingAudioResult("release the Windows microphone packet", hr)
	}
	return pcm, err
}

func (a *windowsMeetingAudio) copyPacket(data *int16, frames, flags, limit uint32) ([]int16, error) {
	if frames > limit || frames > windowsMeetingMaxFrames || (data == nil && flags&windowsMeetingSilent == 0) {
		return nil, errors.New("the Windows microphone returned an invalid audio packet")
	}
	// A discontinuity on the first packet does not break any audio already
	// delivered. Subsequent gaps must interrupt instead of compressing time.
	if a.seenPCM && flags&windowsMeetingDiscontinuity != 0 {
		return nil, errors.New("Windows microphone input lost audio; the recording was interrupted")
	}
	a.seenPCM = true
	pcm := make([]int16, frames)
	if flags&windowsMeetingSilent == 0 {
		copy(pcm, unsafe.Slice(data, frames))
	}
	return pcm, nil
}

func drainWindowsMeetingAudio(audio windowsMeetingPackets, remaining uint32, tail []int16) ([]int16, error) {
	for {
		pcm, err := audio.read(remaining)
		tail = append(tail, pcm...)
		if err != nil || len(pcm) == 0 {
			return tail, err
		}
		remaining -= uint32(len(pcm))
	}
}

// uintptr parameters originate in direct unsafe.Pointer conversions. Keep Go
// storage alive and non-moving for the synchronous call; no COM call retains it.
//
//go:uintptrescapes
func windowsMeetingCOMCall(method uintptr, args ...uintptr) uint32 {
	hr, _, _ := syscall.SyscallN(method, args...)
	return uint32(hr)
}

func windowsMeetingAudioResult(operation string, hr uint32) error {
	if int32(hr) >= 0 {
		return nil
	}
	var detail string
	switch hr {
	case uint32(windows.E_ACCESSDENIED), 0x800704ec: // HRESULT_FROM_WIN32(ERROR_ACCESS_DISABLED_BY_POLICY)
		detail = "; check Microphone access and Let desktop apps access your microphone in Windows Settings"
	case 0x80070490: // HRESULT_FROM_WIN32(ERROR_NOT_FOUND)
		detail = "; select a default input device in Windows Sound settings and check Windows microphone privacy settings"
	case 0x88890004, 0x8889000f, 0x88890026: // DEVICE_INVALIDATED, ENDPOINT_CREATE_FAILED, RESOURCES_INVALIDATED
		detail = "; the selected input is no longer available"
	case 0x88890008: // UNSUPPORTED_FORMAT
		detail = "; the selected input does not support recording in the required format"
	case 0x8889000a: // DEVICE_IN_USE
		detail = "; the selected input is in use by another application"
	case 0x88890010: // SERVICE_NOT_RUNNING
		detail = "; the Windows Audio service is not running"
	}
	return fmt.Errorf("could not %s (0x%08x)%s", operation, hr, detail)
}
