package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	chatmodel "spool/internal/model"
)

const (
	dshSubagentHistoryBudget      = 5 * time.Second
	dshSubagentHistoryNodeBudget  = 500 * time.Millisecond
	dshSubagentHistoryConcurrency = 8
)

// 任务卡在读取时从原生目录与日志投影；本投影和 completion bridge 都不存储正文。
// 只有目录事件的活动使用独立身份，不按时间或 surface 位置猜测所属根回复。
type dshHistoryCatalogAnchor struct {
	entry dshCatalogEntry
	owner string
	seq   int64
}

type dshHistoryTask struct {
	owner string
	seq   int64
	part  chatmodel.Part
}

func dshHistoryCatalog(sessionID string, records []dshRecord) map[string]dshHistoryCatalogAnchor {
	anchors := map[string]dshHistoryCatalogAnchor{}
	owner := ""
	for _, record := range records {
		ev := record.Event
		switch ev.Type {
		case "turn/start", "turn/end":
			var data dshHistoryData
			if json.Unmarshal(ev.Data, &data) == nil && data.Turn != nil && dshSafeNumber(*data.Turn) {
				if ev.Type == "turn/start" {
					owner = dshIdentity(sessionID, "turn", *data.Turn)
				} else {
					owner = ""
				}
			}
		case "subagent/catalog":
			if entry, ok := dshParseCatalogEvent(ev); ok && dshSafeNumber(entry.CreatedAt) {
				// 重复的目录元信息不能把子会话创建归属移到另一根回合。
				// 展示标签由当前目录投影提供。
				if _, exists := anchors[entry.ID]; !exists {
					anchors[entry.ID] = dshHistoryCatalogAnchor{entry: entry, owner: owner, seq: ev.Seq}
				}
			}
		}
	}
	return anchors
}

func dshHistoryCatalogEntries(ctx context.Context, c *dshClient, id string) ([]dshCatalogEntry, error) {
	var projection struct {
		Kind    string `json:"kind"`
		AsOfSeq *int64 `json:"asOfSeq"`
		Values  struct {
			Catalog []dshCatalogEntry `json:"subagentCatalog"`
		} `json:"values"`
	}
	if err := c.call(ctx, "session/projections", dshArgs(map[string]any{"sessionId": id}), &projection); err != nil {
		return nil, err
	}
	if projection.Kind != "sequenced" || projection.AsOfSeq == nil || *projection.AsOfSeq < -1 || *projection.AsOfSeq > dshMaxSafeInteger {
		return nil, errors.New("DSH subagent catalog is unavailable")
	}
	return projection.Values.Catalog, nil
}

func dshHistoryTaskOwner(rootID string, entry dshCatalogEntry, anchor dshHistoryCatalogAnchor) string {
	if anchor.owner != "" {
		return anchor.owner
	}
	if anchor.seq >= 0 {
		return dshIdentity(rootID, "event", anchor.seq)
	}
	// 当前目录可能保留已从根 surface 移除的成员事件。
	// 此时使用独立活动，不制造根回复。
	identity := sha256.Sum256([]byte(entry.ID))
	return fmt.Sprintf("%s:%x", dshIdentity(rootID, "catalog", entry.CreatedAt), identity[:8])
}

func dshNewHistoryTask(rootID, parentID string, entry dshCatalogEntry) *dshTrackedSubagent {
	// TaskProgress 保留树结构与控制路由所需的机器身份；
	// 缺少标签时的标题及公开诊断不显示 ID 或原生路径。
	title := strings.TrimSpace(dshSubagentDisplayTitle(entry.Name, entry.Label, ""))
	task := newLiveTask(dshSubagentTaskIDPrefix+entry.ID, title)
	task.progress.ID, task.progress.AgentType = entry.ID, entry.Mode
	task.progress.StartedAt = entry.CreatedAt
	if parentID != rootID {
		task.progress.ParentID = parentID
	}
	task.status, task.progress.WorkState = "unknown", "unknown"
	return &dshTrackedSubagent{entry: entry, parentID: parentID, task: task, stepNames: map[string]string{}}
}

func dshHistoryTaskDiagnostic(child *dshTrackedSubagent, text string) {
	child.task.status, child.task.progress.WorkState = "unknown", "unknown"
	child.task.step(chatmodel.TaskStep{ID: "history-diagnostic", Kind: chatmodel.TaskStepMessage, Text: text})
}

func dshFinishHistoryTask(child *dshTrackedSubagent) chatmodel.Part {
	// liveTask 为实时观察测量墙钟耗时；历史重读只能采用日志时间，
	// 确保重启前后的投影完全一致。
	if child.task.duration == 0 && child.task.status != "unknown" && child.task.status != chatmodel.ToolRunning {
		child.task.duration = 1
	}
	child.task.measured = false
	event, _ := child.task.event()
	part := *event.Part
	part.Timestamp = child.task.progress.StartedAt
	// liveTask 的纯文本后备包含 ParentID；只保留结构化路由元信息，
	// 不在任务卡正文打印不透明的原生身份。
	if parent := child.task.progress.ParentID; parent != "" {
		part.Text = strings.ReplaceAll(part.Text, "\nParent: "+parent, "")
	}
	return part
}

// dshProjectHistoryChild 复用实时任务解释器，只输入最新原生回合的当前 surface。
// 不直接重放追加日志，避免把已替换的消息或工具复活为任务摘要。
func dshProjectHistoryChild(child *dshTrackedSubagent, opening dshFollowFrame, records []dshRecord) error {
	turns, _, _, err := projectDSHHistoryState(child.entry.ID, records)
	if err != nil || len(records) == 0 && opening.Cursor != -1 || len(records) != 0 && (records[0].Event.Seq != 0 || records[len(records)-1].Event.Seq != opening.Cursor) {
		return errors.New("DSH subagent history is incomplete")
	}
	interpreter := &dshSubagentTracker{}
	for _, record := range records {
		if record.Event.Type == "subagent/descriptor" {
			interpreter.applyChildEvent(child, record.Event, false)
		}
	}
	latest := chatmodel.Turn{Status: chatmodel.StatusRunning}
	for _, record := range records {
		ev := record.Event
		if ev.Type != "turn/start" && ev.Type != "turn/end" {
			continue
		}
		var data dshHistoryData
		_ = json.Unmarshal(ev.Data, &data)
		if data.Turn == nil {
			continue
		}
		owner := dshIdentity(child.entry.ID, "turn", *data.Turn)
		if ev.Type == "turn/start" {
			latest = chatmodel.Turn{NativeTurnID: owner, StartedAt: ev.Time, Status: chatmodel.StatusRunning}
		} else if owner == latest.NativeTurnID {
			latest.Status, _, _ = dshTurnEnd(data.Reason)
			latest.FinishedAt = ev.Time
		}
	}
	if latest.NativeTurnID == "" {
		return nil
	}
	for _, turn := range turns {
		if turn.NativeTurnID == latest.NativeTurnID {
			latest.Parts = turn.Parts
			break
		}
	}
	visible := map[string]bool{}
	tools := map[string]bool{}
	results := map[string]bool{}
	for _, part := range latest.Parts {
		if block := strings.LastIndex(part.ID, ":block:"); block >= 0 {
			visible[part.ID[:block]] = true
		}
		if part.Kind == "tool_use" {
			tools[part.ID] = true
		} else if part.Kind == "tool_result" {
			results[part.ID] = true
		}
	}
	current := ""
	for _, record := range records {
		ev := record.Event
		var data dshHistoryData
		_ = json.Unmarshal(ev.Data, &data)
		owner := current
		if data.Turn != nil {
			owner = dshIdentity(child.entry.ID, "turn", *data.Turn)
		}
		if ev.Type == "turn/start" {
			current = owner
		}
		keep := owner == latest.NativeTurnID
		switch ev.Type {
		case "turn/start", "turn/end":
		case "user/message", "assistant/message":
			keep = visible[dshIdentity(child.entry.ID, "seq", ev.Seq)]
		case "tool/call":
			keep = keep && tools[data.CallID]
		case "tool/result":
			keep = keep && results[data.Message.ToolCallID]
		default:
			keep = false
		}
		if keep {
			interpreter.applyChildEvent(child, ev, false)
		}
		if ev.Type == "turn/end" {
			current = ""
		}
	}
	child.task.progress.StartedAt = latest.StartedAt
	if latest.Status != chatmodel.StatusRunning {
		child.task.duration = max(1, latest.FinishedAt-latest.StartedAt)
	}
	return nil
}

// 创建目录只证明子会话的出生归属，不证明后续工作仍属于该根回合。
// 原生 relay 来源只给 senderSessionId；复用后以最新 child turn 作为独立活动，
// 不按时间、重复目录或消息正文猜测根 owner。fork 继承的回合不计作复用。
func dshHistoryReusedChildOwner(id string, records []dshRecord) string {
	seen := map[string]bool{}
	current, latest := "", ""
	for _, record := range records {
		ev := record.Event
		if ev.Type == "subagent/descriptor" {
			seen = map[string]bool{}
			latest = current
			if current != "" {
				seen[current] = true
			}
			continue
		}
		if ev.Type != "turn/start" && ev.Type != "turn/end" {
			continue
		}
		var data dshHistoryData
		if json.Unmarshal(ev.Data, &data) != nil || data.Turn == nil || !dshSafeNumber(*data.Turn) {
			continue
		}
		owner := dshIdentity(id, "turn", *data.Turn)
		if ev.Type == "turn/start" {
			seen[owner], current, latest = true, owner, owner
		} else if owner == current {
			current = ""
		}
	}
	if len(seen) > 1 {
		return latest
	}
	return ""
}

func dshValidateRootOpening(opening dshFollowFrame, rootID string) error {
	if opening.Header.Version != 4 || !filepath.IsAbs(opening.Header.CWD) || !dshRootSession(opening.Header.Origin, opening.Header.ParentSession) || opening.Header.ID != rootID {
		return errors.New("DSH history source is not an ordinary current-format session")
	}
	if projected := opening.Projections.Values.WorkingDirectory; projected != nil && *projected != "" {
		if !filepath.IsAbs(*projected) || filepath.Clean(*projected) != filepath.Clean(opening.Header.CWD) {
			return errors.New("DSH history projected working directory differs from its source")
		}
	}
	return nil
}

func dshHistoryFallbackEntries(records []dshRecord, anchors map[string]dshHistoryCatalogAnchor) []dshCatalogEntry {
	if len(anchors) == 0 {
		return nil
	}
	var entries []dshCatalogEntry
	for _, record := range records {
		entry, ok := dshParseCatalogEvent(record.Event)
		if ok && anchors[entry.ID].seq == record.Event.Seq {
			entries = append(entries, entry)
		}
	}
	return entries
}

// dshSubagentHistoryProjection 在普通根日志完整验证后执行。
// 子会话或目录失败只生成局部任务诊断；调用者取消或 Host generation 失效才拒绝整次读取。
// 读取始终被动、按地址授权、有界，不向替换后的 Host 重放。
func dshSubagentHistoryProjection(ctx context.Context, c *dshClient, opening dshFollowFrame, records []dshRecord, history *DSHHistory) error {
	if err := dshValidateRootOpening(opening, history.SessionID); err != nil {
		return err
	}
	projectionCtx, cancel := context.WithTimeout(ctx, dshSubagentHistoryBudget)
	defer cancel()
	catalogCtx, cancelCatalog := context.WithTimeout(projectionCtx, dshSubagentHistoryNodeBudget)
	entries, err := dshHistoryCatalogEntries(catalogCtx, c, history.SessionID)
	cancelCatalog()
	anchors := dshHistoryCatalog(history.SessionID, records)
	fallback := dshHistoryFallbackEntries(records, anchors)
	return dshSubagentHistoryProjectionWithRoot(ctx, c, opening, anchors, fallback, entries, err, history)
}

func dshSubagentHistoryProjectionWithRoot(ctx context.Context, c *dshClient, opening dshFollowFrame, anchors map[string]dshHistoryCatalogAnchor, fallbackEntries []dshCatalogEntry, entries []dshCatalogEntry, catalogErr error, history *DSHHistory) error {
	if err := dshValidateRootOpening(opening, history.SessionID); err != nil {
		return err
	}
	rootID := history.SessionID
	catalogAvailable := catalogErr == nil && (entries != nil || len(anchors) == 0)
	if !catalogAvailable {
		// 保留创建事件的局部诊断；没有当前父目录证明时不读任何子正文。
		// 目录失败不能清空正常根回复。
		entries = fallbackEntries
	}
	if len(entries) == 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		if c.ctx.Err() != nil {
			return errors.New("DSH history source generation changed")
		}
		return nil
	}
	projectionCtx, cancel := context.WithTimeout(ctx, dshSubagentHistoryBudget)
	defer cancel()
	var tasks []dshHistoryTask
	visited := map[string]bool{rootID: true}
	nodes := 0
	type node struct {
		child   *dshTrackedSubagent
		owner   string
		seq     int64
		read    bool
		reused  bool
		catalog []dshCatalogEntry
		births  map[string]dshHistoryCatalogAnchor
	}
	readNode := func(n *node) {
		// 期限从该节点开始执行时计算；慢兄弟不能借用其他节点的预算。
		nodeCtx, cancelNode := context.WithTimeout(projectionCtx, dshSubagentHistoryNodeBudget)
		defer cancelNode()
		child := n.child
		entry := child.entry
		address := dshSubagentAddress(child.parentID, entry.ID, entry.Mode)
		childOpening, readErr := dshOpenSubagentSnapshot(nodeCtx, c, address, 1000)
		if readErr == nil && (childOpening.Type != "snapshot" || childOpening.Header.Version != 4 || childOpening.Header.ID != entry.ID || childOpening.Header.ParentSession != child.parentID || childOpening.Header.Origin != "subagent" || !filepath.IsAbs(childOpening.Header.CWD)) {
			readErr = ErrDSHSubagentUnauthorized
		}
		var childRecords []dshRecord
		if readErr == nil {
			childRecords, readErr = dshAddressRecords(nodeCtx, c, address, childOpening)
		}
		if readErr == nil {
			readErr = dshProjectHistoryChild(child, childOpening, childRecords)
		}
		if readErr != nil {
			dshHistoryTaskDiagnostic(child, "Subagent history is unavailable.")
			return
		}
		if owner := dshHistoryReusedChildOwner(entry.ID, childRecords); owner != "" {
			n.owner, n.seq, n.reused = owner, -1, true
		}
		state, stateErr := dshReadSubagentState(nodeCtx, c, entry.ID)
		if stateErr != nil || state.Cursor != childOpening.Cursor {
			dshHistoryTaskDiagnostic(child, "Subagent activity is unconfirmed.")
		} else if state.Running || dshQueueHasWork(state.Queue) || len(state.PendingInput) != 0 {
			child.task.status, child.task.progress.WorkState = chatmodel.ToolRunning, "running"
			child.task.duration = 0
		} else if child.terminalStatus != "" {
			child.task.status = child.terminalStatus
			child.task.progress.WorkState = ""
			if entry.Mode == "continuable" {
				child.task.progress.WorkState = "idle"
			}
		} else {
			dshHistoryTaskDiagnostic(child, "Subagent completion is unconfirmed.")
		}
		n.catalog, _ = dshHistoryCatalogEntries(nodeCtx, c, entry.ID)
		if len(n.catalog) != 0 {
			n.births = dshHistoryCatalog(entry.ID, childRecords)
		}
	}
	var walk func(string, string, int, []dshCatalogEntry, map[string]dshHistoryCatalogAnchor)
	walk = func(parentID, inheritedOwner string, depth int, catalog []dshCatalogEntry, births map[string]dshHistoryCatalogAnchor) {
		// 先为兄弟分配有界槽位，读取完成后才展开后代；慢分支不能独占读取。
		catalog = catalog[max(0, len(catalog)-dshSubagentMaxNodes):]
		var siblings []*node
		for _, entry := range catalog {
			if nodes >= dshSubagentMaxNodes || !validDSHID(entry.ID) || !dshSafeNumber(entry.CreatedAt) {
				continue
			}
			nodes++
			anchor, exists := births[entry.ID]
			if !exists {
				anchor.seq = -1
			}
			owner := inheritedOwner
			if owner == "" {
				owner = dshHistoryTaskOwner(rootID, entry, anchor)
			}
			child := dshNewHistoryTask(rootID, parentID, entry)
			n := &node{child: child, owner: owner, seq: anchor.seq}
			switch {
			case !catalogAvailable:
				dshHistoryTaskDiagnostic(child, "Subagent catalog is unavailable.")
			case visited[entry.ID] || depth > dshSubagentMaxDepth:
				dshHistoryTaskDiagnostic(child, "Subagent catalog membership is unavailable.")
			case exists && anchor.entry.Mode != entry.Mode:
				dshHistoryTaskDiagnostic(child, "Subagent catalog membership is unavailable.")
			case entry.Mode == "external":
				dshHistoryTaskDiagnostic(child, "External subagent history is unavailable.")
			case entry.Mode != "continuable" && entry.Mode != "one-shot":
				dshHistoryTaskDiagnostic(child, "Subagent history is unsupported.")
			default:
				visited[entry.ID], n.read = true, true
			}
			siblings = append(siblings, n)
		}
		jobs := make(chan *node, len(siblings))
		for _, n := range siblings {
			if n.read {
				jobs <- n
			}
		}
		close(jobs)
		var workers sync.WaitGroup
		for range min(len(jobs), dshSubagentHistoryConcurrency) {
			workers.Add(1)
			go func() {
				defer workers.Done()
				for n := range jobs {
					readNode(n)
				}
			}()
		}
		workers.Wait()
		// 只在固定目录顺序中安装结果，完成次序不影响任务顺序与 digest。
		for _, n := range siblings {
			part := dshFinishHistoryTask(n.child)
			part.NativeTurnID = n.owner
			tasks = append(tasks, dshHistoryTask{owner: n.owner, seq: n.seq, part: part})
			if len(n.catalog) != 0 {
				owner := n.owner
				if n.reused {
					// 后代创建事件有自己的原生 parent turn，不能借用最新工作的 owner。
					owner = ""
				}
				walk(n.child.entry.ID, owner, depth+1, n.catalog, n.births)
			}
		}
	}
	walk(rootID, "", 1, entries, anchors)
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.ctx.Err() != nil {
		return errors.New("DSH history source generation changed")
	}
	if len(tasks) == 0 {
		return nil
	}
	dshInstallHistoryTasks(history, tasks)
	// 根 cursor 无法标记子工作变化。只哈希有界任务投影，不复制日志；
	// 重读与重启保持稳定，后续子摘要或工具变化使各客户端原生历史视图失效。
	var revision []any
	for _, task := range tasks {
		revision = append(revision, struct {
			Owner string
			Part  chatmodel.Part
			Facts *chatmodel.ToolNative
		}{task.owner, task.part, task.part.Native})
	}
	encoded, _ := json.Marshal(revision)
	history.Version += fmt.Sprintf(":subagents:%x", sha256.Sum256(encoded))
	return nil
}

func dshInstallHistoryTasks(history *DSHHistory, tasks []dshHistoryTask) {
	turns := append([]chatmodel.Turn{}, history.Turns...)
	byOwner := map[string]int{}
	for i, turn := range turns {
		byOwner[turn.NativeTurnID] = i
		turns[i].Parts = append([]chatmodel.Part{}, turn.Parts...)
	}
	for _, task := range tasks {
		index, exists := byOwner[task.owner]
		if !exists {
			index = len(turns)
			byOwner[task.owner] = index
			turns = append(turns, chatmodel.Turn{ID: task.owner, NativeTurnID: task.owner, Backend: chatmodel.BackendDSH, NativeHistory: true, SourceOffset: task.seq, StartedAt: task.part.Timestamp, Status: chatmodel.StatusCompleted})
		}
		turns[index].Parts = append(turns[index].Parts, task.part)
	}
	parts := []chatmodel.Part{}
	for i := range turns {
		turn := &turns[i]
		inputs := turn.InputEnd - turn.PartStart
		turn.PartStart = len(parts)
		turn.InputEnd = turn.PartStart + inputs
		parts = append(parts, turn.Parts...)
		turn.PartEnd = len(parts)
	}
	history.Turns, history.Parts = turns, parts
}
