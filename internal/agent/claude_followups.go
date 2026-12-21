package agent

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
)

func claudeToolUseResultValue(record map[string]any) any {
	if record == nil {
		return nil
	}
	if value, ok := record["toolUseResult"]; ok && value != nil {
		return value
	}
	return record["tool_use_result"]
}

func claudeToolUseResultMap(record map[string]any) map[string]any {
	body, _ := claudeToolUseResultValue(record).(map[string]any)
	return body
}

func claudeSameOutputPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ca == cb {
		return true
	}
	ra, errA := filepath.EvalSymlinks(ca)
	rb, errB := filepath.EvalSymlinks(cb)
	return errA == nil && errB == nil && ra == rb
}

func claudeInputsMatch(inputs, ids []string) bool {
	return len(ids) == 0 || len(inputs) == 0 || slices.ContainsFunc(ids, func(id string) bool {
		return slices.Contains(inputs, id)
	})
}

func appendUniqueClaudeInputs(dst, inputs []string) []string {
	for _, id := range inputs {
		if id != "" && !slices.Contains(dst, id) {
			dst = append(dst, id)
		}
	}
	return dst
}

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

// 本轮任务的完成通知必须被实际轮次处理；时间流逝和裸 idle 都不是确认。
// 状态只由所属 runClaude 的读取 goroutine 更新。
type claudeFollowups struct {
	runs             map[string]string
	seen             map[string]bool
	pending          map[string]uint64
	outputs          map[string]string             // task/run → 原生协议声明的结果文件
	observed         map[string]claudeFollowupRead // tool_use_id → 首次到达时固定的读取范围
	observedTools    map[string]uint64             // tool_use_id → 根级 tool_result 首次到达时的通知序号
	observedRequests map[uintptr]uint64            // system/status(requesting) → 首次到达时的通知序号
	reads            map[string]claudeFollowupRead // tool_use_id → 已发起的任务结果读取
	consumed         map[string]claudeFollowupRead // 当前原生轮次实际读取的通知，等待所属 result
	sequence         uint64
	covered          uint64
	toolPending      bool     // 当前轮次是否已出现待进入下一轮模型请求的根级 tool_result
	toolSeq          uint64   // 当前轮次根级 tool_result 到达时的最大通知序号
	toolMessage      string   // 产生该 tool_result 前的最近助手消息 ID，避免同消息分片提前吸收
	toolInputs       []string // 记录 toolPending 时所属轮次输入
	absorbed         uint64   // 已被当前轮次后续模型请求确认吸收的通知序号
	absorbedInputs   []string // 吸收该序号范围的轮次输入
	answering        bool
	unclaimed        bool // 自动轮次在 pending 为空时已启动（如 wakeup_source 早于退出快照）
}

type claudeFollowupRead struct {
	key        string
	sequence   uint64
	inputs     []string
	taskOutput bool
}

func (read claudeFollowupRead) matches(ids []string) bool {
	return claudeInputsMatch(read.inputs, ids)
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
			// 首次补齐运行身份仍属于已观察到的同一任务，保留其未处理通知和读取归属。
			if sequence, pending := f.pending[oldKey]; pending {
				f.pending[newKey] = sequence
			}
			if f.seen[oldKey] {
				f.seen[newKey] = true
			}
			if output := f.outputs[oldKey]; output != "" {
				f.outputs[newKey] = output
			}
			if read, ok := f.consumed[oldKey]; ok {
				read.key = newKey
				f.consumed[newKey] = read
			}
		}
		for tool, read := range f.observed {
			if previous == "" && read.key == oldKey {
				read.key = newKey
				f.observed[tool] = read
			}
		}
		for tool, read := range f.reads {
			if read.key == oldKey {
				if previous == "" {
					read.key = newKey
					f.reads[tool] = read
				} else {
					delete(f.reads, tool)
				}
			}
		}
		// 生命周期已确认进入新运行，旧运行的迟到通知和读取不再影响当前任务。
		delete(f.pending, oldKey)
		delete(f.outputs, oldKey)
		delete(f.consumed, oldKey)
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

func (f *claudeFollowups) output(id, run, path string) {
	current, known := f.runs[id]
	if !known || path == "" || run != "" && current != "" && run != current {
		return
	}
	if f.outputs == nil {
		f.outputs = map[string]string{}
	}
	f.outputs[id+"\x00"+current] = path
}

// 审批等待会先处理生命周期、后重放根级工具帧；即使此时没有通知，也必须
// 固定首次到达时的读取范围，不能在重放时追认后来完成的任务。
func (f *claudeFollowups) observeCall(item map[string]any) {
	tool := stringValue(item["id"])
	if tool == "" || item["name"] != "Read" && item["name"] != "TaskOutput" {
		return
	}
	if _, observed := f.observed[tool]; observed {
		return
	}
	if f.observed == nil {
		f.observed = map[string]claudeFollowupRead{}
	}
	f.observed[tool] = f.taskRead(item)
}

func (f *claudeFollowups) taskRead(item map[string]any) claudeFollowupRead {
	input, _ := item["input"].(map[string]any)
	read := claudeFollowupRead{taskOutput: item["name"] == "TaskOutput"}
	switch item["name"] {
	case "TaskOutput":
		id := stringValue(input["task_id"])
		if run, known := f.runs[id]; known {
			read.key = id + "\x00" + run
		}
	case "Read":
		path := stringValue(input["file_path"])
		for candidate, output := range f.outputs {
			if claudeSameOutputPath(path, output) && f.pending[candidate] != 0 {
				if read.key != "" {
					return claudeFollowupRead{} // 路径不能唯一标识任务，继续保留通知等待。
				}
				read.key = candidate
			}
		}
	}
	read.sequence = f.pending[read.key]
	return read
}

// 审批等待会先处理生命周期、后重放根级工具结果；固定 tool_result 首次到达时
// 已经存在的完成通知序号，避免重放时把之后才完成的任务误算为本轮次已吸收。
func (f *claudeFollowups) observeToolResult(item map[string]any) {
	tool := stringValue(item["tool_use_id"])
	if tool == "" {
		return
	}
	if _, observed := f.observedTools[tool]; observed {
		return
	}
	if f.observedTools == nil {
		f.observedTools = map[string]uint64{}
	}
	f.observedTools[tool] = f.sequence
}

func (f *claudeFollowups) discardToolResult(item map[string]any) {
	if tool := stringValue(item["tool_use_id"]); tool != "" {
		delete(f.observedTools, tool)
	}
}

func (f *claudeFollowups) observeRequest(value map[string]any) {
	if value == nil {
		return
	}
	key := reflect.ValueOf(value).Pointer()
	if _, observed := f.observedRequests[key]; observed {
		return
	}
	if f.observedRequests == nil {
		f.observedRequests = map[uintptr]uint64{}
	}
	f.observedRequests[key] = f.sequence
}

func (f *claudeFollowups) takeRequest(value map[string]any) uint64 {
	if value != nil {
		key := reflect.ValueOf(value).Pointer()
		if seq, observed := f.observedRequests[key]; observed {
			delete(f.observedRequests, key)
			return seq
		}
	}
	return f.sequence
}

// 根级 tool_result 到达说明原生 query() 循环在发起下一轮模型请求前会排空
// 队列中已有的 task_notification；真正进入下一轮模型请求时由 absorbRequest/absorb 确认。
func (f *claudeFollowups) toolResult(item map[string]any, message string, inputs []string) {
	tool := stringValue(item["tool_use_id"])
	seq, observed := f.observedTools[tool]
	delete(f.observedTools, tool)
	if !observed {
		seq = f.sequence
	}
	if !f.toolPending {
		f.toolPending = true
		f.toolSeq = seq
		f.toolMessage = message
		f.toolInputs = slices.Clone(inputs)
		return
	}
	if seq > f.toolSeq {
		f.toolSeq = seq
	}
	f.toolMessage = message
	f.toolInputs = appendUniqueClaudeInputs(f.toolInputs, inputs)
}

// absorbRequest 在同一已接纳轮次发出下一次模型请求（system/status requesting）时确认：
// 从根级 tool_result 到请求发起前已经到达的任务通知均被原生 query() 循环吸收，
// Claude CLI 不会再在 result 后开启独立的自动跟进轮次。
func (f *claudeFollowups) absorbRequest(seq uint64, inputs []string) {
	if !f.toolPending {
		return
	}
	target := max(f.toolSeq, seq)
	if target > f.absorbed {
		f.absorbed = target
	}
	if target > 0 {
		f.absorbedInputs = appendUniqueClaudeInputs(f.absorbedInputs, f.toolInputs)
		f.absorbedInputs = appendUniqueClaudeInputs(f.absorbedInputs, inputs)
	}
	f.toolPending, f.toolSeq, f.toolMessage, f.toolInputs = false, 0, "", nil
}

// absorb 为缺少 system/status(requesting) 的旧版 CLI 提供兜底：当同一已接纳轮次
// 出现新的 message_start 或不同 message.id 的 assistant 帧时，仅确认根级 tool_result
// 到达前已经存在的通知已被吸收，避免把请求在途期间迟到的通知误算入当前回复。
func (f *claudeFollowups) absorb(message string, inputs []string) {
	if !f.toolPending {
		return
	}
	if message != "" && f.toolMessage != "" && message == f.toolMessage {
		return
	}
	if f.toolSeq > f.absorbed {
		f.absorbed = f.toolSeq
	}
	if f.toolSeq > 0 {
		f.absorbedInputs = appendUniqueClaudeInputs(f.absorbedInputs, f.toolInputs)
		f.absorbedInputs = appendUniqueClaudeInputs(f.absorbedInputs, inputs)
	}
	f.toolPending, f.toolSeq, f.toolMessage, f.toolInputs = false, 0, "", nil
}

// 只在根级工具帧被所属回合接纳后绑定输入；读取范围沿用首次到达的快照。
func (f *claudeFollowups) call(item map[string]any, inputs []string) {
	f.observeCall(item)
	tool := stringValue(item["id"])
	read, observed := f.observed[tool]
	delete(f.observed, tool)
	if !observed || read.sequence == 0 || f.pending[read.key] != read.sequence {
		return
	}
	if f.reads == nil {
		f.reads = map[string]claudeFollowupRead{}
	}
	read.inputs = slices.Clone(inputs)
	f.reads[tool] = read
}

func (f *claudeFollowups) result(item, record map[string]any) {
	tool := stringValue(item["tool_use_id"])
	read, known := f.reads[tool]
	delete(f.reads, tool)
	if !known || item["is_error"] == true || f.pending[read.key] != read.sequence {
		return
	}
	if read.taskOutput {
		body := claudeToolUseResultMap(record)
		task, _ := body["task"].(map[string]any)
		id, run, _ := strings.Cut(read.key, "\x00")
		if body["retrieval_status"] != "success" || task["task_id"] != id || !claudeTaskTerminal(stringValue(task["status"])) {
			return
		}
		for _, actual := range []string{stringValue(task["run_id"]), stringValue(body["run_id"]), stringValue(record["run_id"])} {
			if actual != "" && run != "" && actual != run {
				return
			}
		}
	}
	if f.consumed == nil {
		f.consumed = map[string]claudeFollowupRead{}
	}
	f.consumed[read.key] = read
}

func (f *claudeFollowups) waiting() bool { return len(f.pending) > 0 }

func (f *claudeFollowups) begin() {
	if !f.answering {
		f.answering, f.covered, f.unclaimed = true, f.sequence, len(f.pending) == 0
	}
}

// 原生自动答复与用户插话合批时，保留该答复已经读取的结果归属及轮中吸收范围。
// 只迁移已有读取/吸收，不扩大自动轮次的通知 covered 范围。
func (f *claudeFollowups) join(inputs []string) {
	if f.toolPending && len(f.toolInputs) > 0 {
		f.toolInputs = appendUniqueClaudeInputs(f.toolInputs, inputs)
	}
	if f.absorbed > 0 && len(f.absorbedInputs) > 0 {
		f.absorbedInputs = appendUniqueClaudeInputs(f.absorbedInputs, inputs)
	}
	if !f.answering {
		return
	}
	bind := func(read claudeFollowupRead) claudeFollowupRead {
		read.inputs = appendUniqueClaudeInputs(read.inputs, inputs)
		return read
	}
	for tool, read := range f.reads {
		f.reads[tool] = bind(read)
	}
	for key, read := range f.consumed {
		f.consumed[key] = bind(read)
	}
}

// abort 在轮次被外部轮次打断/丢弃时复位在途状态，不消耗任何待处理通知。
func (f *claudeFollowups) abort() {
	f.answering, f.unclaimed = false, false
	f.toolPending, f.toolSeq, f.toolMessage, f.toolInputs = false, 0, "", nil
	f.absorbed, f.absorbedInputs = 0, nil
	clear(f.reads)
	clear(f.consumed)
}

func (f *claudeFollowups) settle(ids []string) {
	absorbedOK := f.absorbed > 0 && claudeInputsMatch(f.absorbedInputs, ids)
	for key, sequence := range f.pending {
		read, consumed := f.consumed[key]
		if f.answering && sequence <= f.covered || absorbedOK && sequence <= f.absorbed || consumed && read.sequence == sequence && read.matches(ids) {
			delete(f.pending, key)
		}
	}
	if absorbedOK {
		f.absorbed, f.absorbedInputs = 0, nil
	}
	if f.toolPending && claudeInputsMatch(f.toolInputs, ids) {
		f.toolPending, f.toolSeq, f.toolMessage, f.toolInputs = false, 0, "", nil
	}
	for key, read := range f.consumed {
		if read.matches(ids) {
			delete(f.consumed, key)
		}
	}
	for tool, read := range f.reads {
		if read.matches(ids) {
			delete(f.reads, tool)
		}
	}
	f.answering, f.unclaimed = false, false
}
