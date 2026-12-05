package asr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	DialogueAcousticWindowMs = 10 * 60 * 1000
	// DiarizationMaxDurationMs bounds the entire input timeline, including gaps.
	DiarizationMaxDurationMs = 30 * 60 * 1000
	DiarizationTimeout       = 10 * time.Minute
	// Dialogue keeps one cluster space for the complete recording.
	DialogueMaxDurationMs     = 60 * 60 * 1000
	LongDialogueMaxDurationMs = 3 * 60 * 60 * 1000
	DialogueMaxSpeakers       = 16
	DialogueTimeout           = 25 * time.Minute
	diarizationMaxWAVBytes    = 44 + DialogueMaxDurationMs*RequiredSampleRate/1000*(RequiredBitsPerSample/8)
	diarizationMaxModelBytes  = 256 << 20
	diarizationMaxStdout      = 1 << 20
	diarizationMaxClusters    = 64
)

// SpeakerTurn is a time span emitted by the diarizer. Cluster has meaning only
// within one inference result; it is neither a person ID nor a voiceprint.
type SpeakerTurn struct {
	StartMs, EndMs int
	Cluster        int
}

type diarizationFiles struct {
	bin, lib, segmentation, embedding string
}

func standaloneDiarizationFiles(root string) diarizationFiles {
	return diarizationFiles{
		bin:          filepath.Join(root, "bin", diarizerExecutableName()),
		lib:          filepath.Join(root, "lib"),
		segmentation: filepath.Join(root, "segmentation.onnx"),
		embedding:    filepath.Join(root, "embedding.onnx"),
	}
}

func (m *Manager) diarizationFiles() diarizationFiles {
	if _, err := os.Lstat(filepath.Join(m.root, dialogueRelease.backupDir)); os.IsNotExist(err) {
		managed := standaloneDiarizationFiles(filepath.Join(m.root, dialogueInstallDir))
		if managed.available() {
			return managed
		}
	}
	// Keep installations from the original bundled and manual layouts working.
	models := filepath.Join(m.root, "models", "diarization")
	bundled := diarizationFiles{filepath.Join(m.root, "bin", diarizerExecutableName()), filepath.Join(m.root, "lib"),
		filepath.Join(models, "segmentation.onnx"), filepath.Join(models, "embedding.onnx")}
	if bundled.available() {
		return bundled
	}
	return standaloneDiarizationFiles(filepath.Join(m.root, "diarization"))
}

func (files diarizationFiles) available() bool {
	if !isRegularFile(files.bin) {
		return false
	}
	for _, model := range []string{files.segmentation, files.embedding} {
		info, err := os.Stat(model)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > diarizationMaxModelBytes {
			return false
		}
	}
	return true
}

// DiarizationAvailable 检查本地分离资源及 ASR 开关，不加载模型。
func (m *Manager) DiarizationAvailable() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.availableLocked() && m.transcriber == nil && m.diarizationFiles().available()
}

// Diarize classifies a local 16 kHz mono PCM WAV using the same inference
// slots as transcription, but with its own deadline for whole meetings.
func (m *Manager) Diarize(ctx context.Context, wavPath string, durationMs int) (turns []SpeakerTurn, err error) {
	if durationMs <= 0 || durationMs > DiarizationMaxDurationMs {
		return nil, errors.New("speaker diarization requires audio up to 30 minutes")
	}
	return m.diarize(ctx, wavPath, durationMs, 0, DiarizationTimeout)
}

// DiarizeDialogue classifies the complete saved recording with a known headcount.
func (m *Manager) DiarizeDialogue(ctx context.Context, wavPath string, durationMs, speakers int) ([]SpeakerTurn, error) {
	// Long recordings use local speaker counts before matching clusters across windows.
	if durationMs <= 0 || durationMs > DialogueMaxDurationMs || speakers < 0 || speakers > DialogueMaxSpeakers || (speakers == 0 && durationMs > DialogueAcousticWindowMs) {
		return nil, errors.New("invalid dialogue duration or speaker count")
	}
	return m.diarize(ctx, wavPath, durationMs, speakers, DialogueTimeout)
}

func (m *Manager) diarize(ctx context.Context, wavPath string, durationMs, speakers int, timeout time.Duration) (turns []SpeakerTurn, err error) {
	path, err := filepath.Abs(wavPath)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve diarization input: %w", ErrInputPreparation, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("%w: stat diarization input: %w", ErrInputPreparation, err)
	}
	if !info.Mode().IsRegular() || info.Size() <= 44 || info.Size() > diarizationMaxWAVBytes || info.Size() > int64(44+durationMs*RequiredSampleRate/1000*(RequiredBitsPerSample/8)) {
		return nil, errors.New("invalid diarization WAV size")
	}
	ctx, finish, err := m.beginDiarization(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		if errors.Is(finish(), ErrDiarizationDeferred) {
			turns, err = nil, ErrDiarizationDeferred
		}
	}()
	return withInference(ctx, m, timeout, func(ctx context.Context, _ inference) ([]SpeakerTurn, error) {
		files := m.diarizationFiles()
		if !files.available() {
			return nil, ErrUnavailable
		}
		args := []string{
			"--segmentation.pyannote-model=" + files.segmentation,
			"--embedding.model=" + files.embedding,
			"--segmentation.provider=cpu", "--embedding.provider=cpu",
			"--segmentation.num-threads=2", "--embedding.num-threads=2", "--min-duration-off=0",
		}
		if speakers > 0 {
			args = append(args, fmt.Sprintf("--clustering.num-clusters=%d", speakers))
		}
		cmd := exec.CommandContext(ctx, files.bin, append(args, path)...)
		cmd.Env = files.runtimeEnv()
		cmd.WaitDelay = 2 * time.Second
		var stdout diarizationOutput
		cmd.Stdout = &stdout
		cmd.Stderr = io.Discard // Do not log operator paths or child process diagnostics.
		runErr := cmd.Run()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if stdout.exceeded {
			return nil, errors.New("speaker diarization exceeded stdout limit")
		}
		if runErr != nil {
			return nil, fmt.Errorf("sherpa-onnx speaker diarization failed: %w", runErr)
		}
		return parseDiarizationOutput(stdout.buffer.String(), durationMs)
	})
}

func (m *Manager) beginDiarization(ctx context.Context) (context.Context, func() error, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if m.meetingActive {
		return nil, nil, ErrDiarizationDeferred
	}
	if m.diarizationDone != nil {
		return nil, nil, ErrBusy
	}
	ctx, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	m.diarizationCancel, m.diarizationDone = cancel, done
	return ctx, func() error {
		m.mu.Lock()
		cause := context.Cause(ctx)
		m.diarizationCancel, m.diarizationDone = nil, nil
		close(done)
		m.mu.Unlock()
		cancel(nil)
		return cause
	}, nil
}

func (files diarizationFiles) runtimeEnv() []string {
	env := os.Environ()
	dirs := files.lib + string(os.PathListSeparator) + filepath.Dir(files.bin)
	switch runtime.GOOS {
	case "darwin":
		return prependEnvPath(env, "DYLD_LIBRARY_PATH", dirs)
	case "linux":
		return prependEnvPath(env, "LD_LIBRARY_PATH", dirs)
	case "windows":
		return prependEnvPath(env, "PATH", dirs)
	default:
		return env
	}
}

type diarizationOutput struct {
	// Do not embed bytes.Buffer: its io.ReaderFrom would bypass the Write limit.
	buffer   bytes.Buffer
	exceeded bool
}

func (out *diarizationOutput) Write(p []byte) (int, error) {
	if len(p) > diarizationMaxStdout-out.buffer.Len() {
		out.exceeded = true
		return 0, errors.New("speaker diarization exceeded stdout limit")
	}
	return out.buffer.Write(p)
}

// sherpa-onnx v2.0.3 prints config, "Started", then ToString() for each
// turn. Nonresult diagnostics/progress are sent to stderr. Confidence is
// optional; Spool uses temporal overlap rather than clustering confidence.
var diarizationLine = regexp.MustCompile(`^([0-9]+\.[0-9]{3})\s+--\s+([0-9]+\.[0-9]{3})\s+speaker_([0-9]+)(?:\s+confidence=(?:n/a|-?[0-9]+\.[0-9]{3}))?$`)

func parseDiarizationOutput(raw string, durationMs int) ([]SpeakerTurn, error) {
	var turns []SpeakerTurn
	clusters := make(map[int64]struct{})
	started := false
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSpace(line)
		if !started {
			started = line == "Started"
			continue
		}
		if line == "" {
			continue
		}
		parts := diarizationLine.FindStringSubmatch(line)
		if parts == nil {
			return nil, errors.New("unexpected sherpa-onnx diarization result")
		}
		start, errStart := strconv.Atoi(strings.Replace(parts[1], ".", "", 1))
		end, errEnd := strconv.Atoi(strings.Replace(parts[2], ".", "", 1))
		cluster, errCluster := strconv.ParseInt(parts[3], 10, 32)
		if errStart != nil || errEnd != nil || errCluster != nil || end < start {
			return nil, errors.New("invalid sherpa-onnx diarization turn")
		}
		// Frame-based segmentation can slightly exceed the end of the input.
		if end = min(end, durationMs); end > start {
			clusters[cluster] = struct{}{}
			if len(clusters) > diarizationMaxClusters {
				return nil, errors.New("speaker diarization exceeded cluster limit")
			}
			turns = append(turns, SpeakerTurn{StartMs: start, EndMs: end, Cluster: int(cluster)})
		}
	}
	if !started {
		return nil, errors.New("missing sherpa-onnx diarization results header")
	}
	return turns, nil
}
