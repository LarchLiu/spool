package agent

import "slices"

type claudeReply uint8

const (
	claudeNoReply claudeReply = iota
	claudeUserReply
	claudeAutomaticReply
	claudeForeignReply
)

// Spool 一次请求可跨多个 CLI 轮次。主消息、插话和自动跟进各自结算。
type claudeTurns struct {
	mainID         string
	mainQueued     bool
	mainStarted    bool
	mainDone       bool
	resumePreamble bool
	steering       map[string]bool     // true 表示插话已开始，仍在等待结果
	automatic      map[string][]string // 已排队的自动命令 → 所属输入（含合批后的用户输入）
	reply          claudeReply
	replyID        string   // 自动或外部轮次在输出上附带的输入 UUID
	replyInputs    []string // 当前已接纳输出所属输入，供工具结果绑定回合；无标识帧沿用
}

func claudeInputIDs(value map[string]any) []string {
	var ids []string
	if id := stringValue(value["user_message_uuid"]); id != "" {
		ids = append(ids, id)
	}
	entries, _ := value["user_message_uuids"].([]any)
	for _, entry := range entries {
		if id := stringValue(entry); id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

func (turns *claudeTurns) owns(ids []string) bool {
	for _, id := range ids {
		if id == turns.mainID && !turns.mainDone || turns.steering[id] {
			return true
		}
	}
	return false
}

func (turns *claudeTurns) known(id string) bool {
	_, steered := turns.steering[id]
	return id == turns.mainID || steered
}

func (turns *claudeTurns) startMain() {
	turns.mainStarted, turns.mainQueued, turns.resumePreamble = true, false, false
	turns.reply, turns.replyID = claudeUserReply, ""
	turns.replyInputs = []string{turns.mainID}
}

func (turns *claudeTurns) waiting() bool {
	if !turns.mainDone || turns.reply == claudeUserReply || turns.reply == claudeAutomaticReply {
		return true
	}
	for _, active := range turns.steering {
		if active {
			return true
		}
	}
	return false
}

// queued 是明确的在途自动命令；completed 仍需等待所属 SDK result，
// cancelled/discarded/refused 才可在没有 result 时释放归属。
func (turns *claudeTurns) automaticLifecycle(id, state, wakeup string) {
	if id == "" || turns.known(id) {
		return
	}
	switch state {
	case "queued":
		if wakeup != "" && turns.automatic[id] == nil {
			if turns.automatic == nil {
				turns.automatic = map[string][]string{}
			}
			turns.automatic[id] = []string{id}
		}
	case "cancelled", "discarded", "refused":
		delete(turns.automatic, id)
	}
}

func (turns *claudeTurns) joinAutomatic(ids []string) {
	if turns.reply != claudeAutomaticReply {
		return
	}
	if inputs, known := turns.automatic[turns.replyID]; known {
		for _, id := range ids {
			if id != "" && !slices.Contains(inputs, id) {
				inputs = append(inputs, id)
			}
		}
		turns.automatic[turns.replyID] = inputs
	}
}

// UUID 只标在每路输出的首帧，后续无标识帧继承当前轮次的归属。
func (turns *claudeTurns) observeOutput(value map[string]any, ids []string, expectingAutomatic bool) bool {
	switch {
	case turns.owns(ids):
		turns.joinAutomatic(ids)
		if slices.Contains(ids, turns.mainID) {
			turns.mainStarted, turns.mainQueued, turns.resumePreamble = true, false, false
		}
		turns.reply, turns.replyID = claudeUserReply, ""
		turns.replyInputs = slices.Clone(ids)
	case stringValue(value["resume_reason"]) != "":
		turns.reply = claudeForeignReply
		if len(ids) > 0 {
			turns.replyID = ids[0]
		}
	case len(ids) > 0:
		if turns.replyID != "" && slices.Contains(ids, turns.replyID) {
			break
		}
		canBindAutomatic := turns.reply == claudeNoReply && expectingAutomatic || turns.reply == claudeAutomaticReply && turns.replyID == ""
		if canBindAutomatic && !slices.ContainsFunc(ids, turns.known) {
			turns.reply, turns.replyID = claudeAutomaticReply, ids[0]
			turns.replyInputs = slices.Clone(ids)
		} else {
			turns.reply, turns.replyID = claudeForeignReply, ids[0]
		}
	case turns.reply == claudeNoReply:
		switch {
		case turns.mainQueued:
			turns.reply = claudeForeignReply
		case turns.mainDone:
			turns.reply = claudeAutomaticReply
		default:
			turns.startMain()
		}
	}
	return turns.reply != claudeForeignReply
}

func (turns *claudeTurns) admitsResult(value map[string]any, ids []string, localCommand bool) bool {
	if len(ids) > 0 {
		return turns.owns(ids) || turns.reply == claudeAutomaticReply &&
			(slices.Contains(ids, turns.replyID) || turns.replyID == "" && !slices.ContainsFunc(ids, turns.known))
	}
	if turns.reply == claudeForeignReply || turns.reply == claudeNoReply && turns.mainQueued || stringValue(value["resume_reason"]) != "" {
		return false
	}
	if turns.resumePreamble && !turns.mainStarted && turns.reply == claudeNoReply && value["subtype"] == "success" && value["is_error"] != true {
		n, counted := numberValue(value["num_turns"])
		if !localCommand && counted && n == 0 && stringValue(value["result"]) == "" {
			turns.resumePreamble = false
			return false
		}
	}
	return true
}

func (turns *claudeTurns) discardResult(ids []string) {
	if turns.reply == claudeForeignReply && (turns.replyID == "" || len(ids) == 0 || slices.Contains(ids, turns.replyID)) {
		turns.reply, turns.replyID, turns.replyInputs = claudeNoReply, "", nil
	}
}

func (turns *claudeTurns) settle(ids []string) {
	inputs := ids
	if len(inputs) == 0 {
		inputs = turns.replyInputs
	}
	for command, owners := range turns.automatic {
		if slices.ContainsFunc(inputs, func(id string) bool { return slices.Contains(owners, id) }) {
			delete(turns.automatic, command)
		}
	}
	if slices.Contains(ids, turns.mainID) || len(ids) == 0 && !turns.mainQueued && turns.reply != claudeAutomaticReply {
		turns.mainDone = true
	}
	for id := range turns.steering {
		if len(ids) == 0 || slices.Contains(ids, id) {
			turns.steering[id] = false
		}
	}
	turns.reply, turns.replyID, turns.replyInputs = claudeNoReply, "", nil
}
