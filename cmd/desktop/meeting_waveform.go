package main

const (
	desktopMeetingWaveformBars    = 40
	desktopMeetingWaveformSamples = desktopMeetingRate * 80 / 1000
)

// Only a few seconds of quantized peaks live in memory; neither the PCM nor
// the waveform is copied into the session manifest or sent to the server.
// The recorder mutex guards updates and snapshots.
type desktopMeetingWaveform struct {
	bars       [desktopMeetingWaveformBars]int
	next, size int
	samples    int
	peak       int
}

func (w *desktopMeetingWaveform) append(pcm []int16) {
	for _, sample := range pcm {
		value := int(sample)
		w.peak = max(w.peak, value, -value)
		w.samples++
		if w.samples == desktopMeetingWaveformSamples {
			w.bars[w.next] = (w.peak*100 + 16384) / 32768
			w.next = (w.next + 1) % len(w.bars)
			w.size = min(w.size+1, len(w.bars))
			w.samples, w.peak = 0, 0
		}
	}
}

func (w *desktopMeetingWaveform) snapshot() []int {
	if w.size == 0 {
		return nil
	}
	bars := make([]int, w.size)
	start := (w.next - w.size + len(w.bars)) % len(w.bars)
	n := copy(bars, w.bars[start:])
	copy(bars[n:], w.bars[:w.next])
	return bars
}
