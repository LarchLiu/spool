//go:build !(darwin || (linux && !android) || windows) || !(amd64 || arm64)

package main

import (
	"spool/internal/asr"
	"spool/internal/asr/asrwire"
)

func nativeSpeakerEmbeddingAvailable(string) bool { return false }

func nativeSpeakerEmbeddings(asrwire.Request) ([][]float32, error) {
	return nil, asr.ErrUnavailable
}
