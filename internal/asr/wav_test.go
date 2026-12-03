package asr

import (
	"encoding/binary"
	"math"
	"testing"

	chatmodel "spool/internal/model"
)

func TestParseWAVValidAndWaveform(t *testing.T) {
	// 1 second of 440 Hz sine wave at 16 kHz.
	samples := make([]int16, 16000)
	for i := range samples {
		samples[i] = int16(12000 * math.Sin(2*math.Pi*440*float64(i)/16000))
	}
	wav := EncodePCM16WAV(samples, 16000)
	info, err := ParseWAV(wav)
	if err != nil {
		t.Fatalf("ParseWAV failed: %v", err)
	}
	if info.SampleRate != 16000 || info.Channels != 1 || info.BitsPerSample != 16 {
		t.Fatalf("unexpected wav info: %+v", info)
	}
	if info.DurationMs != 1000 {
		t.Fatalf("duration_ms = %d, want 1000", info.DurationMs)
	}
	peaks := ComputeWaveform(wav, info, 32)
	if len(peaks) != 32 {
		t.Fatalf("len(peaks) = %d, want 32", len(peaks))
	}
	for i, p := range peaks {
		if p < 50 || p > 100 {
			t.Fatalf("peak[%d] = %d, expected strong uniform sine wave in [50,100]", i, p)
		}
	}
}

func TestParseWAVRejectsInvalidInputs(t *testing.T) {
	if _, err := ParseWAV(nil); err == nil {
		t.Fatal("expected error for empty data")
	}
	if _, err := ParseWAV([]byte("not a wav")); err == nil {
		t.Fatal("expected error for non-RIFF data")
	}
	// Wrong sample rate (44100 Hz).
	badRate := EncodePCM16WAV(make([]int16, 1600), 44100)
	if _, err := ParseWAV(badRate); err == nil {
		t.Fatal("expected error for 44100 Hz WAV")
	}
	// Stereo WAV.
	stereo := EncodePCM16WAV(make([]int16, 1600), 16000)
	binary.LittleEndian.PutUint16(stereo[22:24], 2)
	binary.LittleEndian.PutUint16(stereo[32:34], 4)
	if _, err := ParseWAV(stereo); err == nil {
		t.Fatal("expected error for stereo WAV")
	}
	// Exceeds max size.
	oversize := make([]byte, chatmodel.MaxVoiceBytes+1)
	if _, err := ParseWAV(oversize); err == nil {
		t.Fatal("expected error for oversize WAV")
	}
	// Truncated data chunk.
	valid := EncodePCM16WAV(make([]int16, 1600), 16000)
	if _, err := ParseWAV(valid[:len(valid)-10]); err == nil {
		t.Fatal("expected error for truncated WAV")
	}
}

func TestParseWAVChecksRIFFBoundaries(t *testing.T) {
	valid := EncodePCM16WAV([]int16{1, -2}, RequiredSampleRate)
	junk := []byte{'J', 'U', 'N', 'K', 1, 0, 0, 0, 42, 0}
	withTrailingChunk := func(chunk []byte) []byte {
		wav := append(append([]byte(nil), valid...), chunk...)
		binary.LittleEndian.PutUint32(wav[4:8], uint32(len(wav)-8))
		return wav
	}
	withSize := func(wav []byte, offset int, size uint32) []byte {
		wav = append([]byte(nil), wav...)
		binary.LittleEndian.PutUint32(wav[offset:offset+4], size)
		return wav
	}
	for _, test := range []struct {
		name string
		wav  []byte
	}{
		{"zero RIFF size", withSize(valid, 4, 0)},
		{"RIFF lacks WAVE type", withSize(valid, 4, 3)},
		{"RIFF exceeds file", withSize(valid, 4, uint32(len(valid)-7))},
		{"RIFF size overflows int", withSize(valid, 4, math.MaxUint32)},
		{"data crosses RIFF end despite backing bytes", withSize(valid, 4, uint32(len(valid)-10))},
		{"chunk size overflows int on conversion", withSize(valid, 40, math.MaxUint32)},
		{"chunk end overflows int on addition", withSize(valid, 40, math.MaxInt32)},
		{"trailing chunk header truncated", withTrailingChunk(junk[:7])},
		{"trailing chunk payload truncated", withTrailingChunk(junk[:8])},
		{"trailing chunk pad missing", withTrailingChunk(junk[:9])},
		{"trailing chunk pad outside RIFF", withSize(withTrailingChunk(junk), 4, uint32(len(valid)+len(junk)-9))},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := ParseWAV(test.wav); err == nil {
				t.Fatal("accepted malformed RIFF/WAVE")
			}
		})
	}

	// Padded ancillary chunks are valid both before and after the PCM data.
	wav := append(append(append([]byte(nil), valid[:36]...), junk...), valid[36:]...)
	wav = append(wav, junk...)
	binary.LittleEndian.PutUint32(wav[4:8], uint32(len(wav)-8))
	for _, input := range [][]byte{wav, append(wav, 1, 2, 3)} {
		info, err := ParseWAV(input)
		if err != nil || info.DataOffset != 44+len(junk) || info.DataSize != 4 || info.DurationMs != 1 {
			t.Fatalf("ParseWAV with ancillary chunks = %+v, %v", info, err)
		}
	}
}

func TestNormalizeWaveformClampsOrRecomputes(t *testing.T) {
	samples := make([]int16, 8000)
	for i := range samples {
		samples[i] = int16(8000 * math.Sin(2*math.Pi*220*float64(i)/16000))
	}
	wav := EncodePCM16WAV(samples, 16000)
	info, err := ParseWAV(wav)
	if err != nil {
		t.Fatal(err)
	}
	// Valid client peaks are clamped to [0, 100].
	normalized := NormalizeWaveform([]int{-5, 0, 10, 50, 80, 100, 150, 42}, wav, info)
	want := []int{0, 0, 10, 50, 80, 100, 100, 42}
	for i := range want {
		if normalized[i] != want[i] {
			t.Fatalf("normalized[%d] = %d, want %d", i, normalized[i], want[i])
		}
	}
	// Too few peaks triggers server-side recomputation.
	recomputed := NormalizeWaveform([]int{1, 2}, wav, info)
	if len(recomputed) != chatmodel.DefaultVoicePeaks {
		t.Fatalf("len(recomputed) = %d, want %d", len(recomputed), chatmodel.DefaultVoicePeaks)
	}
}
