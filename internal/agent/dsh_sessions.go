package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"reflect"
	"sort"

	chatmodel "spool/internal/model"
)

// rc.3 的列表响应只有 items；Remote 参数名为 _request，与写操作接口不同。
// 不根据返回的会话摘要猜造分页 cursor。
type dshSessionSummary struct {
	SessionID       string         `json:"sessionId"`
	UpdatedAt       int64          `json:"updatedAt"`
	CWD             string         `json:"cwd"`
	Origin          string         `json:"origin"`
	ParentSessionID string         `json:"parentSessionId"`
	FormatStatus    string         `json:"formatStatus"`
	Projections     *dshProjection `json:"projections"`
}

func dshSessionSummaries(ctx context.Context, c *dshClient) ([]dshSessionSummary, error) {
	var result struct {
		Items []dshSessionSummary `json:"items"`
	}
	if err := c.call(ctx, "session/list", map[string]any{"_request": map[string]any{}}, &result); err != nil {
		return nil, err
	}
	if result.Items == nil {
		return nil, errors.New("DSH session directory is incomplete")
	}
	seen := make(map[string]bool, len(result.Items))
	for _, item := range result.Items {
		if !validDSHID(item.SessionID) || !dshSafeNumber(item.UpdatedAt) || seen[item.SessionID] {
			return nil, errors.New("DSH session directory has invalid identities")
		}
		seen[item.SessionID] = true
	}
	return result.Items, nil
}

func dshArchiveSet(ids []string) (map[string]bool, error) {
	if ids == nil {
		return nil, errors.New("DSH archive directory is incomplete")
	}
	set := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !validDSHID(id) || set[id] {
			return nil, errors.New("DSH archive directory has invalid identities")
		}
		set[id] = true
	}
	return set, nil
}

func dshArchives(ctx context.Context, c *dshClient) (map[string]bool, error) {
	stream, err := c.open(ctx, "workspace/follow", map[string]any{})
	if err != nil {
		return nil, err
	}
	defer stream.close()
	var frame struct {
		Type  string `json:"type"`
		Value struct {
			ArchivedSessionIDs []string `json:"archivedSessionIds"`
		} `json:"value"`
	}
	if err := stream.next(ctx, &frame); err != nil {
		return nil, err
	}
	if frame.Type != "baseline" {
		return nil, errors.New("DSH workspace directory has no complete baseline")
	}
	return dshArchiveSet(frame.Value.ArchivedSessionIDs)
}

// ArchivedSessionIDs 只读取完整原生归档集合，不扫描会话目录或打开正文。
func (r *DSHRunner) ArchivedSessionIDs(ctx context.Context) ([]string, error) {
	h, release, err := r.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	check := r.metadataHostCheck(h)
	if err := check(ctx); err != nil {
		return nil, err
	}
	archived, err := dshArchives(ctx, h.client)
	if err != nil {
		return nil, err
	}
	if err := check(ctx); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(archived))
	for id := range archived {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}

func dshPassiveSnapshot(ctx context.Context, c *dshClient, id string, maxMessages int) (dshFollowFrame, error) {
	var opening dshFollowFrame
	stream, err := c.open(ctx, "session/follow", dshArgs(map[string]any{"address": map[string]any{"kind": "session", "sessionId": id}, "maxMessages": maxMessages}))
	if err != nil {
		return opening, err
	}
	defer stream.close()
	if err := stream.next(ctx, &opening); err != nil {
		return opening, err
	}
	if opening.Type != "snapshot" || opening.Header.ID != id || opening.Header.Version != 4 || !filepath.IsAbs(opening.Header.CWD) {
		return opening, dshCommandSourceError(errors.New("DSH passive session source is unavailable or requires migration"))
	}
	return opening, nil
}

func dshRootSession(origin, parent string) bool { return origin == "" && parent == "" }

// 使用实际 Host 的有效存储目录，而非表示系统用户目录的 ready.host.home。
// 元数据操作在连接 generation 失效后不重新连接，也不重放请求。
func (r *DSHRunner) metadataHostCheck(h *dshHost) func(context.Context) error {
	checkLocked := r.metadataHostCheckLocked(h)
	return func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		r.mu.Lock()
		err := checkLocked()
		r.mu.Unlock()
		return err
	}
}

func (r *DSHRunner) metadataHostCheckLocked(h *dshHost) func() error {
	r.mu.Lock()
	binary, home, mcpBridge, client := r.binary, r.home, r.mcpBridgeEnabled, h.client
	r.mu.Unlock()
	return func() error {
		current := !r.closed && r.host == h && h.client == client &&
			r.binary == binary && r.home == home && r.hostHome == home &&
			r.mcpBridgeEnabled == mcpBridge && r.hostMCPBridge == mcpBridge
		if !current || client.ctx.Err() != nil || !filepath.IsAbs(h.home) {
			return errors.New("DSH metadata source generation changed; operation was not replayed")
		}
		return nil
	}
}

// ListSessions 不激活或迁移会话，不提交 prompt，也不写入配置。
// Limit 和 Offset 只限制普通会话；归档元数据完整返回，
// 使 LocalSessionIndex 无需再次调用归档列表 RPC。
func (r *DSHRunner) ListSessions(ctx context.Context, opts ListSessionsOptions) (_ []LocalSession, err error) {
	defer func() {
		if err != nil {
			log.Printf("event=dsh_session_discovery_failed reason=%q", dshCommandDiscoveryReason(err))
		}
	}()
	if opts.Offset < 0 {
		return nil, errors.New("invalid DSH directory offset")
	}
	cwd := ""
	if opts.Directory != "" {
		cwd, err = WorkingDirectory(opts.Directory)
		if err != nil {
			return nil, err
		}
	}
	h, release, err := r.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	check := r.metadataHostCheck(h)
	items, err := dshSessionSummaries(ctx, h.client)
	if err != nil {
		return nil, err
	}
	archived, err := dshArchives(ctx, h.client)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		seen[item.SessionID] = true
	}
	// 不静默丢弃普通列表中缺失的归档会话身份。
	// 仅被动解析其 header；读取失败时不能将发现结果视为完整目录。
	for id := range archived {
		if seen[id] {
			continue
		}
		opening, err := dshPassiveSnapshot(ctx, h.client, id, 1)
		if err != nil {
			return nil, err
		}
		items = append(items, dshSessionSummary{SessionID: id, CWD: opening.Header.CWD, UpdatedAt: opening.Header.CreatedAt, Origin: opening.Header.Origin, ParentSessionID: opening.Header.ParentSession})
	}
	var ordinary, archives []LocalSession
	skippedMigration := 0
	for _, item := range items {
		if !dshRootSession(item.Origin, item.ParentSessionID) {
			continue
		}
		migration := item.FormatStatus == "migration-required"
		if item.FormatStatus != "" && item.FormatStatus != "current" && !migration {
			return nil, errors.New("DSH session directory contains a migration-required or unknown format; no migration was performed")
		}
		if migration {
			skippedMigration++
			// 旧格式只使用已解码的头部；cwd 缺失也要保留身份和归档真值。
		}
		if !migration && item.CWD == "" {
			opening, err := dshPassiveSnapshot(ctx, h.client, item.SessionID, 1)
			if err != nil {
				return nil, err
			}
			if !dshRootSession(opening.Header.Origin, opening.Header.ParentSession) {
				continue
			}
			item.CWD = opening.Header.CWD
		}
		directory := item.CWD
		if filepath.IsAbs(item.CWD) {
			directory, err = WorkingDirectory(item.CWD)
			if err != nil && migration {
				// 旧项目目录可能已删除；这条元信息不会成为可打开的来源。
				directory, err = filepath.Clean(item.CWD), nil
			}
		} else if !migration {
			err = errors.New("DSH session directory has an invalid working directory")
		}
		if err != nil {
			return nil, err
		}
		if cwd != "" && directory != cwd {
			continue
		}
		row := LocalSession{ID: item.SessionID, Directory: directory, Backend: chatmodel.BackendDSH, UpdatedAt: item.UpdatedAt, Archived: archived[item.SessionID], RequiresMigration: migration, FormatKnown: true}
		if item.Projections != nil && item.Projections.Values.Title != nil {
			row.Title, row.CustomTitle, row.TitleAuthoritative = *item.Projections.Values.Title, *item.Projections.Values.Title, true
		}
		metadata, _ := json.Marshal(item)
		row.Generation = fmt.Sprintf("dsh:%x", sha256.Sum256(append([]byte(h.home+"\x00"), metadata...)))
		if row.Archived || row.RequiresMigration {
			archives = append(archives, row)
		} else {
			ordinary = append(ordinary, row)
		}
	}
	sortRows := func(rows []LocalSession) {
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].UpdatedAt != rows[j].UpdatedAt {
				return rows[i].UpdatedAt > rows[j].UpdatedAt
			}
			return rows[i].ID < rows[j].ID
		})
	}
	sortRows(ordinary)
	sortRows(archives)
	start := min(opts.Offset, len(ordinary))
	end := len(ordinary)
	if opts.Limit > 0 {
		end = start + min(opts.Limit, end-start)
	}
	if err := check(ctx); err != nil {
		return nil, err
	}
	if skippedMigration > 0 {
		log.Printf("event=dsh_session_migration_required count=%d", skippedMigration)
	}
	return append(ordinary[start:end], archives...), nil
}

// dshSourceSnapshot 只读取目标来源，不激活会话；归档许可由具体操作决定。
func dshSourceSnapshot(ctx context.Context, c *dshClient, id, cwd string, maxMessages int, allowArchive bool) (dshFollowFrame, error) {
	var opening dshFollowFrame
	// rc.3 的 projections 先 stat 目标，旧格式仅返回 migration-required，
	// 不进入可能在内存准备迁移的 follow。完整 session/list 只供外部发现使用。
	var projection struct {
		Kind    string `json:"kind"`
		AsOfSeq *int64 `json:"asOfSeq"`
	}
	if err := c.call(ctx, "session/projections", dshArgs(map[string]any{"sessionId": id}), &projection); err != nil {
		return opening, err
	}
	if projection.Kind != "sequenced" || projection.AsOfSeq == nil || *projection.AsOfSeq < -1 || *projection.AsOfSeq > dshMaxSafeInteger {
		return opening, dshCommandSourceError(errors.New("DSH metadata source is not an ordinary current-format session"))
	}
	if !allowArchive {
		archived, err := dshArchives(ctx, c)
		if err != nil {
			return opening, err
		}
		if archived[id] {
			return opening, dshCommandSourceError(errors.New("DSH session is archived"))
		}
	}
	opening, err := dshPassiveSnapshot(ctx, c, id, maxMessages)
	if err != nil {
		return opening, err
	}
	actual, err := WorkingDirectory(opening.Header.CWD)
	if err != nil || actual != cwd || !dshRootSession(opening.Header.Origin, opening.Header.ParentSession) {
		return opening, dshCommandSourceError(errors.New("DSH session belongs to a different working directory or origin"))
	}
	// Skills 目录优先使用投影 cwd，不能只验证不变的 header 而跨项目读取。
	if projected := opening.Projections.Values.WorkingDirectory; projected != nil {
		if !filepath.IsAbs(*projected) {
			return opening, dshCommandSourceError(errors.New("DSH projected working directory is invalid"))
		}
		actual, err := WorkingDirectory(*projected)
		if err != nil || actual != cwd {
			return opening, dshCommandSourceError(errors.New("DSH projected working directory differs from the authorized source"))
		}
	}
	return opening, nil
}

type dshMetadataLease struct {
	ctx     context.Context
	host    *dshHost
	opening dshFollowFrame
	check   func(context.Context) error
	release func()
}

func (r *DSHRunner) metadataSession(ctx context.Context, q AgentRequest, maxMessages int) (_ *dshMetadataLease, err error) {
	if !validDSHID(q.NativeSessionID) || q.Prompt != "" || len(q.Attachments) != 0 || len(q.Files) != 0 {
		return nil, errors.New("DSH metadata operation requires an existing source session and no input")
	}
	cwd, err := WorkingDirectory(q.WorkingDirectory)
	if err != nil {
		return nil, err
	}
	chat, ctx, release, err := r.reserve(ctx, q)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			release()
		}
	}()
	r.mu.Lock()
	mismatch := chat.session != "" && chat.session != q.NativeSessionID
	r.mu.Unlock()
	if mismatch {
		return nil, errors.New("DSH metadata source differs from the authorized chat")
	}
	if err = r.bind(q, chat, q.NativeSessionID); err != nil {
		return nil, err
	}
	if err = q.checkBeforeTranscript(ctx); err != nil {
		return nil, err
	}
	h, unref, err := r.acquire(ctx)
	if err != nil {
		return nil, err
	}
	previous := release
	release = func() { unref(); previous() }
	checkHost := r.metadataHostCheck(h)
	var opening dshFollowFrame
	check := func(ctx context.Context) error {
		if err := q.checkBeforeTranscript(ctx); err != nil {
			return err
		}
		if err := checkHost(ctx); err != nil {
			return err
		}
		var state struct {
			Cursor       *int64            `json:"cursor"`
			Running      *bool             `json:"running"`
			Queue        []json.RawMessage `json:"queue"`
			PendingInput []json.RawMessage `json:"pendingInput"`
		}
		if err := h.client.call(ctx, "session/state", dshArgs(map[string]any{"sessionId": q.NativeSessionID}), &state); err != nil {
			return err
		}
		if state.Cursor == nil || *state.Cursor < -1 || *state.Cursor > dshMaxSafeInteger || state.Running == nil || state.Queue == nil || state.PendingInput == nil {
			return errors.New("DSH session idle state is unknown")
		}
		if *state.Running || len(state.Queue) != 0 || len(state.PendingInput) != 0 {
			return errors.New("DSH session already has pending work")
		}
		if opening.Header.ID != "" && *state.Cursor != opening.Cursor {
			return errors.New("DSH metadata source history changed")
		}
		return checkHost(ctx)
	}
	opening, err = dshSourceSnapshot(ctx, h.client, q.NativeSessionID, cwd, maxMessages, true)
	if err != nil {
		return nil, err
	}
	if err = check(ctx); err != nil {
		return nil, err
	}
	return &dshMetadataLease{ctx: ctx, host: h, opening: opening, check: check, release: release}, nil
}

func dshCompleteRecords(ctx context.Context, c *dshClient, id string, opening dshFollowFrame) ([]dshRecord, error) {
	records, err := dshHistoryRecords(ctx, c, id, opening)
	if err != nil {
		return nil, err
	}
	if len(records) == 0 && opening.Cursor != -1 || len(records) != 0 && (records[0].Event.Seq != 0 || records[len(records)-1].Event.Seq != opening.Cursor) {
		return nil, errors.New("DSH metadata history is incomplete")
	}
	if _, _, err := projectDSHHistory(id, records); err != nil {
		return nil, err
	}
	return records, nil
}

// dshForkBoundary 只接受可见且已由服务端验证的原生回合身份。
// 在真实日志中解析包含式 turn/end 终点，绝不使用 SourceOffset。
func dshForkBoundary(id, through string, records []dshRecord) (int64, error) {
	if through != "" {
		turns, _, err := projectDSHHistory(id, records)
		if err != nil {
			return 0, err
		}
		visible := false
		for _, turn := range turns {
			visible = visible || turn.NativeTurnID == through
		}
		if !visible {
			return 0, errors.New("DSH fork reply is no longer visible in the source session")
		}
	}
	boundary := int64(-1)
	for _, record := range records {
		if record.Event.Type != "turn/end" {
			continue
		}
		var data dshHistoryData
		if err := json.Unmarshal(record.Event.Data, &data); err != nil || data.Turn == nil {
			return 0, errors.New("DSH fork source has no valid turn end")
		}
		if through == "" || dshIdentity(id, "turn", *data.Turn) == through {
			boundary = record.Event.Seq
		}
	}
	if boundary < 0 {
		return 0, errors.New("DSH fork source has no matching completed turn")
	}
	if through == "" {
		// rc.3 省略 atSeq 时，默认包含最后一个 turn/end 之后的独立事件，
		// 并在下一次输入或回合开始之前截止。
		for _, record := range records {
			if record.Event.Seq <= boundary {
				continue
			}
			event := record.Event
			if event.Type == "turn/start" || event.Type == "agent/inbox/spliced" || event.Type == "user/message" && bytes.Equal(bytes.TrimSpace(event.SurfaceOp), []byte(`"append"`)) {
				break
			}
			boundary = event.Seq
		}
	}
	return boundary, nil
}

func dshForkRecordData(event dshEvent) (any, string, error) {
	var data any
	if err := json.Unmarshal(event.Data, &data); err != nil {
		return nil, "", err
	}
	object, _ := data.(map[string]any)
	message := object
	if event.Type == "assistant/message" || event.Type == "tool/result" {
		message, _ = object["message"].(map[string]any)
	}
	input := ""
	if event.Type == "user/message" || event.Type == "assistant/message" || event.Type == "tool/result" {
		id, _ := message["id"].(string)
		if event.Type == "user/message" {
			source, _ := message["source"].(map[string]any)
			if source["kind"] == "user" {
				input = id
			}
		}
		delete(message, "id")
	}
	return data, input, nil
}

func dshForkJSONEqual(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == 0 && len(b) == 0
	}
	var aValue, bValue any
	return json.Unmarshal(a, &aValue) == nil && json.Unmarshal(b, &bValue) == nil && reflect.DeepEqual(aValue, bValue)
}

func dshForkInputIDs(sourceID, targetID string, source, target []dshRecord, boundary int64) (map[string]string, error) {
	ids := make(map[string]string)
	prefixLength := 0
	for i, record := range source {
		if record.Event.Seq > boundary {
			break
		}
		if i >= len(target) {
			return nil, errors.New("DSH fork did not inherit the complete source prefix")
		}
		a, b := record.Event, target[i].Event
		aData, aInput, aErr := dshForkRecordData(a)
		bData, bInput, bErr := dshForkRecordData(b)
		if aErr != nil || bErr != nil || a.Seq != b.Seq || a.Type != b.Type || a.Time != b.Time || !reflect.DeepEqual(aData, bData) || !dshForkJSONEqual(a.SurfaceOp, b.SurfaceOp) || !dshForkJSONEqual(a.SourceEventSeqs, b.SourceEventSeqs) {
			return nil, errors.New("DSH fork history does not match the verified source prefix")
		}
		if aInput != "" {
			if bInput == "" || ids[aInput] != "" && ids[aInput] != bInput {
				return nil, errors.New("DSH fork input identity is ambiguous")
			}
			ids[aInput] = bInput
		}
		if a.Type == "turn/start" || a.Type == "turn/end" {
			var data dshHistoryData
			_ = json.Unmarshal(a.Data, &data)
			if data.Turn != nil {
				ids[dshIdentity(sourceID, "turn", *data.Turn)] = dshIdentity(targetID, "turn", *data.Turn)
			}
		}
		prefixLength++
	}
	if len(target) != prefixLength {
		return nil, errors.New("DSH fork inherited history outside the verified source prefix")
	}
	return ids, nil
}

func (r *DSHRunner) ForkNativeSession(ctx context.Context, q AgentRequest) (ForkedSession, error) {
	lease, err := r.metadataSession(ctx, q, 1000)
	if err != nil {
		return ForkedSession{}, err
	}
	defer lease.release()
	ctx, c := lease.ctx, lease.host.client
	archived, err := dshArchives(ctx, c)
	if err != nil {
		return ForkedSession{}, err
	}
	if archived[q.NativeSessionID] {
		return ForkedSession{}, errors.New("DSH archived source cannot be forked")
	}
	records, err := dshCompleteRecords(ctx, c, q.NativeSessionID, lease.opening)
	if err != nil {
		return ForkedSession{}, err
	}
	boundary, err := dshForkBoundary(q.NativeSessionID, q.ForkThroughTurn, records)
	if err != nil {
		return ForkedSession{}, err
	}
	if err := lease.check(ctx); err != nil {
		return ForkedSession{}, err
	}
	request := map[string]any{"sessionId": q.NativeSessionID, "allowMigration": false}
	if q.ForkThroughTurn != "" {
		request["atSeq"] = boundary
	}
	var result struct {
		SessionID string `json:"sessionId"`
	}
	if err := c.call(ctx, "session/fork", dshArgs(request), &result); err != nil {
		// rc.3 在 Workspace 绑定失败时会明确返回已创建的子会话身份。
		// 只保留这个已确认的身份，不从错误文本中猜测。
		var remote *dshRemoteError
		if errors.As(err, &remote) && remote.Code == "session/workspace-attach-failed" {
			var details struct {
				SessionID string `json:"sessionId"`
			}
			if json.Unmarshal(remote.Details, &details) == nil && validDSHID(details.SessionID) && details.SessionID != q.NativeSessionID {
				return ForkedSession{ID: details.SessionID}, err
			}
		}
		return ForkedSession{}, err
	}
	fork := ForkedSession{ID: result.SessionID}
	// Remote 成功创建子会话后，后续失败仍保留其身份。
	// 绝不重试 fork，也不通过删除原生数据进行补偿。
	if !validDSHID(fork.ID) || fork.ID == q.NativeSessionID {
		return ForkedSession{}, errors.New("DSH returned an invalid fork identity")
	}
	if err := lease.check(ctx); err != nil {
		return fork, err
	}
	opening, err := dshPassiveSnapshot(ctx, c, fork.ID, 1000)
	if err != nil {
		return fork, err
	}
	sourceCWD, _ := WorkingDirectory(lease.opening.Header.CWD)
	targetCWD, err := WorkingDirectory(opening.Header.CWD)
	if err != nil || targetCWD != sourceCWD || !dshRootSession(opening.Header.Origin, opening.Header.ParentSession) {
		return fork, errors.New("DSH fork belongs to a different working directory or origin")
	}
	target, err := dshCompleteRecords(ctx, c, fork.ID, opening)
	if err != nil {
		return fork, err
	}
	fork.InputIDs, err = dshForkInputIDs(q.NativeSessionID, fork.ID, records, target, boundary)
	if err != nil {
		return fork, err
	}
	return fork, lease.check(ctx)
}

func (r *DSHRunner) setSessionArchived(ctx context.Context, q AgentRequest, archive bool) error {
	lease, err := r.metadataSession(ctx, q, 1)
	if err != nil {
		return err
	}
	defer lease.release()
	ctx, c := lease.ctx, lease.host.client
	before, err := dshArchives(ctx, c)
	if err != nil {
		return err
	}
	if err := lease.check(ctx); err != nil {
		return err
	}
	method := "workspace/unarchiveSession"
	if archive {
		method = "workspace/archiveSession"
	}
	var result struct {
		ArchivedSessionIDs []string `json:"archivedSessionIds"`
	}
	// 有意省略 stopActivity：归档操作不得取消正在执行的任务。
	if err := c.call(ctx, method, dshArgs(map[string]any{"sessionId": q.NativeSessionID}), &result); err != nil {
		return err
	}
	reported, err := dshArchiveSet(result.ArchivedSessionIDs)
	if err != nil {
		return err
	}
	expected := before
	if archive {
		expected[q.NativeSessionID] = true
	} else {
		delete(expected, q.NativeSessionID)
	}
	if !reflect.DeepEqual(expected, reported) {
		return errors.New("DSH archive response changed unrelated sessions or omitted the requested state")
	}
	after, err := dshArchives(ctx, c)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(reported, after) {
		return errors.New("DSH archive state could not be confirmed from the complete directory")
	}
	return lease.check(ctx)
}

// ValidateSession 在调用方提交显式绑定之前，被动确认当前来源身份、cwd、
// 格式及原生空闲状态；不激活会话，也不修改任何原生配置或数据。
func (r *DSHRunner) ValidateSession(ctx context.Context, q AgentRequest) error {
	lease, err := r.metadataSession(ctx, q, 1)
	if err != nil {
		return err
	}
	defer lease.release()
	archived, err := dshArchives(lease.ctx, lease.host.client)
	if err != nil {
		return err
	}
	if archived[q.NativeSessionID] {
		return errors.New("DSH archived source cannot be bound")
	}
	return lease.check(lease.ctx)
}

func (r *DSHRunner) ArchiveSession(ctx context.Context, q AgentRequest) error {
	return r.setSessionArchived(ctx, q, true)
}
func (r *DSHRunner) UnarchiveSession(ctx context.Context, q AgentRequest) error {
	return r.setSessionArchived(ctx, q, false)
}
