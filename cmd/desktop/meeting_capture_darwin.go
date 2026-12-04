//go:build darwin && cgo

package main

/*
#cgo CFLAGS: -x objective-c -fblocks
#cgo LDFLAGS: -framework AudioToolbox -framework AVFoundation -framework Foundation
#import <AVFoundation/AVFoundation.h>
#include <AudioToolbox/AudioToolbox.h>
#include <pthread.h>
#include <stdatomic.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

#define MEETING_MIC_RATE 16000
#define MEETING_MIC_PACKET 320
#define MEETING_RING_SAMPLES (2 * MEETING_MIC_RATE)

// A standalone binary may lack an Info.plist. Calling the TCC prompt
// without the usage description can terminate the process.
static bool meetingMicUsageDescription(void) {
    @autoreleasepool {
        id purpose = [[NSBundle mainBundle] objectForInfoDictionaryKey:@"NSMicrophoneUsageDescription"];
        return [purpose isKindOfClass:[NSString class]] && [purpose length] != 0;
    }
}

// TCC owns the prompt. Cancellation simply stops waiting; its late completion
// cannot open a microphone or call into a dead Go recorder.
static atomic_bool meetingPermissionPending;
static int meetingMicPermission(void) {
    @autoreleasepool {
        AVAuthorizationStatus status = [AVCaptureDevice authorizationStatusForMediaType:AVMediaTypeAudio];
        if (status == AVAuthorizationStatusAuthorized) return 1;
        if (status != AVAuthorizationStatusNotDetermined) return -1;
        if (!atomic_exchange(&meetingPermissionPending, true)) {
            [AVCaptureDevice requestAccessForMediaType:AVMediaTypeAudio completionHandler:^(BOOL granted) {
                atomic_store(&meetingPermissionPending, false);
            }];
        }
        return 0;
    }
}

typedef struct {
    AudioQueueRef queue;
    pthread_mutex_t mu;
    int16_t data[MEETING_RING_SAMPLES];
    uint32_t readAt, pending;
    OSStatus error;
    bool stopping;
} MeetingMic;

static void meetingMicCallback(void *context, AudioQueueRef queue, AudioQueueBufferRef buffer,
        const AudioTimeStamp *stamp, UInt32 packets, const AudioStreamPacketDescription *descriptions) {
    MeetingMic *mic = context;
    pthread_mutex_lock(&mic->mu);
    if (!mic->error) {
        uint32_t count = buffer->mAudioDataByteSize / sizeof(int16_t);
        if (count > MEETING_RING_SAMPLES - mic->pending) {
            mic->error = -1;
        } else {
            uint32_t head = (mic->readAt + mic->pending) % MEETING_RING_SAMPLES;
            uint32_t n = MEETING_RING_SAMPLES - head;
            if (n > count) n = count;
            const int16_t *in = buffer->mAudioData;
            memcpy(mic->data + head, in, n * sizeof(int16_t));
            if (count > n) memcpy(mic->data, in + n, (count - n) * sizeof(int16_t));
            mic->pending += count;
            if (!mic->stopping) mic->error = AudioQueueEnqueueBuffer(queue, buffer, 0, NULL);
        }
    }
    pthread_mutex_unlock(&mic->mu);
}

static MeetingMic *meetingMicOpen(OSStatus *status) {
    MeetingMic *mic = calloc(1, sizeof(MeetingMic));
    if (!mic) { *status = -1; return NULL; }
    if (pthread_mutex_init(&mic->mu, NULL) != 0) { free(mic); *status = -1; return NULL; }
    const AudioStreamBasicDescription format = {
        .mSampleRate = MEETING_MIC_RATE, .mFormatID = kAudioFormatLinearPCM,
        .mFormatFlags = kLinearPCMFormatFlagIsSignedInteger | kAudioFormatFlagIsPacked,
        .mBytesPerPacket = 2, .mFramesPerPacket = 1, .mBytesPerFrame = 2,
        .mChannelsPerFrame = 1, .mBitsPerChannel = 16,
    };
    *status = AudioQueueNewInput(&format, meetingMicCallback, mic, NULL, NULL, 0, &mic->queue);
    if (*status == noErr) {
        AudioStreamBasicDescription actual = {0};
        UInt32 actualSize = sizeof(actual);
        *status = AudioQueueGetProperty(mic->queue, kAudioQueueProperty_StreamDescription, &actual, &actualSize);
        if (*status == noErr && (actual.mSampleRate != MEETING_MIC_RATE || actual.mFormatID != kAudioFormatLinearPCM ||
                  actual.mChannelsPerFrame != 1 || actual.mBitsPerChannel != 16 || actual.mBytesPerFrame != 2 ||
                  !(actual.mFormatFlags & kLinearPCMFormatFlagIsSignedInteger) ||
                  (actual.mFormatFlags & kAudioFormatFlagIsBigEndian))) *status = kAudioQueueErr_InvalidPropertyValue;
        for (int i = 0; i < 4 && *status == noErr; i++) {
            AudioQueueBufferRef buffer;
            *status = AudioQueueAllocateBuffer(mic->queue, MEETING_MIC_PACKET * sizeof(int16_t), &buffer);
            if (*status == noErr) *status = AudioQueueEnqueueBuffer(mic->queue, buffer, 0, NULL);
        }
        if (*status == noErr) *status = AudioQueueStart(mic->queue, NULL);
    }
    if (*status != noErr) {
        if (mic->queue) AudioQueueDispose(mic->queue, true);
        pthread_mutex_destroy(&mic->mu);
        free(mic);
        return NULL;
    }
    return mic;
}

static uint32_t meetingMicRead(MeetingMic *mic, int16_t *out, uint32_t capacity, OSStatus *error) {
    pthread_mutex_lock(&mic->mu);
    uint32_t count = mic->pending < capacity ? mic->pending : capacity;
    uint32_t n = MEETING_RING_SAMPLES - mic->readAt;
    if (n > count) n = count;
    memcpy(out, mic->data + mic->readAt, n * sizeof(int16_t));
    memcpy(out + n, mic->data, (count - n) * sizeof(int16_t));
    mic->readAt = (mic->readAt + count) % MEETING_RING_SAMPLES;
    mic->pending -= count;
    *error = mic->error;
    pthread_mutex_unlock(&mic->mu);
    return count;
}

static void meetingMicStop(MeetingMic *mic) {
    pthread_mutex_lock(&mic->mu);
    mic->stopping = true;
    pthread_mutex_unlock(&mic->mu);
    // Synchronous disposal stops callbacks before the ring can be freed.
    AudioQueueStop(mic->queue, true);
    AudioQueueDispose(mic->queue, true);
}

static void meetingMicFree(MeetingMic *mic) {
    pthread_mutex_destroy(&mic->mu);
    free(mic);
}
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"time"
	"unsafe"
)

func desktopMeetingCaptureSupported() bool { return bool(C.meetingMicUsageDescription()) }

type darwinMeetingMic struct {
	samples chan []int16
	errors  chan error
	stop    chan struct{}
	done    chan struct{}
}

func openDesktopMeetingMic(ctx context.Context) (desktopMeetingMic, error) {
	if !desktopMeetingCaptureSupported() {
		return nil, errDesktopMeetingUnsupported
	}
	permission, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		if err := permission.Err(); err != nil {
			return nil, err
		}
		status := C.meetingMicPermission()
		if status > 0 {
			break
		}
		if status < 0 {
			return nil, errors.New("allow Spool to use the microphone in macOS System Settings")
		}
		select {
		case <-permission.Done():
			return nil, permission.Err()
		case <-tick.C:
		}
	}
	if err := permission.Err(); err != nil {
		return nil, err
	}
	var status C.OSStatus
	native := C.meetingMicOpen(&status)
	if native == nil {
		return nil, fmt.Errorf("could not open the macOS microphone (%d)", int32(status))
	}
	if err := permission.Err(); err != nil {
		C.meetingMicStop(native)
		C.meetingMicFree(native)
		return nil, err
	}
	mic := &darwinMeetingMic{samples: make(chan []int16, 33), errors: make(chan error, 1), stop: make(chan struct{}), done: make(chan struct{})}
	go mic.run(native)
	return mic, nil
}

func (m *darwinMeetingMic) Samples() <-chan []int16 { return m.samples }
func (m *darwinMeetingMic) Errors() <-chan error    { return m.errors }
func (m *darwinMeetingMic) Close()                  { close(m.stop); <-m.done }

func (m *darwinMeetingMic) run(native *C.MeetingMic) {
	defer close(m.done)
	defer close(m.samples)
	defer close(m.errors)
	defer C.meetingMicFree(native)
	tick := time.NewTicker(40 * time.Millisecond)
	defer tick.Stop()
	lastAudio := time.Now()
	pcm := make([]int16, 2*desktopMeetingRate)
	read := func() ([]int16, error) {
		// Make a Go-owned batch from the native ring before publishing it.
		var status C.OSStatus
		n := int(C.meetingMicRead(native, (*C.int16_t)(unsafe.Pointer(&pcm[0])), C.uint32_t(len(pcm)), &status))
		var err error
		if status != 0 {
			err = fmt.Errorf("macOS microphone input stopped (%d)", int32(status))
		}
		return append([]int16(nil), pcm[:n]...), err
	}
	finish := func(batch []int16, err error) {
		C.meetingMicStop(native)
		tail, tailErr := read()
		// Only this goroutine sends, and normal ticks leave one slot free.
		// The controller drains after Close returns, so combine the final PCM.
		if batch = append(batch, tail...); len(batch) != 0 {
			m.samples <- batch
		}
		if err = errors.Join(err, tailErr); err != nil {
			m.errors <- err
		}
	}
	for {
		select {
		case <-m.stop:
			finish(nil, nil)
			return
		case <-tick.C:
			batch, err := read()
			if err != nil {
				finish(batch, err)
				return
			}
			if len(batch) != 0 {
				if len(m.samples) >= cap(m.samples)-1 {
					finish(batch, errors.New("the microphone could not keep up with local storage"))
					return
				}
				m.samples <- batch
				lastAudio = time.Now()
			} else if time.Since(lastAudio) > 5*time.Second {
				finish(nil, errors.New("the microphone stopped supplying audio"))
				return
			}
		}
	}
}
