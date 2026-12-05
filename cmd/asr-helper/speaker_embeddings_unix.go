//go:build (darwin || (linux && !android)) && (amd64 || arm64)

package main

import "github.com/ebitengine/purego"

func openSpeakerEmbeddingLibrary(path string) (func(string) (uintptr, error), func(), error) {
	handle, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, nil, err
	}
	return func(name string) (uintptr, error) { return purego.Dlsym(handle, name) }, func() { _ = purego.Dlclose(handle) }, nil
}
