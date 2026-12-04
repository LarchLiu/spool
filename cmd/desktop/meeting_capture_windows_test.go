//go:build windows && (amd64 || arm64)

package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestWindowsMeetingCancelledOpen(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if mic, err := openDesktopMeetingMic(ctx); mic != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled open returned %v, %v", mic, err)
	}
}

func TestWindowsMeetingPCM(t *testing.T) {
	var a windowsMeetingAudio
	input := []int16{-32768, 73, 32767}
	pcm, err := a.copyPacket(&input[0], 3, windowsMeetingDiscontinuity, 3)
	input[0] = 0
	if err != nil || !slices.Equal(pcm, []int16{-32768, 73, 32767}) {
		t.Fatalf("first packet did not provide independent signed PCM: %v, %v", pcm, err)
	}
	pcm, err = a.copyPacket(nil, 2, windowsMeetingSilent, 2)
	if err != nil || !slices.Equal(pcm, []int16{0, 0}) {
		t.Fatalf("silent packet did not preserve its duration: %v, %v", pcm, err)
	}
	if pcm, err := a.copyPacket(&input[0], 3, windowsMeetingDiscontinuity, 3); pcm != nil || err == nil {
		t.Fatalf("discontinuous audio was not rejected: %v, %v", pcm, err)
	}
	if pcm, err := a.copyPacket(&input[0], 3, 0, 2); pcm != nil || err == nil {
		t.Fatalf("packet larger than the native buffer was not rejected: %v, %v", pcm, err)
	}
	if pcm, err := a.copyPacket(nil, 1, 0, 1); pcm != nil || err == nil {
		t.Fatalf("missing PCM data was not rejected: %v, %v", pcm, err)
	}
}

func TestWindowsMeetingAudioErrors(t *testing.T) {
	for _, tt := range []struct {
		hr   uint32
		want string
	}{
		{uint32(windows.S_FALSE), ""}, // Stop on an already stopped stream
		{0x08890001, ""},              // No capture packet currently ready
		{uint32(windows.E_ACCESSDENIED), "Let desktop apps access your microphone"},
		{0x800704ec, "Windows Settings"},
		{0x80070490, "select a default input device"},
		{0x88890004, "selected input is no longer available"},
	} {
		err := windowsMeetingAudioResult("open the Windows microphone", tt.hr)
		if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("HRESULT 0x%08x returned %v; want %q", tt.hr, err, tt.want)
		}
	}
}

func TestWindowsMeetingNativeLayout(t *testing.T) {
	var format windowsMeetingWaveFormat
	if unsafe.Offsetof(format.rate) != 4 || unsafe.Offsetof(format.bytesPerSec) != 8 ||
		unsafe.Offsetof(format.blockAlign) != 12 || unsafe.Offsetof(format.bits) != 14 || unsafe.Offsetof(format.extraBytes) != 16 {
		t.Fatal("incompatible WAVEFORMATEX layout")
	}
}

type windowsMeetingTestPackets struct {
	readPackets [][]int16
	stopPackets [][]int16
	readErr     error
	stopped     bool
}

func (a *windowsMeetingTestPackets) read(limit uint32) ([]int16, error) {
	if len(a.readPackets) == 0 {
		if a.stopped {
			return nil, nil
		}
		return nil, a.readErr
	}
	pcm := a.readPackets[0]
	a.readPackets = a.readPackets[1:]
	if uint32(len(pcm)) > limit {
		return nil, errors.New("test packet exceeds requested limit")
	}
	return pcm, nil
}

func (a *windowsMeetingTestPackets) stop() error {
	a.stopped = true
	a.readPackets = a.stopPackets
	return nil
}

func TestWindowsMeetingStopDrainsWithoutConsumer(t *testing.T) {
	for _, test := range []struct {
		name    string
		packets *windowsMeetingTestPackets
		cancel  bool
		want    [][]int16
		wantErr error
	}{
		{name: "cancelled", packets: &windowsMeetingTestPackets{stopPackets: [][]int16{{1, 2}, {3}}}, cancel: true, want: [][]int16{{1, 2, 3}}},
		{name: "overflow", packets: &windowsMeetingTestPackets{readPackets: [][]int16{{1}, {2}}, stopPackets: [][]int16{{3, 4}}}, want: [][]int16{{1}, {2, 3, 4}}, wantErr: errWindowsMeetingMicBackpressure},
		{name: "packet error", packets: &windowsMeetingTestPackets{readPackets: [][]int16{{1}}, stopPackets: [][]int16{{3, 4}}, readErr: context.Canceled}, want: [][]int16{{1}}, wantErr: context.Canceled},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if test.cancel {
				cancel()
			}
			m := &windowsMeetingMic{samples: make(chan []int16, 2), errors: make(chan error, 1), cancel: cancel, done: make(chan struct{})}
			go func() {
				defer close(m.done)
				defer close(m.samples)
				defer close(m.errors)
				m.record(ctx, test.packets, 4)
			}()
			select {
			case <-m.done:
			case <-time.After(2 * time.Second):
				t.Fatal("recording did not stop without a sample consumer")
			}
			m.Close()
			m.Close()
			var got [][]int16
			for pcm := range m.Samples() {
				got = append(got, pcm)
			}
			if !test.packets.stopped || !slices.EqualFunc(got, test.want, slices.Equal[[]int16, int16]) {
				t.Fatalf("stop drained %v (stopped=%t), want %v", got, test.packets.stopped, test.want)
			}
			if err := <-m.Errors(); !errors.Is(err, test.wantErr) {
				t.Fatalf("capture error = %v, want %v", err, test.wantErr)
			}
		})
	}
}
