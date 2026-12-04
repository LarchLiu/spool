//go:build windows && (amd64 || arm64)

package main

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const (
	windowsMeetingMicQueue     = 128
	windowsMeetingMicPoll      = 20 * time.Millisecond
	windowsMeetingMicStall     = 5 * time.Second
	windowsMeetingMicOpenLimit = 10 * time.Second
)

// A synchronous Windows audio call may outlive cancellation. Do not start
// another native worker until that call returns and the old device is released.
var windowsMeetingMicSlot = make(chan struct{}, 1)

var errWindowsMeetingMicBackpressure = errors.New("the microphone could not keep up with local storage")

func desktopMeetingCaptureSupported() bool { return true }

type windowsMeetingMic struct {
	samples chan []int16
	errors  chan error
	cancel  context.CancelFunc
	done    chan struct{}
}

func openDesktopMeetingMic(ctx context.Context) (desktopMeetingMic, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case windowsMeetingMicSlot <- struct{}{}:
	default:
		return nil, errors.New("the Windows microphone is busy or still being released; try again")
	}

	capture, cancel := context.WithCancel(ctx)
	startup, stopStartup := context.WithTimeout(capture, windowsMeetingMicOpenLimit)
	defer stopStartup()
	m := &windowsMeetingMic{samples: make(chan []int16, windowsMeetingMicQueue), errors: make(chan error, 1), cancel: cancel, done: make(chan struct{})}
	ready := make(chan error, 1)
	go func() {
		err := m.run(startup, capture, ready)
		<-windowsMeetingMicSlot
		close(m.errors)
		close(m.samples)
		close(m.done)
		if err != nil {
			ready <- err
		}
	}()
	select {
	case err := <-ready:
		if err != nil {
			cancel()
			return nil, err
		}
		if startup.Err() == nil {
			return m, nil
		}
	case <-startup.Done():
	}
	cancel()
	return nil, fmt.Errorf("could not open the Windows microphone: %w", startup.Err())
}

func (m *windowsMeetingMic) Samples() <-chan []int16 { return m.samples }
func (m *windowsMeetingMic) Errors() <-chan error    { return m.errors }

func (m *windowsMeetingMic) Close() {
	m.cancel()
	<-m.done
}

func (m *windowsMeetingMic) run(startup, ctx context.Context, ready chan<- error) error {
	if err := startup.Err(); err != nil {
		return err
	}
	// Use one COM apartment/thread for the stream's entire lifetime, including
	// each GetBuffer/ReleaseBuffer pair and releasing the native interfaces.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_MULTITHREADED); err != nil && !errors.Is(err, syscall.Errno(windows.S_FALSE)) {
		// x/sys also reports S_FALSE (1) as an error; that is a successful
		// initialization and still needs a matching CoUninitialize.
		return fmt.Errorf("could not initialize Windows audio: %w", err)
	}
	defer windows.CoUninitialize()

	audio, err := openWindowsMeetingAudio(startup)
	if err != nil {
		return err
	}
	defer audio.close()
	if err := startup.Err(); err != nil {
		return err
	}
	if err := audio.start(); err != nil {
		return err
	}
	if err := startup.Err(); err != nil {
		_ = audio.stop()
		return err
	}
	ready <- nil
	m.record(ctx, audio, audio.frames)
	return nil
}

// The recording loop owns the native client and is the sole sample producer.
type windowsMeetingPackets interface {
	read(limit uint32) ([]int16, error)
	stop() error
}

func (m *windowsMeetingMic) record(ctx context.Context, audio windowsMeetingPackets, frames uint32) {
	tail, captureErr := m.capture(ctx, audio, frames)
	// Stop (not Reset) freezes the stream without flushing buffered packets.
	// Drain them before releasing the interfaces, but never join audio across a
	// discontinuity or a failed packet read.
	if err := audio.stop(); err != nil {
		if captureErr == nil {
			captureErr = err
		}
	} else if captureErr == nil || errors.Is(captureErr, errWindowsMeetingMicBackpressure) {
		var err error
		tail, err = drainWindowsMeetingAudio(audio, frames, tail)
		if captureErr == nil {
			captureErr = err
		}
	}
	if len(tail) != 0 {
		m.samples <- tail // capture always reserves one slot for this batch
	}
	if captureErr != nil {
		m.errors <- captureErr
	}
}

func (m *windowsMeetingMic) capture(ctx context.Context, audio windowsMeetingPackets, frames uint32) ([]int16, error) {
	lastAudio := time.Now()
	tick := time.NewTicker(windowsMeetingMicPoll)
	defer tick.Stop()
	for ctx.Err() == nil {
		// 一次轮询可能有多个包，尤其是线程经历短暂调度停顿后。
		for ctx.Err() == nil {
			pcm, err := audio.read(frames)
			if len(pcm) > 0 {
				if len(m.samples) >= cap(m.samples)-1 {
					if err == nil {
						err = errWindowsMeetingMicBackpressure
					}
					return pcm, err
				}
				m.samples <- pcm
				lastAudio = time.Now()
			}
			if err != nil {
				return nil, err
			}
			if len(pcm) == 0 {
				break
			}
		}
		if ctx.Err() == nil && time.Since(lastAudio) > windowsMeetingMicStall {
			return nil, errors.New("the Windows microphone stopped supplying audio; check the default input and microphone privacy settings")
		}
		select {
		case <-ctx.Done():
			return nil, nil
		case <-tick.C:
		}
	}
	return nil, nil
}
