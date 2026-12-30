package workspace

import (
	"crypto/sha256"
	"fmt"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func (s *Store) dshHistorySourceID(chatID, sessionID string) string {
	return dshHistorySourceID(chatID, s.dshSourceEnvironment(), sessionID)
}

func dshHistorySourceID(chatID, environment, sessionID string) string {
	source := sha256.Sum256([]byte(chatID + "\x00" + environment + "\x00" + sessionID))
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

func (s *Store) dshUnsubmittedSource(chat chatmodel.Session, result agent.AgentResult, environment string) string {
	nativeID := result.SessionID
	if nativeID == "" && result.AgentState != nil {
		nativeID = result.AgentState.NativeSessionID
	}
	if nativeID == "" {
		nativeID = chat.NativeSessionID
	}
	if nativeID == "" {
		return ""
	}
	return dshHistorySourceID(chat.ID, environment, nativeID)
}

// 未提交的输入只在内存中展示，不写入或取代原生历史。
func mergeDSHUnsubmittedTurn(chat chatmodel.Session, finished completedTurn) (chatmodel.Session, bool) {
	turn := finished.turn
	if chat.UpdatedAt < turn.FinishedAt {
		return chat, true // 读取发生于回合结算之前，不撤销失败气泡。
	}
	var source string
	if chat.NativeHistory != nil {
		source = chat.NativeHistory.SourceID
	}
	if source != *finished.dshUnsubmittedSource || source == "" && chat.NativeSessionID != "" {
		return chat, false
	}
	inputs := max(0, min(turn.InputEnd-turn.PartStart, len(turn.Parts)))
	turn.Parts = ownedParts(turn.Parts[:inputs])
	turn.PartStart = len(chat.Transcript.Parts)
	turn.InputEnd = turn.PartStart + inputs
	turn.PartEnd = turn.InputEnd
	// History unavailable can already include the runtime's body-less turn.
	if last := len(chat.Turns) - 1; last >= 0 && chat.Turns[last].ID == turn.ID {
		chat.Turns = chat.Turns[:last:last]
	}
	chat.Turns = append(append([]chatmodel.Turn(nil), chat.Turns...), turn)
	chat.Transcript.Parts = append(append([]chatmodel.Part(nil), chat.Transcript.Parts...), turn.Parts...)
	chat.Transcript.Captured = len(chat.Transcript.Parts)
	chat.Status = turn.Status
	return chat, true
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
