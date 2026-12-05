// Package asr manages the optional local sherpa-onnx + SenseVoiceSmall
// speech-to-text runtime on the Spool host. Like internal/voxl, it exposes no
// remote HTTP installation endpoints.
package asr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	Version        = "2.0.3"
	ModelVersion   = "sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2025-09-09"
	RuntimeName    = "sherpa-onnx"
	ModelName      = "SenseVoiceSmall (int8)"
	vadThresholdMs = 25_000
)

var (
	ErrUnavailable     = errors.New("Voice input (ASR) is not installed or enabled on this server")
	ErrBusy            = errors.New("Voice transcription is busy; try again shortly")
	ErrEmptyTranscript = errors.New("No speech detected in voice recording")
	// ErrDiarizationDeferred means meeting transcription took priority.
	ErrDiarizationDeferred = errors.New("speaker diarization deferred for meeting transcription")
	// ErrInputPreparation means local audio preparation failed before inference.
	ErrInputPreparation = errors.New("could not prepare audio for inference")
)

type Status struct {
	Installed                      bool   `json:"installed"`
	Installing                     bool   `json:"installing"`
	Running                        bool   `json:"running"`
	Directory                      string `json:"directory"`
	Runtime                        string `json:"runtime,omitempty"`
	RuntimeVersion                 string `json:"runtime_version,omitempty"`
	Model                          string `json:"model,omitempty"`
	Error                          string `json:"error,omitempty"`
	InstallStep                    string `json:"install_step,omitempty"`
	DialogueInstalled              bool   `json:"dialogue_installed"`
	DialogueLongInstalled          bool   `json:"dialogue_long_installed"`
	DialogueOnlineInstallAvailable bool   `json:"dialogue_online_install_available"`
	DialogueInstalling             bool   `json:"dialogue_installing"`
	DialogueInstallStep            string `json:"dialogue_install_step,omitempty"`
	DialogueError                  string `json:"dialogue_error,omitempty"`
	// StorageUnavailable is set by the host when voice files cannot be managed.
	StorageUnavailable bool `json:"storage_unavailable,omitempty"`
}

type Result struct {
	Text     string
	Language string
}

// Transcriber abstracts speech-to-text inference for testing and alternate engines.
type Transcriber interface {
	Transcribe(ctx context.Context, wavPath string, durationMs int) (Result, error)
}

type InstallOptions struct {
	// BinaryDir optionally imports pre-existing sherpa-onnx binaries and shared
	// libraries from a local directory instead of downloading from GitHub.
	BinaryDir string
	// ModelDir optionally imports pre-existing model.int8.onnx, tokens.txt, and
	// optional silero_vad.onnx from a local directory instead of downloading.
	ModelDir string
}

type Manager struct {
	root              string
	changed           func()
	mu                sync.Mutex
	status            Status
	enabled           bool
	mutating          bool
	active            int
	sem               chan struct{}
	meetingActive     bool
	diarizationCancel context.CancelCauseFunc
	diarizationDone   chan struct{}
	transcribeTimeout time.Duration
	vadThresholdMs    int
	transcriber       Transcriber
	runtimeURL        string
	modelURL          string
	vadURL            string

	embeddingHelper     string
	probeSlot           chan struct{}
	embeddingProbe      embeddingProbe
	fingerprintMu       sync.Mutex
	acousticFingerprint acousticFingerprint
}

func New(root string, changed func()) *Manager {
	return &Manager{
		root:              root,
		changed:           changed,
		sem:               make(chan struct{}, 2),
		transcribeTimeout: 45 * time.Second,
		vadThresholdMs:    vadThresholdMs,
		embeddingHelper:   installedSpeakerEmbeddingHelper(),
		probeSlot:         make(chan struct{}, 1),
	}
}

// SetTranscriber injects a custom Transcriber (primarily for tests).
func (m *Manager) SetTranscriber(t Transcriber) {
	m.mu.Lock()
	m.transcriber = t
	m.mu.Unlock()
	m.notify()
}

func (m *Manager) notify() {
	if m.changed != nil {
		m.changed()
	}
}

func (m *Manager) offlineBinary() string {
	name := "sherpa-onnx-offline"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(m.root, "bin", name)
}

func (m *Manager) vadOfflineBinary() string {
	name := "sherpa-onnx-vad-with-offline-asr"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(m.root, "bin", name)
}

func (m *Manager) modelDir() string {
	return filepath.Join(m.root, "models", "sensevoice-small-int8")
}

func (m *Manager) modelPath() string {
	return filepath.Join(m.modelDir(), "model.int8.onnx")
}

func (m *Manager) tokensPath() string {
	return filepath.Join(m.modelDir(), "tokens.txt")
}

func (m *Manager) vadModelPath() string {
	return filepath.Join(m.root, "models", "silero_vad.onnx")
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func (m *Manager) installedOnDisk() bool {
	// A failed or interrupted publication must not appear installed until
	// all previous entries have been restored or the new release is committed.
	if _, err := os.Lstat(filepath.Join(m.root, installBackupDir)); !os.IsNotExist(err) {
		return false
	}
	return isRegularFile(m.offlineBinary()) && isRegularFile(m.modelPath()) && isRegularFile(m.tokensPath())
}

// BaseStatus reports installed speech recognition and short-dialogue
// resources without starting the optional native embedding helper.
func (m *Manager) BaseStatus() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, _ := m.statusLocked()
	return v
}

func (m *Manager) Status() Status {
	v, _ := m.dialogueStatus(false)
	return v
}

// DialogueCapabilities returns enabled short- and long-dialogue support from
// the same snapshot and native capability check used by local settings.
func (m *Manager) DialogueCapabilities() (available, longAvailable bool) {
	status, usable := m.dialogueStatus(true)
	return usable && status.DialogueInstalled, usable && status.DialogueLongInstalled
}

func (m *Manager) dialogueStatus(requireEnabled bool) (Status, bool) {
	m.mu.Lock()
	status, files := m.statusLocked()
	usable := m.enabled && !m.mutating
	if !status.DialogueInstalled || (requireEnabled && !usable) {
		m.mu.Unlock()
		return status, usable
	}
	install, ok := m.embeddingInstallation(files)
	m.mu.Unlock()
	if !ok {
		return status, usable
	}
	probe := m.embeddingCapabilities(context.Background(), install)
	// Do not hold the manager lock across a child process, or combine an
	// old result with a different layout published while the probe ran.
	m.mu.Lock()
	defer m.mu.Unlock()
	status, files = m.statusLocked()
	usable = m.enabled && !m.mutating
	if status.DialogueInstalled && probe.ok {
		if latest, ok := m.embeddingInstallation(files); ok && latest == install {
			assets, err := latest.assets()
			status.DialogueLongInstalled = err == nil && sameDialogueAssets(assets, probe.assets)
		}
	}
	return status, usable
}

func (m *Manager) statusLocked() (Status, diarizationFiles) {
	v := m.status
	v.Directory = m.root
	v.Runtime = RuntimeName
	v.RuntimeVersion = Version
	v.Model = ModelName
	v.Running = m.active > 0
	v.Installed = m.transcriber != nil || m.installedOnDisk()
	v.DialogueOnlineInstallAvailable = m.DialogueOnlineInstallAvailable()
	var files diarizationFiles
	if m.transcriber == nil && v.Installed {
		files = m.diarizationFiles()
		v.DialogueInstalled = files.available()
	}
	return v, files
}

func (m *Manager) SetEnabled(enabled bool) {
	m.mu.Lock()
	changed := m.enabled != enabled
	m.enabled = enabled
	m.mu.Unlock()
	if changed {
		m.notify()
	}
}

func (m *Manager) Enabled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.enabled
}

func (m *Manager) Available() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.availableLocked()
}

func (m *Manager) availableLocked() bool {
	return m.enabled && !m.mutating && (m.transcriber != nil || m.installedOnDisk())
}

type inference struct {
	custom    Transcriber
	threshold int
}

func withInference[T any](ctx context.Context, m *Manager, timeout time.Duration, run func(context.Context, inference) (T, error)) (T, error) {
	var zero T
	if !m.Available() {
		return zero, ErrUnavailable
	}
	select {
	case m.sem <- struct{}{}:
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-time.After(5 * time.Second):
		return zero, ErrBusy
	}
	defer func() { <-m.sem }()

	m.mu.Lock()
	// 等待期间的配置变更不能与推理同时访问运行时。
	if !m.availableLocked() {
		m.mu.Unlock()
		return zero, ErrUnavailable
	}
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return zero, err
	}
	m.active++
	config := inference{custom: m.transcriber, threshold: m.vadThresholdMs}
	if timeout == 0 {
		timeout = m.transcribeTimeout
	}
	m.mu.Unlock()
	m.notify()
	defer func() {
		m.mu.Lock()
		m.active--
		m.mu.Unlock()
		m.notify()
	}()

	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	return run(ctx, config)
}

// Transcribe converts a 16 kHz mono PCM WAV file into text using SenseVoiceSmall.
func (m *Manager) Transcribe(ctx context.Context, wavPath string, durationMs int) (Result, error) {
	res, err := withInference(ctx, m, 0, func(ctx context.Context, config inference) (Result, error) {
		if config.custom != nil {
			return config.custom.Transcribe(ctx, wavPath, durationMs)
		}
		useVAD := durationMs > config.threshold && isRegularFile(m.vadOfflineBinary()) && isRegularFile(m.vadModelPath())
		raw, err := m.runSherpa(ctx, wavPath, useVAD)
		if err != nil {
			return Result{}, err
		}
		if useVAD {
			return parseVADOutput(raw), nil
		}
		return parseOfflineOutput(raw)
	})
	if err != nil {
		return Result{}, err
	}
	res.Text = CleanTranscript(res.Text)
	res.Language = NormalizeLanguage(res.Language)
	if res.Text == "" {
		return Result{}, ErrEmptyTranscript
	}
	return res, nil
}

func (m *Manager) runSherpa(ctx context.Context, wavPath string, useVAD bool) (string, error) {
	threads := min(4, max(1, runtime.NumCPU()))

	bin := m.offlineBinary()
	args := []string{
		"--sense-voice-model=" + m.modelPath(),
		"--sense-voice-language=auto",
		"--sense-voice-use-itn=true",
		"--tokens=" + m.tokensPath(),
		fmt.Sprintf("--num-threads=%d", threads),
		"--debug=false",
	}
	if useVAD {
		paddedPath, err := writeVADInput(wavPath)
		if err != nil {
			return "", fmt.Errorf("%w: prepare sherpa-onnx VAD input: %w", ErrInputPreparation, err)
		}
		defer os.Remove(paddedPath)
		wavPath = paddedPath
		bin = m.vadOfflineBinary()
		args = append(args, "--silero-vad-model="+m.vadModelPath())
	}

	cmd := exec.CommandContext(ctx, bin, append(args, wavPath)...)
	cmd.Env = m.runtimeEnv(os.Environ())
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			if errors.Is(ctxErr, context.DeadlineExceeded) {
				return "", fmt.Errorf("voice transcription timed out: %w", ctxErr)
			}
			return "", ctxErr
		}
		detail := strings.TrimSpace(stderr.String())
		if len(detail) > 240 {
			detail = detail[len(detail)-240:]
		}
		if detail != "" {
			return "", fmt.Errorf("sherpa-onnx failed: %w (%s)", err, detail)
		}
		return "", fmt.Errorf("sherpa-onnx failed: %w", err)
	}
	return stdout.String(), nil
}

func (m *Manager) runtimeEnv(base []string) []string {
	libDir := filepath.Join(m.root, "lib")
	binDir := filepath.Join(m.root, "bin")
	switch runtime.GOOS {
	case "darwin":
		return prependEnvPath(base, "DYLD_LIBRARY_PATH", libDir+string(os.PathListSeparator)+binDir)
	case "linux":
		return prependEnvPath(base, "LD_LIBRARY_PATH", libDir+string(os.PathListSeparator)+binDir)
	case "windows":
		return prependEnvPath(base, "PATH", binDir+string(os.PathListSeparator)+libDir)
	default:
		return base
	}
}

func prependEnvPath(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	found := false
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) || (runtime.GOOS == "windows" && strings.EqualFold(entry[:min(len(entry), len(prefix))], prefix)) {
			existing := entry[len(prefix):]
			if existing != "" {
				out = append(out, prefix+value+string(os.PathListSeparator)+existing)
			} else {
				out = append(out, prefix+value)
			}
			found = true
			continue
		}
		out = append(out, entry)
	}
	if !found {
		out = append(out, prefix+value)
	}
	return out
}

type sherpaOfflineJSON struct {
	Lang string `json:"lang"`
	Text string `json:"text"`
}

func parseOfflineOutput(raw string) (Result, error) {
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var parsed sherpaOfflineJSON
		if err := json.Unmarshal([]byte(line), &parsed); err == nil {
			return Result{Text: parsed.Text, Language: parsed.Lang}, nil
		}
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed != "" {
		return Result{Text: trimmed}, nil
	}
	return Result{}, nil
}

var vadLinePattern = regexp.MustCompile(`^\s*\d+(?:\.\d+)?\s*--\s*\d+(?:\.\d+)?:\s*(.*)$`)

func parseVADOutput(raw string) Result {
	var parts []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if match := vadLinePattern.FindStringSubmatch(line); match != nil {
			if segment := strings.TrimSpace(match[1]); segment != "" {
				parts = append(parts, segment)
			}
			continue
		}
		// Fallback if a custom helper emits JSON lines.
		if strings.HasPrefix(line, "{") {
			var parsed sherpaOfflineJSON
			if err := json.Unmarshal([]byte(line), &parsed); err == nil && strings.TrimSpace(parsed.Text) != "" {
				parts = append(parts, strings.TrimSpace(parsed.Text))
			}
		}
	}
	return Result{Text: strings.Join(parts, " ")}
}

var senseVoiceTagPattern = regexp.MustCompile(`<\|[^|>]+\|>`)

// CleanTranscript removes any residual SenseVoice control tags and normalizes whitespace.
func CleanTranscript(text string) string {
	cleaned := senseVoiceTagPattern.ReplaceAllString(text, "")
	cleaned = strings.ReplaceAll(cleaned, "\r\n", "\n")
	return strings.TrimSpace(cleaned)
}

// NormalizeLanguage converts SenseVoice language tokens such as "<|zh|>" to "zh".
func NormalizeLanguage(lang string) string {
	lang = strings.TrimSpace(lang)
	lang = strings.TrimPrefix(lang, "<|")
	lang = strings.TrimSuffix(lang, "|>")
	lang = strings.ToLower(strings.TrimSpace(lang))
	switch lang {
	case "zh", "en", "ja", "ko", "yue":
		return lang
	default:
		return ""
	}
}
