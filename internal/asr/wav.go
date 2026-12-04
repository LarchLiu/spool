package asr

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"

	chatmodel "spool/internal/model"
)

const (
	RequiredSampleRate    = 16000
	RequiredChannels      = 1
	RequiredBitsPerSample = 16
)

// WAVInfo describes a validated 16 kHz mono 16-bit PCM WAV recording.
type WAVInfo struct {
	SampleRate    int
	Channels      int
	BitsPerSample int
	DataOffset    int
	DataSize      int
	DurationMs    int
}

// ParseWAV validates that data is a 16 kHz mono 16-bit PCM WAV file within
// Spool's size and duration limits.
func ParseWAV(data []byte) (WAVInfo, error) {
	if len(data) == 0 {
		return WAVInfo{}, fmt.Errorf("Voice recording is empty")
	}
	if len(data) > chatmodel.MaxVoiceBytes {
		return WAVInfo{}, fmt.Errorf("Voice recording must be at most 4 MB")
	}
	if len(data) < 44 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return WAVInfo{}, fmt.Errorf("Voice recording must be a valid 16 kHz mono PCM WAV file")
	}
	riffSize := uint64(binary.LittleEndian.Uint32(data[4:8]))
	if riffSize < 4 || riffSize > uint64(len(data)-8) {
		return WAVInfo{}, fmt.Errorf("Voice recording WAV header is truncated or invalid")
	}
	end := 8 + int(riffSize)

	var (
		hasFmt     bool
		hasData    bool
		info       WAVInfo
		audioFmt   uint16
		blockAlign uint16
		sampleRate uint32
	)

	for offset := 12; offset < end; {
		if end-offset < 8 {
			return WAVInfo{}, fmt.Errorf("Voice recording WAV chunk header is truncated")
		}
		chunkID := string(data[offset : offset+4])
		chunkSize := uint64(binary.LittleEndian.Uint32(data[offset+4 : offset+8]))
		payloadStart := offset + 8
		// An odd payload requires a padding byte inside the RIFF container.
		// Bound the padded size before converting offsets to int, including on 32-bit hosts.
		paddedSize := chunkSize + chunkSize%2
		if paddedSize > uint64(end-payloadStart) {
			return WAVInfo{}, fmt.Errorf("Voice recording WAV chunk is truncated")
		}
		offset = payloadStart + int(paddedSize)
		if hasFmt && hasData {
			continue // Still validate the boundaries of chunks after the audio.
		}
		switch chunkID {
		case "fmt ":
			if chunkSize < 16 {
				return WAVInfo{}, fmt.Errorf("Voice recording WAV format chunk is invalid")
			}
			audioFmt = binary.LittleEndian.Uint16(data[payloadStart : payloadStart+2])
			info.Channels = int(binary.LittleEndian.Uint16(data[payloadStart+2 : payloadStart+4]))
			sampleRate = binary.LittleEndian.Uint32(data[payloadStart+4 : payloadStart+8])
			blockAlign = binary.LittleEndian.Uint16(data[payloadStart+12 : payloadStart+14])
			info.BitsPerSample = int(binary.LittleEndian.Uint16(data[payloadStart+14 : payloadStart+16]))
			hasFmt = true
		case "data":
			info.DataOffset = payloadStart
			info.DataSize = int(chunkSize)
			hasData = true
		}
	}

	if !hasFmt || !hasData {
		return WAVInfo{}, fmt.Errorf("Voice recording must be a valid 16 kHz mono PCM WAV file")
	}
	if audioFmt != 1 || info.Channels != RequiredChannels || sampleRate != RequiredSampleRate || info.BitsPerSample != RequiredBitsPerSample {
		return WAVInfo{}, fmt.Errorf("Voice recording must be 16 kHz mono 16-bit PCM WAV")
	}
	info.SampleRate = int(sampleRate)
	expectedAlign := uint16(info.Channels * (info.BitsPerSample / 8))
	if blockAlign != expectedAlign || info.DataSize == 0 || info.DataSize%int(expectedAlign) != 0 {
		return WAVInfo{}, fmt.Errorf("Voice recording contains invalid PCM audio data")
	}
	samples := info.DataSize / int(expectedAlign)
	durationMs := int(int64(samples) * 1000 / int64(info.SampleRate))
	if durationMs <= 0 {
		durationMs = 1
	}
	if durationMs > chatmodel.MaxVoiceDurationMs {
		return WAVInfo{}, fmt.Errorf("Voice recording must be at most %d seconds", chatmodel.MaxVoiceDurationMs/1000)
	}
	info.DurationMs = durationMs
	return info, nil
}

// ComputeWaveform computes normalized 0..100 amplitude bars from validated PCM16 WAV bytes.
func ComputeWaveform(data []byte, info WAVInfo, buckets int) []int {
	if buckets < chatmodel.MinVoicePeaks {
		buckets = chatmodel.DefaultVoicePeaks
	}
	if buckets > chatmodel.MaxVoicePeaks {
		buckets = chatmodel.MaxVoicePeaks
	}
	totalSamples := info.DataSize / 2
	if totalSamples <= 0 || info.DataOffset+info.DataSize > len(data) {
		return make([]int, buckets)
	}
	raw := make([]float64, buckets)
	maxVal := 0.0
	for b := 0; b < buckets; b++ {
		start := b * totalSamples / buckets
		end := (b + 1) * totalSamples / buckets
		if end <= start {
			end = min(totalSamples, start+1)
		}
		var sumSq float64
		count := end - start
		for s := start; s < end; s++ {
			off := info.DataOffset + s*2
			sample := int16(binary.LittleEndian.Uint16(data[off : off+2]))
			norm := float64(sample) / 32768.0
			sumSq += norm * norm
		}
		rms := math.Sqrt(sumSq / float64(count))
		// Mild perceptual curve so quiet speech remains visible alongside peaks.
		shaped := math.Pow(rms, 0.65)
		raw[b] = shaped
		if shaped > maxVal {
			maxVal = shaped
		}
	}
	peaks := make([]int, buckets)
	if maxVal < 1e-4 {
		return peaks
	}
	// Normalize against the clip's peak while avoiding blowing up near-silence.
	scale := math.Max(maxVal, 0.12)
	for i, v := range raw {
		pct := int(math.Round((v / scale) * 100))
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		peaks[i] = pct
	}
	return peaks
}

// NormalizeWaveform validates client-supplied waveform bars or computes them from WAV PCM data.
func NormalizeWaveform(peaks []int, data []byte, info WAVInfo) []int {
	if len(peaks) >= chatmodel.MinVoicePeaks && len(peaks) <= chatmodel.MaxVoicePeaks {
		out := make([]int, len(peaks))
		for i, v := range peaks {
			if v < 0 {
				v = 0
			}
			if v > 100 {
				v = 100
			}
			out[i] = v
		}
		return out
	}
	return ComputeWaveform(data, info, chatmodel.DefaultVoicePeaks)
}

const (
	vadWindowSamples = 512
	vadPaddingMaxMs  = 2 * vadWindowSamples * 1000 / RequiredSampleRate
)

// writeVADInput makes a private working copy without changing the uploaded
// recording or its duration. It normalizes the container but preserves every
// original PCM sample.
func writeVADInput(wavPath string) (string, error) {
	in, err := os.Open(wavPath)
	if err != nil {
		return "", err
	}
	defer in.Close()
	data, err := io.ReadAll(io.LimitReader(in, chatmodel.MaxVoiceBytes+1))
	if err != nil {
		return "", err
	}
	info, err := ParseWAV(data)
	if err != nil {
		return "", err
	}

	// The v2.0.3 VAD CLI feeds only complete 512-sample windows and calls
	// Flush only on a partial window. Complete the last window, add a full
	// zero window for Silero v5's lookahead, and leave one zero in a partial
	// window to force Flush. A long silence could close the segment early
	// under the model's normal silence rule and trim the tail instead.
	samples := info.DataSize / 2
	fullSamples := (samples + 2*vadWindowSamples - 1) / vadWindowSamples * vadWindowSamples
	padded := make([]byte, 44+(fullSamples+1)*2)
	putPCM16WAVHeader(padded, info.SampleRate)
	copy(padded[44:], data[info.DataOffset:info.DataOffset+info.DataSize])

	out, err := os.CreateTemp("", "spool-vad-*.wav")
	if err != nil {
		return "", err
	}
	_, writeErr := out.Write(padded)
	if err := errors.Join(writeErr, out.Close()); err != nil {
		_ = os.Remove(out.Name())
		return "", err
	}
	return out.Name(), nil
}

// EncodePCM16WAV builds a valid mono 16-bit PCM WAV byte slice.
func EncodePCM16WAV(samples []int16, sampleRate int) []byte {
	out := make([]byte, 44+len(samples)*2)
	putPCM16WAVHeader(out, sampleRate)
	for i, s := range samples {
		binary.LittleEndian.PutUint16(out[44+i*2:44+i*2+2], uint16(s))
	}
	return out
}

func putPCM16WAVHeader(out []byte, sampleRate int) {
	dataSize := len(out) - 44
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(36+dataSize))
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16)
	binary.LittleEndian.PutUint16(out[20:22], 1)
	binary.LittleEndian.PutUint16(out[22:24], 1)
	binary.LittleEndian.PutUint32(out[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(out[28:32], uint32(sampleRate*2))
	binary.LittleEndian.PutUint16(out[32:34], 2)
	binary.LittleEndian.PutUint16(out[34:36], 16)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], uint32(dataSize))
}
