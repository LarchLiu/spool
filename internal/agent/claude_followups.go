package agent

import "strings"

func isDecimalDigits(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}

// compareClaudeRunID 按数值比较十进制运行号，避免 "10" < "9"；
// 对非数字不透明 ID 返回 ordered=false，不按字典序丢弃新运行。
func compareClaudeRunID(a, b string) (int, bool) {
	if a == b {
		return 0, true
	}
	if !isDecimalDigits(a) || !isDecimalDigits(b) {
		return 0, false
	}
	na := strings.TrimLeft(a, "0")
	nb := strings.TrimLeft(b, "0")
	if len(na) != len(nb) {
		if len(na) < len(nb) {
			return -1, true
		}
		return 1, true
	}
	return strings.Compare(na, nb), true
}

func claudeRunOlder(run, previous string) bool {
	if run == "" || previous == "" {
		return false
	}
	cmp, ordered := compareClaudeRunID(run, previous)
	return ordered && cmp < 0
}

func claudeRunNewer(run, previous string) bool {
	if run == "" || previous == "" || run == previous {
		return false
	}
	cmp, ordered := compareClaudeRunID(run, previous)
	return !ordered || cmp > 0
}

// 本轮任务的完成通知必须被实际自动轮次处理；时间流逝和裸 idle 都不是确认。
// 状态只由所属 runClaude 的读取 goroutine 更新。
type claudeFollowups struct {
	runs      map[string]string
	seen      map[string]bool
	pending   map[string]uint64
	sequence  uint64
	covered   uint64
	answering bool
	unclaimed bool // 自动轮次在 pending 为空时已启动（如 wakeup_source 早于退出快照）
}

func (f *claudeFollowups) track(id, run string) {
	if id == "" {
		return
	}
	if f.runs == nil {
		f.runs = map[string]string{}
		f.seen = map[string]bool{}
		f.pending = map[string]uint64{}
	}
	if previous, ok := f.runs[id]; ok {
		if run == "" || previous == run || claudeRunOlder(run, previous) {
			return
		}
		oldKey, newKey := id+"\x00"+previous, id+"\x00"+run
		if previous != "" && f.seen[newKey] {
			// 非数字不透明运行 ID 已经终结过，不因迟到事件回切到旧运行。
			return
		}
		if previous == "" {
			// 首次补齐运行身份仍属于已观察到的同一任务，保留其未处理通知。
			if sequence, pending := f.pending[oldKey]; pending {
				f.pending[newKey] = sequence
			}
			if f.seen[oldKey] {
				f.seen[newKey] = true
			}
		}
		// 生命周期已确认进入新运行，旧运行的迟到通知不再阻塞当前任务。
		delete(f.pending, oldKey)
	}
	f.runs[id] = run
}

func (f *claudeFollowups) complete(id, run string, skip bool) {
	current, known := f.runs[id]
	if !known || run != "" && current != "" && run != current {
		return
	}
	key := id + "\x00" + current
	if skip {
		// ambient/skip_transcript 是原生协议的明确无跟进路径，也可确认先到的成员退出。
		f.seen[key] = true
		delete(f.pending, key)
		return
	}
	if f.seen[key] {
		return
	}
	f.seen[key] = true
	f.sequence++
	f.pending[key] = f.sequence
	if f.answering && f.unclaimed {
		// 本自动轮次先于触发任务的退场快照启动，将首个退场归属给本轮次，
		// 后续在答复期间完成的其它任务仍保留待下一个自动轮次消费。
		f.covered = f.sequence
		f.unclaimed = false
	}
}

func (f *claudeFollowups) waiting() bool { return len(f.pending) > 0 }

func (f *claudeFollowups) begin() {
	if !f.answering {
		f.answering, f.covered, f.unclaimed = true, f.sequence, len(f.pending) == 0
	}
}

// abort 在自动轮次被外部轮次打断/丢弃时复位在途状态，不消耗任何待处理通知。
func (f *claudeFollowups) abort() {
	f.answering, f.unclaimed = false, false
}

func (f *claudeFollowups) settle() {
	if !f.answering {
		return
	}
	for key, sequence := range f.pending {
		if sequence <= f.covered {
			delete(f.pending, key)
		}
	}
	f.answering, f.unclaimed = false, false
}
