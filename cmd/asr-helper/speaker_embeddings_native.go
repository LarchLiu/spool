//go:build (darwin || (linux && !android) || windows) && (amd64 || arm64)

package main

import (
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"github.com/ebitengine/purego"

	"spool/internal/asr"
	"spool/internal/asr/asrwire"
)

// SherpaOnnxSpeakerEmbeddingExtractorConfig in sherpa-onnx v2.0.3.
type speakerEmbeddingConfig struct {
	model      *byte
	numThreads int32
	debug      int32
	provider   *byte
}

type speakerEmbeddingAPI struct {
	create           func(*speakerEmbeddingConfig) uintptr
	destroy          func(uintptr)
	dim              func(uintptr) int32
	createStream     func(uintptr) uintptr
	destroyStream    func(uintptr)
	acceptWaveform   func(uintptr, int32, *float32, int32)
	inputFinished    func(uintptr)
	ready            func(uintptr, uintptr) int32
	compute          func(uintptr, uintptr) *float32
	destroyEmbedding func(*float32)
}

func loadSpeakerEmbeddingAPI(library string) (*speakerEmbeddingAPI, func()) {
	lookup, closeLibrary, err := openSpeakerEmbeddingLibrary(library)
	if err != nil {
		return nil, nil
	}
	var api speakerEmbeddingAPI
	for _, binding := range []struct {
		name   string
		target any
	}{
		{"SherpaOnnxCreateSpeakerEmbeddingExtractor", &api.create},
		{"SherpaOnnxDestroySpeakerEmbeddingExtractor", &api.destroy},
		{"SherpaOnnxSpeakerEmbeddingExtractorDim", &api.dim},
		{"SherpaOnnxSpeakerEmbeddingExtractorCreateStream", &api.createStream},
		{"SherpaOnnxDestroyOnlineStream", &api.destroyStream},
		{"SherpaOnnxOnlineStreamAcceptWaveform", &api.acceptWaveform},
		{"SherpaOnnxOnlineStreamInputFinished", &api.inputFinished},
		{"SherpaOnnxSpeakerEmbeddingExtractorIsReady", &api.ready},
		{"SherpaOnnxSpeakerEmbeddingExtractorComputeEmbedding", &api.compute},
		{"SherpaOnnxSpeakerEmbeddingExtractorDestroyEmbedding", &api.destroyEmbedding},
	} {
		address, err := lookup(binding.name)
		if err != nil || address == 0 {
			closeLibrary()
			return nil, nil
		}
		purego.RegisterFunc(binding.target, address)
	}

	return &api, closeLibrary
}

func nativeSpeakerEmbeddingAvailable(library string) bool {
	api, closeLibrary := loadSpeakerEmbeddingAPI(library)
	if api == nil {
		return false
	}
	closeLibrary()
	return true
}

func nativeSpeakerEmbeddings(request asrwire.Request) ([][]float32, error) {
	model, err := filepath.Abs(request.Model)
	if err != nil || strings.ContainsRune(model, 0) {
		return nil, asr.ErrInputPreparation
	}
	api, closeLibrary := loadSpeakerEmbeddingAPI(request.Library)
	if api == nil {
		return nil, asr.ErrUnavailable
	}
	defer closeLibrary()

	modelCString := append([]byte(model), 0)
	cpuCString := []byte("cpu\x00")
	config := speakerEmbeddingConfig{model: &modelCString[0], numThreads: 2, provider: &cpuCString[0]}
	extractor := api.create(&config)
	runtime.KeepAlive(config)
	if extractor == 0 {
		return nil, errSpeakerEmbedding
	}
	defer api.destroy(extractor)
	dim := api.dim(extractor)
	if dim <= 0 || dim > asrwire.MaxDim {
		return nil, errSpeakerEmbedding
	}
	vectors := make([][]float32, 0, len(request.WAVs))
	for _, path := range request.WAVs {
		samples, err := readSpeakerEmbeddingWAV(path)
		if err != nil {
			return nil, err
		}
		vector, err := api.embed(extractor, samples, int(dim))
		if err != nil {
			return nil, err
		}
		vectors = append(vectors, vector)
	}
	return vectors, nil
}

func (api speakerEmbeddingAPI) embed(extractor uintptr, samples []float32, dim int) ([]float32, error) {
	stream := api.createStream(extractor)
	if stream == 0 {
		return nil, errSpeakerEmbedding
	}
	defer api.destroyStream(stream)
	api.acceptWaveform(stream, asr.RequiredSampleRate, &samples[0], int32(len(samples)))
	runtime.KeepAlive(samples)
	api.inputFinished(stream)
	if api.ready(extractor, stream) == 0 {
		return nil, errSpeakerEmbedding
	}
	values := api.compute(extractor, stream)
	if values == nil {
		return nil, errSpeakerEmbedding
	}
	defer api.destroyEmbedding(values)
	return append([]float32(nil), unsafe.Slice(values, dim)...), nil
}
