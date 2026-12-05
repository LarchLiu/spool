// spool-asr-helper isolates the optional native Sherpa C API from the host
// executable. In particular, Linux server and CLI startup must work without glibc.
package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"spool/internal/asr"
	"spool/internal/asr/asrwire"
)

var errSpeakerEmbedding = errors.New("speaker embedding extraction failed")

func main() {
	if len(os.Args) != 2 {
		os.Exit(asrwire.ExitInvalidInput)
	}
	os.Exit(run(os.Args[1], os.Stdin, os.Stdout))
}

func run(mode string, in io.Reader, out io.Writer) int {
	if mode == "--version" {
		return writeReply(out, []byte(asrwire.Version))
	}
	if mode != "probe" && mode != "extract" {
		return asrwire.ExitInvalidInput
	}
	data, err := io.ReadAll(io.LimitReader(in, asrwire.MaxInput+1))
	var request asrwire.Request
	if err != nil || len(data) > asrwire.MaxInput || json.Unmarshal(data, &request) != nil ||
		!filepath.IsAbs(request.Library) || strings.ContainsRune(request.Library, 0) {
		return asrwire.ExitInvalidInput
	}
	if mode == "probe" {
		if !nativeSpeakerEmbeddingAvailable(request.Library) {
			return asrwire.ExitUnavailable
		}
		return writeReply(out, []byte(asrwire.ProbeOK))
	}
	if len(request.WAVs) == 0 || len(request.WAVs) > asrwire.MaxBatch || request.Model == "" || strings.ContainsRune(request.Model, 0) {
		return asrwire.ExitInvalidInput
	}
	vectors, err := nativeSpeakerEmbeddings(request)
	switch {
	case errors.Is(err, asr.ErrInputPreparation):
		return asrwire.ExitInvalidInput
	case errors.Is(err, asr.ErrUnavailable):
		return asrwire.ExitUnavailable
	case err != nil:
		return 1
	}
	var payload bytes.Buffer
	payload.Write(binary.LittleEndian.AppendUint32(nil, uint32(len(vectors[0]))))
	for _, vector := range vectors {
		_ = binary.Write(&payload, binary.LittleEndian, vector)
	}
	return writeReply(out, payload.Bytes())
}

func writeReply(out io.Writer, data []byte) int {
	if n, err := out.Write(data); err != nil || n != len(data) {
		return 1
	}
	return 0
}

const speakerEmbeddingMaxWAV = (64 << 10) + asr.SpeakerEmbeddingMaxDurationMs*asr.RequiredSampleRate/1000*2

func readSpeakerEmbeddingWAV(path string) ([]float32, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > speakerEmbeddingMaxWAV {
		return nil, asr.ErrInputPreparation
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, asr.ErrInputPreparation
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, speakerEmbeddingMaxWAV+1))
	if err != nil || len(data) > speakerEmbeddingMaxWAV {
		return nil, asr.ErrInputPreparation
	}
	wav, err := asr.ParseWAV(data)
	if err != nil {
		return nil, asr.ErrInputPreparation
	}
	count := wav.DataSize / 2
	if count < asr.SpeakerEmbeddingMinDurationMs*asr.RequiredSampleRate/1000 || count > asr.SpeakerEmbeddingMaxDurationMs*asr.RequiredSampleRate/1000 {
		return nil, asr.ErrInputPreparation
	}
	pcm := data[wav.DataOffset : wav.DataOffset+wav.DataSize]
	samples := make([]float32, count)
	for i := range samples {
		samples[i] = float32(int16(binary.LittleEndian.Uint16(pcm[2*i:]))) / 32768
	}
	return samples, nil
}
