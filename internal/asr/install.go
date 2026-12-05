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

var asrRelease = installRelease{backupDir: installBackupDir, entries: []string{"bin", "lib", "models", "manifest.json"}, label: "ASR"}

type installRelease struct {
	backupDir string
	entries   []string
	label     string
}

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
	return m.reserveMutation(installing, nil)
}

func (m *Manager) reserveMutation(installing bool, guard func(func() error) error) error {
	m.mu.Lock()
	if m.mutating || m.status.DialogueInstalling || (!installing && (m.active > 0 || m.diarizationDone != nil)) {
		m.mu.Unlock()
		return ErrBusy
	}
	reserve := func() error {
		m.mutating = true
		if installing {
			m.status.Installing = true
			m.status.InstallStep = "Preparing ASR directory"
			m.status.Error = ""
		}
		return nil
	}
	if guard == nil {
		guard = func(commit func() error) error { return commit() }
	}
	err := guard(reserve)
	m.mu.Unlock()
	if err == nil {
		m.notify()
	}
	return err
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
// SenseVoiceSmall INT8 and Silero VAD under m.root. Dialogue resources have a separate installer.
// Existing inference continues while the installer stages and validates the release.
func (m *Manager) Install(ctx context.Context, opts InstallOptions) error {
	if err := m.beginMutation(true); err != nil {
		return err
	}
	return m.install(ctx, opts)
}

// BeginInstall reserves installation synchronously and installs in the
// background. If accepted, done is called after the final status is published.
func (m *Manager) BeginInstall(ctx context.Context, opts InstallOptions, done func()) error {
	return m.BeginInstallGuarded(ctx, opts, done, nil)
}

// BeginInstallGuarded runs the synchronous reservation inside guard. The guard
// must invoke its callback synchronously exactly once to accept, or return an
// error without calling it. Notification and background work run outside it.
func (m *Manager) BeginInstallGuarded(ctx context.Context, opts InstallOptions, done func(), guard func(func() error) error) error {
	if err := m.reserveMutation(true, guard); err != nil {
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

func (m *Manager) install(ctx context.Context, opts InstallOptions) error {
	return m.installWithClient(ctx, opts, &http.Client{Timeout: 15 * time.Minute})
}

func (m *Manager) installWithClient(ctx context.Context, opts InstallOptions, client *http.Client) (retErr error) {
	defer func() { m.endMutation(retErr) }()

	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(m.root, 0o700); err != nil {
		return fmt.Errorf("create ASR directory: %w", err)
	}
	if _, err := os.Lstat(filepath.Join(m.root, installBackupDir)); !os.IsNotExist(err) {
		if err := m.withIdleInference(ctx, func() error { return asrRelease.rollback(m.root) }); err != nil {
			return fmt.Errorf("recover previous ASR installation: %w", err)
		}
	}
	stage, err := os.MkdirTemp(m.root, ".install-*")
	if err != nil {
		return fmt.Errorf("create ASR staging directory: %w", err)
	}
	defer os.RemoveAll(stage)

	files := speechFiles(stage)
	stageBin := filepath.Dir(files.offlineBinary())
	stageLib := filepath.Join(stage, "lib")
	stageSenseVoice := files.modelDir()
	for _, dir := range []string{stageBin, stageLib, stageSenseVoice} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}

	if err := m.stageRuntime(ctx, client, stage, stageBin, stageLib, opts.BinaryDir, isASRBinary, m.setInstallStep); err != nil {
		return err
	}

	if !isRegularFile(files.offlineBinary()) {
		return fmt.Errorf("installed sherpa-onnx runtime is missing %s", filepath.Base(files.offlineBinary()))
	}

	// 2. Install SenseVoiceSmall INT8 and Silero VAD models.
	if opts.ModelDir != "" {
		m.setInstallStep("Importing local SenseVoiceSmall model")
		if err := importLocalModels(opts.ModelDir, stageSenseVoice, files.vadModelPath()); err != nil {
			return err
		}
	} else {
		modelURL := m.modelURL
		if modelURL == "" {
			modelURL = defaultModelArchiveURL
		}
		m.setInstallStep("Downloading SenseVoiceSmall model")
		modelArchive := filepath.Join(stage, "sensevoice.tar.bz2")
		if err := downloadFile(ctx, client, modelURL, modelArchive, 0); err != nil {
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
		if err := downloadFile(ctx, client, vadURL, files.vadModelPath(), 0); err != nil {
			return fmt.Errorf("download Silero VAD model: %w", err)
		}
	}

	if !isRegularFile(files.modelPath()) || !isRegularFile(files.tokensPath()) {
		return fmt.Errorf("SenseVoiceSmall model directory must contain model.int8.onnx and tokens.txt")
	}
	if err := validateStagedVAD(ctx, files, opts); err != nil {
		return err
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
	return m.withIdleInference(ctx, func() error {
		if err := asrRelease.publish(stage, m.root); err != nil {
			return err
		}
		// 已在暂存目录验证过；切换目录后重新记录已发布文件的身份。
		assets, err := m.speechFiles().vadAssets()
		m.vadProbe = vadProbe{assets: assets, checked: time.Now(), ok: err == nil}
		return nil
	})
}

// 等待旧发布空闲，然后在锁内切换。等待期间仍可推理，只有已经空闲、
// 即将切换时才短暂阻止新推理，也不把忙碌状态广播为资源不可用。
func (m *Manager) withIdleInference(ctx context.Context, publish func() error) error {
	m.mu.Lock()
	if m.active > 0 && ctx.Err() == nil {
		idle := make(chan struct{})
		m.inferenceIdle = idle
		m.mu.Unlock()
		select {
		case <-idle:
		case <-ctx.Done():
		}
		m.mu.Lock()
		m.inferenceIdle = nil
	}
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return publish()
}

// DialogueOnlineInstallAvailable is the shared installer archive capability.
// Offline imports remain supported even when no downloadable runtime exists.
func (m *Manager) DialogueOnlineInstallAvailable() bool {
	_, err := m.runtimeArchiveURL()
	return err == nil
}

func (m *Manager) runtimeArchiveURL() (string, error) {
	if m.runtimeURL != "" {
		return m.runtimeURL, nil
	}
	return defaultRuntimeArchiveURL(runtime.GOOS, runtime.GOARCH)
}

func (m *Manager) stageRuntime(ctx context.Context, client *http.Client, stage, binDir, libDir, binaryDir string, matchBinary func(string) bool, setStep func(string)) error {
	if binaryDir != "" {
		setStep("Importing local sherpa-onnx binaries")
		if err := importLocalBinaries(binaryDir, binDir, libDir, matchBinary); err != nil {
			return err
		}
	} else {
		runtimeURL, err := m.runtimeArchiveURL()
		if err != nil {
			return err
		}
		setStep("Downloading sherpa-onnx runtime")
		archivePath := filepath.Join(stage, "runtime.tar.bz2")
		if err := downloadFile(ctx, client, runtimeURL, archivePath, 0); err != nil {
			return fmt.Errorf("download sherpa-onnx runtime: %w", err)
		}
		setStep("Extracting sherpa-onnx runtime")
		if err := extractRuntimeArchive(archivePath, binDir, libDir, matchBinary); err != nil {
			return fmt.Errorf("extract sherpa-onnx runtime: %w", err)
		}
	}
	return nil
}

// Uninstall removes managed ASR and dialogue resources.
// It returns ErrBusy while transcription or another mutation is in progress.
func (m *Manager) Uninstall(_ context.Context) (retErr error) {
	if err := m.beginMutation(false); err != nil {
		return err
	}
	defer func() { m.endMutation(retErr) }()

	m.mu.Lock()
	defer m.mu.Unlock()
	m.status.DialogueError = ""
	return errors.Join(asrRelease.remove(m.root), dialogueRelease.remove(m.root))
}

func (release installRelease) remove(root string) error {
	var removeErr error
	for _, rel := range release.entries {
		removeErr = errors.Join(removeErr, os.RemoveAll(filepath.Join(root, rel)))
	}
	if removeErr != nil {
		return removeErr
	}
	return os.RemoveAll(filepath.Join(root, release.backupDir))
}

func (release installRelease) publish(stage, root string) (retErr error) {
	backup := filepath.Join(root, release.backupDir)
	if err := os.Mkdir(backup, 0o700); err != nil {
		return fmt.Errorf("create %s rollback directory: %w", release.label, err)
	}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, release.rollback(root))
		}
	}()

	// Move all previous entries out of the way before placing any new ones.
	// Lstat also preserves legacy symlinks, even if their targets are missing.
	for _, rel := range release.entries {
		current := filepath.Join(root, rel)
		if _, err := os.Lstat(current); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return fmt.Errorf("inspect current %s %s: %w", release.label, rel, err)
		}
		if err := os.Rename(current, filepath.Join(backup, rel)); err != nil {
			return fmt.Errorf("back up current %s %s: %w", release.label, rel, err)
		}
	}
	marker := filepath.Join(backup, installPublishMarker)
	if err := os.Mkdir(marker, 0o700); err != nil {
		return fmt.Errorf("begin %s publication: %w", release.label, err)
	}
	for _, rel := range release.entries {
		if err := os.Rename(filepath.Join(stage, rel), filepath.Join(root, rel)); err != nil {
			return fmt.Errorf("publish %s %s: %w", release.label, rel, err)
		}
	}

	// Detach the rollback directory in one rename to commit; the caller can
	// then clean up the previous release along with the staging files.
	retired := filepath.Join(stage, "previous")
	if err := os.Rename(backup, retired); err != nil {
		return fmt.Errorf("commit %s installation: %w", release.label, err)
	}
	return nil
}

func (release installRelease) rollback(root string) error {
	backup := filepath.Join(root, release.backupDir)
	info, err := os.Lstat(backup)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s rollback path is not a directory: %s", release.label, backup)
	}
	marker := filepath.Join(backup, installPublishMarker)
	if _, err := os.Lstat(marker); err == nil {
		// A publication may have put new entries at any of the final paths.
		// Remove them all before restoring anything, then clear the marker so
		// a retry cannot delete entries that have already been restored.
		for _, rel := range release.entries {
			if err := os.RemoveAll(filepath.Join(root, rel)); err != nil {
				return fmt.Errorf("remove unpublished %s %s: %w", release.label, rel, err)
			}
		}
		if err := os.Remove(marker); err != nil {
			return fmt.Errorf("clear %s publication marker: %w", release.label, err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect %s publication marker: %w", release.label, err)
	}
	var restoreErr error
	for _, rel := range release.entries {
		old := filepath.Join(backup, rel)
		if _, err := os.Lstat(old); os.IsNotExist(err) {
			continue
		} else if err != nil {
			restoreErr = errors.Join(restoreErr, fmt.Errorf("inspect backed-up %s %s: %w", release.label, rel, err))
			continue
		}
		if err := os.Rename(old, filepath.Join(root, rel)); err != nil {
			restoreErr = errors.Join(restoreErr, fmt.Errorf("restore previous %s %s: %w", release.label, rel, err))
		}
	}
	if restoreErr != nil {
		return fmt.Errorf("recover %s installation from %s: %w", release.label, backup, restoreErr)
	}
	if err := os.Remove(backup); err != nil {
		return fmt.Errorf("remove %s rollback directory: %w", release.label, err)
	}
	return nil
}

func downloadFile(ctx context.Context, client *http.Client, url, dst string, maxBytes int64) error {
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
	if maxBytes > 0 {
		if resp.ContentLength > maxBytes {
			return fmt.Errorf("download exceeds %d bytes", maxBytes)
		}
		return writeBoundedDiarizationFile(dst, resp.Body, maxBytes)
	}
	return writeExtractedFile(dst, resp.Body, 0o600)
}

func isASRBinary(name string) bool {
	base := strings.TrimSuffix(strings.ToLower(name), ".exe")
	return base == "sherpa-onnx-offline" || base == "sherpa-onnx-vad-with-offline-asr"
}

func isSharedLibrary(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".dll") ||
		strings.HasSuffix(lower, ".dylib") ||
		strings.Contains(lower, ".so")
}

func extractRuntimeArchive(archivePath, binDir, libDir string, matchBinary func(string) bool) error {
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
		case parent == "bin" && matchBinary(base):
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

func importLocalBinaries(srcRoot, binDir, libDir string, matchBinary func(string) bool) error {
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
			return matchBinary(n) || isSharedLibrary(n)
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
	if err := copyDir(srcRoot, binDir, matchBinary); err != nil {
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
