package workspace

import (
	"errors"
	"slices"

	chatmodel "spool/internal/model"
)

// replaceDSHHistoryLocked 安装完整原生投影，并原子替换实时历史基线。
// 本地运行回合保留身份与生命周期，正文和此前回合均来自同一版本；调用者持有 liveMu。
func (a *App) replaceDSHHistoryLocked(chat chatmodel.Session, live chatmodel.Turn, nativeTurnID string) (chatmodel.Turn, error) {
	if nativeTurnID == "" {
		nativeTurnID = live.NativeTurnID
	}
	index := -1
	for i, turn := range chat.Turns {
		if nativeTurnID != "" && turn.NativeTurnID == nativeTurnID {
			index = i
			break
		}
	}
	if index >= 0 {
		for _, turn := range chat.Turns[index+1:] {
			if !slices.Contains(live.NativeTurnIDs, turn.NativeTurnID) {
				return live, errors.New("DSH running turn is not the owned native surface tail")
			}
		}
	}
	inputs := max(0, min(live.InputEnd-live.PartStart, len(live.Parts)))
	input := ownedParts(live.Parts[:inputs])
	base := cloneTranscript(chat.Transcript)
	turns := append([]chatmodel.Turn(nil), chat.Turns...)
	live.Parts = input
	if index >= 0 {
		native := chat.Turns[index]
		base.Parts = base.Parts[:native.PartStart]
		turns = turns[:index]
		live.Parts = ownedParts(native.Parts)
		for _, following := range chat.Turns[index+1:] {
			live.Parts = append(live.Parts, ownedParts(following.Parts)...)
		}
		inputs = dshRootInputCount(native.Parts, input, live.ID)
		// 原生投影没有本地输入的操作者归属，沿用已验证的发送者。
		for i := 0; i < min(inputs, len(input)); i++ {
			live.Parts[i].UserID = input[i].UserID
		}
		live.NativeTurnID = native.NativeTurnID
	}
	base.Captured = len(base.Parts)
	live.PartStart = len(base.Parts)
	live.InputEnd = live.PartStart + inputs
	live.PartEnd = live.PartStart + len(live.Parts)
	populateTurnContent(&live)
	a.liveBase[chat.ID], a.liveHistory[chat.ID] = base, nil
	a.liveTurns[chat.ID] = turns
	if a.liveNativeHistory == nil {
		a.liveNativeHistory = map[string]*chatmodel.NativeHistorySource{}
	}
	a.liveNativeHistory[chat.ID] = chat.NativeHistory
	delete(a.completed, chat.ID)
	return live, nil
}

func nativeHistoryRevisionChanged(before, after *chatmodel.NativeHistorySource) bool {
	if before == nil || after == nil {
		return before != after
	}
	return before.SourceID != after.SourceID || before.Version != after.Version
}
