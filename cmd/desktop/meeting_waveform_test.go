package main

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestDesktopMeetingWaveformShowsQuietSpeechWithoutOverstatingShortPeaks(t *testing.T) {
	var w desktopMeetingWaveform
	pcm := slices.Repeat([]int16{-1024}, desktopMeetingWaveformSamples)
	w.append(pcm[:640])
	if got := w.snapshot(); len(got) != 0 {
		t.Fatalf("partial input produced a complete bucket: %v", got)
	}
	w.append(pcm[640:])
	clear(pcm)
	pcm[0] = -32768
	w.append(pcm)
	w.append(slices.Repeat([]int16{-32768}, len(pcm)))
	clear(pcm)
	w.append(pcm)
	if got := w.snapshot(); !slices.Equal(got, []int{21, 20, 100, 0}) {
		t.Fatalf("levels = %v, want quiet speech, one-sample peak, full scale, silence", got)
	}
	for range desktopMeetingWaveformBars - 2 {
		w.append(pcm)
	}
	w.append(slices.Repeat([]int16{8192}, len(pcm)))
	want := make([]int, desktopMeetingWaveformBars)
	want[len(want)-1] = 65
	if got := w.snapshot(); !slices.Equal(got, want) {
		t.Fatalf("waveform did not retain the newest buckets in order: %v", got)
	}
}

func TestDesktopMeetingWaveformAndActualTimeFreezeOnPause(t *testing.T) {
	factory := newDesktopMeetingTestFactory()
	r := desktopMeetingTestRecorder(t, filepath.Join(t.TempDir(), "recordings"), desktopMeetingTestConfig(factory))
	scope := desktopMeetingTestScope
	if _, err := r.start(t.Context(), scope, &desktopMeetingTestTransport{}, "Waveform"); err != nil {
		t.Fatal(err)
	}
	mic := desktopMeetingReceive(t, factory.opened)
	mic.samples <- slices.Repeat([]int16{4096}, desktopMeetingWaveformSamples)
	desktopMeetingEventually(t, func() bool { return desktopMeetingTestSnapshot(t, r, scope).ElapsedMS == 80 })
	if _, err := r.action(t.Context(), scope, "pause"); err != nil {
		t.Fatal(err)
	}
	paused := desktopMeetingTestSnapshot(t, r, scope)
	if paused.ElapsedMS != 80 || !slices.Equal(paused.Waveform, []int{45}) {
		t.Fatalf("paused = %+v", paused)
	}
	chat := desktopMeetingTestSnapshot(t, r, desktopMeetingScope{scope.Server, scope.Account, ""})
	if len(chat.Waveform) != 0 {
		t.Fatalf("main chat received waveform: %v", chat.Waveform)
	}
	paused.Waveform[0] = 99
	if got := desktopMeetingTestSnapshot(t, r, scope); got.ElapsedMS != 80 || !slices.Equal(got.Waveform, []int{45}) {
		t.Fatalf("paused snapshot changed: %+v", got)
	}
	if _, err := r.action(t.Context(), scope, "resume"); err != nil {
		t.Fatal(err)
	}
	resumed := desktopMeetingReceive(t, factory.opened)
	resumed.samples <- make([]int16, desktopMeetingWaveformSamples)
	desktopMeetingEventually(t, func() bool {
		state := desktopMeetingTestSnapshot(t, r, scope)
		return state.ElapsedMS == 160 && slices.Equal(state.Waveform, []int{45, 0})
	})
}
