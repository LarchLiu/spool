package asr

import (
	"archive/tar"
	"compress/bzip2"
	"context"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	diarizerBinaryBase            = "sherpa-onnx-offline-speaker-diarization"
	defaultSegmentationArchiveURL = "https://github.com/k2-fsa/sherpa-onnx/releases/download/speaker-segmentation-models/sherpa-onnx-pyannote-segmentation-3-0.tar.bz2"
	defaultEmbeddingModelURL      = "https://github.com/k2-fsa/sherpa-onnx/releases/download/speaker-recongition-models/3dspeaker_speech_eres2net_base_sv_zh-cn_3dspeaker_16k.onnx"
	maxSegmentationArchiveBytes   = 64 << 20
	// Leave room for archive metadata and ancillary files as well as the model.
	maxSegmentationTarBytes = diarizationMaxModelBytes + (16 << 20)
)

func diarizerExecutableName() string {
	if runtime.GOOS == "windows" {
		return diarizerBinaryBase + ".exe"
	}
	return diarizerBinaryBase
}

const dialogueInstallDir = "dialogue"

var dialogueRelease = installRelease{backupDir: ".dialogue-install-rollback", entries: []string{dialogueInstallDir}, label: "dialogue resources"}

// InstallDialogue installs the optional speaker diarization runtime and models.
// Basic ASR remains available while the new resources are staged.
func (m *Manager) InstallDialogue(ctx context.Context, opts InstallOptions) error {
	if err := m.checkDialogueInstallOptions(opts); err != nil {
		return err
	}
	if err := m.beginDialogueInstall(); err != nil {
		return err
	}
	return m.installDialogue(ctx, opts, &http.Client{Timeout: 15 * time.Minute})
}

// BeginInstallDialogue reserves the installer and runs it in the background.
func (m *Manager) BeginInstallDialogue(ctx context.Context, opts InstallOptions, done func()) error {
	if err := m.checkDialogueInstallOptions(opts); err != nil {
		return err
	}
	if err := m.beginDialogueInstall(); err != nil {
		return err
	}
	go func() {
		if done != nil {
			defer done()
		}
		_ = m.installDialogue(ctx, opts, &http.Client{Timeout: 15 * time.Minute})
	}()
	return nil
}

func (m *Manager) checkDialogueInstallOptions(opts InstallOptions) error {
	if opts.BinaryDir != "" {
		return nil
	}
	_, err := m.runtimeArchiveURL()
	return err
}

func (m *Manager) beginDialogueInstall() error {
	m.mu.Lock()
	if m.mutating || m.status.DialogueInstalling || m.diarizationDone != nil {
		m.mu.Unlock()
		return ErrBusy
	}
	if !m.installedOnDisk() {
		m.mu.Unlock()
		return fmt.Errorf("Install speech recognition before installing dialogue resources.")
	}
	m.status.DialogueInstalling = true
	m.status.DialogueInstallStep = "Preparing dialogue resources"
	m.status.DialogueError = ""
	m.mu.Unlock()
	m.notify()
	return nil
}

func (m *Manager) setDialogueInstallStep(step string) {
	m.mu.Lock()
	m.status.DialogueInstallStep = step
	m.mu.Unlock()
	m.notify()
}

func (m *Manager) installDialogue(ctx context.Context, opts InstallOptions, client *http.Client) (retErr error) {
	defer func() {
		m.mu.Lock()
		m.status.DialogueInstalling = false
		m.status.DialogueInstallStep = ""
		if retErr != nil {
			m.status.DialogueError = retErr.Error()
		}
		m.mu.Unlock()
		m.notify()
	}()

	m.mu.Lock()
	err := dialogueRelease.rollback(m.root)
	m.mu.Unlock()
	if err != nil {
		return err
	}
	stage, err := os.MkdirTemp(m.root, ".install-dialogue-*")
	if err != nil {
		return fmt.Errorf("create dialogue staging directory: %w", err)
	}
	defer os.RemoveAll(stage)

	files := standaloneDiarizationFiles(filepath.Join(stage, dialogueInstallDir))
	// Use a self-contained runtime so upgrading either release cannot leave
	// the other with binaries and libraries from different versions.
	binDir := filepath.Dir(files.bin)
	for _, dir := range []string{binDir, files.lib} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	match := func(name string) bool { return strings.EqualFold(name, diarizerExecutableName()) }
	if err := m.stageRuntime(ctx, client, stage, binDir, files.lib, opts.BinaryDir, match, m.setDialogueInstallStep); err != nil {
		return err
	}
	if !isRegularFile(files.bin) {
		return fmt.Errorf("installed sherpa-onnx runtime is missing %s", diarizerExecutableName())
	}
	modelDir := filepath.Dir(files.segmentation)
	if opts.ModelDir != "" {
		m.setDialogueInstallStep("Importing local speaker models")
		if err := importLocalDiarizationModels(opts.ModelDir, modelDir); err != nil {
			return fmt.Errorf("import speaker diarization models: %w", err)
		}
	} else if err := m.downloadDiarizationModels(ctx, client, stage, modelDir); err != nil {
		return err
	}
	if !files.available() {
		return fmt.Errorf("Dialogue resources require both segmentation.onnx and embedding.onnx.")
	}

	m.setDialogueInstallStep("Finalizing dialogue installation")
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	// A previously installed diarizer may have started while we downloaded.
	if m.diarizationDone != nil {
		return ErrBusy
	}
	return dialogueRelease.publish(stage, m.root)
}

func (m *Manager) downloadDiarizationModels(ctx context.Context, client *http.Client, stage, modelDir string) error {
	if err := os.MkdirAll(modelDir, 0o700); err != nil {
		return err
	}
	m.setInstallStep("Downloading speaker segmentation model")
	archive := filepath.Join(stage, "segmentation.tar.bz2")
	if err := downloadFile(ctx, client, defaultSegmentationArchiveURL, archive, maxSegmentationArchiveBytes); err != nil {
		return fmt.Errorf("download speaker segmentation model: %w", err)
	}
	m.setInstallStep("Extracting speaker segmentation model")
	if err := extractSegmentationModel(archive, filepath.Join(modelDir, "segmentation.onnx")); err != nil {
		return fmt.Errorf("extract speaker segmentation model: %w", err)
	}
	m.setInstallStep("Downloading speaker embedding model")
	if err := downloadFile(ctx, client, defaultEmbeddingModelURL, filepath.Join(modelDir, "embedding.onnx"), diarizationMaxModelBytes); err != nil {
		return fmt.Errorf("download speaker embedding model: %w", err)
	}
	return nil
}

func extractSegmentationModel(archive, dst string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	return extractSegmentationTar(bzip2.NewReader(f), dst)
}

func extractSegmentationTar(r io.Reader, dst string) error {
	limited := &io.LimitedReader{R: r, N: maxSegmentationTarBytes + 1}
	tr := tar.NewReader(limited)
	found := false
	for {
		hdr, err := tr.Next()
		if limited.N == 0 {
			return fmt.Errorf("segmentation archive exceeds %d uncompressed bytes", maxSegmentationTarBytes)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(hdr.Name, "./")
		if path.Base(strings.ReplaceAll(name, "\\", "/")) != "model.onnx" {
			continue
		}
		if found {
			return fmt.Errorf("segmentation archive contains multiple model.onnx entries")
		}
		if !fs.ValidPath(name) || strings.ContainsAny(name, "\\:") || (hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA) {
			return fmt.Errorf("segmentation archive requires a regular model.onnx at a relative path")
		}
		if hdr.Size <= 0 || hdr.Size > diarizationMaxModelBytes {
			return fmt.Errorf("segmentation model size must be between 1 and %d bytes", diarizationMaxModelBytes)
		}
		if err := writeExtractedFile(dst, tr, 0o600); err != nil {
			return err
		}
		found = true
	}
	if !found {
		return fmt.Errorf("segmentation archive is missing model.onnx")
	}
	// Read through the end of the bzip2 stream to check its integrity,
	// including any tar padding, without allowing unlimited decompression.
	if _, err := io.Copy(io.Discard, limited); err != nil {
		return err
	}
	if limited.N == 0 {
		return fmt.Errorf("segmentation archive exceeds %d uncompressed bytes", maxSegmentationTarBytes)
	}
	return nil
}

func importLocalDiarizationModels(srcRoot, dstDir string) error {
	names := []string{"segmentation.onnx", "embedding.onnx"}
	// Prefer a dedicated subdirectory, but also accept the pair alongside
	// model.int8.onnx. Never mix models from the two directories.
	for _, srcDir := range []string{filepath.Join(srcRoot, "diarization"), srcRoot} {
		present := 0
		for _, name := range names {
			info, err := os.Stat(filepath.Join(srcDir, name))
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > diarizationMaxModelBytes {
				return fmt.Errorf("%s must be a regular file between 1 and %d bytes", name, diarizationMaxModelBytes)
			}
			present++
		}
		if present == 0 {
			continue
		}
		if present != len(names) {
			return fmt.Errorf("%s must contain both segmentation.onnx and embedding.onnx", srcDir)
		}
		if err := os.MkdirAll(dstDir, 0o700); err != nil {
			return err
		}
		for _, name := range names {
			if err := copyDiarizationModel(filepath.Join(srcDir, name), filepath.Join(dstDir, name)); err != nil {
				return fmt.Errorf("copy %s: %w", name, err)
			}
		}
		return nil
	}
	return nil
}

func copyDiarizationModel(src, dst string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	return writeBoundedDiarizationFile(dst, f, diarizationMaxModelBytes)
}

func writeBoundedDiarizationFile(dst string, r io.Reader, maxBytes int64) error {
	limited := &io.LimitedReader{R: r, N: maxBytes + 1}
	if err := writeExtractedFile(dst, limited, 0o600); err != nil {
		return err
	}
	if limited.N == 0 {
		return fmt.Errorf("resource exceeds %d bytes", maxBytes)
	}
	if limited.N == maxBytes+1 {
		return fmt.Errorf("empty resource")
	}
	return nil
}
