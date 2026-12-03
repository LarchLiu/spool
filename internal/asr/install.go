package asr

import (
	"archive/tar"
	"compress/bzip2"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	defaultModelArchiveURL = "https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/" + ModelVersion + ".tar.bz2"
	defaultVADModelURL     = "https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/silero_vad.onnx"
	installBackupDir       = ".install-rollback"
	installPublishMarker   = ".publishing"
)

var installEntries = [...]string{"bin", "lib", "models", "manifest.json"}

func defaultRuntimeArchiveURL(goos, goarch string) (string, error) {
	base := "https://github.com/k2-fsa/sherpa-onnx/releases/download/v" + Version + "/"
	switch goos + "/" + goarch {
	case "darwin/arm64":
		return base + "sherpa-onnx-v" + Version + "-osx-arm64-shared-no-tts.tar.bz2", nil
	case "darwin/amd64":
		return base + "sherpa-onnx-v" + Version + "-osx-x64-shared-no-tts.tar.bz2", nil
	case "linux/amd64":
		return base + "sherpa-onnx-v" + Version + "-linux-x64-shared-no-tts.tar.bz2", nil
	case "linux/arm64":
		return base + "sherpa-onnx-v" + Version + "-linux-aarch64-shared-cpu.tar.bz2", nil
	case "windows/amd64":
		return base + "sherpa-onnx-v" + Version + "-win-x64-shared-MT-Release-no-tts.tar.bz2", nil
	default:
		return "", fmt.Errorf("prebuilt sherpa-onnx runtime is not available for %s/%s; pass --binary-dir with local binaries", goos, goarch)
	}
}

func (m *Manager) beginMutation(installing bool) error {
	m.mu.Lock()
	if m.active > 0 || m.mutating {
		m.mu.Unlock()
		return ErrBusy
	}
	m.mutating = true
	if installing {
		m.status.Installing = true
		m.status.InstallStep = "Preparing ASR directory"
		m.status.Error = ""
	}
	m.mu.Unlock()
	m.notify()
	return nil
}

func (m *Manager) endMutation(opErr error) {
	m.mu.Lock()
	if m.status.Installing {
		m.status.Installing = false
		m.status.InstallStep = ""
	}
	if opErr != nil {
		m.status.Error = opErr.Error()
	} else {
		m.status.Error = ""
	}
	m.mutating = false
	m.mu.Unlock()
	m.notify()
}

func (m *Manager) setInstallStep(step string) {
	m.mu.Lock()
	m.status.InstallStep = step
	m.mu.Unlock()
	m.notify()
}

// Install downloads (or imports from local paths) the sherpa-onnx runtime,
// SenseVoiceSmall INT8 model, and Silero VAD model under m.root.
// It returns ErrBusy while transcription or another mutation is in progress.
func (m *Manager) Install(ctx context.Context, opts InstallOptions) error {
	if err := m.beginMutation(true); err != nil {
		return err
	}
	return m.install(ctx, opts)
}

// BeginInstall reserves installation synchronously and installs in the
// background. If accepted, done is called after the final status is published.
func (m *Manager) BeginInstall(ctx context.Context, opts InstallOptions, done func()) error {
	if err := m.beginMutation(true); err != nil {
		return err
	}
	go func() {
		if done != nil {
			defer done()
		}
		_ = m.install(ctx, opts)
	}()
	return nil
}

func (m *Manager) install(ctx context.Context, opts InstallOptions) (retErr error) {
	defer func() { m.endMutation(retErr) }()

	if err := os.MkdirAll(m.root, 0o700); err != nil {
		return fmt.Errorf("create ASR directory: %w", err)
	}
	m.mu.Lock()
	err := rollbackInstallation(m.root)
	m.mu.Unlock()
	if err != nil {
		return fmt.Errorf("recover previous ASR installation: %w", err)
	}
	stage, err := os.MkdirTemp(m.root, ".install-*")
	if err != nil {
		return fmt.Errorf("create ASR staging directory: %w", err)
	}
	defer os.RemoveAll(stage)

	stageBin := filepath.Join(stage, "bin")
	stageLib := filepath.Join(stage, "lib")
	stageModels := filepath.Join(stage, "models")
	stageSenseVoice := filepath.Join(stageModels, "sensevoice-small-int8")
	for _, dir := range []string{stageBin, stageLib, stageSenseVoice} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}

	// 1. Install runtime binaries and shared libraries.
	if opts.BinaryDir != "" {
		m.setInstallStep("Importing local sherpa-onnx binaries")
		if err := importLocalBinaries(opts.BinaryDir, stageBin, stageLib); err != nil {
			return err
		}
	} else {
		runtimeURL := m.runtimeURL
		if runtimeURL == "" {
			var err error
			runtimeURL, err = defaultRuntimeArchiveURL(runtime.GOOS, runtime.GOARCH)
			if err != nil {
				return err
			}
		}
		m.setInstallStep("Downloading sherpa-onnx runtime")
		archivePath := filepath.Join(stage, "runtime.tar.bz2")
		if err := downloadFile(ctx, runtimeURL, archivePath); err != nil {
			return fmt.Errorf("download sherpa-onnx runtime: %w", err)
		}
		m.setInstallStep("Extracting sherpa-onnx runtime")
		if err := extractRuntimeArchive(archivePath, stageBin, stageLib); err != nil {
			return fmt.Errorf("extract sherpa-onnx runtime: %w", err)
		}
	}

	offlineName := filepath.Base(m.offlineBinary())
	if !isRegularFile(filepath.Join(stageBin, offlineName)) {
		return fmt.Errorf("installed sherpa-onnx runtime is missing %s", offlineName)
	}

	// 2. Install SenseVoiceSmall INT8 and Silero VAD models.
	if opts.ModelDir != "" {
		m.setInstallStep("Importing local SenseVoiceSmall model")
		if err := importLocalModels(opts.ModelDir, stageSenseVoice, filepath.Join(stageModels, "silero_vad.onnx")); err != nil {
			return err
		}
	} else {
		modelURL := m.modelURL
		if modelURL == "" {
			modelURL = defaultModelArchiveURL
		}
		m.setInstallStep("Downloading SenseVoiceSmall model")
		modelArchive := filepath.Join(stage, "sensevoice.tar.bz2")
		if err := downloadFile(ctx, modelURL, modelArchive); err != nil {
			return fmt.Errorf("download SenseVoiceSmall model: %w", err)
		}
		m.setInstallStep("Extracting SenseVoiceSmall model")
		if err := extractSenseVoiceModel(modelArchive, stageSenseVoice); err != nil {
			return fmt.Errorf("extract SenseVoiceSmall model: %w", err)
		}

		vadURL := m.vadURL
		if vadURL == "" {
			vadURL = defaultVADModelURL
		}
		m.setInstallStep("Downloading Silero VAD model")
		if err := downloadFile(ctx, vadURL, filepath.Join(stageModels, "silero_vad.onnx")); err != nil {
			return fmt.Errorf("download Silero VAD model: %w", err)
		}
	}

	if !isRegularFile(filepath.Join(stageSenseVoice, "model.int8.onnx")) || !isRegularFile(filepath.Join(stageSenseVoice, "tokens.txt")) {
		return fmt.Errorf("SenseVoiceSmall model directory must contain model.int8.onnx and tokens.txt")
	}

	manifest, err := json.MarshalIndent(map[string]string{
		"runtime":       RuntimeName,
		"version":       Version,
		"model":         ModelName,
		"model_version": ModelVersion,
		"installed_at":  time.Now().UTC().Format(time.RFC3339),
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode ASR manifest: %w", err)
	}
	if err := os.WriteFile(filepath.Join(stage, "manifest.json"), manifest, 0o600); err != nil {
		return fmt.Errorf("stage ASR manifest: %w", err)
	}

	// 3. Publish the release and its manifest as one transaction.
	m.setInstallStep("Finalizing ASR installation")
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return publishInstallation(stage, m.root)
}

// Uninstall removes locally installed ASR binaries and models.
// It returns ErrBusy while transcription or another mutation is in progress.
func (m *Manager) Uninstall(_ context.Context) (retErr error) {
	if err := m.beginMutation(false); err != nil {
		return err
	}
	defer func() { m.endMutation(retErr) }()

	m.mu.Lock()
	defer m.mu.Unlock()
	var firstErr error
	for _, rel := range installEntries {
		if err := os.RemoveAll(filepath.Join(m.root, rel)); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		return firstErr
	}
	return os.RemoveAll(filepath.Join(m.root, installBackupDir))
}

func publishInstallation(stage, root string) (retErr error) {
	backup := filepath.Join(root, installBackupDir)
	if err := os.Mkdir(backup, 0o700); err != nil {
		return fmt.Errorf("create ASR rollback directory: %w", err)
	}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, rollbackInstallation(root))
		}
	}()

	// Move all previous entries out of the way before placing any new ones.
	// Lstat also preserves legacy symlinks, even if their targets are missing.
	for _, rel := range installEntries {
		current := filepath.Join(root, rel)
		if _, err := os.Lstat(current); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return fmt.Errorf("inspect current ASR %s: %w", rel, err)
		}
		if err := os.Rename(current, filepath.Join(backup, rel)); err != nil {
			return fmt.Errorf("back up current ASR %s: %w", rel, err)
		}
	}
	marker := filepath.Join(backup, installPublishMarker)
	if err := os.Mkdir(marker, 0o700); err != nil {
		return fmt.Errorf("begin ASR publication: %w", err)
	}
	for _, rel := range installEntries {
		if err := os.Rename(filepath.Join(stage, rel), filepath.Join(root, rel)); err != nil {
			return fmt.Errorf("publish ASR %s: %w", rel, err)
		}
	}

	// Detach the rollback directory in one rename to commit; the caller can
	// then clean up the previous release along with the staging files.
	retired := filepath.Join(stage, "previous")
	if err := os.Rename(backup, retired); err != nil {
		return fmt.Errorf("commit ASR installation: %w", err)
	}
	return nil
}

func rollbackInstallation(root string) error {
	backup := filepath.Join(root, installBackupDir)
	info, err := os.Lstat(backup)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("ASR rollback path is not a directory: %s", backup)
	}
	marker := filepath.Join(backup, installPublishMarker)
	if _, err := os.Lstat(marker); err == nil {
		// A publication may have put new entries at any of the final paths.
		// Remove them all before restoring anything, then clear the marker so
		// a retry cannot delete entries that have already been restored.
		for _, rel := range installEntries {
			if err := os.RemoveAll(filepath.Join(root, rel)); err != nil {
				return fmt.Errorf("remove unpublished ASR %s: %w", rel, err)
			}
		}
		if err := os.Remove(marker); err != nil {
			return fmt.Errorf("clear ASR publication marker: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect ASR publication marker: %w", err)
	}
	var restoreErr error
	for _, rel := range installEntries {
		old := filepath.Join(backup, rel)
		if _, err := os.Lstat(old); os.IsNotExist(err) {
			continue
		} else if err != nil {
			restoreErr = errors.Join(restoreErr, fmt.Errorf("inspect backed-up ASR %s: %w", rel, err))
			continue
		}
		if err := os.Rename(old, filepath.Join(root, rel)); err != nil {
			restoreErr = errors.Join(restoreErr, fmt.Errorf("restore previous ASR %s: %w", rel, err))
		}
	}
	if restoreErr != nil {
		return fmt.Errorf("recover ASR installation from %s: %w", backup, restoreErr)
	}
	if err := os.Remove(backup); err != nil {
		return fmt.Errorf("remove ASR rollback directory: %w", err)
	}
	return nil
}

func downloadFile(ctx context.Context, url, dst string) error {
	client := &http.Client{Timeout: 15 * time.Minute}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Spool")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, resp.Body)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func isWantedRuntimeBinary(name string) bool {
	base := strings.ToLower(strings.TrimSuffix(name, ".exe"))
	return base == "sherpa-onnx-offline" || base == "sherpa-onnx-vad-with-offline-asr"
}

func isSharedLibrary(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".dll") ||
		strings.HasSuffix(lower, ".dylib") ||
		strings.Contains(lower, ".so")
}

func extractRuntimeArchive(archivePath, binDir, libDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	tr := tar.NewReader(bzip2.NewReader(f))
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		clean := path.Clean(strings.ReplaceAll(hdr.Name, "\\", "/"))
		if clean == "." || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "..") {
			continue
		}
		parts := strings.Split(clean, "/")
		if len(parts) < 2 {
			continue
		}
		parent := parts[len(parts)-2]
		base := parts[len(parts)-1]
		if base == "" || base == "." || base == ".." {
			continue
		}
		var dst string
		var mode os.FileMode
		switch {
		case parent == "bin" && isWantedRuntimeBinary(base):
			dst, mode = filepath.Join(binDir, base), 0o755
		case (parent == "lib" || parent == "bin") && isSharedLibrary(base):
			targetDir := libDir
			if parent == "bin" {
				targetDir = binDir
			}
			dst, mode = filepath.Join(targetDir, base), 0o755
		default:
			continue
		}
		switch hdr.Typeflag {
		case tar.TypeReg, tar.TypeRegA:
			if err := writeExtractedFile(dst, tr, mode); err != nil {
				return err
			}
		case tar.TypeSymlink:
			// Allow safe sibling symlinks (e.g. libonnxruntime.dylib -> libonnxruntime.1.17.1.dylib).
			linkTarget := path.Clean(strings.ReplaceAll(hdr.Linkname, "\\", "/"))
			if strings.HasPrefix(linkTarget, "/") || strings.Contains(linkTarget, "/") || linkTarget == "." || linkTarget == ".." {
				continue
			}
			_ = os.Remove(dst)
			if err := os.Symlink(linkTarget, dst); err != nil {
				return err
			}
		}
	}
	return nil
}

func extractSenseVoiceModel(archivePath, modelDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	tr := tar.NewReader(bzip2.NewReader(f))
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		clean := path.Clean(strings.ReplaceAll(hdr.Name, "\\", "/"))
		base := path.Base(clean)
		if base != "model.int8.onnx" && base != "tokens.txt" && base != "LICENSE" {
			continue
		}
		if err := writeExtractedFile(filepath.Join(modelDir, base), tr, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func writeExtractedFile(dst string, r io.Reader, mode os.FileMode) error {
	_ = os.Remove(dst)
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, r)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func importLocalBinaries(srcRoot, binDir, libDir string) error {
	info, err := os.Stat(srcRoot)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("binary directory not found: %s", srcRoot)
	}
	copyDir := func(dir, target string, match func(string) bool) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			name := entry.Name()
			if !match(name) {
				continue
			}
			src := filepath.Join(dir, name)
			dst := filepath.Join(target, name)
			if entry.Type()&os.ModeSymlink != 0 {
				link, err := os.Readlink(src)
				if err != nil {
					return err
				}
				if filepath.IsAbs(link) || link == "." || link == ".." || strings.Contains(link, string(filepath.Separator)) || strings.Contains(link, "/") {
					if err := copyFile(src, dst, 0o755); err != nil {
						return err
					}
					continue
				}
				_ = os.Remove(dst)
				if err := os.Symlink(link, dst); err != nil {
					return err
				}
				continue
			}
			if !entry.IsDir() {
				if err := copyFile(src, dst, 0o755); err != nil {
					return err
				}
			}
		}
		return nil
	}

	// Accept either a root containing bin/ and lib/, or a flat directory.
	if sub, err := os.Stat(filepath.Join(srcRoot, "bin")); err == nil && sub.IsDir() {
		if err := copyDir(filepath.Join(srcRoot, "bin"), binDir, func(n string) bool {
			return isWantedRuntimeBinary(n) || isSharedLibrary(n)
		}); err != nil {
			return err
		}
		if subLib, err := os.Stat(filepath.Join(srcRoot, "lib")); err == nil && subLib.IsDir() {
			if err := copyDir(filepath.Join(srcRoot, "lib"), libDir, isSharedLibrary); err != nil {
				return err
			}
		}
		return nil
	}
	if err := copyDir(srcRoot, binDir, isWantedRuntimeBinary); err != nil {
		return err
	}
	return copyDir(srcRoot, libDir, isSharedLibrary)
}

func importLocalModels(srcRoot, senseVoiceDir, vadDst string) error {
	info, err := os.Stat(srcRoot)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("model directory not found: %s", srcRoot)
	}
	for _, name := range []string{"model.int8.onnx", "tokens.txt", "LICENSE"} {
		src := filepath.Join(srcRoot, name)
		if isRegularFile(src) {
			if err := copyFile(src, filepath.Join(senseVoiceDir, name), 0o600); err != nil {
				return err
			}
		}
	}
	if vadSrc := filepath.Join(srcRoot, "silero_vad.onnx"); isRegularFile(vadSrc) {
		if err := copyFile(vadSrc, vadDst, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeExtractedFile(dst, in, mode)
}
