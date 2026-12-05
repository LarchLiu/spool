package asr

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"spool/internal/asr/asrwire"
	"spool/internal/executil"
)

const (
	SpeakerEmbeddingMaxBatch      = asrwire.MaxBatch
	SpeakerEmbeddingMinDurationMs = 500
	SpeakerEmbeddingMaxDurationMs = 15_000

	speakerEmbeddingTimeout   = 3 * time.Minute
	speakerEmbeddingMaxOutput = 4 + 4*asrwire.MaxBatch*asrwire.MaxDim
)

var errSpeakerEmbedding = errors.New("speaker embedding extraction failed")

func speakerEmbeddingLibraryName() string {
	switch runtime.GOOS {
	case "darwin":
		return "libsherpa-onnx-c-api.dylib"
	case "linux":
		return "libsherpa-onnx-c-api.so"
	case "windows":
		return "sherpa-onnx-c-api.dll"
	default:
		return ""
	}
}

func speakerEmbeddingHelperName() string {
	if runtime.GOOS == "windows" {
		return asrwire.HelperName + ".exe"
	}
	return asrwire.HelperName
}

func installedSpeakerEmbeddingHelper() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	dir := filepath.Dir(exe)
	if runtime.GOOS == "darwin" && filepath.Base(dir) == "MacOS" && filepath.Base(filepath.Dir(dir)) == "Contents" {
		return filepath.Join(filepath.Dir(dir), "Resources", speakerEmbeddingHelperName())
	}
	return filepath.Join(dir, speakerEmbeddingHelperName())
}

func (files diarizationFiles) speakerEmbeddingLibrary() string {
	name := speakerEmbeddingLibraryName()
	if name == "" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		return ""
	}
	for _, dir := range []string{files.lib, filepath.Dir(files.bin)} {
		path := filepath.Join(dir, name)
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
			return path
		}
	}
	return ""
}

// SpeakerEmbeddingsAvailable reports the enabled native long-dialogue capability.
func (m *Manager) SpeakerEmbeddingsAvailable() bool {
	_, available := m.DialogueCapabilities()
	return available
}

// SpeakerEmbeddings extracts one unit-L2 vector per caller-prepared 16 kHz
// mono PCM16 WAV, preserving input order. It returns no partial results.
func (m *Manager) SpeakerEmbeddings(ctx context.Context, wavPaths []string) (vectors [][]float32, err error) {
	if len(wavPaths) == 0 || len(wavPaths) > SpeakerEmbeddingMaxBatch {
		return nil, ErrInputPreparation
	}
	ctx, finish, err := m.beginDiarization(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		if errors.Is(finish(), ErrDiarizationDeferred) {
			vectors, err = nil, ErrDiarizationDeferred
		}
	}()
	return withInference(ctx, m, speakerEmbeddingTimeout, func(ctx context.Context, config inference) ([][]float32, error) {
		files := m.diarizationFiles()
		if config.custom != nil || !files.available() {
			return nil, ErrUnavailable
		}
		installation, ok := m.embeddingInstallation(files)
		if !ok || !m.embeddingCapabilities(ctx, installation).ok {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return nil, ErrUnavailable
		}
		data, err := runSpeakerEmbeddingProcess(ctx, installation, "extract", asrwire.Request{
			Library: installation.library, Model: installation.files.embedding, WAVs: wavPaths,
		})
		if err != nil {
			return nil, err
		}
		return decodeSpeakerEmbeddings(data, len(wavPaths))
	})
}

type embeddingInstallation struct {
	helper, library string
	files           diarizationFiles
}

func (m *Manager) embeddingInstallation(files diarizationFiles) (embeddingInstallation, bool) {
	helper := m.embeddingHelper
	library := files.speakerEmbeddingLibrary()
	if library == "" || helper == "" || !isRegularFile(helper) {
		return embeddingInstallation{}, false
	}
	helper, err := filepath.Abs(helper)
	if err != nil {
		return embeddingInstallation{}, false
	}
	library, err = filepath.Abs(library)
	if err != nil {
		return embeddingInstallation{}, false
	}
	paths := []*string{&files.bin, &files.lib, &files.segmentation, &files.embedding}
	for _, path := range paths {
		*path, err = filepath.Abs(*path)
		if err != nil {
			return embeddingInstallation{}, false
		}
	}
	return embeddingInstallation{helper: helper, library: library, files: files}, true
}

func (install embeddingInstallation) environment() []string {
	// Leave the original CLI's loader search behavior unchanged, but don't
	// pass caller-supplied loader overrides to the isolated helper. The macOS
	// C API uses an @loader_path rpath; it needs no DYLD entitlement.
	env := os.Environ()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return env
	}
	filtered := env[:0]
	for _, entry := range env {
		if !strings.HasPrefix(entry, "DYLD_") && !strings.HasPrefix(entry, "LD_") {
			filtered = append(filtered, entry)
		}
	}
	if runtime.GOOS == "linux" {
		separator := string(os.PathListSeparator)
		var dirs []string
		for _, dir := range []string{install.files.lib, filepath.Dir(install.files.bin)} {
			// The dynamic loader cannot escape separators in its search list.
			// Never let a data directory create a relative or empty entry.
			if filepath.IsAbs(dir) && !strings.ContainsAny(dir, separator+";") {
				dirs = append(dirs, dir)
			}
		}
		if len(dirs) > 0 {
			return append(filtered, "LD_LIBRARY_PATH="+strings.Join(dirs, separator))
		}
	}
	return filtered
}

func runSpeakerEmbeddingProcess(ctx context.Context, install embeddingInstallation, mode string, request asrwire.Request) ([]byte, error) {
	input, err := json.Marshal(request)
	if err != nil || len(input) > asrwire.MaxInput {
		return nil, ErrInputPreparation
	}
	cmd := exec.CommandContext(ctx, install.helper, mode)
	executil.HideWindow(cmd)
	cmd.Env = install.environment()
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdin = bytes.NewReader(input)
	stdout := &speakerEmbeddingOutput{}
	cmd.Stdout, cmd.Stderr = stdout, io.Discard
	err = cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			switch exit.ExitCode() {
			case asrwire.ExitInvalidInput:
				return nil, ErrInputPreparation
			case asrwire.ExitUnavailable:
				return nil, ErrUnavailable
			}
		}
		return nil, errSpeakerEmbedding
	}
	return stdout.buffer.Bytes(), nil
}

type speakerEmbeddingOutput struct{ buffer bytes.Buffer }

func (out *speakerEmbeddingOutput) Write(p []byte) (int, error) {
	if len(p) > speakerEmbeddingMaxOutput-out.buffer.Len() {
		return 0, errSpeakerEmbedding
	}
	return out.buffer.Write(p)
}

func decodeSpeakerEmbeddings(data []byte, count int) ([][]float32, error) {
	if count < 1 || count > SpeakerEmbeddingMaxBatch || len(data) < 4 {
		return nil, errSpeakerEmbedding
	}
	dim := binary.LittleEndian.Uint32(data)
	if dim == 0 || dim > asrwire.MaxDim || len(data) != 4+4*int(dim)*count {
		return nil, errSpeakerEmbedding
	}
	data = data[4:]
	vectors := make([][]float32, count)
	for i := range vectors {
		vector := make([]float32, dim)
		var sum float64
		for j := range vector {
			value := math.Float32frombits(binary.LittleEndian.Uint32(data))
			data = data[4:]
			vector[j] = value
			sum += float64(value) * float64(value)
		}
		if sum == 0 || math.IsNaN(sum) || math.IsInf(sum, 0) {
			return nil, errSpeakerEmbedding
		}
		norm := math.Sqrt(sum)
		for j, value := range vector {
			vector[j] = float32(float64(value) / norm)
		}
		vectors[i] = vector
	}
	return vectors, nil
}
