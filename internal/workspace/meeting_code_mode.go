package workspace

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/cases"
	"modernc.org/sqlite"

	"spool/internal/agent"
	"spool/internal/asr"
	"spool/internal/i18n"
	chatmodel "spool/internal/model"
)

const codeModeMeetingMenu = "meetings/会议"

var (
	errCodeModeMeetingUnavailable = errors.New("Meeting is unavailable in this project")
	errCodeModeMeetingReceiver    = errors.New("Cannot verify this Codex chat's meeting data receiver. Generate from the meeting page instead")
)

// Keep filtering and the limit in SQLite. SQLite lower() folds ASCII only;
// this deterministic scalar does not materialize unbounded Go-side result sets.
var meetingTitleFold = cases.Fold()

func init() {
	sqlite.MustRegisterDeterministicScalarFunction("spool_meeting_casefold", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		text, _ := args[0].(string)
		return meetingTitleFold.String(text), nil
	})
}

func (a *App) meetingCodeModeCapabilities(grant agentMCPGrant, project string) []codeModeCapability {
	user := grant.identity.User.ID
	if project == "" || !a.store.CanAccessProject(user, project) {
		return nil
	}
	meetingID := map[string]any{"type": "string", "minLength": 1, "maxLength": 128, "description": "Exact meeting ID returned by meetings.search; never guess from a title."}
	caps := []codeModeCapability{
		{ID: "meetings.search", Menu: codeModeMeetingMenu, Access: "read",
			Summary:     "Find meetings by title in this conversation's project (查找会议). If multiple match, ask the user to select using title and date. Use next_cursor as after to continue.",
			InputSchema: codeModeSchema(map[string]any{"query": map[string]any{"type": "string", "maxLength": 256}, "after": meetingID, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 10}}),
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				return a.searchCodeModeMeetings(ctx, user, project, raw)
			}},
		{ID: "meetings.status", Menu: codeModeMeetingMenu, Access: "read",
			Summary:     "Check transcription, dialogue, speaker review, and notes/task generation status (转录、对话稿、纪要、待办进度). Set include_results only if the user asks for the completed notes or suggested tasks in chat. No raw transcript or audio is returned.",
			InputSchema: codeModeSchema(map[string]any{"meeting_id": meetingID, "include_results": map[string]any{"type": "boolean"}}, "meeting_id"),
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var input struct {
					ID             string `json:"meeting_id"`
					IncludeResults bool   `json:"include_results"`
				}
				if err := decodeCodeModeArgs(raw, &input); err != nil {
					return nil, err
				}
				return a.codeModeMeetingStatus(ctx, user, project, input.ID, input.IncludeResults)
			}},
	}
	if !a.store.CanCreateChat(user, project) {
		return caps
	}
	return append(caps,
		codeModeCapability{ID: "meetings.generate_dialogue", Menu: codeModeMeetingMenu, Access: "write",
			Summary: "Queue a speaker-labeled dialogue draft (生成对话稿) for a fully transcribed meeting owned by the requester. Ask for the number of speakers if missing; optional names are display-only in first-speaking order. The same Agent, model and reasoning setting as this turn handle speaker review. Requires human confirmation. Check meetings.status later.",
			InputSchema: codeModeSchema(map[string]any{
				"meeting_id": meetingID, "speaker_count": map[string]any{"type": "integer", "minimum": 1, "maximum": asr.DialogueMaxSpeakers},
				"speaker_names": map[string]any{"type": "array", "maxItems": asr.DialogueMaxSpeakers, "items": map[string]any{"type": "string", "maxLength": meetingDialogueNameLimit}},
			}, "meeting_id", "speaker_count"),
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				return a.generateCodeModeDialogue(ctx, grant, project, raw)
			}},
		codeModeCapability{ID: "meetings.generate_notes", Menu: codeModeMeetingMenu, Access: "write",
			Summary:     "Generate meeting minutes and suggested action items together (生成纪要和待办) for a fully transcribed meeting owned by the requester. Use this turn's Agent, model and reasoning setting. Prefer finished dialogue; otherwise use the original transcript. Requires human confirmation before sending meeting text to the model. Never creates board threads. Use meetings.status later; on explicit retry, pass the failed/stopped attempt's notes_chat_id as retry_chat_id.",
			InputSchema: codeModeSchema(map[string]any{"meeting_id": meetingID, "retry_chat_id": map[string]any{"type": "string", "minLength": 1, "maxLength": 128}}, "meeting_id"),
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				return a.generateCodeModeMeetingNotes(ctx, grant, project, raw)
			}},
	)
}

type codeModeMeetingSummary struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	CreatedAt  int64  `json:"created_at"`
	DurationMs int    `json:"duration_ms"`
	CanManage  bool   `json:"can_manage"`
}

func meetingCodeModeSummary(m meetingRow) codeModeMeetingSummary {
	return codeModeMeetingSummary{m.ID, chatmodel.Clip(m.Title, 512), m.Status, m.CreatedAt, m.DurationMs, m.CanManage}
}

func (a *App) searchCodeModeMeetings(ctx context.Context, user, project string, raw json.RawMessage) (any, error) {
	var input struct {
		Query string `json:"query"`
		After string `json:"after"`
		Limit int    `json:"limit"`
	}
	if err := decodeCodeModeArgs(raw, &input); err != nil {
		return nil, err
	}
	if input.Limit == 0 {
		input.Limit = 8
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	access, err := readMeetingAccess(ctx, tx, user, project)
	if err != nil {
		return nil, codeModeMeetingError(err)
	}
	query := `SELECT ` + meetingRowColumns + ` FROM project_meetings WHERE project_id=?`
	args := []any{project}
	if text := strings.TrimSpace(input.Query); text != "" {
		query += ` AND instr(spool_meeting_casefold(title),?)>0`
		args = append(args, meetingTitleFold.String(text))
	}
	if input.After != "" {
		cursor, err := readMeetingRow(ctx, tx, access, project, input.After)
		if err != nil {
			return nil, codeModeMeetingError(err)
		}
		query += ` AND (created_at,id)<(?,?)`
		args = append(args, cursor.CreatedAt, cursor.ID)
	}
	query += ` ORDER BY created_at DESC,id DESC LIMIT ?`
	rows, err := tx.QueryContext(ctx, query, append(args, input.Limit+1)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := struct {
		Meetings   []codeModeMeetingSummary `json:"meetings"`
		NextCursor string                   `json:"next_cursor,omitempty"`
	}{Meetings: make([]codeModeMeetingSummary, 0, input.Limit)}
	for rows.Next() {
		m, err := scanMeeting(rows, access)
		if err != nil {
			return nil, err
		}
		if len(out.Meetings) == input.Limit {
			out.NextCursor = out.Meetings[input.Limit-1].ID
			break
		}
		out.Meetings = append(out.Meetings, meetingCodeModeSummary(m))
	}
	return out, rows.Err()
}

type codeModeMeetingProgress struct {
	codeModeMeetingSummary
	UploadedMs int  `json:"uploaded_ms"`
	Stale      bool `json:"stale,omitempty"`
}

type codeModeMeetingStatusView struct {
	Meeting              codeModeMeetingProgress `json:"meeting"`
	DialogueStatus       string                  `json:"dialogue_status"`
	DialogueReviewStatus string                  `json:"dialogue_review_status"`
	CanGenerateDialogue  bool                    `json:"can_generate_dialogue"`
	NotesStatus          string                  `json:"notes_status"`
	*meetingNotesLink
	Notes           string                  `json:"notes,omitempty"`
	NotesTruncated  bool                    `json:"notes_truncated,omitempty"`
	TaskSuggestions []meetingTaskSuggestion `json:"task_suggestions,omitempty"`
	TasksTruncated  bool                    `json:"task_suggestions_truncated,omitempty"`
}

func (a *App) codeModeMeetingStatus(ctx context.Context, user, project, id string, includeResults bool) (codeModeMeetingStatusView, error) {
	if !chatmodel.ValidID(id) {
		return codeModeMeetingStatusView{}, errCodeModeMeetingUnavailable
	}
	var notesChatID string
	out, err := meetingPage(ctx, a.store, user, project, id, func(tx *sql.Tx, m meetingRow) (codeModeMeetingStatusView, error) {
		notesChatID = m.NotesChatID
		out := codeModeMeetingStatusView{
			Meeting:        codeModeMeetingProgress{meetingCodeModeSummary(m), m.UploadedMs, m.Stale},
			DialogueStatus: "idle", DialogueReviewStatus: "idle", NotesStatus: "idle",
		}
		var reviewPending bool
		var reviewStatus string
		var leaseUntil int64
		err := tx.QueryRowContext(ctx, `SELECT d.status,d.review_pending,COALESCE(r.status,''),COALESCE(r.lease_until,0)
			FROM project_meeting_dialogue d LEFT JOIN project_meeting_dialogue_review r ON r.meeting_id=d.meeting_id AND r.revision=d.revision
			WHERE d.meeting_id=?`, id).Scan(&out.DialogueStatus, &reviewPending, &reviewStatus, &leaseUntil)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return out, err
		}
		if out.DialogueStatus == "complete" {
			out.DialogueReviewStatus = meetingDialogueReviewStatus(reviewPending, reviewStatus, leaseUntil)
		}
		if canGenerateMeetingDialogue(m) && (out.DialogueStatus == "idle" || out.DialogueStatus == "failed") {
			out.CanGenerateDialogue, err = meetingDialogueRecordingReady(ctx, tx, m)
			if err != nil {
				return out, err
			}
		}
		return out, nil
	})
	if err != nil {
		return out, codeModeMeetingError(err)
	}
	if out.CanGenerateDialogue {
		available, limit := a.meetingDialogueCapability(ctx)
		if err := ctx.Err(); err != nil {
			return out, err
		}
		out.CanGenerateDialogue = available && out.Meeting.DurationMs <= limit
	}
	chat, ok := a.store.readableMeetingNotesChat(user, project, notesChatID)
	if !ok {
		return out, nil
	}
	link, err := readMeetingNotesLink(ctx, a.store.db, chat)
	if err != nil {
		return out, err
	}
	out.meetingNotesLink = &link
	view, err := a.store.meetingNotesResultView(ctx, chat, link)
	if err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if !errors.Is(err, errMeetingNotesHistory) {
			return out, err
		}
		// The meeting page cannot render notes in this case either. Do not
		// report a failed/retryable result until the history proves it.
		out.NotesStatus = "unavailable"
		return out, nil
	}
	out.NotesStatus = string(view.Status)
	if includeResults {
		out.Notes, out.NotesTruncated = clipCodeModeJSONText(view.Notes, 24<<10)
		out.TaskSuggestions = view.TaskSuggestions
		for i, task := range view.TaskSuggestions {
			title, titleTruncated := clipCodeModeJSONText(task.Title, 512)
			description, descriptionTruncated := clipCodeModeJSONText(task.Description, 2048)
			out.TaskSuggestions[i] = meetingTaskSuggestion{Title: title, Description: description}
			out.TasksTruncated = out.TasksTruncated || titleTruncated || descriptionTruncated
		}
	}
	return out, nil
}

func codeModeMeetingError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return errCodeModeMeetingUnavailable
	}
	return err
}

// 会议确认绑定登录会话和显示给发起人的会议；提交事务内复查，
// 不把鉴权和外观可变的标题交给脚本，也不在等待确认时持有事务。
type meetingChatApproval struct {
	app       *App
	grant     agentMCPGrant
	meeting   codeModeMeetingSummary
	selection meetingChatSelection
}

func (approval *meetingChatApproval) check(ctx context.Context, tx *sql.Tx, project string, m meetingRow) error {
	if approval == nil {
		return nil
	}
	if approval.meeting != meetingCodeModeSummary(m) {
		return errors.New("The meeting changed while awaiting confirmation; check its status and try again")
	}
	return approval.app.checkMeetingSource(ctx, tx, approval.grant, project, approval.selection)
}

func (approval *meetingChatApproval) receiver() string {
	if approval == nil {
		return ""
	}
	return approval.selection.receiver
}

func (approval *meetingChatApproval) commit(ctx context.Context, tx *sql.Tx) error {
	if approval == nil {
		return tx.Commit()
	}
	return approval.app.agentMCP.commitWrite(ctx, approval.grant, tx.Commit)
}

// Use the submission transaction for source access, control and persisted turn
// state; Store permission helpers would acquire a second SQLite connection.
func (a *App) checkMeetingSource(ctx context.Context, tx *sql.Tx, grant agentMCPGrant, project string, selection meetingChatSelection) error {
	if !a.agentMCP.writesAllowed(grant) {
		return errMeetingForbidden
	}
	var backend chatmodel.Backend
	var nativeID string
	err := tx.QueryRowContext(ctx, `SELECT s.backend,s.native_session_id FROM auth_sessions a
		JOIN users u ON u.id=a.user_id JOIN project_members member ON member.user_id=u.id
		JOIN projects p ON p.id=member.project_id JOIN sessions s ON s.project_id=p.id
		LEFT JOIN users owner ON owner.id=s.user_id
		WHERE a.token_hash=? AND a.expires_at>? AND u.id=? AND u.disabled=0 AND p.id=? AND p.archived=0
		AND s.id=? AND s.status=? AND `+visibleSessionSQL+` AND `+controllableSessionSQL+`
		AND (owner.disabled=0 OR EXISTS(SELECT 1 FROM local_sessions WHERE session_id=s.id))
		AND (s.user_id=u.id OR p.shared_chats=1 OR EXISTS(SELECT 1 FROM chat_collaborators WHERE session_id=s.id AND user_id=u.id))
		AND NOT EXISTS(SELECT 1 FROM automation_chats WHERE session_id=s.id)

		AND `+mainSessionSQL+`
		AND NOT EXISTS(SELECT 1 FROM federation_users fu WHERE fu.user_id=u.id)
		AND EXISTS(SELECT 1 FROM turn_actors t WHERE t.session_id=s.id AND t.turn_id=? AND t.user_id=u.id)`,
		grant.identity.TokenHash, time.Now().UnixMilli(), grant.identity.User.ID, project, grant.chat, chatmodel.StatusRunning, grant.turn).Scan(&backend, &nativeID)
	if errors.Is(err, sql.ErrNoRows) {
		return errMeetingForbidden
	}
	if err != nil {
		return err
	}
	if backend != selection.backend || a.store.nativeSessionArchived(backend, nativeID) {
		return errMeetingForbidden
	}
	// Steering may hold liveMu while writing SQLite. Never wait for it with
	// this transaction open. Contention leaves the request safely retryable.
	if !a.liveMu.TryLock() {
		return errors.New("The source chat is changing; try again")
	}
	current, err := a.meetingSelectionFromTurn(a.live[grant.chat], grant, backend)
	a.liveMu.Unlock()
	if err != nil || current.backend != selection.backend || current.receiver != selection.receiver || current.dialogueUnsupported != selection.dialogueUnsupported || current.options.Model != selection.options.Model || current.options.ReasoningEffort != selection.options.ReasoningEffort ||
		!maps.EqualFunc(current.options.ConfigOptions, selection.options.ConfigOptions, func(a, b json.RawMessage) bool { return string(a) == string(b) }) {
		return errMeetingForbidden
	}
	return nil
}

type meetingChatSelection struct {
	backend             chatmodel.Backend
	options             chatmodel.CodexOptions
	receiver            string
	dialogueUnsupported bool // Existing dialogue jobs persist only model/thought-level selections.
}

var errDSHDialogueConfig = errors.New("DeepSeek Harness dialogue review cannot preserve additional provider, permission or other dynamic choices; use the meeting workflow's default or model/thought-level configuration")

func meetingSelectionFromTurn(turn chatmodel.Turn, grant agentMCPGrant, backend chatmodel.Backend) (meetingChatSelection, error) {
	if turn.ID != grant.turn || turn.UserID != grant.identity.User.ID || turn.Status != chatmodel.StatusRunning || turn.Backend != backend {
		return meetingChatSelection{}, errMeetingForbidden
	}
	options := chatmodel.CodexOptions{Model: turn.RequestedModel, ReasoningEffort: turn.ReasoningEffort}
	if options.Model == "" {
		options.Model = turn.Model
	}
	if backend == chatmodel.BackendDSH {
		options.ConfigOptions = chatmodel.AgentConfigSettings{}
		for id, value := range turn.ConfigOptions {
			if id != "permission" {
				options.ConfigOptions[id] = append(json.RawMessage(nil), value...)
			}
		}
		if chatmodel.ValidateAgentConfigOptions(options) != nil {
			return meetingChatSelection{}, errMeetingNotesSelection
		}
		return meetingChatSelection{backend: backend, options: options}, nil
	}
	if !backend.Valid() || chatmodel.ValidateCodexOptions(options) != nil {
		return meetingChatSelection{}, errMeetingNotesSelection
	}
	return meetingChatSelection{backend: backend, options: options, receiver: turn.MeetingReceiver}, nil
}

func (a *App) meetingSelectionFromTurn(turn chatmodel.Turn, grant agentMCPGrant, backend chatmodel.Backend) (meetingChatSelection, error) {
	selection, err := meetingSelectionFromTurn(turn, grant, backend)
	if err != nil || backend != chatmodel.BackendDSH {
		return selection, err
	}
	host := a.store.dshRunner()
	if host == nil {
		return meetingChatSelection{}, errMeetingNotesAgent
	}
	state := host.DSHSnapshot(grant.chat)
	if state == nil || !state.Connected {
		return meetingChatSelection{}, errMeetingNotesAgent
	}
	return dshMeetingSelectionState(selection, turn.ConfigOptions, state.ConfigOptions), nil
}

func dshMeetingSelectionState(selection meetingChatSelection, explicit chatmodel.AgentConfigSettings, options []chatmodel.AgentConfigOption) meetingChatSelection {
	categories := map[string]string{}
	for _, option := range options {
		categories[option.ID] = option.Category
		if option.Category == "permission" || option.ID == "permission" {
			delete(selection.options.ConfigOptions, option.ID)
			continue // Notes always use their own deny-all policy, never the source permission.
		}
		value, isString := option.CurrentValue.(string)
		if option.CurrentValue == nil || isString && value == "" {
			continue
		}
		if option.Category == "model" && isString {
			selection.options.Model = value
		}
		if option.Category == "thought_level" && isString {
			selection.options.ReasoningEffort = value
		}
		if raw, err := json.Marshal(option.CurrentValue); err == nil {
			selection.options.ConfigOptions[option.ID] = raw
		}
	}
	for id := range explicit {
		if category := categories[id]; category != "model" && category != "thought_level" {
			selection.dialogueUnsupported = true
		}
	}
	for id, raw := range selection.options.ConfigOptions {
		var value string
		category := categories[id]
		if (category != "model" && category != "thought_level") || json.Unmarshal(raw, &value) != nil {
			selection.dialogueUnsupported = true
		}
	}
	return selection
}

func (a *App) codeModeMeetingSelection(grant agentMCPGrant, project string) (meetingChatSelection, error) {
	chat, err := a.codeModeSession(grant)
	if err != nil {
		return meetingChatSelection{}, err
	}
	if !a.agentMCP.writesAllowed(grant) || chat.ProjectID != project {
		return meetingChatSelection{}, errMeetingForbidden
	}
	a.liveMu.Lock()
	defer a.liveMu.Unlock()
	return a.meetingSelectionFromTurn(a.live[grant.chat], grant, chat.Backend)
}

func (a *App) confirmCodeModeMeeting(ctx context.Context, grant agentMCPGrant, m meetingRow, selection meetingChatSelection, title string, disclosure ...chatmodel.ApprovalMessage) (*meetingChatApproval, error) {
	label := string(selection.backend)
	if selection.backend == chatmodel.BackendCodex {
		if !agent.ValidCodexMeetingReceiver(selection.receiver) {
			return nil, errCodeModeMeetingReceiver
		}
		label += " (" + selection.receiver + ")"
	}
	date := time.UnixMilli(m.CreatedAt).UTC().Format("2006-01-02 15:04 UTC")
	details := []chatmodel.ApprovalMessage{
		{Key: "meetings.approvalMeeting", Args: map[string]string{"title": strconv.Quote(chatmodel.Clip(m.Title, 512)), "date": date}},
		{Key: "meetings.approvalMeetingID", Args: map[string]string{"value": m.ID}},
		{Key: "meetings.approvalAgent", Args: map[string]string{"value": label}},
		meetingApprovalValue("meetings.approvalModel", "meetings.approvalModelDefault", selection.options.Model),
		meetingApprovalValue("meetings.approvalEffort", "meetings.approvalEffortDefault", selection.options.ReasoningEffort),
	}
	details = append(details, disclosure...)
	lines := make([]string, 0, len(details))
	for _, message := range details {
		pairs := make([]string, 0, 2*len(message.Args))
		for key, value := range message.Args {
			pairs = append(pairs, "{"+key+"}", value)
		}
		lines = append(lines, strings.NewReplacer(pairs...).Replace(i18n.Translate("en", message.Key)))
	}
	answer, err := a.requestScopedApproval(ctx, grant.chat, grant.turn, grant.identity.User.ID,
		chatmodel.ApprovalRequest{Kind: "permission", Title: title, Detail: strings.Join(lines, "\n"), DetailI18n: details})
	if err != nil {
		return nil, err
	}
	if !answer.Allow {
		return nil, errors.New("The user declined the meeting operation")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &meetingChatApproval{app: a, grant: grant, meeting: meetingCodeModeSummary(m), selection: selection}, nil
}

func meetingApprovalValue(key, defaultKey, value string) chatmodel.ApprovalMessage {
	if value == "" {
		return chatmodel.ApprovalMessage{Key: defaultKey}
	}
	return chatmodel.ApprovalMessage{Key: key, Args: map[string]string{"value": value}}
}

func (a *App) codeModeManagedMeeting(ctx context.Context, grant agentMCPGrant, project, id string, check func(*sql.Tx, meetingRow) error) (meetingRow, error) {
	if !chatmodel.ValidID(id) {
		return meetingRow{}, errCodeModeMeetingUnavailable
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return meetingRow{}, err
	}
	defer tx.Rollback()
	m, err := readManagedMeeting(ctx, tx, grant.identity.User.ID, project, id)
	if err != nil {
		return m, codeModeMeetingError(err)
	}
	return m, check(tx, m)
}

func (a *App) generateCodeModeDialogue(ctx context.Context, grant agentMCPGrant, project string, raw json.RawMessage) (any, error) {
	var input struct {
		ID    string   `json:"meeting_id"`
		Count int      `json:"speaker_count"`
		Names []string `json:"speaker_names"`
	}
	if err := decodeCodeModeArgs(raw, &input); err != nil {
		return nil, err
	}
	names, err := meetingDialogueNames(input.Names, input.Count)
	if err != nil {
		return nil, err
	}
	selection, err := a.codeModeMeetingSelection(grant, project)
	if err != nil {
		return nil, err
	}
	if selection.backend == chatmodel.BackendDSH && selection.dialogueUnsupported {
		return nil, errDSHDialogueConfig
	}
	body := meetingDialogueRequest{SpeakerCount: input.Count, SpeakerNames: names, Backend: selection.backend,
		Model: selection.options.Model, ReasoningEffort: selection.options.ReasoningEffort}
	available, limit := a.meetingDialogueCapability(ctx)
	var existing string
	m, err := a.codeModeManagedMeeting(ctx, grant, project, input.ID, func(tx *sql.Tx, m meetingRow) error {
		if err := a.checkMeetingSource(ctx, tx, grant, project, selection); err != nil {
			return err
		}
		var err error
		existing, err = meetingDialogueRequestState(ctx, tx, m, grant.identity.User.ID, body, names)
		if err != nil || existing != "" {
			return err
		}
		return a.checkMeetingDialogueReady(ctx, tx, project, m, body, available, limit, true)
	})
	if err != nil {
		return nil, err
	}
	if existing != "" {
		return map[string]string{"status": existing}, nil
	}
	disclosure := []chatmodel.ApprovalMessage{
		{Key: "meetings.approvalSpeakerCount", Args: map[string]string{"value": strconv.Itoa(input.Count)}},
	}
	if len(input.Names) > 0 {
		disclosure = append(disclosure, chatmodel.ApprovalMessage{Key: "meetings.approvalSpeakerNames", Args: map[string]string{"value": fmt.Sprintf("%q", names)}})
	}
	disclosure = append(disclosure, chatmodel.ApprovalMessage{Key: "meetings.approvalDialogueDisclosure"})
	body.approval, err = a.confirmCodeModeMeeting(ctx, grant, m, selection, "meetings.dialogueGenerate", disclosure...)
	if err != nil {
		return nil, err
	}
	status, err := a.queueMeetingDialogue(ctx, grant.identity.User.ID, project, m.ID, body)
	return map[string]string{"status": status}, codeModeMeetingError(err)
}

func (a *App) generateCodeModeMeetingNotes(ctx context.Context, grant agentMCPGrant, project string, raw json.RawMessage) (any, error) {
	var input struct {
		ID    string `json:"meeting_id"`
		Retry string `json:"retry_chat_id"`
	}
	if err := decodeCodeModeArgs(raw, &input); err != nil {
		return nil, err
	}
	if input.Retry != "" && !chatmodel.ValidID(input.Retry) {
		return nil, errMeetingNotesConflict
	}
	selection, err := a.codeModeMeetingSelection(grant, project)
	if err != nil {
		return nil, err
	}
	m, err := a.codeModeManagedMeeting(ctx, grant, project, input.ID, func(_ *sql.Tx, _ meetingRow) error { return nil })
	if err != nil {
		return nil, err
	}
	request := meetingNotesRequest{Backend: selection.backend, RetryChatID: input.Retry, Options: &selection.options, preview: true,
		approval: &meetingChatApproval{app: a, grant: grant, meeting: meetingCodeModeSummary(m), selection: selection}}
	link, needsApproval, err := a.startMeetingNotes(ctx, grant.identity.User.ID, project, m.ID, request)
	if err != nil || !needsApproval {
		return codeModeNotesGeneration{meetingNotesLink: link}, codeModeMeetingError(err)
	}
	request.approval, err = a.confirmCodeModeMeeting(ctx, grant, m, selection, "meetings.generateNotes",
		chatmodel.ApprovalMessage{Key: "meetings.approvalNotesDisclosure"})
	if err != nil {
		return nil, err
	}
	request.preview = false
	link, created, err := a.startMeetingNotes(ctx, grant.identity.User.ID, project, m.ID, request)
	return codeModeNotesGeneration{link, created}, codeModeMeetingError(err)
}

type codeModeNotesGeneration struct {
	meetingNotesLink
	Created bool `json:"created"`
}
