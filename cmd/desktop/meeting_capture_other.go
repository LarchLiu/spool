//go:build (!darwin && !windows && !linux) || (darwin && !cgo) || ((windows || linux) && !amd64 && !arm64)

package main

import "context"

func desktopMeetingCaptureSupported() bool { return false }

func openDesktopMeetingMic(context.Context) (desktopMeetingMic, error) {
	return nil, errDesktopMeetingUnsupported
}
