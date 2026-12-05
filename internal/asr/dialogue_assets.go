package asr

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"spool/internal/asr/asrwire"
)

const (
	embeddingProbeTimeout = 3 * time.Second
	// Recheck even unchanged install files occasionally: a system dependency
	// might have been repaired or removed outside the managed runtime.
	embeddingProbeTTL = time.Minute
)

type dialogueAsset struct {
	name, path string
	info       os.FileInfo
	change     int64
}

type embeddingProbe struct {
	install embeddingInstallation
	assets  []dialogueAsset
	checked time.Time
	ok      bool
}

type acousticFingerprint struct {
	assets []dialogueAsset
	value  string
}

// Accommodate official releases and manual layouts with runtime libraries in
// either bin/ or lib/. A newly installed transitive library also invalidates a
// negative probe. Names in the fingerprint distinguish resolution order, not
// absolute install paths; os.ReadDir gives a stable ordering within each dir.
func (install embeddingInstallation) assets() ([]dialogueAsset, error) {
	var assets []dialogueAsset
	add := func(name, path string, required bool) error {
		info, change, err := dialogueFileInfo(path)
		if !required && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return ErrUnavailable
		}
		assets = append(assets, dialogueAsset{name, path, info, change})
		return nil
	}
	for _, asset := range []struct{ name, path string }{
		{"helper", install.helper}, {"c-api", install.library}, {"diarizer", install.files.bin},
		{"segmentation", install.files.segmentation}, {"embedding", install.files.embedding},
	} {
		if err := add(asset.name, asset.path, true); err != nil {
			return nil, err
		}
	}
	for _, group := range []struct{ name, path string }{{"lib", install.files.lib}, {"bin", filepath.Dir(install.files.bin)}} {
		entries, err := os.ReadDir(group.path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if !entry.IsDir() && isSharedLibrary(entry.Name()) {
				if err := add(group.name+"/"+entry.Name(), filepath.Join(group.path, entry.Name()), false); err != nil {
					return nil, err
				}
			}
		}
	}
	return assets, nil
}

func sameDialogueFile(a, b os.FileInfo) bool {
	return a.Size() == b.Size() && a.Mode() == b.Mode() && a.ModTime().Equal(b.ModTime()) && os.SameFile(a, b)
}

func sameDialogueAssets(a, b []dialogueAsset) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].name != b[i].name || a[i].path != b[i].path || a[i].change != b[i].change || !sameDialogueFile(a[i].info, b[i].info) {
			return false
		}
	}
	return true
}

func (m *Manager) embeddingCapabilities(ctx context.Context, install embeddingInstallation) embeddingProbe {
	return m.probeEmbeddingCapabilities(ctx, install, true)
}

func (m *Manager) probeEmbeddingCapabilities(ctx context.Context, install embeddingInstallation, wait bool) embeddingProbe {
	probeCtx, cancel := context.WithTimeout(ctx, embeddingProbeTimeout)
	defer cancel()
	acquired := takeProbeSlot(probeCtx, m.probeSlot, wait)
	if acquired {
		defer func() { <-m.probeSlot }()
	}
	cached := m.embeddingProbe.Load()
	if !acquired {
		// dialogueStatus checks that this snapshot is for the current assets.
		if !wait && cached != nil && cached.install == install {
			return *cached
		}
		return embeddingProbe{}
	}
	assets, err := install.assets()
	if err != nil || probeCtx.Err() != nil {
		return embeddingProbe{}
	}
	if cached != nil && install == cached.install && time.Since(cached.checked) < embeddingProbeTTL && sameDialogueAssets(assets, cached.assets) {
		return *cached
	}
	data, err := runSpeakerEmbeddingProcess(probeCtx, install, "probe", asrwire.Request{Library: install.library})
	ok := err == nil && string(data) == asrwire.ProbeOK
	// A canceled caller must not poison the cache for other meetings or settings.
	if ctx.Err() != nil {
		return embeddingProbe{}
	}
	after, err := install.assets()
	if err != nil || !sameDialogueAssets(assets, after) {
		return embeddingProbe{}
	}
	result := embeddingProbe{install, assets, time.Now(), ok}
	m.embeddingProbe.Store(&result)
	return result
}

// DialogueAcousticFingerprint identifies the content of the selected acoustic
// assets for long-dialogue checkpoints. It is stable across restarts and
// installation directories. Callers should compare before and after inference
// to reject a window computed while an operator replaced its resources.
func (m *Manager) DialogueAcousticFingerprint(ctx context.Context) (string, error) {
	m.fingerprintMu.Lock()
	defer m.fingerprintMu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	current := func() (embeddingInstallation, bool) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if !m.availableLocked() || m.transcriber != nil {
			return embeddingInstallation{}, false
		}
		files := m.diarizationFiles()
		if !files.available() {
			return embeddingInstallation{}, false
		}
		return m.embeddingInstallation(files)
	}
	install, ok := current()
	if !ok {
		return "", ErrUnavailable
	}
	probe := m.embeddingCapabilities(ctx, install)
	if !probe.ok {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return "", ErrUnavailable
	}
	assets := probe.assets
	if now, ok := current(); !ok || now != install {
		return "", ErrUnavailable
	}
	if sameDialogueAssets(assets, m.acousticFingerprint.assets) {
		return m.acousticFingerprint.value, nil
	}
	hash := sha256.New()
	fmt.Fprint(hash, "spool-dialogue-acoustic-assets/v1\x00")
	for _, asset := range assets {
		digest, err := hashDialogueAsset(ctx, asset)
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", ErrUnavailable
		}
		fmt.Fprintf(hash, "%s\x00%x\x00", asset.name, digest)
	}
	if now, ok := current(); !ok || now != install {
		return "", ErrUnavailable
	}
	after, err := install.assets()
	if err != nil || !sameDialogueAssets(assets, after) {
		return "", ErrUnavailable
	}
	result := hex.EncodeToString(hash.Sum(nil))
	m.acousticFingerprint = acousticFingerprint{assets, result}
	return result, nil
}

func hashDialogueAsset(ctx context.Context, asset dialogueAsset) ([]byte, error) {
	file, err := os.Open(asset.path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !sameDialogueFile(asset.info, info) {
		return nil, ErrUnavailable
	}
	hash := sha256.New()
	_, err = io.Copy(hash, dialogueHashReader{ctx, file})
	return hash.Sum(nil), err
}

type dialogueHashReader struct {
	ctx context.Context
	io.Reader
}

func (r dialogueHashReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}
