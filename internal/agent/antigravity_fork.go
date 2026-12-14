package agent

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

var ErrACPReplyForkUnavailable = errors.New("forking from this reply requires Antigravity CLI 1.5.28 or newer and a verified native reply")

// AntigravityReplyForkSupported gates the AIR extension, not generic ACP forks.
// Older agy versions silently ignore AIR metadata and fork at the tail.
func AntigravityReplyForkSupported(version string) bool {
	version, _, _ = strings.Cut(strings.TrimPrefix(version, "v"), "+")
	parts := strings.Split(version, ".")
	if len(parts) != 3 {
		return false
	}
	var numbers [3]uint64
	for i, part := range parts {
		value, err := strconv.ParseUint(part, 10, 32)
		if err != nil || part == "" {
			return false
		}
		numbers[i] = value
	}
	return numbers[0] > 1 || numbers[0] == 1 && (numbers[1] > 5 || numbers[1] == 5 && numbers[2] >= 28)
}

func antigravityForkMeta(message string) (json.RawMessage, error) {
	index, err := strconv.ParseInt(strings.TrimPrefix(message, "step-"), 10, 64)
	if err != nil || index < 0 || message != "step-"+strconv.FormatInt(index, 10) {
		return nil, ErrACPReplyForkUnavailable
	}
	return json.Marshal(map[string]any{"jetbrains": map[string]any{"air": map[string]any{"fork": map[string]any{"version": 1, "messageId": message}}}})
}
