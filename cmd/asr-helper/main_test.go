package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spool/internal/asr"
	"spool/internal/asr/asrwire"
)

func TestHelperRequestBounds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "library")
	req, err := json.Marshal(asrwire.Request{Library: path, Model: "model.onnx", WAVs: make([]string, asrwire.MaxBatch+1)})
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range [][]byte{nil, bytes.Repeat([]byte(" "), asrwire.MaxInput+1), []byte(`{"Library":"relative"}`), req} {
		var out bytes.Buffer
		if code := run("extract", bytes.NewReader(input), &out); code != asrwire.ExitInvalidInput || out.Len() != 0 {
			t.Fatalf("malformed request returned exit %d and %d output bytes", code, out.Len())
		}
	}
	var out bytes.Buffer
	if code := run("--version", strings.NewReader(""), &out); code != 0 || out.String() != asrwire.Version {
		t.Fatalf("version returned %q, %d", out.String(), code)
	}
}

func TestHelperValidatesWAV(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snippet.wav")
	minSamples := asr.SpeakerEmbeddingMinDurationMs * asr.RequiredSampleRate / 1000
	maxSamples := asr.SpeakerEmbeddingMaxDurationMs * asr.RequiredSampleRate / 1000
	for _, tc := range []struct {
		count, rate int
		valid       bool
	}{
		{minSamples - 1, asr.RequiredSampleRate, false},
		{minSamples, asr.RequiredSampleRate, true},
		{maxSamples, asr.RequiredSampleRate, true},
		{maxSamples + 1, asr.RequiredSampleRate, false},
		{minSamples, 8000, false},
	} {
		samples := make([]int16, tc.count)
		samples[0], samples[1] = -32768, 16384
		if err := os.WriteFile(path, asr.EncodePCM16WAV(samples, tc.rate), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := readSpeakerEmbeddingWAV(path)
		if tc.valid {
			if err != nil || len(out) != tc.count || out[0] != -1 || out[1] != 0.5 {
				t.Fatalf("valid snippet (%d samples) returned %d samples, %v", tc.count, len(out), err)
			}
		} else if !errors.Is(err, asr.ErrInputPreparation) || out != nil {
			t.Fatalf("invalid snippet (%d samples, %d Hz) returned %d samples, %v", tc.count, tc.rate, len(out), err)
		}
	}
	if _, err := readSpeakerEmbeddingWAV(filepath.Dir(path)); !errors.Is(err, asr.ErrInputPreparation) {
		t.Fatalf("directory input returned %v", err)
	}
}
