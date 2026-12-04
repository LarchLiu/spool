package main

import "math"

const (
	desktopMeetingWaveformBars    = 40
	desktopMeetingWaveformSamples = desktopMeetingRate * 80 / 1000
)

// 最近几秒的电平仅用于界面显示，不写入录音记录，也不上传。
// 更新和读取均由录音器的锁保护。
type desktopMeetingWaveform struct {
	bars       [desktopMeetingWaveformBars]int
	next, size int
	samples    int
	sumSquares int64
}

func (w *desktopMeetingWaveform) append(pcm []int16) {
	for _, sample := range pcm {
		value := int64(sample)
		w.sumSquares += value * value
		w.samples++
		if w.samples == desktopMeetingWaveformSamples {
			// 与 Android 聊天语音使用相同曲线，静音保留为 0。
			rms := math.Sqrt(float64(w.sumSquares)/float64(w.samples)) / 32768
			w.bars[w.next] = min(100, int(math.Round(math.Pow(rms, .55)*140)))
			w.next = (w.next + 1) % len(w.bars)
			w.size = min(w.size+1, len(w.bars))
			w.samples, w.sumSquares = 0, 0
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
