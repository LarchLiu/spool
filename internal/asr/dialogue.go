package asr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// DialogueWindow 是已保存音频中的一段识别窗口。输出坐标相对于该窗口开头。
type DialogueWindow struct {
	Path       string
	DurationMs int
}

type DialogueToken struct {
	StartMs int
	EndMs   int
	Text    string
}

const DialogueBatchSize = 8

// DialogueRecognitionAvailable reports whether native SenseVoice token
// recognition can run, independently of the optional speaker diarizer.
func (m *Manager) DialogueRecognitionAvailable() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.transcriber == nil && m.availableLocked()
}

// TranscribeDialogueBatch 保留 SenseVoice 离线输出的 token 时间戳。和会后分离一样让位于实时转录。
func (m *Manager) TranscribeDialogueBatch(ctx context.Context, windows []DialogueWindow) (result [][]DialogueToken, err error) {
	if len(windows) == 0 || len(windows) > DialogueBatchSize {
		return nil, errors.New("invalid dialogue transcription batch")
	}
	var paths []string
	for _, w := range windows {
		if w.DurationMs <= 0 || w.DurationMs > 60_000 {
			return nil, errors.New("invalid dialogue transcription window")
		}
		path, err := filepath.Abs(w.Path)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInputPreparation, err)
		}
		paths = append(paths, path)
	}
	ctx, finish, err := m.beginDiarization(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		if errors.Is(finish(), ErrDiarizationDeferred) {
			result, err = nil, ErrDiarizationDeferred
		}
	}()
	return withInference(ctx, m, 3*time.Minute, func(ctx context.Context, config inference) ([][]DialogueToken, error) {
		if config.custom != nil {
			return nil, ErrUnavailable
		}
		files := m.speechFiles()
		args := []string{
			"--sense-voice-model=" + files.modelPath(), "--tokens=" + files.tokensPath(),
			"--sense-voice-language=auto", "--sense-voice-use-itn=true", "--num-threads=2", "--debug=false",
		}
		cmd := exec.CommandContext(ctx, files.offlineBinary(), append(args, paths...)...)
		cmd.Env = files.runtimeEnv(os.Environ())
		cmd.WaitDelay = 2 * time.Second
		var output diarizationOutput
		cmd.Stdout, cmd.Stderr = &output, io.Discard
		if err := cmd.Run(); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("dialogue transcription failed: %w", err)
		}
		if output.exceeded {
			return nil, errors.New("dialogue transcription exceeded stdout limit")
		}
		return parseDialogueOutput(output.buffer.String(), windows)
	})
}

func parseDialogueOutput(raw string, windows []DialogueWindow) ([][]DialogueToken, error) {
	result := make([][]DialogueToken, 0, len(windows))
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var value struct {
			Tokens     []string  `json:"tokens"`
			Timestamps []float64 `json:"timestamps"`
		}
		if len(result) >= len(windows) || json.Unmarshal([]byte(line), &value) != nil || len(value.Tokens) != len(value.Timestamps) {
			return nil, errors.New("invalid dialogue transcription output")
		}
		duration := windows[len(result)].DurationMs
		tokens := make([]DialogueToken, 0, len(value.Tokens))
		for i, token := range value.Tokens {
			start := value.Timestamps[i]
			if start < -0.5 || start > float64(duration)/1000+0.5 || (i > 0 && start < value.Timestamps[i-1]) {
				return nil, errors.New("invalid dialogue token timestamp")
			}
			a := min(duration-1, max(0, int(math.Round(start*1000))))
			b := a + 140
			if i+1 < len(value.Timestamps) {
				b = int(math.Round(value.Timestamps[i+1] * 1000))
			}
			b = min(duration, a+220, max(a+1, b))
			tokens = append(tokens, DialogueToken{a, b, strings.ReplaceAll(token, "▁", " ")})
		}
		if !HasDialogueText(tokens) {
			return nil, fmt.Errorf("empty dialogue transcription for window %d", len(result)+1)
		}
		result = append(result, tokens)
	}
	if len(result) != len(windows) {
		return nil, errors.New("missing dialogue transcription output")
	}
	return result, nil
}

// HasDialogueText 检查识别窗口是否有可展示的文本。
func HasDialogueText(tokens []DialogueToken) bool {
	for _, token := range tokens {
		if strings.TrimSpace(token.Text) != "" {
			return true
		}
	}
	return false
}
