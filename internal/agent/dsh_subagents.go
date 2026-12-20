package agent

import (
	"context"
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
	dshSubagentMaxDepth       = 16
	dshSubagentMaxNodes       = 256
	dshSubagentStopTimeout    = 10 * time.Second
	dshSubagentPollInterval   = 80 * time.Millisecond
	dshSubagentTaskIDPrefix   = "dsh-subagent:"
	dshSubagentSummaryMaxRune = 240
)

var (
	ErrDSHSubagentUnauthorized     = errors.New("DSH subagent does not belong to this session")
	ErrDSHSubagentNotFound         = errors.New("DSH subagent was not found")
	ErrDSHSubagentUnsupported      = errors.New("DSH subagent does not support this operation")
	ErrDSHSubagentStopUnconfirmed  = errors.New("DSH subagent stop is unconfirmed")
	ErrDSHSubagentModelUnconfirmed = errors.New("DSH subagent model selection persistence is unconfirmed")
)

type DSHSubagentModel struct {
	Provider        string `json:"provider"`
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
}

type DSHSubagentModelChoice struct {
	Provider      string   `json:"provider"`
	ProviderName  string   `json:"provider_name,omitempty"`
	Model         string   `json:"model"`
	Name          string   `json:"name,omitempty"`
	Efforts       []string `json:"efforts,omitempty"`
	DefaultEffort string   `json:"default_effort,omitempty"`
}

type DSHSubagent struct {
	ID             string            `json:"id"`
	ParentID       string            `json:"parent_id"`
	RootID         string            `json:"root_id"`
	Depth          int               `json:"depth"`
	Name           string            `json:"name,omitempty"`
	Label          string            `json:"label,omitempty"`
	Mode           string            `json:"mode"`
	Provider       string            `json:"provider,omitempty"`
	CreatedAt      int64             `json:"created_at,omitempty"`
	Running        bool              `json:"running"`
	Active         bool              `json:"active"`
	Model          *DSHSubagentModel `json:"model,omitempty"`
	CanInterrupt   bool              `json:"can_interrupt"`
	CanSelectModel bool              `json:"can_select_model"`
	Diagnostic     string            `json:"diagnostic,omitempty"`
	cursor         int64
}

type DSHSubagentTree struct {
	RootSessionID string                   `json:"root_session_id"`
	Subagents     []DSHSubagent            `json:"subagents"`
	Models        []DSHSubagentModelChoice `json:"models,omitempty"`
}

type DSHSubagentInterruptResult struct {
	ChildSessionID string `json:"child_session_id"`
	Accepted       bool   `json:"accepted"`
	Stopped        bool   `json:"stopped"`
}

type DSHSubagentSelectModelResult struct {
	ChildSessionID string           `json:"child_session_id"`
	Selected       DSHSubagentModel `json:"selected"`
}

type dshChildOwnership struct {
	chatID          string
	rootSessionID   string
	parentSessionID string
	mode            string
	name            string
	label           string
	hostConn        context.Context
	turnCtx         context.Context
}

type dshCatalogEntry struct {
	ID        string `json:"id"`
	CreatedAt int64  `json:"createdAt"`
	Mode      string `json:"mode"`
	Label     string `json:"label,omitempty"`
	Name      string `json:"name,omitempty"`
}

type dshCatalogEventData struct {
	Version        int    `json:"version"`
	ChildID        string `json:"childId"`
	ChildCreatedAt int64  `json:"childCreatedAt"`
	Mode           string `json:"mode"`
	Label          string `json:"label,omitempty"`
	Name           string `json:"name,omitempty"`
}

type dshDescriptorEventData struct {
	Version  int    `json:"version"`
	Mode     string `json:"mode"`
	Provider string `json:"provider,omitempty"`
	Label    string `json:"label,omitempty"`
	Name     string `json:"name,omitempty"`
}

func dshSubagentAddress(parentSessionID, childSessionID, mode string) map[string]any {
	return map[string]any{
		"kind":            "subagent",
		"parentSessionId": parentSessionID,
		"childSessionId":  childSessionID,
		"mode":            mode,
	}
}

func dshSubagentDisplayTitle(name, label, childID string) string {
	switch {
	case strings.TrimSpace(name) != "" && strings.TrimSpace(label) != "":
		return strings.TrimSpace(name) + " · " + strings.TrimSpace(label)
	case strings.TrimSpace(name) != "":
		return strings.TrimSpace(name)
	case strings.TrimSpace(label) != "":
		return strings.TrimSpace(label)
	default:
		if len(childID) > 12 {
			return "subagent " + childID[:12]
		}
		return "subagent " + childID
	}
}

func dshSubagentLabel(owner *dshChildOwnership) string {
	if owner == nil {
		return ""
	}
	return dshSubagentDisplayTitle(owner.name, owner.label, "")
}

func dshParseCatalogEvent(ev dshEvent) (dshCatalogEntry, bool) {
	if ev.Type != "subagent/catalog" || len(ev.Data) == 0 {
		return dshCatalogEntry{}, false
	}
	var data dshCatalogEventData
	if json.Unmarshal(ev.Data, &data) != nil || !validDSHID(data.ChildID) || data.Version < 0 || data.Version > 3 || data.ChildCreatedAt < 0 {
		return dshCatalogEntry{}, false
	}
	switch data.Mode {
	case "continuable", "one-shot", "external", "unknown":
	default:
		return dshCatalogEntry{}, false
	}
	return dshCatalogEntry{
		ID:        data.ChildID,
		CreatedAt: data.ChildCreatedAt,
		Mode:      data.Mode,
		Label:     strings.TrimSpace(data.Label),
		Name:      strings.TrimSpace(data.Name),
	}, true
}

func dshParseDescriptorEvent(ev dshEvent) (dshDescriptorEventData, bool) {
	if ev.Type != "subagent/descriptor" || len(ev.Data) == 0 {
		return dshDescriptorEventData{}, false
	}
	var data dshDescriptorEventData
	if json.Unmarshal(ev.Data, &data) != nil {
		return dshDescriptorEventData{}, false
	}
	return data, true
}

func dshReadSubagentProjection(ctx context.Context, c *dshClient, sessionID string) ([]dshCatalogEntry, *DSHSubagentModel, error) {
	var projection struct {
		Kind    string `json:"kind"`
		AsOfSeq *int64 `json:"asOfSeq"`
		Values  struct {
			SubagentCatalog []dshCatalogEntry `json:"subagentCatalog"`
			ModelSelection  struct {
				LastUsed *dshSelection `json:"lastUsed"`
				Next     *dshSelection `json:"next"`
			} `json:"modelSelection"`
		} `json:"values"`
	}
	if err := c.call(ctx, "session/projections", dshArgs(map[string]any{"sessionId": sessionID}), &projection); err != nil {
		return nil, nil, err
	}
	if projection.Kind != "sequenced" || projection.AsOfSeq == nil || *projection.AsOfSeq < -1 || *projection.AsOfSeq > dshMaxSafeInteger {
		return nil, nil, errors.New("DSH session projection is unavailable")
	}
	var selected *DSHSubagentModel
	sel := projection.Values.ModelSelection.Next
	if sel == nil {
		sel = projection.Values.ModelSelection.LastUsed
	}
	if sel != nil && strings.TrimSpace(sel.Provider) != "" && strings.TrimSpace(sel.Model) != "" {
		selected = &DSHSubagentModel{
			Provider:        sel.Provider,
			Model:           sel.Model,
			ReasoningEffort: sel.ReasoningEffort,
		}
	}
	entries := make([]dshCatalogEntry, 0, len(projection.Values.SubagentCatalog))
	for _, entry := range projection.Values.SubagentCatalog {
		if !validDSHID(entry.ID) || entry.CreatedAt < 0 {
			return nil, nil, errors.New("DSH subagent catalog is invalid")
		}
		entries = append(entries, entry)
	}
	return entries, selected, nil
}

// dshSubagentHistory 使用 kind: "subagent" 地址读取经 Host validateAddress 核验后的子 Agent 历史，
// 供子 Agent 审批路由查询真实 tool/call 参数，绝不退回 root session 地址。
func dshSubagentHistory(ctx context.Context, c *dshClient, parentSessionID, childSessionID, mode string) (DSHHistory, error) {
	result := DSHHistory{SessionID: childSessionID, Turns: []chatmodel.Turn{}, Parts: []chatmodel.Part{}}
	if !validDSHID(parentSessionID) || !validDSHID(childSessionID) || (mode != "continuable" && mode != "one-shot" && mode != "unknown") {
		return result, ErrDSHSubagentUnauthorized
	}
	address := dshSubagentAddress(parentSessionID, childSessionID, mode)
	opening, err := dshOpenSubagentSnapshot(ctx, c, address, 1000)
	if err != nil {
		return result, err
	}
	if opening.Type != "snapshot" || opening.Header.ID != childSessionID || opening.Header.Origin != "subagent" || opening.Header.ParentSession != parentSessionID {
		return result, ErrDSHSubagentUnauthorized
	}
	records, err := dshAddressRecords(ctx, c, address, opening)
	if err != nil {
		return result, err
	}
	result.WorkingDirectory = opening.Header.CWD
	result.Turns, result.Parts, result.State, err = projectDSHHistoryState(childSessionID, records)
	if err != nil {
		result.Status = "partial"
		return result, err
	}
	result.Status = "available"
	return result, nil
}

// 每次只持有读取 snapshot 所需的短期流，不让历史已静止的节点占据共享连接。
func dshOpenSubagentSnapshot(ctx context.Context, c *dshClient, address map[string]any, maxMessages int) (dshFollowFrame, error) {
	stream, err := c.openStream(ctx, "session/follow", dshArgs(map[string]any{
		"address": address, "activate": false, "maxMessages": maxMessages,
	}), true)
	if err != nil {
		return dshFollowFrame{}, err
	}
	defer stream.close()
	var raw json.RawMessage
	if err := stream.next(ctx, &raw); err != nil {
		return dshFollowFrame{}, err
	}
	var required struct {
		Cursor  *int64       `json:"cursor"`
		Records *[]dshRecord `json:"records"`
		HasMore *bool        `json:"hasMore"`
	}
	var opening dshFollowFrame
	if err := json.Unmarshal(raw, &required); err != nil {
		return opening, err
	}
	if err := json.Unmarshal(raw, &opening); err != nil {
		return opening, err
	}
	if required.Cursor == nil || required.Records == nil || required.HasMore == nil || opening.Type != "snapshot" || opening.Header.Version != 4 || !filepath.IsAbs(opening.Header.CWD) {
		return opening, errors.New("DSH subagent snapshot is incomplete")
	}
	return opening, nil
}

func dshAddressRecords(ctx context.Context, c *dshClient, address map[string]any, opening dshFollowFrame) ([]dshRecord, error) {
	if opening.Cursor < -1 || opening.Cursor > dshMaxSafeInteger {
		return nil, errors.New("DSH history cursor is invalid")
	}
	validate := func(records []dshRecord, before int64) error {
		previous := int64(-1)
		for _, record := range records {
			seq := record.Event.Seq
			if record.Type != "event" || seq < 0 || seq <= previous || seq > opening.Cursor || seq >= before {
				return errors.New("DSH history page did not advance")
			}
			previous = seq
		}
		return nil
	}
	records := opening.Records
	if len(records) > 100000 {
		return nil, errors.New("DSH history limit exceeded")
	}
	if err := validate(records, opening.Cursor+1); err != nil {
		return nil, err
	}
	for more := opening.HasMore; more; {
		if len(records) == 0 || len(records) >= 100000 {
			return nil, errors.New("DSH history limit exceeded")
		}
		before := records[0].Event.Seq
		var page struct {
			Records []dshRecord `json:"records"`
			HasMore *bool       `json:"hasMore"`
		}
		if err := c.call(ctx, "session/events", dshArgs(map[string]any{
			"address":     address,
			"throughSeq":  opening.Cursor,
			"beforeSeq":   before,
			"maxMessages": 1000,
		}), &page); err != nil {
			return nil, err
		}
		if len(page.Records) == 0 || len(page.Records) > 100000-len(records) {
			return nil, errors.New("DSH history page did not advance")
		}
		if err := validate(page.Records, before); err != nil {
			return nil, err
		}
		if page.HasMore == nil {
			return nil, errors.New("DSH history page is incomplete")
		}
		records = append(page.Records, records...)
		more = *page.HasMore
	}
	// cursor 只在从首事件到固定快照尾部完全连续时才有观察证明。
	if int64(len(records)) != opening.Cursor+1 {
		return nil, errors.New("DSH subagent history is incomplete")
	}
	for i, record := range records {
		if record.Event.Seq != int64(i) {
			return nil, errors.New("DSH subagent history has a sequence gap")
		}
	}
	return records, nil
}

// dshVerifySubagentPage 调用 session/page 的 subagent 地址，由 Host validateAddress
// 强制证明 childSessionID 确实是 parentSessionID 的有效子会话且 mode 与 descriptor 一致。
func dshVerifySubagentPage(ctx context.Context, c *dshClient, parentSessionID, childSessionID, mode string) (dshHeader, []dshRecord, error) {
	var page struct {
		Cursor  *int64      `json:"cursor"`
		Records []dshRecord `json:"records"`
		HasMore bool        `json:"hasMore"`
	}
	if err := c.call(ctx, "session/page", dshArgs(map[string]any{
		"address":     dshSubagentAddress(parentSessionID, childSessionID, mode),
		"maxMessages": 1,
	}), &page); err != nil {
		return dshHeader{}, nil, err
	}
	// rc.3 的 page 只有 cursor/records/hasMore，没有 header；Host 在返回前已校验地址。
	if page.Cursor == nil || *page.Cursor < -1 || *page.Cursor > dshMaxSafeInteger || page.Records == nil {
		return dshHeader{}, nil, errors.New("DSH subagent page is incomplete")
	}
	return dshHeader{}, page.Records, nil
}

// dshVerifySubagentTree 从已验证的 rootSessionID 前序遍历父级 subagent/catalog，
// 对每个本地子会话调用 Host validateAddress（session/page kind:"subagent"）确认归属，
// 并读取其被动 session/state 与模型选择。
func dshVerifySubagentTree(ctx context.Context, c *dshClient, rootSessionID string) ([]DSHSubagent, map[string]DSHSubagent, error) {
	if !validDSHID(rootSessionID) {
		return nil, nil, errors.New("DSH root session identity is invalid")
	}
	rootCatalog, _, err := dshReadSubagentProjection(ctx, c, rootSessionID)
	if err != nil {
		return nil, nil, err
	}
	var (
		list    []DSHSubagent
		byID    = map[string]DSHSubagent{}
		visited = map[string]bool{rootSessionID: true}
	)
	var walk func(parentID string, depth int, entries []dshCatalogEntry) error
	walk = func(parentID string, depth int, entries []dshCatalogEntry) error {
		if depth > dshSubagentMaxDepth && len(entries) > 0 {
			return errors.New("DSH subagent depth limit exceeded")
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !validDSHID(entry.ID) || visited[entry.ID] {
				return errors.New("DSH subagent catalog has duplicate or cyclic membership")
			}
			visited[entry.ID] = true
			node := DSHSubagent{
				ID:        entry.ID,
				ParentID:  parentID,
				RootID:    rootSessionID,
				Depth:     depth,
				Name:      strings.TrimSpace(entry.Name),
				Label:     strings.TrimSpace(entry.Label),
				Mode:      entry.Mode,
				CreatedAt: entry.CreatedAt,
			}
			if entry.Mode == "external" {
				// 外部执行没有本地子会话，作为叶节点保留。
				list = append(list, node)
				byID[node.ID] = node
				continue
			}
			if entry.Mode != "continuable" && entry.Mode != "one-shot" && entry.Mode != "unknown" {
				node.Diagnostic = "unsupported"
				list = append(list, node)
				byID[node.ID] = node
				continue
			}
			_, pageRecords, pageErr := dshVerifySubagentPage(ctx, c, parentID, entry.ID, entry.Mode)
			if pageErr != nil {
				var remote *dshRemoteError
				if errors.As(pageErr, &remote) {
					switch remote.Code {
					case "subagent/unauthorized", "subagent/not-found", "subagent/catalog-diagnostic":
						node.Diagnostic = remote.Code
					default:
						node.Diagnostic = "unavailable"
					}
				} else {
					node.Diagnostic = "unavailable"
				}
				// 未通过 Host validateAddress 核验的分支不授予中断或选模权限。
				list = append(list, node)
				continue
			}
			for _, rec := range pageRecords {
				if desc, ok := dshParseDescriptorEvent(rec.Event); ok {
					if desc.Provider != "" {
						node.Provider = desc.Provider
					}
					if node.Label == "" && desc.Label != "" {
						node.Label = desc.Label
					}
				}
			}
			state, stateErr := dshReadSubagentState(ctx, c, entry.ID)
			if stateErr != nil {
				node.Diagnostic = "state_unavailable"
			} else {
				node.Active = state.Active
				node.cursor = state.Cursor
				node.Running = state.Running || dshQueueHasWork(state.Queue) || len(state.PendingInput) != 0
			}
			childCatalog, model, projErr := dshReadSubagentProjection(ctx, c, entry.ID)
			if projErr == nil {
				node.Model = model
			} else {
				node.Diagnostic = "catalog_unavailable"
			}
			if entry.Mode == "continuable" || entry.Mode == "one-shot" {
				node.CanInterrupt = true
			}
			if entry.Mode == "continuable" {
				node.CanSelectModel = true
			}
			if entry.Mode == "unknown" {
				node.Diagnostic = "unsupported"
			}
			list = append(list, node)
			byID[node.ID] = node
			if projErr == nil && len(childCatalog) > 0 {
				if err := walk(entry.ID, depth+1, childCatalog); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(rootSessionID, 1, rootCatalog); err != nil {
		return nil, nil, err
	}
	if list == nil {
		list = []DSHSubagent{}
	}
	return list, byID, nil
}

func dshCatalogModelChoices(ctx context.Context, c *dshClient) []DSHSubagentModelChoice {
	var catalog dshCatalog
	if err := c.call(ctx, "models/catalog", map[string]any{}, &catalog); err != nil {
		return nil
	}
	choices := make([]DSHSubagentModelChoice, 0)
	for _, g := range catalog.Groups {
		for _, m := range g.Models {
			choice := DSHSubagentModelChoice{
				Provider:     g.ID,
				ProviderName: g.Name,
				Model:        m.ID,
				Name:         m.Name,
			}
			if m.Reasoning != nil {
				choice.DefaultEffort = m.Reasoning.DefaultEffort
				for _, e := range m.Reasoning.Efforts {
					choice.Efforts = append(choice.Efforts, e.ID)
				}
			}
			choices = append(choices, choice)
		}
	}
	return choices
}

// 空/残缺回执不能当成 !running，否则会提前释放父回合的授权。
func dshReadSubagentState(ctx context.Context, c *dshClient, id string) (dshSessionState, error) {
	var wire struct {
		Cursor       *int64          `json:"cursor"`
		Running      *bool           `json:"running"`
		Active       *bool           `json:"active"`
		Queue        json.RawMessage `json:"queue"`
		PendingInput []string        `json:"pendingInput"`
	}
	if err := c.call(ctx, "session/state", dshArgs(map[string]any{"sessionId": id}), &wire); err != nil {
		return dshSessionState{}, err
	}
	if wire.Cursor == nil || *wire.Cursor < -1 || *wire.Cursor > dshMaxSafeInteger || wire.Running == nil || wire.Active == nil || len(wire.Queue) == 0 || wire.PendingInput == nil {
		return dshSessionState{}, errors.New("DSH subagent state is incomplete")
	}
	var queue []dshQueuedItem
	if err := json.Unmarshal(wire.Queue, &queue); err != nil {
		return dshSessionState{}, err
	}
	// 冷会话没有 live Agent，原生协议明确返回 queue:null；缺失字段则仍拒绝。
	if *wire.Active && queue == nil || !*wire.Active && *wire.Running {
		return dshSessionState{}, errors.New("DSH subagent state is inconsistent")
	}
	return dshSessionState{Cursor: *wire.Cursor, Running: *wire.Running, Active: *wire.Active, Queue: queue, PendingInput: wire.PendingInput}, nil
}

// dshWaitSubagentQuiescent 在 subagents/interruptByUser 返回 accepted 后持续轮询
// session/state，只有明确确认运行态、待处理队列与挂起输入全部清空才算停止。
func dshWaitSubagentQuiescent(ctx context.Context, c *dshClient, childSessionID string) error {
	waitCtx, cancel := context.WithTimeout(ctx, dshSubagentStopTimeout)
	defer cancel()
	ticker := time.NewTicker(dshSubagentPollInterval)
	defer ticker.Stop()
	for {
		state, err := dshReadSubagentState(waitCtx, c, childSessionID)
		if err == nil {
			if !state.Running && !dshQueueHasWork(state.Queue) && len(state.PendingInput) == 0 {
				return nil
			}
		} else if waitCtx.Err() != nil {
			return ErrDSHSubagentStopUnconfirmed
		}
		select {
		case <-waitCtx.Done():
			return ErrDSHSubagentStopUnconfirmed
		case <-c.ctx.Done():
			return ErrDSHSubagentStopUnconfirmed
		case <-ticker.C:
		}
	}
}

func (r *DSHRunner) verifySubagentRoot(ctx context.Context, q AgentRequest) (*dshHost, func(), string, error) {
	if strings.TrimSpace(q.NativeSessionID) == "" || !validDSHID(q.NativeSessionID) {
		return nil, nil, "", errors.New("DSH session identity is invalid")
	}
	cwd, err := WorkingDirectory(q.WorkingDirectory)
	if err != nil {
		return nil, nil, "", err
	}
	if err := q.checkBeforeTranscript(ctx); err != nil {
		return nil, nil, "", err
	}
	h, unref, err := r.acquire(ctx)
	if err != nil {
		return nil, nil, "", err
	}
	if _, err := dshSourceSnapshot(ctx, h.client, q.NativeSessionID, cwd, 1, false); err != nil {
		unref()
		return nil, nil, "", err
	}
	if err := q.checkBeforeTranscript(ctx); err != nil {
		unref()
		return nil, nil, "", err
	}
	return h, unref, q.NativeSessionID, nil
}

// Subagents 读取并核验当前根会话的原生子 Agent 树与状态，不激活冷会话。
func (r *DSHRunner) Subagents(ctx context.Context, q AgentRequest) (DSHSubagentTree, error) {
	h, unref, rootID, err := r.verifySubagentRoot(ctx, q)
	if err != nil {
		return DSHSubagentTree{}, err
	}
	defer unref()
	list, _, err := dshVerifySubagentTree(ctx, h.client, rootID)
	if err != nil {
		return DSHSubagentTree{}, err
	}
	// 限制展示而不是有效历史总量；控制与准入仍核验完整目录。
	if len(list) > dshSubagentMaxNodes {
		visible := make([]DSHSubagent, 0, dshSubagentMaxNodes)
		for _, node := range list {
			if node.Running || node.Diagnostic != "" {
				visible = append(visible, node)
			}
		}
		for i := len(list) - 1; i >= 0 && len(visible) < dshSubagentMaxNodes; i-- {
			if !list[i].Running && list[i].Diagnostic == "" {
				visible = append(visible, list[i])
			}
		}
		list = visible
	}
	return DSHSubagentTree{
		RootSessionID: rootID,
		Subagents:     list,
		Models:        dshCatalogModelChoices(ctx, h.client),
	}, nil
}

// InterruptSubagent 先证明 childSessionID 归属于当前根会话与已核验目录，
// 再调用 subagents/interruptByUser 并持续轮询 session/state 确认真正停止。
func (r *DSHRunner) InterruptSubagent(ctx context.Context, q AgentRequest, childSessionID string) (DSHSubagentInterruptResult, error) {
	childSessionID = strings.TrimSpace(childSessionID)
	if !validDSHID(childSessionID) {
		return DSHSubagentInterruptResult{}, ErrDSHSubagentNotFound
	}
	h, unref, rootID, err := r.verifySubagentRoot(ctx, q)
	if err != nil {
		return DSHSubagentInterruptResult{}, err
	}
	defer unref()
	_, verified, err := dshVerifySubagentTree(ctx, h.client, rootID)
	if err != nil {
		return DSHSubagentInterruptResult{}, err
	}
	node, ok := verified[childSessionID]
	if !ok {
		return DSHSubagentInterruptResult{}, ErrDSHSubagentUnauthorized
	}
	if !node.CanInterrupt {
		return DSHSubagentInterruptResult{}, ErrDSHSubagentUnsupported
	}
	if err := q.checkBeforeTranscript(ctx); err != nil {
		return DSHSubagentInterruptResult{}, err
	}
	var receipt struct {
		Accepted bool `json:"accepted"`
	}
	if err := h.client.call(ctx, "subagents/interruptByUser", map[string]any{"childSessionId": childSessionID}, &receipt); err != nil {
		return DSHSubagentInterruptResult{}, err
	}
	if !receipt.Accepted {
		return DSHSubagentInterruptResult{ChildSessionID: childSessionID, Accepted: false, Stopped: false}, ErrDSHSubagentStopUnconfirmed
	}
	if err := dshWaitSubagentQuiescent(ctx, h.client, childSessionID); err != nil {
		return DSHSubagentInterruptResult{ChildSessionID: childSessionID, Accepted: true, Stopped: false}, err
	}
	return DSHSubagentInterruptResult{
		ChildSessionID: childSessionID,
		Accepted:       true,
		Stopped:        true,
	}, nil
}

// SelectSubagentModel 先证明 childSessionID 是当前根会话下可续聊的本地子 Agent，
// 再通过 subagents/selectModelByUser 独立选模，不修改 root 或全局默认模型。
func (r *DSHRunner) SelectSubagentModel(ctx context.Context, q AgentRequest, childSessionID, provider, model, reasoningEffort string) (DSHSubagentSelectModelResult, error) {
	childSessionID = strings.TrimSpace(childSessionID)
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	reasoningEffort = strings.TrimSpace(reasoningEffort)
	if !validDSHID(childSessionID) {
		return DSHSubagentSelectModelResult{}, ErrDSHSubagentNotFound
	}
	if provider == "" || model == "" {
		return DSHSubagentSelectModelResult{}, errors.New("provider and model are required")
	}
	h, unref, rootID, err := r.verifySubagentRoot(ctx, q)
	if err != nil {
		return DSHSubagentSelectModelResult{}, err
	}
	defer unref()
	_, verified, err := dshVerifySubagentTree(ctx, h.client, rootID)
	if err != nil {
		return DSHSubagentSelectModelResult{}, err
	}
	node, ok := verified[childSessionID]
	if !ok {
		return DSHSubagentSelectModelResult{}, ErrDSHSubagentUnauthorized
	}
	if !node.CanSelectModel {
		return DSHSubagentSelectModelResult{}, ErrDSHSubagentUnsupported
	}
	if err := q.checkBeforeTranscript(ctx); err != nil {
		return DSHSubagentSelectModelResult{}, err
	}
	payload := map[string]any{
		"childSessionId": childSessionID,
		"provider":       provider,
		"model":          model,
	}
	if reasoningEffort != "" {
		payload["reasoningEffort"] = reasoningEffort
	}
	var receipt struct {
		Selected dshSelection `json:"selected"`
	}
	if err := h.client.call(ctx, "subagents/selectModelByUser", dshArgs(payload), &receipt); err != nil {
		var remote *dshRemoteError
		if errors.As(err, &remote) {
			switch remote.Code {
			case "subagent/model-selection-unconfirmed":
				return DSHSubagentSelectModelResult{}, fmt.Errorf("%w: %s", ErrDSHSubagentModelUnconfirmed, remote.Message)
			case "subagent/unauthorized":
				return DSHSubagentSelectModelResult{}, fmt.Errorf("%w: %s", ErrDSHSubagentUnauthorized, remote.Message)
			case "subagent/not-resumable":
				return DSHSubagentSelectModelResult{}, fmt.Errorf("%w: %s", ErrDSHSubagentUnsupported, remote.Message)
			}
		}
		return DSHSubagentSelectModelResult{}, err
	}
	if receipt.Selected.Provider != provider || receipt.Selected.Model != model || reasoningEffort != "" && receipt.Selected.ReasoningEffort != reasoningEffort {
		return DSHSubagentSelectModelResult{}, ErrDSHSubagentModelUnconfirmed
	}
	return DSHSubagentSelectModelResult{
		ChildSessionID: childSessionID,
		Selected: DSHSubagentModel{
			Provider:        receipt.Selected.Provider,
			Model:           receipt.Selected.Model,
			ReasoningEffort: receipt.Selected.ReasoningEffort,
		},
	}, nil
}

func (r *DSHRunner) registerChildOwnership(childID string, owner dshChildOwnership) bool {
	if !validDSHID(childID) || owner.hostConn == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	chat := r.chats[owner.chatID]
	if r.connection != owner.hostConn || owner.hostConn.Err() != nil || chat == nil || !chat.busy || chat.session != owner.rootSessionID || chat.turnCtx != owner.turnCtx {
		return false
	}
	if r.children == nil {
		r.children = map[string]dshChildOwnership{}
	}
	if existing, ok := r.children[childID]; ok && existing.hostConn == owner.hostConn && (existing.chatID != owner.chatID || existing.rootSessionID != owner.rootSessionID) {
		return false
	}
	r.children[childID] = owner
	return true
}

func (r *DSHRunner) unregisterChildOwnership(childID, chatID, rootSessionID string, hostConn context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.children[childID]; ok && existing.chatID == chatID && existing.rootSessionID == rootSessionID && existing.hostConn == hostConn {
		delete(r.children, childID)
	}
}

func (r *DSHRunner) clearStaleChildrenLocked(conn context.Context) {
	for id, owner := range r.children {
		if conn == nil || owner.hostConn != conn {
			delete(r.children, id)
		}
	}
}

type dshTrackedSubagent struct {
	entry          dshCatalogEntry
	parentID       string
	depth          int
	owned          bool
	verified       bool
	active         bool
	running        bool
	task           *liveTask
	stepNames      map[string]string
	cursor         int64
	startCursor    int64
	failure        error
	terminalStatus string
	stopConfirmed  bool
}

// dshSubagentTracker 跟踪单次 DSHRunner.Run() 期间归属于当前根会话的子 Agent，
// 将子状态与输出投影到共享任务卡，开放经核验的 child -> root 审批路由，
// 并在父回合结束/取消时保护本工作拥有的运行中子 Agent 生命周期。
type dshSubagentTracker struct {
	runner        *DSHRunner
	client        *dshClient
	chatID        string
	rootSessionID string
	emit          func(AgentEvent) error
	turnCtx       context.Context

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu                  sync.Mutex
	closed              bool
	projectionSupported bool
	preExistingIdle     map[string]bool
	preExistingCursors  map[string]int64
	tracked             map[string]*dshTrackedSubagent
	order               []string
	ownedIDs            map[string]bool
	emitErr             error
}

func newDSHSubagentTracker(r *DSHRunner, c *dshClient, chatID, rootSessionID string, emit func(AgentEvent) error) *dshSubagentTracker {
	ctx, cancel := context.WithCancel(c.ctx)
	r.mu.Lock()
	var turnCtx context.Context
	if chat := r.chats[chatID]; chat != nil {
		turnCtx = chat.turnCtx
	}
	r.mu.Unlock()
	return &dshSubagentTracker{
		runner:             r,
		client:             c,
		chatID:             chatID,
		rootSessionID:      rootSessionID,
		emit:               emit,
		turnCtx:            turnCtx,
		ctx:                ctx,
		cancel:             cancel,
		preExistingIdle:    map[string]bool{},
		preExistingCursors: map[string]int64{},
		tracked:            map[string]*dshTrackedSubagent{},
		ownedIDs:           map[string]bool{},
	}
}

// seedBeforePrompt 记录提交本回合前已经存在且处于静止状态的历史子 Agent，
// 避免把历史完成节点误当成本次工作；已有活跃子工作则拒绝新回合，不能接管。
func (t *dshSubagentTracker) seedBeforePrompt(ctx context.Context) error {
	nodes, _, err := dshVerifySubagentTree(ctx, t.client, t.rootSessionID)
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.projectionSupported = true
	for _, node := range nodes {
		// 提交前正在进行的原生子工作不属于本次 Run，不能接管或取消。
		if node.Mode != "external" && node.Diagnostic != "" {
			return errors.New("DSH pre-existing subagent quiescence is unconfirmed")
		}
		if node.Running {
			return errors.New("DSH session already has active subagent work")
		}
		t.preExistingIdle[node.ID] = true
		t.preExistingCursors[node.ID] = node.cursor
	}
	return nil
}

func (t *dshSubagentTracker) observeRootEvent(ev dshEvent) {
	if t == nil {
		return
	}
	entry, ok := dshParseCatalogEvent(ev)
	if !ok {
		return
	}
	t.trackChild(t.rootSessionID, entry, 1, true)
}

func (t *dshSubagentTracker) trackChild(parentID string, entry dshCatalogEntry, depth int, owned bool) {
	if t == nil || !validDSHID(entry.ID) || depth > dshSubagentMaxDepth {
		return
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	if _, exists := t.tracked[entry.ID]; exists {
		if owned {
			t.ownedIDs[entry.ID] = true
			t.tracked[entry.ID].owned = true
		}
		t.mu.Unlock()
		return
	}
	if entry.Mode == "external" {
		task := newLiveTask(dshSubagentTaskIDPrefix+entry.ID, dshSubagentDisplayTitle(entry.Name, entry.Label, entry.ID))
		task.progress.ID = entry.ID
		if parentID != t.rootSessionID {
			task.progress.ParentID = parentID
		}
		task.progress.AgentType = "external"
		task.status, task.progress.WorkState = "unknown", "unknown"
		child := &dshTrackedSubagent{
			entry:    entry,
			parentID: parentID,
			depth:    depth,
			owned:    false,
			task:     task,
		}
		t.tracked[entry.ID] = child
		t.order = append(t.order, entry.ID)
		t.mu.Unlock()
		t.emitChild(child)
		return
	}
	if entry.Mode != "continuable" && entry.Mode != "one-shot" && entry.Mode != "unknown" {
		t.mu.Unlock()
		return
	}
	cursor := int64(-1)
	if t.preExistingIdle[entry.ID] {
		cursor = t.preExistingCursors[entry.ID]
	}
	child := &dshTrackedSubagent{
		entry:       entry,
		parentID:    parentID,
		depth:       depth,
		owned:       owned,
		running:     true,
		stepNames:   map[string]string{},
		cursor:      cursor,
		startCursor: cursor,
	}
	t.tracked[entry.ID] = child
	t.order = append(t.order, entry.ID)
	if owned {
		t.ownedIDs[entry.ID] = true
	}
	t.wg.Add(1)
	t.mu.Unlock()
	go t.followChild(child)
}

func (t *dshSubagentTracker) followChild(child *dshTrackedSubagent) {
	defer t.wg.Done()
	t.mu.Lock()
	entry, parentID := child.entry, child.parentID
	t.mu.Unlock()
	address := dshSubagentAddress(parentID, entry.ID, entry.Mode)
	registered := false
	defer func() {
		if registered {
			t.runner.unregisterChildOwnership(entry.ID, t.chatID, t.rootSessionID, t.client.ctx)
		}
	}()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		err := t.sampleChild(child, address)
		if err != nil {
			if t.ctx.Err() != nil {
				return
			}
			t.markChildUnavailable(child, err)
		} else if !registered {
			owner := dshChildOwnership{
				chatID: t.chatID, rootSessionID: t.rootSessionID, parentSessionID: parentID,
				mode: entry.Mode, name: entry.Name, label: entry.Label,
				hostConn: t.client.ctx, turnCtx: t.turnCtx,
			}
			if !t.runner.registerChildOwnership(entry.ID, owner) {
				t.markChildUnavailable(child, ErrDSHSubagentUnauthorized)
				return
			}
			registered = true
		}
		select {
		case <-t.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// 只在持久游标前进时读取新的被动 snapshot；整个 Host 的短期观察预算由 client 管理。
func (t *dshSubagentTracker) sampleChild(child *dshTrackedSubagent, address map[string]any) error {
	state, err := dshReadSubagentState(t.ctx, t.client, child.entry.ID)
	if err != nil {
		return err
	}
	t.mu.Lock()
	cursor, observed := child.cursor, child.verified && child.task != nil
	t.mu.Unlock()
	if !observed || state.Cursor > cursor {
		opening, err := dshOpenSubagentSnapshot(t.ctx, t.client, address, 200)
		if err != nil {
			return err
		}
		if opening.Type != "snapshot" || opening.Header.ID != child.entry.ID || opening.Header.Origin != "subagent" || opening.Header.ParentSession != child.parentID {
			return ErrDSHSubagentUnauthorized
		}
		records, err := dshAddressRecords(t.ctx, t.client, address, opening)
		if err != nil {
			return err
		}
		if opening.Cursor < state.Cursor || opening.Cursor < cursor {
			return errors.New("DSH subagent snapshot did not reach the observed cursor")
		}
		// 每次从完整日志的当前 surface 重建，撤回被替换的摘要、提示和工具，
		// 不让最终任务卡覆盖历史解释器已经正确移除的内容。
		projected := dshNewHistoryTask(t.rootSessionID, child.parentID, child.entry)
		if opening.Cursor > child.startCursor {
			if err := dshProjectHistoryChild(projected, opening, records); err != nil {
				return err
			}
		}
		t.mu.Lock()
		if child.task != nil {
			projected.task.last, projected.task.revision = child.task.last, child.task.revision
		}
		if child.stopConfirmed {
			if child.terminalStatus == "" {
				child.terminalStatus = projected.terminalStatus
			}
			projected.terminalStatus = child.terminalStatus
			projected.task.status = child.terminalStatus
			if projected.task.status == "" {
				projected.task.status = "unknown"
			}
			projected.task.progress.WorkState = ""
			if child.entry.Mode == "continuable" {
				projected.task.progress.WorkState = "idle"
			}
			for i := range projected.task.steps {
				if projected.task.steps[i].Status == chatmodel.ToolRunning {
					projected.task.steps[i].Status = projected.task.status
				}
			}
		}
		child.task, child.stepNames = projected.task, projected.stepNames
		child.terminalStatus, child.failure = projected.terminalStatus, projected.failure
		child.verified, child.cursor = true, opening.Cursor
		t.mu.Unlock()
		// 目录不是正文 surface；新出现的后代仍按原生目录事件发现。
		for _, rec := range records {
			if rec.Event.Seq > cursor && rec.Event.Type == "subagent/catalog" {
				t.applyChildEvent(child, rec.Event, false)
			}
		}
	} else {
		t.mu.Lock()
		child.failure = nil
		t.mu.Unlock()
	}
	t.applyChildState(child, state)
	t.emitChild(child)
	return nil
}

func (t *dshSubagentTracker) markChildUnavailable(child *dshTrackedSubagent, err error) {
	t.mu.Lock()
	child.failure = err
	if child.task != nil {
		child.task.progress.WorkState = "unknown"
	}
	t.mu.Unlock()
	t.emitChild(child)
}

// 在锁内生成不可变快照，回调不持有 tracker 锁。
func (t *dshSubagentTracker) emitChild(child *dshTrackedSubagent) {
	t.mu.Lock()
	var event AgentEvent
	var changed bool
	if child.task != nil {
		event, changed = child.task.event()
	}
	t.mu.Unlock()
	if changed {
		if err := t.emit(event); err != nil {
			t.mu.Lock()
			if t.emitErr == nil {
				t.emitErr = err
			}
			t.mu.Unlock()
		}
	}
}

// 回调失败不是可恢复的原生观察失败；采样成功或停止确认不能抹去它。
func (t *dshSubagentTracker) callbackError() error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.emitErr
}

func (t *dshSubagentTracker) refreshChildState(child *dshTrackedSubagent) {
	if child == nil {
		return
	}
	stateCtx, cancel := context.WithTimeout(t.ctx, 3*time.Second)
	state, err := dshReadSubagentState(stateCtx, t.client, child.entry.ID)
	cancel()
	if err == nil {
		t.applyChildState(child, state)
	}
}

func (t *dshSubagentTracker) applyChildState(child *dshTrackedSubagent, state dshSessionState) {
	running := state.Running || dshQueueHasWork(state.Queue) || len(state.PendingInput) != 0
	t.mu.Lock()
	defer t.mu.Unlock()
	if child.task == nil || child.stopConfirmed {
		return
	}
	child.active = state.Active
	child.running = running
	if running {
		child.task.status = chatmodel.ToolRunning
		child.task.progress.WorkState = "running"
	} else {
		if child.terminalStatus != "" {
			child.task.status = child.terminalStatus
		} else {
			// 静止证明不等于成功终态，缺少原生 turn/end 时只显示未知。
			child.task.status = "unknown"
		}
		if child.entry.Mode == "continuable" {
			child.task.progress.WorkState = "idle"
		} else {
			child.task.progress.WorkState = ""
		}
	}
}

func (t *dshSubagentTracker) applyChildEvent(child *dshTrackedSubagent, ev dshEvent, live bool) {
	if child == nil {
		return
	}
	t.mu.Lock()
	hasTask := child.task != nil
	t.mu.Unlock()
	if !hasTask {
		return
	}
	changed := false
	switch ev.Type {
	case "subagent/descriptor":
		if desc, ok := dshParseDescriptorEvent(ev); ok {
			t.mu.Lock()
			if desc.Provider != "" {
				child.task.progress.AgentType = desc.Provider
				changed = true
			}
			if child.entry.Label == "" && desc.Label != "" {
				child.entry.Label = desc.Label
				child.task.part.Name = chatmodel.Clip(dshSubagentDisplayTitle(child.entry.Name, child.entry.Label, child.entry.ID), 240)
				changed = true
			}
			t.mu.Unlock()
		}
	case "subagent/catalog":
		if nested, ok := dshParseCatalogEvent(ev); ok {
			t.mu.Lock()
			owned := child.owned
			t.mu.Unlock()
			t.trackChild(child.entry.ID, nested, child.depth+1, owned)
		}
	case "turn/start":
		t.mu.Lock()
		if child.stopConfirmed {
			t.mu.Unlock()
			return
		}
		// continuable child 的每次新工作不得携带上一次的提示、摘要和工具计数。
		previous := child.task
		task := newLiveTask(previous.part.ID, previous.part.Name)
		task.progress.ID = previous.progress.ID
		task.progress.ParentID = previous.progress.ParentID
		task.progress.AgentType = previous.progress.AgentType
		task.last, task.revision = previous.last, previous.revision
		task.progress.WorkState = "running"
		child.task = task
		child.stepNames = map[string]string{}
		child.terminalStatus = ""
		child.stopConfirmed = false
		child.running = true
		changed = true
		t.mu.Unlock()
	case "user/message":
		var msg dshMessage
		text := ""
		if json.Unmarshal(ev.Data, &msg) == nil && len(msg.Content) > 0 {
			text = dshExtractMessageText(msg.Content)
		} else {
			var data dshHistoryData
			if json.Unmarshal(ev.Data, &data) == nil {
				text = dshExtractMessageText(data.Message.Content)
			}
		}
		if text != "" {
			t.mu.Lock()
			if child.task.description == "" {
				child.task.description = dshTruncateText(text, dshSubagentSummaryMaxRune)
				changed = true
			}
			t.mu.Unlock()
		}
	case "tool/call":
		var data dshHistoryData
		if json.Unmarshal(ev.Data, &data) == nil && data.Name != "" {
			callID := data.CallID
			if callID == "" {
				callID = fmt.Sprintf("seq:%d", ev.Seq)
			}
			input := ""
			if data.Arguments != nil {
				input = dshTruncateText(strings.TrimSpace(*data.Arguments), 200)
			}
			t.mu.Lock()
			child.stepNames[callID] = data.Name
			child.task.tool(callID, data.Name)
			child.task.step(chatmodel.TaskStep{
				ID:     callID,
				Kind:   "tool",
				Name:   data.Name,
				Input:  input,
				Status: chatmodel.ToolRunning,
			})
			changed = true
			t.mu.Unlock()
		}
	case "tool/result":
		var data dshHistoryData
		if json.Unmarshal(ev.Data, &data) == nil {
			callID := data.Message.ToolCallID
			if callID == "" {
				callID = data.CallID
			}
			status := chatmodel.ToolCompleted
			if data.Message.IsError {
				status = chatmodel.ToolFailed
			}
			t.mu.Lock()
			name := child.stepNames[callID]
			if callID != "" {
				child.task.step(chatmodel.TaskStep{
					ID:     callID,
					Kind:   "tool",
					Name:   name,
					Status: status,
				})
				changed = true
			}
			t.mu.Unlock()
		}
	case "assistant/message":
		var data dshHistoryData
		if json.Unmarshal(ev.Data, &data) == nil {
			text := dshExtractMessageText(data.Message.Content)
			if text != "" {
				summary := dshTruncateText(text, dshSubagentSummaryMaxRune)
				t.mu.Lock()
				child.task.progress.Summary = summary
				child.task.step(chatmodel.TaskStep{
					ID:   fmt.Sprintf("msg:%d", ev.Seq),
					Kind: chatmodel.TaskStepMessage,
					Text: summary,
				})
				changed = true
				t.mu.Unlock()
			}
		}
	case "turn/end":
		var data struct {
			Reason json.RawMessage `json:"reason"`
		}
		_ = json.Unmarshal(ev.Data, &data)
		// 兼容旧夹具的字符串编码，但所有合法原生 reason 共用权威终态解析。
		var reasonStr string
		if json.Unmarshal(data.Reason, &reasonStr) == nil {
			data.Reason, _ = json.Marshal(map[string]string{"kind": reasonStr})
		}
		status, _, reasonErr := dshTurnEnd(data.Reason)
		t.mu.Lock()
		if child.stopConfirmed {
			t.mu.Unlock()
			return
		}
		switch status {
		case chatmodel.StatusStopped, chatmodel.StatusInterrupted:
			child.task.status = "stopped"
		case chatmodel.StatusFailed:
			child.task.status = chatmodel.ToolFailed
		case chatmodel.StatusCompleted:
			child.task.status = chatmodel.ToolCompleted
		default:
			child.task.status = "unknown"
			child.failure = reasonErr
		}
		child.terminalStatus = child.task.status
		changed = true
		t.mu.Unlock()
		if live {
			t.refreshChildState(child)
		}
	}
	if live && changed {
		t.emitChild(child)
	}
}

func dshExtractMessageText(blocks []json.RawMessage) string {
	var parts []string
	for _, raw := range blocks {
		var block struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &block) != nil {
			continue
		}
		if block.Type == "text" {
			if trimmed := strings.TrimSpace(block.Text); trimmed != "" {
				parts = append(parts, trimmed)
			}
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

func dshTruncateText(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}

// syncDiscoveredOwnedChildren 主动扫描当前根会话目录，将本回合期间出现但尚未被
// root follow 捕获的直属/后代子 Agent 纳入追踪，防止父回合提前结束。
func (t *dshSubagentTracker) syncDiscoveredOwnedChildren(ctx context.Context) error {
	_, err := t.discoverOwnedChildren(ctx)
	return err
}

func (t *dshSubagentTracker) discoverOwnedChildren(ctx context.Context) ([]DSHSubagent, error) {
	if t == nil {
		return nil, nil
	}
	nodes, _, err := dshVerifySubagentTree(ctx, t.client, t.rootSessionID)
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, node := range nodes {
		t.mu.Lock()
		wasIdleBefore := t.preExistingIdle[node.ID]
		baseline := t.preExistingCursors[node.ID]
		alreadyTracked := t.tracked[node.ID] != nil
		t.mu.Unlock()
		if node.Diagnostic != "" && node.Mode != "external" {
			errs = append(errs, errors.New("DSH subagent ownership or observation is unconfirmed"))
			if !node.CanInterrupt {
				continue
			}
		}
		if !alreadyTracked && wasIdleBefore && !node.Running && node.Diagnostic == "" && node.cursor <= baseline {
			continue
		}
		t.trackChild(node.ParentID, dshCatalogEntry{
			ID: node.ID, CreatedAt: node.CreatedAt, Mode: node.Mode,
			Label: node.Label, Name: node.Name,
		}, node.Depth, true)
		// session/page 已核验地址，不能等异步 follow 才允许父取消发出停止信号。
		if node.CanInterrupt {
			t.mu.Lock()
			if child := t.tracked[node.ID]; child != nil {
				child.verified = true
			}
			t.mu.Unlock()
		}
	}
	return nodes, errors.Join(errs...)
}

// hasRunningOwnedChildren 核实本回合拥有的全部本地子 Agent 是否都已静止；
// 只要仍有子 Agent 运行中或队列未空，父回合不得提前释放授权与 MCP 资源。
func (t *dshSubagentTracker) hasRunningOwnedChildren(ctx context.Context) (bool, error) {
	if t == nil {
		return false, nil
	}
	if err := t.callbackError(); err != nil {
		return false, err
	}
	t.mu.Lock()
	canSync := t.projectionSupported || len(t.ownedIDs) > 0
	t.mu.Unlock()
	if canSync {
		if err := t.syncDiscoveredOwnedChildren(ctx); err != nil {
			return false, err
		}
	}
	t.mu.Lock()
	ids := make([]string, 0, len(t.ownedIDs))
	for id := range t.ownedIDs {
		child := t.tracked[id]
		if child == nil || (child.entry.Mode != "continuable" && child.entry.Mode != "one-shot") {
			continue
		}
		ids = append(ids, id)
	}
	t.mu.Unlock()
	for _, id := range ids {
		state, err := dshReadSubagentState(ctx, t.client, id)
		if err != nil {
			return false, err
		}
		t.mu.Lock()
		child := t.tracked[id]
		failure, verified, cursor := child.failure, child.verified, child.cursor
		t.mu.Unlock()
		if failure != nil {
			return false, errors.New("DSH subagent observation is unconfirmed")
		}
		if !verified || cursor < state.Cursor || state.Running || dshQueueHasWork(state.Queue) || len(state.PendingInput) != 0 {
			return true, nil
		}
	}
	return false, nil
}

// 停止确认后重扫完整目录，直到 owned 集合和工作状态共同收敛。
// 任一轮中新发布的后代都要再次停止；达到时间或轮数上限仍不能释放资源。
func (t *dshSubagentTracker) interruptOwnedChildren(ctx context.Context) error {
	if t == nil {
		return nil
	}
	for range dshSubagentMaxDepth + 2 {
		if ctx.Err() != nil {
			return ErrDSHSubagentStopUnconfirmed
		}
		if err := t.interruptOwnedChildrenOnce(ctx); err != nil {
			return err
		}
		t.mu.Lock()
		count := len(t.ownedIDs)
		t.mu.Unlock()
		nodes, err := t.discoverOwnedChildren(ctx)
		if err != nil {
			return err
		}
		byID := make(map[string]DSHSubagent, len(nodes))
		for _, node := range nodes {
			byID[node.ID] = node
		}
		t.mu.Lock()
		stable := count == len(t.ownedIDs)
		for id := range t.ownedIDs {
			child := t.tracked[id]
			if child == nil || child.entry.Mode != "continuable" && child.entry.Mode != "one-shot" {
				continue
			}
			node, exists := byID[id]
			if !exists || node.ParentID != child.parentID || node.Mode != child.entry.Mode || node.Running || node.Diagnostic != "" {
				stable = false
			}
		}
		t.mu.Unlock()
		if stable {
			return nil
		}
	}
	return ErrDSHSubagentStopUnconfirmed
}

// 每轮并行发信号与确认；慢节点不能阻塞同级停止。
func (t *dshSubagentTracker) interruptOwnedChildrenOnce(ctx context.Context) error {
	syncErr := t.syncDiscoveredOwnedChildren(ctx)
	t.mu.Lock()
	var children []*dshTrackedSubagent
	for id := range t.ownedIDs {
		child := t.tracked[id]
		if child != nil && (child.entry.Mode == "continuable" || child.entry.Mode == "one-shot") {
			children = append(children, child)
		}
	}
	t.mu.Unlock()
	type signalResult struct {
		child       *dshTrackedSubagent
		interrupted bool
		err         error
	}
	signals := make(chan signalResult, len(children))
	for _, child := range children {
		go func(child *dshTrackedSubagent) {
			result := signalResult{child: child}
			defer func() { signals <- result }()
			// 重新用 Host 地址证据核验，不依赖异步 observer 的 verified 标记。
			if _, _, err := dshVerifySubagentPage(ctx, t.client, child.parentID, child.entry.ID, child.entry.Mode); err != nil {
				result.err = errors.New("DSH subagent cleanup ownership is unconfirmed")
				return
			}
			state, err := dshReadSubagentState(ctx, t.client, child.entry.ID)
			if err == nil && !state.Running && !dshQueueHasWork(state.Queue) && len(state.PendingInput) == 0 {
				t.applyChildState(child, state)
				return
			}
			var receipt struct {
				Accepted bool `json:"accepted"`
			}
			if err := t.client.call(ctx, "subagents/interruptByUser", map[string]any{"childSessionId": child.entry.ID}, &receipt); err != nil {
				result.err = fmt.Errorf("DSH subagent interrupt failed: %w", err)
				return
			}
			if !receipt.Accepted {
				result.err = errors.New("DSH subagent interrupt rejected")
				return
			}
			result.interrupted = true
		}(child)
	}
	confirmed := make(chan error, len(children))
	errs := []error{syncErr}
	waits := 0
	for range children {
		result := <-signals
		if result.err != nil {
			errs = append(errs, result.err)
			continue
		}
		waits++
		go func(result signalResult) {
			var err error
			if result.interrupted {
				err = dshWaitSubagentQuiescent(ctx, t.client, result.child.entry.ID)
			}
			if err == nil {
				t.settleChildStop(result.child, result.interrupted)
			}
			confirmed <- err
		}(result)
	}
	for range waits {
		errs = append(errs, <-confirmed)
	}
	return errors.Join(errs...)
}

// state 已确认静止时显式结算任务，不让尚未消费的 follow 终态或旧 state 复活 Running。
func (t *dshSubagentTracker) settleChildStop(child *dshTrackedSubagent, interrupted bool) {
	t.mu.Lock()
	if child.task == nil {
		child.task = newLiveTask(dshSubagentTaskIDPrefix+child.entry.ID, dshSubagentDisplayTitle(child.entry.Name, child.entry.Label, child.entry.ID))
		child.task.progress.ID = child.entry.ID
		child.task.progress.AgentType = child.entry.Mode
		if child.parentID != t.rootSessionID {
			child.task.progress.ParentID = child.parentID
		}
	}
	child.stopConfirmed = true
	child.running = false
	child.failure = nil
	if !interrupted {
		child.task.status = child.terminalStatus
		if child.task.status == "" {
			child.task.status = "unknown"
		}
	}
	if interrupted {
		child.terminalStatus = "stopped"
		child.task.status = "stopped"
	}
	for i := range child.task.steps {
		if child.task.steps[i].Status == chatmodel.ToolRunning {
			child.task.steps[i].Status = child.task.status
		}
	}
	if child.entry.Mode == "continuable" {
		child.task.progress.WorkState = "idle"
	} else {
		child.task.progress.WorkState = ""
	}
	t.mu.Unlock()
	t.emitChild(child)
}

type dshSubagentCleanupError struct{ err error }

func (e *dshSubagentCleanupError) Error() string { return e.err.Error() }
func (e *dshSubagentCleanupError) Unwrap() error { return e.err }

func (t *dshSubagentTracker) close() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	t.cancel()
	t.wg.Wait()
}

// taskParts 返回本回合已核验子 Agent 的共享任务卡 Part 快照（仅 ToolNative{Kind:"task"}），
// 在父回合结束时并入 result.Parts，绝不向 root 回复正文追加任何子 Agent 输出。
func (t *dshSubagentTracker) taskParts() []chatmodel.Part {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	parts := make([]chatmodel.Part, 0, len(t.order))
	for _, id := range t.order {
		child := t.tracked[id]
		if child == nil || child.task == nil {
			continue
		}
		if ev, ok := child.task.event(); ok && ev.Part != nil {
			parts = append(parts, *ev.Part)
			continue
		}
		if child.task.last.Native != nil {
			parts = append(parts, child.task.last)
		}
	}
	return parts
}

// checkChildInteraction 不把曾经验证过的归属当成永久授权；等待用户期间来源、
// 会话绑定或访问权发生变化后，旧答案不能再交给 Host。
func (r *DSHRunner) checkChildInteraction(ctx context.Context, c *dshClient, childID string, owner *dshChildOwnership) error {
	if owner == nil || owner.hostConn != c.ctx || owner.turnCtx == nil || owner.turnCtx.Err() != nil {
		return ErrDSHSubagentUnauthorized
	}
	r.mu.Lock()
	chat := r.chats[owner.chatID]
	active := r.connection == c.ctx && chat != nil && chat.busy && chat.session == owner.rootSessionID && chat.turnCtx == owner.turnCtx && chat.approve != nil
	var request AgentRequest
	if active {
		request = chat.request
	}
	r.mu.Unlock()
	if !active {
		return ErrDSHSubagentUnauthorized
	}
	verifyCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := request.checkBeforeTranscript(verifyCtx); err != nil {
		return err
	}
	cwd, err := WorkingDirectory(request.WorkingDirectory)
	if err != nil {
		return err
	}
	if _, err := dshSourceSnapshot(verifyCtx, c, owner.rootSessionID, cwd, 1, false); err != nil {
		return err
	}
	node, err := dshVerifySubagentTarget(verifyCtx, c, owner.rootSessionID, childID)
	if err != nil {
		return err
	}
	if node.ParentID != owner.parentSessionID || node.Mode != owner.mode || node.Diagnostic != "" || !node.CanInterrupt {
		return ErrDSHSubagentUnauthorized
	}
	if err := request.checkBeforeTranscript(verifyCtx); err != nil {
		return err
	}
	r.mu.Lock()
	chat = r.chats[owner.chatID]
	active = r.connection == c.ctx && chat != nil && chat.busy && chat.session == owner.rootSessionID && chat.turnCtx == owner.turnCtx && chat.approve != nil
	r.mu.Unlock()
	if !active {
		return ErrDSHSubagentUnauthorized
	}
	return nil
}

// resolveChildForEvent 在子 Agent 审批/提问事件早于 follow opening 到达时，
// 按当前 Host generation 下处于活跃状态的根会话逐一通过父 catalog + Host validateAddress
// 现场核验归属；未知子会话、其他聊天子会话或旧 generation 一律返回 nil（回复 kind:"next"）。
func (r *DSHRunner) resolveChildForEvent(ctx context.Context, c *dshClient, childSessionID string) (chatmodel.ApprovalHandler, context.Context, *dshChildOwnership) {
	type activeRoot struct {
		chatID        string
		rootSessionID string
		approve       chatmodel.ApprovalHandler
		turnCtx       context.Context
		request       AgentRequest
	}
	r.mu.Lock()
	if r.connection != c.ctx {
		r.mu.Unlock()
		return nil, nil, nil
	}
	candidates := make([]activeRoot, 0, len(r.chats))
	for chatID, chat := range r.chats {
		if chat == nil || !chat.busy || !validDSHID(chat.session) || chat.approve == nil {
			continue
		}
		turnCtx := c.ctx
		if chat.turnCtx != nil {
			turnCtx = chat.turnCtx
		}
		candidates = append(candidates, activeRoot{
			chatID:        chatID,
			rootSessionID: chat.session,
			approve:       chat.approve,
			turnCtx:       turnCtx,
			request:       chat.request,
		})
	}
	r.mu.Unlock()
	if len(candidates) == 0 {
		return nil, nil, nil
	}
	verifyCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for _, cand := range candidates {
		if cand.turnCtx.Err() != nil || cand.request.checkBeforeTranscript(verifyCtx) != nil {
			continue
		}
		cwd, err := WorkingDirectory(cand.request.WorkingDirectory)
		if err != nil {
			continue
		}
		if _, err := dshSourceSnapshot(verifyCtx, c, cand.rootSessionID, cwd, 1, false); err != nil {
			continue
		}
		node, err := dshVerifySubagentTarget(verifyCtx, c, cand.rootSessionID, childSessionID)
		if err != nil || node.Diagnostic != "" || (node.Mode != "continuable" && node.Mode != "one-shot") {
			continue
		}
		owner := dshChildOwnership{
			chatID:          cand.chatID,
			rootSessionID:   cand.rootSessionID,
			parentSessionID: node.ParentID,
			mode:            node.Mode,
			name:            node.Name,
			label:           node.Label,
			hostConn:        c.ctx,
			turnCtx:         cand.turnCtx,
		}
		// 再次核对根会话仍在当前 generation 的同一忙碌回合内，防止竞态投错。
		r.mu.Lock()
		chat := r.chats[cand.chatID]
		stillActive := r.connection == c.ctx && chat != nil && chat.busy && chat.session == cand.rootSessionID && chat.turnCtx == cand.turnCtx && chat.approve != nil
		var approve chatmodel.ApprovalHandler
		turnCtx := c.ctx
		if stillActive {
			approve = chat.approve
			if chat.turnCtx != nil {
				turnCtx = chat.turnCtx
			}
			r.children[childSessionID] = owner
		}
		r.mu.Unlock()
		if stillActive {
			return approve, turnCtx, &owner
		}
	}
	return nil, nil, nil
}
