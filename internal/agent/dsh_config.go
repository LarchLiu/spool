package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	chatmodel "spool/internal/model"
)

type dshSelection struct {
	Provider        string `json:"provider"`
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
}
type dshCatalog struct {
	Default dshSelection `json:"default"`
	Groups  []struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Models []struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			Description string `json:"description"`
			Reasoning   *struct {
				Efforts []struct {
					ID          string `json:"id"`
					Name        string `json:"name"`
					Description string `json:"description"`
				} `json:"efforts"`
				DefaultEffort string `json:"defaultEffort"`
			} `json:"reasoning"`
		} `json:"models"`
	} `json:"groups"`
}
type dshPermissionCatalog struct {
	Options []struct {
		Value       string `json:"value"`
		Name        string `json:"name"`
		Description string `json:"description"`
	} `json:"options"`
	DefaultPreset string `json:"defaultPreset"`
}
type dshProjection struct {
	Kind    string `json:"kind"`
	AsOfSeq int64  `json:"asOfSeq"`
	Values  struct {
		Title            *string         `json:"title"`
		WorkingDirectory string          `json:"workingDirectory"`
		SubagentCatalog  json.RawMessage `json:"subagentCatalog"`
		ModelSelection   struct {
			LastUsed *dshSelection `json:"lastUsed"`
			Next     *dshSelection `json:"next"`
		} `json:"modelSelection"`
		Permissions struct {
			CurrentValue string `json:"currentValue"`
		} `json:"permissions"`
	} `json:"values"`
}

func dshModelID(provider, model string) string {
	data, _ := json.Marshal([]string{provider, model})
	return string(data)
}
func (c dshCatalog) selection(id string) (dshSelection, bool) {
	for _, g := range c.Groups {
		for _, m := range g.Models {
			if dshModelID(g.ID, m.ID) == id {
				return dshSelection{Provider: g.ID, Model: m.ID}, true
			}
		}
	}
	return dshSelection{}, false
}
func (c dshCatalog) options(p dshPermissionCatalog, current dshSelection, permission string) []chatmodel.AgentConfigOption {
	models := chatmodel.AgentConfigOption{ID: "model", Name: "Model", Category: "model", Type: "select", CurrentValue: dshModelID(current.Provider, current.Model), Options: []chatmodel.AgentConfigChoice{}}
	var thought *chatmodel.AgentConfigOption
	for _, g := range c.Groups {
		for _, m := range g.Models {
			models.Options = append(models.Options, chatmodel.AgentConfigChoice{Value: dshModelID(g.ID, m.ID), Name: m.Name, Group: g.Name})
			if g.ID == current.Provider && m.ID == current.Model && m.Reasoning != nil {
				value := current.ReasoningEffort
				if value == "" {
					value = m.Reasoning.DefaultEffort
				}
				option := chatmodel.AgentConfigOption{ID: "reasoning_effort", Name: "Reasoning", Category: "thought_level", Type: "select", CurrentValue: value, Options: []chatmodel.AgentConfigChoice{}}
				// 空值代表当前模型的默认值，防止更换模型后继承失效 effort。
				option.Options = append(option.Options, chatmodel.AgentConfigChoice{Value: "", Name: "Default"})
				for _, e := range m.Reasoning.Efforts {
					option.Options = append(option.Options, chatmodel.AgentConfigChoice{Value: e.ID, Name: e.Name})
				}
				thought = &option
			}
		}
	}
	permissionOption := chatmodel.AgentConfigOption{ID: "permission", Name: "Permissions", Category: "permission", Type: "select", CurrentValue: permission, Options: []chatmodel.AgentConfigChoice{}}
	for _, p := range p.Options {
		if p.Value == "custom" || p.Value == "auto" {
			continue
		}
		permissionOption.Options = append(permissionOption.Options, chatmodel.AgentConfigChoice{Value: p.Value, Name: p.Name})
	}
	options := []chatmodel.AgentConfigOption{models}
	if thought != nil {
		options = append(options, *thought)
	}
	options = append(options, permissionOption)
	return options
}
func dshReadCatalogs(ctx context.Context, c *dshClient) (dshCatalog, dshPermissionCatalog, error) {
	var models dshCatalog
	var permissions dshPermissionCatalog
	if err := c.call(ctx, "models/catalog", map[string]any{}, &models); err != nil {
		return models, permissions, err
	}
	err := c.call(ctx, "permissionPresets/catalog", map[string]any{}, &permissions)
	return models, permissions, err
}
func (r *DSHRunner) Catalog(ctx context.Context) (chatmodel.CodexCatalog, error) {
	h, release, err := r.acquire(ctx)
	if err != nil {
		return chatmodel.CodexCatalog{}, err
	}
	defer release()
	var source dshCatalog
	if err = h.client.call(ctx, "models/catalog", map[string]any{}, &source); err != nil {
		return chatmodel.CodexCatalog{}, err
	}
	result := chatmodel.CodexCatalog{Models: []chatmodel.CodexModel{}, Commands: []chatmodel.SlashCommand{}, DefaultModel: dshModelID(source.Default.Provider, source.Default.Model), DefaultEffort: source.Default.ReasoningEffort}
	for _, g := range source.Groups {
		for _, m := range g.Models {
			entry := chatmodel.CodexModel{Model: dshModelID(g.ID, m.ID), DisplayName: m.Name, Description: m.Description, Efforts: []chatmodel.ReasoningOption{}, IsDefault: g.ID == source.Default.Provider && m.ID == source.Default.Model}
			if m.Reasoning != nil {
				entry.DefaultEffort = m.Reasoning.DefaultEffort
				for _, e := range m.Reasoning.Efforts {
					entry.Efforts = append(entry.Efforts, chatmodel.ReasoningOption{Effort: e.ID, Description: e.Name})
				}
			}
			result.Models = append(result.Models, entry)
		}
	}
	return result, nil
}
func (r *DSHRunner) ConfigCatalog(ctx context.Context, cwd string, draft ...chatmodel.AgentConfigSettings) ([]chatmodel.AgentConfigOption, error) {
	options, _, err := r.ConfigCatalogWithDefaults(ctx, cwd, draft...)
	return options, err
}

// ConfigCatalogWithDefaults 通过内部通道传递已验证的原生默认权限，
// 不将其发布为公共候选值；它是准入依据，不是会话状态。
func (r *DSHRunner) ConfigCatalogWithDefaults(ctx context.Context, cwd string, draft ...chatmodel.AgentConfigSettings) ([]chatmodel.AgentConfigOption, string, error) {
	if _, err := WorkingDirectory(cwd); err != nil {
		return nil, "", err
	}
	h, release, err := r.acquire(ctx)
	if err != nil {
		return nil, "", err
	}
	defer release()
	models, permissions, err := dshReadCatalogs(ctx, h.client)
	if err != nil {
		return nil, "", err
	}
	current := models.Default
	if len(draft) > 0 {
		if raw, ok := draft[0]["model"]; ok {
			value, err := dshConfigString(raw)
			if err != nil {
				return nil, "", err
			}
			var found bool
			current, found = models.selection(value)
			if !found {
				return nil, "", errors.New("DSH model is unavailable")
			}
		}
	}
	options := models.options(permissions, current, permissions.DefaultPreset)
	permission := ""
	if permissions.DefaultPreset != "" && dshConfigAccepts(options, "permission", permissions.DefaultPreset) {
		permission = permissions.DefaultPreset
	}
	for i := range options {
		options[i].CurrentValue = nil
	}
	return options, permission, nil
}

func dshConfigString(raw json.RawMessage) (string, error) {
	var value *string
	if json.Unmarshal(raw, &value) != nil || value == nil {
		return "", errors.New("DSH configuration requires a string")
	}
	return *value, nil
}

func dshConfigAccepts(options []chatmodel.AgentConfigOption, id, value string) bool {
	for _, option := range options {
		if option.ID == id {
			for _, choice := range option.Options {
				if choice.Value == value {
					return true
				}
			}
		}
	}
	return false
}

func dshReadSessionOptions(ctx context.Context, c *dshClient, id string) ([]chatmodel.AgentConfigOption, string, error) {
	models, permissions, err := dshReadCatalogs(ctx, c)
	if err != nil {
		return nil, "", err
	}
	var projection dshProjection
	if err = c.call(ctx, "session/projections", dshArgs(map[string]any{"sessionId": id}), &projection); err != nil {
		return nil, "", err
	}
	if projection.Kind != "sequenced" || projection.Values.Permissions.CurrentValue == "" {
		return nil, "", errors.New("DSH session projections are unavailable")
	}
	current := models.Default
	if projection.Values.ModelSelection.LastUsed != nil {
		current = *projection.Values.ModelSelection.LastUsed
	}
	if projection.Values.ModelSelection.Next != nil {
		current = *projection.Values.ModelSelection.Next
	}
	permission := projection.Values.Permissions.CurrentValue
	return models.options(permissions, current, permission), permission, nil
}

func dshConfigureSession(ctx context.Context, c *dshClient, id string, request AgentRequest) ([]chatmodel.AgentConfigOption, error) {
	models, permissions, err := dshReadCatalogs(ctx, c)
	if err != nil {
		return nil, err
	}
	var projection dshProjection
	if err = c.call(ctx, "session/projections", dshArgs(map[string]any{"sessionId": id}), &projection); err != nil {
		return nil, err
	}
	if projection.Kind != "sequenced" {
		return nil, errors.New("DSH session projections are unavailable")
	}
	current := models.Default
	if projection.Values.ModelSelection.LastUsed != nil {
		current = *projection.Values.ModelSelection.LastUsed
	}
	if projection.Values.ModelSelection.Next != nil {
		current = *projection.Values.ModelSelection.Next
	}
	desired := current
	permission := projection.Values.Permissions.CurrentValue
	settings := effectiveAgentConfigOptions(request)
	values := make(map[string]string, len(settings))
	for key, raw := range settings {
		if key != "model" && key != "permission" && key != "reasoning_effort" {
			return nil, fmt.Errorf("DSH configuration option %s is unavailable", key)
		}
		value, err := dshConfigString(raw)
		if err != nil {
			return nil, err
		}
		values[key] = value
	}
	if value, ok := values["model"]; ok {
		selected, found := models.selection(value)
		if !found {
			return nil, errors.New("DSH model is unavailable")
		}
		if selected.Provider != current.Provider || selected.Model != current.Model {
			desired = selected
		}
	}
	options := models.options(permissions, desired, permission)
	var invalid []string
	for _, key := range []string{"model", "reasoning_effort", "permission"} {
		value, ok := values[key]
		if !ok || dshConfigAccepts(options, key, value) {
			continue
		}
		if _, explicit := request.ConfigOptions[key]; key != "reasoning_effort" || explicit {
			return nil, fmt.Errorf("DSH configuration option %s is unavailable", key)
		}
		delete(values, key)
		// 保存新模型时清除失效依赖；临时模型不能删除旧模型仍有效的聊天覆盖。
		base, baseKnown := current, true
		if raw, ok := request.ConfigDefaults["model"]; ok {
			value, err := dshConfigString(raw)
			if err == nil {
				base, baseKnown = models.selection(value)
			} else {
				baseKnown = false
			}
		}
		if request.prepareOnly || baseKnown && !dshConfigAccepts(models.options(permissions, base, permission), key, value) {
			invalid = append(invalid, key)
		}
	}
	if value, ok := values["reasoning_effort"]; ok {
		desired.ReasoningEffort = value
	}
	// 所有字段先验证，再写入会话；空请求不修改用户默认设置。
	if desired != current {
		payload := map[string]any{"sessionId": id, "provider": desired.Provider, "model": desired.Model}
		if desired.ReasoningEffort != "" {
			payload["reasoningEffort"] = desired.ReasoningEffort
		}
		var selected struct {
			Selected dshSelection `json:"selected"`
		}
		if err = c.call(ctx, "session/selectModel", dshArgs(payload), &selected); err != nil {
			return nil, err
		}
		desired = selected.Selected
	}
	if value, ok := values["permission"]; ok && value != permission {
		var selection struct {
			CurrentValue string `json:"currentValue"`
		}
		if err = c.call(ctx, "permissionPresets/set", dshArgs(map[string]any{"sessionId": id, "preset": value}), &selection); err != nil {
			return nil, err
		}
		permission = selection.CurrentValue
	}
	if request.ReconcileConfig != nil {
		if err := request.checkBeforeTranscript(ctx); err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := request.ReconcileConfig(ctx, invalid); err != nil {
			return nil, err
		}
	}
	return models.options(permissions, desired, permission), nil
}

type DSHHistory struct {
	State                              *chatmodel.DSHHistoryState `json:"-"` // internal validated journal evidence; no bodies
	SessionID, WorkingDirectory, Title string
	Turns                              []chatmodel.Turn
	Parts                              []chatmodel.Part
	ConfigOptions                      []chatmodel.AgentConfigOption
	Version, Status                    string
}
type dshHeader struct {
	ID            string `json:"id"`
	Version       int    `json:"version"`
	CWD           string `json:"cwd"`
	CreatedAt     int64  `json:"createdAt"`
	Origin        string `json:"origin"`
	ParentSession string `json:"parentSession"`
}
type dshFollowFrame struct {
	Type        string          `json:"type"`
	Header      dshHeader       `json:"header"`
	Cursor      int64           `json:"cursor"`
	Records     []dshRecord     `json:"records"`
	HasMore     bool            `json:"hasMore"`
	Event       dshEvent        `json:"event"`
	Frame       json.RawMessage `json:"frame"`
	Projections struct {
		Values struct {
			WorkingDirectory *string `json:"workingDirectory"`
		} `json:"values"`
	} `json:"projections"`
}

// dshHistoryRecords 只读取 opening 的固定快照；调用者决定是否继续订阅 follow。
func dshHistoryRecords(ctx context.Context, c *dshClient, id string, opening dshFollowFrame) ([]dshRecord, error) {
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
			HasMore bool        `json:"hasMore"`
		}
		if err := c.call(ctx, "session/events", dshArgs(map[string]any{"address": map[string]any{"kind": "session", "sessionId": id}, "throughSeq": opening.Cursor, "beforeSeq": before, "maxMessages": 1000}), &page); err != nil {
			return nil, err
		}
		if len(page.Records) == 0 {
			return nil, errors.New("DSH history page did not advance")
		}
		if len(page.Records) > 100000-len(records) {
			return nil, errors.New("DSH history limit exceeded")
		}
		if err := validate(page.Records, before); err != nil {
			return nil, err
		}
		records = append(page.Records, records...)
		more = page.HasMore
	}
	return records, nil
}

func dshReadProjection(ctx context.Context, c *dshClient, id string) (dshProjection, *int64, [32]byte, error) {
	var raw json.RawMessage
	if err := c.call(ctx, "session/projections", dshArgs(map[string]any{"sessionId": id}), &raw); err != nil {
		return dshProjection{}, nil, [32]byte{}, err
	}
	var projection dshProjection
	var seq struct {
		AsOfSeq *int64 `json:"asOfSeq"`
	}
	if err := json.Unmarshal(raw, &projection); err != nil {
		return dshProjection{}, nil, [32]byte{}, err
	}
	if err := json.Unmarshal(raw, &seq); err != nil {
		return dshProjection{}, nil, [32]byte{}, err
	}
	return projection, seq.AsOfSeq, sha256.Sum256(raw), nil
}

func dshSequencedProjection(projection dshProjection, asOfSeq *int64) bool {
	return projection.Kind == "sequenced" && asOfSeq != nil && *asOfSeq >= -1 && *asOfSeq <= dshMaxSafeInteger
}

func dshProjectionCatalogEntries(projection dshProjection) ([]dshCatalogEntry, error) {
	if len(projection.Values.SubagentCatalog) == 0 {
		return nil, nil
	}
	var entries []dshCatalogEntry
	// 子任务目录不是根日志的有效性条件；畸形目录必须走局部任务诊断。
	if err := json.Unmarshal(projection.Values.SubagentCatalog, &entries); err != nil {
		return nil, err
	}
	return entries, nil
}

func dshHistory(ctx context.Context, c *dshClient, id string) (DSHHistory, error) {
	return dshHistoryWithCache(ctx, c, id, nil, nil)
}

func dshHistoryWithCache(ctx context.Context, c *dshClient, id string, cache *dshHistoryCache, check func(context.Context) error) (DSHHistory, error) {
	result := DSHHistory{SessionID: id, Turns: []chatmodel.Turn{}, Parts: []chatmodel.Part{}}
	// 被动 follow 前先 stat 来源；重建子任务卡时也不能让旧格式来源
	// 进入原生准备或迁移。同一次读取复用标题、配置和根子任务目录投影。
	projection, asOfSeq, digest, err := dshReadProjection(ctx, c, id)
	if err != nil {
		return result, err
	}
	if !dshSequencedProjection(projection, asOfSeq) {
		return result, errors.New("DSH history source is unavailable or requires migration")
	}
	entries, catalogErr := dshProjectionCatalogEntries(projection)
	if cache != nil {
		unlock, lockErr := cache.lock(ctx, c, id)
		if lockErr != nil {
			return result, lockErr
		}
		defer unlock()
		if entry, ok := cache.get(c, id, *asOfSeq, digest); ok {
			if err := ctx.Err(); err != nil {
				return DSHHistory{}, err
			}
			if c.ctx.Err() != nil {
				return DSHHistory{}, errors.New("DSH history source generation changed")
			}
			cloned := cloneDSHHistory(entry.base)
			if !entry.hasSubagents {
				return cloned, nil
			}
			if err := dshSubagentHistoryProjectionWithRoot(ctx, c, entry.opening, entry.anchors, entry.fallbackEntries, entries, catalogErr, &cloned); err != nil {
				return DSHHistory{}, err
			}
			return cloned, nil
		}
	}
	stream, err := c.open(ctx, "session/follow", dshArgs(map[string]any{"address": map[string]any{"kind": "session", "sessionId": id}, "activate": false, "maxMessages": 1000}))
	if err != nil {
		return result, err
	}
	var opening dshFollowFrame
	err = stream.next(ctx, &opening)
	stream.close()
	if err != nil {
		return result, err
	}
	if opening.Type != "snapshot" || opening.Header.ID != id || opening.Header.Version <= 0 || opening.Header.CWD == "" {
		return result, errors.New("DSH history source is unavailable")
	}
	records, err := dshHistoryRecords(ctx, c, id, opening)
	if err != nil {
		return result, err
	}
	result.WorkingDirectory = opening.Header.CWD
	result.Version = strconv.Itoa(opening.Header.Version) + ":" + strconv.FormatInt(opening.Cursor, 10) + ":projection:" + dshHistoryProjectionVersion
	result.Turns, result.Parts, result.State, err = projectDSHHistoryState(id, records)
	if err != nil {
		result.Status = "partial"
		return result, err
	}
	result.Status = "available"
	if opening.Cursor != *asOfSeq {
		projection, asOfSeq, digest, err = dshReadProjection(ctx, c, id)
		if err != nil {
			return result, err
		}
		entries, catalogErr = dshProjectionCatalogEntries(projection)
		if !dshSequencedProjection(projection, asOfSeq) {
			catalogErr = errors.New("DSH subagent catalog is unavailable")
		}
	}
	if projection.Values.Title != nil {
		result.Title = *projection.Values.Title
	}
	cacheable := cache != nil && dshSequencedProjection(projection, asOfSeq) && *asOfSeq == opening.Cursor
	// 只展示同一历史快照的原生配置；不能把 next 或今天的默认模型当作上次实际使用。
	if dshSequencedProjection(projection, asOfSeq) && *asOfSeq == opening.Cursor {
		// 正文、附件和完成回合不依赖今天的目录；名称补全仅由轻量配置接口负责。
		result.ConfigOptions = dshHistoryConfigOptions(dshCatalog{}, dshPermissionCatalog{}, projection)
	}
	if err := dshValidateRootOpening(opening, id); err != nil {
		return DSHHistory{}, err
	}
	anchors := dshHistoryCatalog(id, records)
	fallbackEntries := dshHistoryFallbackEntries(records, anchors)
	var base DSHHistory
	if cacheable {
		base = cloneDSHHistory(result)
	}
	if err := dshSubagentHistoryProjectionWithRoot(ctx, c, opening, anchors, fallbackEntries, entries, catalogErr, &result); err != nil {
		return DSHHistory{}, err
	}
	if cacheable {
		if check != nil {
			if err := check(ctx); err != nil {
				return DSHHistory{}, err
			}
		}
		cache.put(&dshHistoryCacheEntry{
			source:          c,
			sessionID:       id,
			cursor:          opening.Cursor,
			digest:          digest,
			opening:         dshCachedOpening(opening),
			anchors:         anchors,
			fallbackEntries: fallbackEntries,
			hasSubagents:    len(entries) > 0 || len(anchors) > 0,
			base:            base,
		})
	}
	return result, nil
}
func dshHistoryConfigOptions(models dshCatalog, permissions dshPermissionCatalog, projection dshProjection) []chatmodel.AgentConfigOption {
	current := projection.Values.ModelSelection.LastUsed
	selection := dshSelection{}
	if current != nil {
		selection = *current
	}
	options := models.options(permissions, selection, projection.Values.Permissions.CurrentValue)
	result := []chatmodel.AgentConfigOption{}
	thought := false
	for _, option := range options {
		switch option.Category {
		case "model":
			if selection.Provider == "" || selection.Model == "" {
				continue
			}
			if _, known := models.selection(dshModelID(selection.Provider, selection.Model)); !known {
				option.Options = append(option.Options, chatmodel.AgentConfigChoice{Value: dshModelID(selection.Provider, selection.Model), Name: selection.Model, Group: selection.Provider})
			}
		case "thought_level":
			// 空历史值仍表示 Agent 默认，不能补成当前目录的默认深度。
			option.CurrentValue = selection.ReasoningEffort
			thought = true
		case "permission":
			if projection.Values.Permissions.CurrentValue == "" {
				continue
			}
		}
		result = append(result, option)
	}
	if !thought && selection.ReasoningEffort != "" {
		result = append(result, chatmodel.AgentConfigOption{ID: "reasoning_effort", Name: "Reasoning", Category: "thought_level", Type: "select", CurrentValue: selection.ReasoningEffort,
			Options: []chatmodel.AgentConfigChoice{{Value: selection.ReasoningEffort, Name: selection.ReasoningEffort}}})
	}
	return result
}

// HistoryConfig 只读配置投影，不读取日志、订阅 follow 或准备原生会话。
func (r *DSHRunner) HistoryConfig(ctx context.Context, q AgentRequest) ([]chatmodel.AgentConfigOption, error) {
	if !validDSHID(q.NativeSessionID) {
		return nil, errors.New("invalid DSH session ID")
	}
	if err := q.checkBeforeTranscript(ctx); err != nil {
		return nil, err
	}
	h, release, err := r.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	check := r.metadataHostCheck(h)
	if err := check(ctx); err != nil {
		return nil, err
	}
	if err := q.checkBeforeTranscript(ctx); err != nil {
		return nil, err
	}
	var raw json.RawMessage
	if err := h.client.call(ctx, "session/projections", dshArgs(map[string]any{"sessionId": q.NativeSessionID}), &raw); err != nil {
		return nil, err
	}
	var projection dshProjection
	var sequence struct {
		AsOfSeq *int64 `json:"asOfSeq"`
	}
	if json.Unmarshal(raw, &projection) != nil || json.Unmarshal(raw, &sequence) != nil || sequence.AsOfSeq == nil || projection.Kind != "sequenced" || projection.AsOfSeq < -1 || projection.AsOfSeq > dshMaxSafeInteger || !sameCleanDSHDirectory(projection.Values.WorkingDirectory, q.WorkingDirectory) {
		return nil, errors.New("DSH configuration source is unavailable")
	}
	models, permissions, _ := dshReadCatalogs(ctx, h.client)
	if err := check(ctx); err != nil {
		return nil, err
	}
	if err := q.checkBeforeTranscript(ctx); err != nil {
		return nil, err
	}
	return dshHistoryConfigOptions(models, permissions, projection), nil
}

func (r *DSHRunner) History(ctx context.Context, id string) (DSHHistory, error) {
	if !validDSHID(id) {
		return DSHHistory{}, errors.New("invalid DSH session ID")
	}
	h, release, err := r.acquire(ctx)
	if err != nil {
		return DSHHistory{}, err
	}
	defer release()
	check := r.metadataHostCheck(h)
	if err := check(ctx); err != nil {
		return DSHHistory{}, err
	}
	history, err := dshHistoryWithCache(ctx, h.client, id, &r.historyCache, check)
	if sourceErr := check(ctx); sourceErr != nil {
		return DSHHistory{}, sourceErr
	}
	return history, err
}
