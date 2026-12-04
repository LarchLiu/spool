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
	// DiarizationMaxDurationMs bounds the entire input timeline, including gaps.
	DiarizationMaxDurationMs = 30 * 60 * 1000
	DiarizationTimeout       = 10 * time.Minute
	diarizationMaxWAVBytes   = 44 + DiarizationMaxDurationMs*RequiredSampleRate/1000*(RequiredBitsPerSample/8)
	diarizationMaxModelBytes = 256 << 20
	diarizationMaxStdout     = 1 << 20
	diarizationMaxClusters   = 64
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

func (m *Manager) diarizationFiles() diarizationFiles {
	root := filepath.Join(m.root, "diarization")
	name := "sherpa-onnx-offline-speaker-diarization"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return diarizationFiles{
		bin:          filepath.Join(root, "bin", name),
		lib:          filepath.Join(root, "lib"),
		segmentation: filepath.Join(root, "segmentation.onnx"),
		embedding:    filepath.Join(root, "embedding.onnx"),
	}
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

// DiarizationAvailable reports whether the opt-in local diarization files are
// present and ASR is enabled. This does not load the models or use the network.
func (m *Manager) DiarizationAvailable() bool {
	return m.Available() && m.diarizationFiles().available()
}

// Diarize classifies a local 16 kHz mono PCM WAV using the same inference
// slots as transcription, but with its own deadline for whole meetings.
func (m *Manager) Diarize(ctx context.Context, wavPath string, durationMs int) (turns []SpeakerTurn, err error) {
	if durationMs <= 0 || durationMs > DiarizationMaxDurationMs {
		return nil, errors.New("speaker diarization requires audio up to 30 minutes")
	}
	path, err := filepath.Abs(wavPath)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve diarization input: %w", ErrInputPreparation, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("%w: stat diarization input: %w", ErrInputPreparation, err)
	}
	if !info.Mode().IsRegular() || info.Size() <= 44 || info.Size() > diarizationMaxWAVBytes {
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
	return withInference(ctx, m, DiarizationTimeout, func(ctx context.Context, _ inference) ([]SpeakerTurn, error) {
		files := m.diarizationFiles()
		if !files.available() {
			return nil, ErrUnavailable
		}
		cmd := exec.CommandContext(ctx, files.bin,
			"--segmentation.pyannote-model="+files.segmentation,
			"--embedding.model="+files.embedding,
			"--segmentation.provider=cpu", "--embedding.provider=cpu",
			"--segmentation.num-threads=2", "--embedding.num-threads=2",
			"--min-duration-off=0", path,
		)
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
