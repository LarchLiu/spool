package workspace

import (
	"crypto/sha256"
	"fmt"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func (s *Store) dshHistorySourceID(chatID, sessionID string) string {
	source := sha256.Sum256([]byte(chatID + "\x00" + s.dshSourceEnvironment() + "\x00" + sessionID))
	return fmt.Sprintf("%x", source[:16])
}

// Completion retains only final source/journal metadata, never a history body.
// Its cursor must be the final projection's, including after a cancelled emit.
func (s *Store) dshCompletionHistory(chatID string, result agent.AgentResult, previous *chatmodel.NativeHistorySource) *chatmodel.NativeHistorySource {
	state := result.DSHHistoryState
	if state == nil || state.SessionID == "" || state.SessionID != result.SessionID {
		return previous
	}
	source := &chatmodel.NativeHistorySource{SourceID: s.dshHistorySourceID(chatID, state.SessionID), Status: "available", DSHState: state}
	if previous != nil {
		source.Version = previous.Version
	}
	return source
}

func dshCompletionInvalidated(chat chatmodel.Session, finished completedTurn) bool {
	before, after := finished.nativeHistory, chat.NativeHistory
	if before == nil {
		return false
	}
	if before.DSHState != nil && chat.NativeSessionID != "" && before.DSHState.SessionID != chat.NativeSessionID {
		return true
	}
	if after == nil {
		return false
	}
	// SourceID includes chat, native home, and session. A source change is not
	// an ordinary cursor advance, even if native turn names happen to match.
	if before.SourceID != "" && after.SourceID != "" && before.SourceID != after.SourceID {
		return true
	}
	a, b := before.DSHState, after.DSHState
	if a == nil || b == nil {
		return false
	}
	if a.SessionID != b.SessionID || chat.NativeSessionID != "" && b.SessionID != chat.NativeSessionID {
		return true
	}
	if after.Status != "available" || a.Cursor < 0 || b.Cursor <= a.Cursor {
		return false
	}
	// This map comes exclusively from fully validated surface folding. An
	// unrelated owner's replacement cannot invalidate this operation's body.
	for _, owner := range finished.turn.NativeTurnIDs {
		if seq, ok := b.ReplacedTurns[owner]; ok && seq > a.Cursor && seq <= b.Cursor {
			return true
		}
	}
	return false
}
