package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"spool/internal/agent"
	"spool/internal/builtinskills"
	"spool/internal/kanban"
	chatmodel "spool/internal/model"
)

const maxQueuedMessages = 20

var (
	errInvalidMessage = errors.New("message must be nonempty and at most 128 KB")
	errQueueMissing   = errors.New("This message is no longer queued")
	errQueueEditVoice = errors.New("Edit the queued voice transcript in place")
)

// validateMessage is what any turn requires of its input. A message is held
// to it before it is queued or steered: one that can never start a turn would
// otherwise stay at the head of its queue, in front of every later message.
func validateMessage(prompt string, files int) error {
	if (strings.TrimSpace(prompt) == "" && files == 0) || len(prompt) > chatmodel.MaxMessageBytes {
		return errInvalidMessage
	}
	return nil
}

// A message accepted while its chat was busy. The queue belongs to the chat,
// not to a client, and lives only as long as this process: uploads are held
// in memory until their turn starts.
type queuedMessage struct {
	id        string
	input     messageInput
	options   chatmodel.CodexOptions
	createdAt int64
	// Reference failures require user intervention and never block the drain.
	sendError string
}

func (m *queuedMessage) hasVoice() bool {
	return m.input.voice != nil && m.input.voice.Saved != nil
}

// A message handed to the provider for the running turn. Until the model
// takes it in, it is shown after everything the turn has produced so far.
type steeringMessage struct {
	id        string
	entry     *queuedMessage
	parts     []chatmodel.Part
	senderKey string // empty when there is no authenticated sender
	// asking is set until the provider answers. A turn that ends meanwhile
	// sets ended, and leaves the message to the request that is asking.
	asking, ended, requeue bool
	// An acknowledgement still outstanding when the HTTP request returned.
	// Only consumption can retire this message; completion alone cannot.
	unconfirmed bool
	// DSH requires native identity evidence for every terminal input outcome.
	evidenceOnly, settled bool
	restored              bool
}

// The steering of one running turn, guarded by liveMu.
type turnSteering struct {
	evidenceOnly bool
	nativeTurn   string
	turn         string
	pending      []*steeringMessage
	order        []*steeringMessage // stable DSH submission order, including settlements
	taken        int
}

func (a *App) queuedMessages(chatID string) []chatmodel.QueuedMessage {
	a.queueMu.Lock()
	defer a.queueMu.Unlock()
	queue := a.queues[chatID]
	if len(queue) == 0 {
		return nil
	}
	messages := make([]chatmodel.QueuedMessage, 0, len(queue))
	for _, entry := range queue {
		message := chatmodel.QueuedMessage{ID: entry.id, ClientMessageID: entry.input.ClientMessageID, UserID: entry.input.userID, Message: entry.input.Message, CreatedAt: entry.createdAt, SendError: entry.sendError, KanbanThreadIDs: entry.input.KanbanThreadIDs}
		for _, file := range entry.input.files {
			message.Attachments = append(message.Attachments, file.Name)
		}
		if entry.hasVoice() {
			message.Voice = entry.input.voice.Saved.Clone()
		}
		messages = append(messages, message)
	}
	return messages
}

// queueChanged wakes idle chat streams; running ones poll the queue anyway.
func (a *App) queueChanged(chatID string) {
	if err := a.store.touchSession(chatID); err != nil {
		log.Printf("chat %s: queue revision: %v", chatID, err)
	}
}

// queueWhileRunning holds a message for the end of the running turn. It
// reports false when no turn is running, so the caller starts one instead.
// turnMu orders this against the release of that turn, which drains the queue.
func (a *App) queueWhileRunning(chat chatmodel.Session, input messageInput, options chatmodel.CodexOptions, front bool) (bool, error) {
	return a.queueWhileRunningContext(context.Background(), chat, input, options, front)
}

// 目录发现可以启动独立探测进程，但不会开启原生对话回合。
// 必须先完成发现再获取 turnMu，避免阻塞当前回合释放。
func (a *App) queueWhileRunningContext(ctx context.Context, chat chatmodel.Session, input messageInput, options chatmodel.CodexOptions, front bool) (bool, error) {
	if err := validateMessage(input.Message, len(input.files)); err != nil {
		return true, err
	}
	if chat.Backend != chatmodel.BackendDSH && !chat.Backend.IsACP() {
		if err := validateGoalInput(input); err != nil {
			return true, err
		}
	}
	if err := a.validateAgentInput(chat, input, options, ctx); err != nil {
		return true, err
	}
	command := runningMessageIsCommand(input.Message)
	if command && len(input.files) > 0 && chat.Backend != chatmodel.BackendDSH {
		return true, fmt.Errorf("Agent commands do not accept attachments")
	}
	available := false
	if command {
		_, err := a.queuedSlashCommand(ctx, chat, input.Message, len(input.files) > 0)
		available = err == nil
		if input.Delivery == "" {
			input.Delivery = "queue"
		}
	}
	a.turnMu.Lock()
	defer a.turnMu.Unlock()
	if a.closing {
		return true, fmt.Errorf("agent service is stopping")
	}
	if a.nativeCommandRunning(chat.ID) {
		return true, fmt.Errorf("a native session command is running")
	}
	a.queueMu.Lock()
	defer a.queueMu.Unlock()
	// 空闲时也不能让明确排队的消息越过积压项；无积压则保留直接发送。
	if a.activeTurns[chat.ID] == nil && (input.Delivery != "queue" || len(a.queues[chat.ID]) == 0) {
		return false, nil
	}
	if command && !available {
		return true, fmt.Errorf("Wait for the running response before using agent commands")
	}
	if len(a.queues[chat.ID]) >= maxQueuedMessages {
		return true, fmt.Errorf("this chat already has %d queued messages", maxQueuedMessages)
	}
	if a.queues == nil {
		a.queues = make(map[string][]*queuedMessage)
	}
	if err := saveVoiceReceipt(a.store.db, input, chat.ID, ""); err != nil {
		return true, err
	}
	input = inheritQueuedPermission(chat, input)
	entry := &queuedMessage{id: chatmodel.NewID(), input: input, options: options, createdAt: time.Now().UnixMilli()}
	if front {
		a.queues[chat.ID] = append([]*queuedMessage{entry}, a.queues[chat.ID]...)
	} else {
		a.queues[chat.ID] = append(a.queues[chat.ID], entry)
	}
	return true, nil
}

// queuedCommand 只读取命令文本和附件标记，不提前取走队列项，
// 避免目录发现期间当前回合结束后漏发这条消息。
func (a *App) queuedCommand(chatID, id string) (string, bool) {
	a.queueMu.Lock()
	defer a.queueMu.Unlock()
	for _, entry := range a.queues[chatID] {
		if entry.id == id {
			return entry.input.Message, len(entry.input.files) > 0
		}
	}
	return "", false
}

// takeQueued removes one message by ID, or the oldest deliverable entry.
func (a *App) takeQueued(chatID, id string) *queuedMessage {
	a.queueMu.Lock()
	defer a.queueMu.Unlock()
	return a.takeQueuedLocked(chatID, id)
}

func (a *App) takeQueuedForStart(chatID string) *queuedMessage {
	a.queueMu.Lock()
	defer a.queueMu.Unlock()
	entry := a.takeQueuedLocked(chatID, "")
	if entry != nil {
		if a.drainingQueues == nil {
			a.drainingQueues = map[string]int{}
		}
		a.drainingQueues[chatID]++
	}
	return entry
}

func (a *App) finishQueuedStart(chatID string) {
	a.queueMu.Lock()
	defer a.queueMu.Unlock()
	if a.drainingQueues[chatID] <= 1 {
		delete(a.drainingQueues, chatID)
	} else {
		a.drainingQueues[chatID]--
	}
}

func (a *App) takeQueuedLocked(chatID, id string) *queuedMessage {
	for i, entry := range a.queues[chatID] {
		if id == "" && entry.sendError == "" || id != "" && entry.id == id {
			a.removeQueuedLocked(chatID, i)
			return entry
		}
	}
	return nil
}

func (a *App) removeQueuedLocked(chatID string, index int) {
	queue := slices.Delete(a.queues[chatID], index, index+1)
	if len(queue) == 0 {
		delete(a.queues, chatID)
	} else {
		a.queues[chatID] = queue
	}
}

// editQueued either moves a text message into the client's composer or updates
// a voice transcript and its explicit selections in place, leaving the recording,
// files and order intact. A nil selection preserves the original IDs.
func (a *App) editQueued(ctx context.Context, chat chatmodel.Session, id string, transcript *string, itemIDs []string, voice bool, identity authIdentity) error {
	chatID := chat.ID
	if id == "" {
		return errQueueMissing
	}
	a.queueMu.Lock()
	defer a.queueMu.Unlock()
	for i, entry := range a.queues[chatID] {
		if entry.id != id {
			continue
		}
		if !voice {
			if entry.hasVoice() {
				return errQueueEditVoice
			}
			a.store.deleteVoiceReceipt(entry.input.voiceReceipt, chatID)
			a.removeQueuedLocked(chatID, i)
			return nil
		}
		if !entry.hasVoice() {
			return errQueueMissing
		}
		if transcript == nil || validateMessage(*transcript, 0) != nil {
			return errInvalidMessage
		}
		if err := validateVoicePrompt(*transcript); err != nil {
			return err
		}
		selected := entry.input.KanbanThreadIDs
		if itemIDs != nil {
			if !entry.input.kanbanReferences && len(itemIDs) != 0 {
				return unavailableKanbanReference(0)
			}
			selected = itemIDs
		}
		if entry.input.kanbanReferences {
			if err := a.store.validateKanbanReferences(ctx, chat.ProjectID, chatID, selected); err != nil {
				return err
			}
		}
		entry.input.Message = *transcript
		entry.input.KanbanThreadIDs = selected
		entry.sendError = ""
		if source := entry.input.agentIdentity; source != nil && agentMCPGrantKey(*source, chatID) != agentMCPGrantKey(identity, chatID) {
			entry.input.agentIdentity = nil
		}
		return nil
	}
	return errQueueMissing
}

// moveQueued changes only the selected entry's position. A concurrent enqueue
// is kept, and a message already taken by a turn cannot be put back by a drag.
func (a *App) moveQueued(chatID, id, before string) bool {
	a.queueMu.Lock()
	defer a.queueMu.Unlock()
	queue := a.queues[chatID]
	from := slices.IndexFunc(queue, func(entry *queuedMessage) bool { return entry.id == id })
	to := len(queue)
	if before != "" {
		to = slices.IndexFunc(queue, func(entry *queuedMessage) bool { return entry.id == before })
	}
	if from < 0 || to < 0 {
		return false
	}
	if from == to {
		return true
	}
	entry := queue[from]
	queue = slices.Delete(queue, from, from+1)
	if from < to {
		to--
	}
	a.queues[chatID] = slices.Insert(queue, to, entry)
	return true
}

// Read uploads before cancelling an entry, so a client can prepare the editor
// and check its attachment limits without risking the queued message.
type queuedDraftFile struct {
	Name      string `json:"name"`
	MediaType string `json:"media_type"`
	Data      []byte `json:"data"`
}

type queuedDraft struct {
	Message       string            `json:"message"`
	Files         []queuedDraftFile `json:"files"`
	KanbanThreads []kanban.Thread   `json:"kanban_items,omitempty"`
}

func (a *App) queuedDraft(chatID, id string) (queuedDraft, bool) {
	a.queueMu.Lock()
	defer a.queueMu.Unlock()
	for _, entry := range a.queues[chatID] {
		if entry.id != id {
			continue
		}
		draft := queuedDraft{Message: entry.input.Message, Files: make([]queuedDraftFile, 0, len(entry.input.files))}
		for _, id := range entry.input.KanbanThreadIDs {
			if item, ok := a.queuedKanbanThread(chatID, id); ok {
				draft.KanbanThreads = append(draft.KanbanThreads, item)
			}
		}
		for _, file := range entry.input.files {
			draft.Files = append(draft.Files, queuedDraftFile{Name: file.Name, MediaType: file.MediaType, Data: file.Data})
		}
		return draft, true
	}
	return queuedDraft{}, false
}

// Voice editing only needs transcript and reference metadata, not the uploads.
// Keep unavailable selections visible so they can be removed explicitly.
type queuedVoiceReference struct {
	ID          string `json:"id"`
	Number      int    `json:"number,omitempty"`
	Title       string `json:"title,omitempty"`
	Unavailable bool   `json:"unavailable,omitempty"`
}

type queuedVoiceDraft struct {
	Message   string                 `json:"message"`
	Items     []queuedVoiceReference `json:"items"`
	CanSelect bool                   `json:"can_select"`
}

func (a *App) voiceQueueDraft(chatID, id string) (queuedVoiceDraft, bool) {
	a.queueMu.Lock()
	defer a.queueMu.Unlock()
	for _, entry := range a.queues[chatID] {
		if entry.id != id || !entry.hasVoice() {
			continue
		}
		draft := queuedVoiceDraft{Message: entry.input.Message, CanSelect: entry.input.kanbanReferences,
			Items: make([]queuedVoiceReference, 0, len(entry.input.KanbanThreadIDs))}
		seen := make(map[string]bool)
		for _, id := range entry.input.KanbanThreadIDs {
			if seen[id] {
				continue
			}
			seen[id] = true
			item, ok := a.queuedKanbanThread(chatID, id)
			draft.Items = append(draft.Items, queuedVoiceReference{
				ID: id, Number: item.Number, Title: item.Title, Unavailable: !ok || item.Deleted,
			})
		}
		return draft, true
	}
	return queuedVoiceDraft{}, false
}

func (a *App) queuedKanbanThread(chatID, id string) (kanban.Thread, bool) {
	var body string
	var item kanban.Thread
	if err := a.store.db.QueryRow(`SELECT body FROM kanban_objects WHERE kind='item' AND id=? AND project_id=(SELECT project_id FROM sessions WHERE id=?)`, id, chatID).Scan(&body); err != nil {
		return kanban.Thread{}, false
	}
	if json.Unmarshal([]byte(body), &item) != nil {
		return kanban.Thread{}, false
	}
	return item, true
}

// restoreQueued puts messages back at the head of the queue, in their order.
func (a *App) restoreQueued(chatID string, entries ...*queuedMessage) {
	if len(entries) == 0 {
		return
	}
	a.queueMu.Lock()
	if a.queues == nil {
		a.queues = make(map[string][]*queuedMessage)
	}
	a.queues[chatID] = append(append([]*queuedMessage(nil), entries...), a.queues[chatID]...)
	a.queueMu.Unlock()
}

// 客户端随消息发送当前权限快照；与当前模式相同的值表示继承，
// 只有不同的选择才覆盖后续原生控制更新的权限，不需要新增请求字段。
func inheritQueuedPermission(chat chatmodel.Session, input messageInput) messageInput {
	if input.PermissionMode == chat.PermissionMode {
		input.PermissionMode = ""
	}
	return input
}

func queuedMessageNeedsEdit(err error) bool {
	var inputErr agentInputError
	return isKanbanReferenceError(err) || errors.Is(err, errQueuedCommandUnavailable) || errors.Is(err, errQueuedCommandAdmission) || errors.As(err, &inputErr)
}

// startQueued sends the oldest deliverable entry. Keep invalid references in
// the queue for editing, but do not retry them on every completed turn.
func (a *App) startQueued(chatID string) error {
	for {
		entry := a.takeQueuedForStart(chatID)
		if entry == nil {
			return nil
		}
		needsEdit := false
		err := func() error {
			// 在取得 turn control 或重新入队之前，取出的输入仍是执行责任。
			defer a.finishQueuedStart(chatID)
			chat, ok := a.store.Get(chatID)
			if !ok {
				return nil
			}
			err := a.startMessageWithQueue(chat, entry.input, entry.options, entry)
			if err == nil {
				return nil
			}
			needsEdit = queuedMessageNeedsEdit(err)
			if needsEdit {
				entry.sendError = err.Error()
			}
			a.restoreQueued(chatID, entry)
			a.queueChanged(chatID)
			return err
		}()
		if err == nil || !needsEdit {
			return err
		}
	}
}

// steerTurn hands a message to the running turn through the provider's own
// steering input. The provider accepting it is not yet the model seeing it:
// the message waits after the turn's output until the provider says which.
func (a *App) steerTurn(ctx context.Context, chat chatmodel.Session, entry *queuedMessage, sender *authIdentity) error {
	// Skill 也必须在下一原生回合解析命令并检查权限，
	// 任何斜杠命令都不能经由运行中回合的文本转向通道发送。
	if runningMessageIsCommand(entry.input.Message) {
		return agent.ErrNoActiveTurn
	}
	if entry.hasVoice() || entry.input.voiceReceipt != nil {
		// A request can still be settling or unbinding an accepted steer after
		// its turn exits. Keep shutdown from reclaiming the recording or receipt.
		a.turnMu.Lock()
		if a.closing {
			a.turnMu.Unlock()
			return agent.ErrNoActiveTurn
		}
		a.turns.Add(1)
		a.turnMu.Unlock()
		defer a.turns.Done()
	}
	if takeover, err := a.takeOverWorkMandateInput(ctx, chat.ID, entry.input); err != nil {
		return err
	} else if takeover {
		return agent.ErrNoActiveTurn
	}
	steerer, ok := a.runner.(interface {
		Steer(context.Context, agent.SteerRequest) error
	})
	if !ok {
		return agent.ErrNoActiveTurn
	}
	// A goal command is a native control, not a message a model can take mid-turn.
	if command, err := chatmodel.ParseGoalCommand(entry.input.Message); err != nil || command != nil {
		return agent.ErrNoActiveTurn
	}
	files, err := a.materializeAttachments(chat.ID, entry.input.files)
	if err != nil {
		return err
	}
	nativePrompt := entry.input.Message
	if entry.input.dshWiki != nil {
		request, err := a.dshWikiQuestionRequest(ctx, chat, entry.input.dshWiki)
		if err != nil {
			return agentInputError{err: err}
		}
		nativePrompt = request.Prompt
	}
	steer := &steeringMessage{id: agent.NewSteerID(), entry: entry, asking: true, parts: steeringParts(entry.input, files, time.Now().UnixMilli()), evidenceOnly: chat.Backend == chatmodel.BackendDSH}
	if sender != nil {
		steer.senderKey = agentMCPGrantKey(*sender, chat.ID)
	}
	a.liveMu.Lock()
	current, live := a.live[chat.ID]
	if !live || current.Status != chatmodel.StatusRunning {
		a.liveMu.Unlock()
		return agent.ErrNoActiveTurn
	}
	state := a.steering[chat.ID]
	if state == nil || state.turn != current.ID {
		state = &turnSteering{turn: current.ID, nativeTurn: current.NativeTurnID, evidenceOnly: steer.evidenceOnly}
		if a.steering == nil {
			a.steering = make(map[string]*turnSteering)
		}
		a.steering[chat.ID] = state
	}
	for i := range steer.parts {
		steer.parts[i].InputID = steer.id
		if steer.parts[i].UserID == "" {
			steer.parts[i].UserID = current.UserID
		}
	}
	user := entry.input.userID
	if user == "" {
		user = current.UserID
	}
	referencePrompt, err := a.store.recordSteeringInput(ctx, chat, current.ID, steer.id, user, steer.parts, entry.input)
	if err != nil {
		a.liveMu.Unlock()
		return err
	}
	if entry.hasVoice() {
		if err := a.store.bindVoiceSteer(chat.ID, current.ID, steer.id, entry.input.voice.Saved.ID, steer.parts); err != nil {
			a.discardSteeringActor(chat.ID, steer.id)
			a.liveMu.Unlock()
			return err
		}
	}
	if err := saveVoiceReceipt(a.store.db, entry.input, chat.ID, ""); err != nil {
		a.discardSteeringActor(chat.ID, steer.id)
		a.liveMu.Unlock()
		return err
	}
	if steer.evidenceOnly {
		if err := a.store.saveDSHSteeringReceipt(chat.ID, user, steer.id, entry.input); err != nil {
			a.discardSteeringActor(chat.ID, steer.id)
			a.liveMu.Unlock()
			return err
		}
		state.order = append(state.order, steer)
	}
	// Registered first: the turn may report the message taken before the
	// provider's answer to this request is read.
	state.pending = append(state.pending, steer)
	a.suspendAgentMCPForSteer(chat.ID, current.ID, steer.id, entry.input.agentIdentity, sender)
	a.liveMu.Unlock()
	request := agent.SteerRequest{ID: steer.id, ChatID: chat.ID, TurnID: current.ID, Prompt: referencePrompt + nativePrompt, Attachments: files, Files: files}
	if entry.input.dshWiki != nil {
		// 展示和 actor 使用原问题；原生输入只使用宿主构造的 JSON snapshot。
		request.Prompt = nativePrompt
		request.DSHWikiSnapshot = true
		var identity *authIdentity
		if source := entry.input.agentIdentity; source != nil {
			copy := *source
			identity = &copy
		}
		if sender != nil {
			copy := *sender
			identity = &copy
		}
		request.BeforeSend = func(ctx context.Context) error {
			if err := a.validateDSHWikiActive(ctx, chat, entry.input.dshWiki, current.ID, identity); err != nil {
				return err
			}
			latest, ok := a.store.getSession(chat.ID)
			if !ok {
				return errors.New("Wiki conversation is unavailable")
			}
			return a.validateDSHWikiSteerConfig(ctx, latest, entry.input)
		}
	}
	err = steerer.Steer(ctx, request)
	a.liveMu.Lock()
	if !errors.Is(err, agent.ErrSteerPending) {
		a.settleAgentMCPForSteer(chat.ID, current.ID, steer.id, err == nil)
	}
	steer.asking = false
	requeued := false
	if errors.Is(err, agent.ErrSteerPending) {
		steer.unconfirmed = true
		err = nil
		if steer.ended && !steer.requeue && !steer.evidenceOnly {
			// The turn ended before acknowledgement. Its request can now
			// queue or start the message through the ordinary idle path.
			err = agent.ErrNoActiveTurn
		}
	}
	switch {
	case steer.settled:
		// The native echo/removal beat the acknowledgement. Its settlement owns
		// the actor, voice receipt and queue position; never settle twice.
	case err != nil:
		state.pending = slices.DeleteFunc(state.pending, func(pending *steeringMessage) bool { return pending == steer })
		if steer.evidenceOnly {
			a.store.releaseDSHSteeringReceipt(chat.ID, steer)
		}
		a.discardSteeringActor(chat.ID, steer.id)
	case steer.ended && steer.requeue:
		// The turn stopped or failed with the message still unseen.
		a.restoreQueued(chat.ID, entry)
		a.discardSteeringActor(chat.ID, steer.id)
		requeued = true
	case steer.ended && !steer.evidenceOnly:
		if persistErr := a.store.settleInputActor(chat.ID, steer.id, "", true, 0); persistErr != nil {
			log.Printf("chat %s: settle steering actor: %v", chat.ID, persistErr)
		}
		a.settleSteeringReceipt(chat.ID, current.ID, steer)
	}
	a.liveMu.Unlock()
	if requeued {
		a.queueChanged(chat.ID)
	}
	return err
}

// steeringParts is a steering message as its turn shows it.
func steeringParts(input messageInput, files []chatmodel.AgentAttachment, at int64) []chatmodel.Part {
	var parts []chatmodel.Part
	if strings.TrimSpace(input.Message) != "" {
		part := chatmodel.Part{Role: "user", Kind: "text", Text: input.Message, Timestamp: at}
		if input.voice != nil && input.voice.Saved != nil {
			part.Voice = input.voice.Saved.Clone()
		}
		parts = append(parts, part)
	}
	for _, file := range files {
		parts = append(parts, chatmodel.Part{Role: "user", Kind: "context", Name: file.Name, Text: file.Name, FilePath: file.Path, Timestamp: at})
	}
	for i := range parts {
		parts[i].ClientMessageID = input.ClientMessageID
		parts[i].UserID = input.userID
	}
	return parts
}

// appendSteering adds a steering message to a turn's parts. Clients show
// adjacent user parts as one message unless their times differ, so the input
// before it is given the time its turn started, and the message a later one.
func appendSteering(parts, message []chatmodel.Part, started int64) []chatmodel.Part {
	last := int64(0)
	for i := len(parts) - 1; i >= 0 && parts[i].Role == "user"; i-- {
		if parts[i].Timestamp == 0 && parts[i].ID == "" {
			parts[i].Timestamp = started
		}
		last = max(last, parts[i].Timestamp)
	}
	at := last + 1
	if len(message) > 0 {
		at = max(at, message[0].Timestamp)
	}
	for _, part := range message {
		part.Timestamp = at
		parts = append(parts, part)
	}
	return parts
}

// withSteeringLocked shows the messages the model has yet to take in after
// the parts of their turn. They are marked pending: a later state of the turn
// may hold one elsewhere, or not at all once it has gone back to the queue,
// and a client must not keep the place it was first shown in. The caller
// holds liveMu.
func (a *App) withSteeringLocked(chatID string, turn chatmodel.Turn) chatmodel.Turn {
	state := a.steering[chatID]
	if state == nil || state.turn != turn.ID || len(state.pending) == 0 {
		return turn
	}
	turn.Parts = ownedParts(turn.Parts)
	settled := len(turn.Parts)
	for _, steer := range state.pending {
		turn.Parts = appendSteering(turn.Parts, steer.parts, turn.StartedAt)
	}
	for i := settled; i < len(turn.Parts); i++ {
		turn.Parts[i].Pending = true
	}
	turn.PartEnd = turn.PartStart + len(turn.Parts)
	return turn
}

// settleSteeringLocked acts on the provider's word about one message: the
// model is about to see it, so it joins the turn where the turn now stands,
// or no turn will take it, so it returns to the head of the queue. It
// reports whether the queue changed. The caller holds liveMu.
func (a *App) settleSteeringLocked(chatID string, turn *chatmodel.Turn, id, nativeID string, taken bool, nativeTurns ...string) (bool, error) {
	state := a.steering[chatID]
	if state == nil || state.turn != turn.ID {
		return false, nil
	}
	at := slices.IndexFunc(state.pending, func(pending *steeringMessage) bool { return pending.id == id })
	if at < 0 {
		return false, nil
	}
	steer := state.pending[at]
	a.settleAgentMCPForSteer(chatID, turn.ID, id, taken)
	occ := inputOccurrence(steer.parts, turn.Parts)
	if err := a.store.settleInputActor(chatID, id, nativeID, taken, occ); err != nil {
		return false, err
	}
	if taken {
		a.store.settleVoiceInput(chatID, id, nativeID, occ)
		a.settleSteeringReceipt(chatID, turn.ID, steer)
	} else {
		a.store.unbindVoiceSteer(chatID, id)
		if steer.evidenceOnly {
			a.store.releaseDSHSteeringReceipt(chatID, steer)
		}
	}
	steer.settled = true
	if taken {
		state.taken++
	}
	state.pending = slices.Delete(state.pending, at, at+1)
	if taken {
		if state.evidenceOnly && len(nativeTurns) > 0 && nativeTurns[0] != "" {
			for i := range steer.parts {
				steer.parts[i].NativeInputID, steer.parts[i].NativeTurnID = nativeID, nativeTurns[0]
			}
			if !slices.Contains(turn.NativeTurnIDs, nativeTurns[0]) {
				turn.NativeTurnIDs = append(slices.Clone(turn.NativeTurnIDs), nativeTurns[0])
			}
		}
		turn.Parts = appendSteering(turn.Parts, steer.parts, turn.StartedAt)
		return false, nil
	}
	if steer.evidenceOnly {
		// 只有原生明确证明未消费后，私有 Wiki 补充才可成为下一回合输入。
		// accepted/unknown 仍留在原账本，不能借清理或回合结束重发。
		if steer.entry.input.dshWiki != nil && steer.entry.input.Delivery == "steer" {
			steer.entry.input.Delivery = "queue"
		}
		a.restoreDSHSteeringLocked(chatID, state, steer)
	} else {
		a.restoreQueued(chatID, steer.entry)
	}
	return true, nil
}

// Stop can make the live callback reject events that were proven during native
// cleanup. Settle the same stable IDs before ending Workspace steering.
func (a *App) settleDSHRunSteeringLocked(chatID string, turn chatmodel.Turn, result agent.AgentResult) (bool, error) {
	current := turn
	if live, ok := a.live[chatID]; ok && live.ID == turn.ID {
		current = live
	}
	if result.TurnID != "" {
		current.NativeTurnID = result.TurnID
	}
	state := a.steering[chatID]
	if state != nil && state.turn == turn.ID {
		state.nativeTurn = current.NativeTurnID
	}
	requeued := false
	for _, event := range result.SteeringEvents {
		if event.Type != "steered" && event.Type != "unsteered" {
			continue
		}
		nativeID, nativeTurn := "", ""
		if event.Part != nil {
			nativeID, nativeTurn = event.Part.InputID, event.Part.NativeTurnID
		}
		changed, err := a.settleSteeringLocked(chatID, &current, event.SteerID, nativeID, event.Type == "steered", nativeTurn)
		if err != nil {
			return requeued, err
		}
		requeued = requeued || changed
	}
	if live, ok := a.live[chatID]; ok && live.ID == turn.ID {
		a.live[chatID] = current
	}
	return requeued, nil
}

func (a *App) settleSteeringReceipt(chatID, turnID string, steer *steeringMessage) {
	if steer.evidenceOnly && steer.entry.input.ClientMessageID != "" && (steer.entry.input.voiceReceipt == nil || steer.entry.input.voiceReceipt.clientID == steer.entry.input.ClientMessageID) {
		return // Durable input-scoped DSH receipt was reserved at admission.
	}
	if err := a.store.settleSilentVoiceReceipt(steer.entry.input, chatID, turnID); err != nil {
		log.Printf("chat %s: settle voice receipt: %v", chatID, err)
	}
}

func (a *App) discardSteeringActor(chatID, inputID string) {
	a.store.unbindVoiceSteer(chatID, inputID)
	if err := a.store.settleInputActor(chatID, inputID, "", false, 0); err != nil {
		log.Printf("chat %s: discard steering actor: %v", chatID, err)
	}
}

// steeredLocked counts the messages the model took in during a turn.
func (a *App) steeredLocked(chatID, turnID string) int {
	if state := a.steering[chatID]; state != nil && state.turn == turnID {
		return state.taken
	}
	return 0
}

// endSteeringLocked closes the steering of a turn that has ended. A completed
// turn took every message its provider acknowledged. An unconfirmed message,
// or an unseen one on a stopped/failed turn, returns to the queue. It reports
// whether the queue changed. The caller holds liveMu.
func (a *App) endSteeringLocked(chatID, turnID string, requeue bool) bool {
	state := a.steering[chatID]
	if state == nil || state.turn != turnID {
		return false
	}
	if state.evidenceOnly && len(state.pending) > 0 {
		// An ended Run cannot prove an accepted or unknown native input was
		// consumed. Keep its actor/voice and pending presentation; the adapter
		// gates writes when cleanup cannot establish an explicit outcome.
		for _, steer := range state.pending {
			steer.ended, steer.requeue = true, false
		}
		return false
	}
	delete(a.steering, chatID)
	var unseen []*queuedMessage
	for _, steer := range state.pending {
		if steer.asking {
			steer.ended, steer.requeue = true, requeue
		} else if requeue || steer.unconfirmed {
			unseen = append(unseen, steer.entry)
			a.discardSteeringActor(chatID, steer.id)
		} else {
			if err := a.store.settleInputActor(chatID, steer.id, "", true, 0); err != nil {
				log.Printf("chat %s: settle steering actor: %v", chatID, err)
			}
			a.settleSteeringReceipt(chatID, turnID, steer)
		}
	}
	state.pending = nil
	a.restoreQueued(chatID, unseen...)
	return len(unseen) > 0
}

func (a *App) turnRunning(chatID string) bool {
	a.turnMu.Lock()
	defer a.turnMu.Unlock()
	return a.activeTurns[chatID] != nil
}

// 格式错误的保留 Library token 也属于命令，不能因为
// ParseSlashCommand 将路径状 token 视为普通输入而降级为文本。
func runningMessageIsCommand(prompt string) bool {
	return chatmodel.ParseSlashCommand(prompt) != nil || strings.HasPrefix(strings.TrimSpace(prompt), "/library:")
}

var (
	errQueuedCommandUnavailable = errors.New("Queued agent command is unavailable")
	errQueuedCommandAdmission   = errors.New("Queued agent command cannot be sent")
)

func queuedCommandAdmissionError(err error) error {
	return fmt.Errorf("%w: %w", errQueuedCommandAdmission, err)
}

// 只有当前服务端与提供方目录能够确认真实命令是否可排队。
// 保留原 token（包括别名），在空闲边界按最新资源重新解析；
// 客户端会话操作和 MCP 配置入口不属于原生执行命令。
func (a *App) queuedSlashCommand(ctx context.Context, chat chatmodel.Session, prompt string, hasAttachments ...bool) (chatmodel.SlashCommand, error) {
	unavailable := func() (chatmodel.SlashCommand, error) {
		return chatmodel.SlashCommand{}, errQueuedCommandUnavailable
	}
	slash := chatmodel.ParseSlashCommand(prompt)
	if slash == nil || !a.enabled(chat.Backend) {
		return unavailable()
	}
	if chat.Backend == chatmodel.BackendDSH {
		input := messageInput{Message: prompt}
		if len(hasAttachments) > 0 && hasAttachments[0] {
			input.files = []uploadedAttachment{{}}
		}
		if err := a.validateDSHInput(chat, input, chatmodel.CodexOptions{}, ctx); err != nil {
			return unavailable()
		}
		if strings.EqualFold(slash.Name, "wiki") {
			return chatmodel.SlashCommand{Name: "wiki", Kind: "prompt", Builtin: true}, nil
		}
		// DSH 控制不能经排队消息进入 CLI；已验证 Skill、/goal 或 /plan 长工作仍走正常原生回合。
		return chatmodel.SlashCommand{Name: slash.Name, Kind: "skill", Scope: "native"}, nil
	}
	if chat.Backend.IsACP() {
		input := messageInput{Message: prompt}
		if len(hasAttachments) > 0 && hasAttachments[0] {
			input.files = []uploadedAttachment{{}}
		}
		if err := a.validateACPInput(chat, input, chatmodel.CodexOptions{}); err != nil {
			return unavailable()
		}
		if id, err := chatmodel.ParseLibrarySkillCommand(prompt); err == nil && id != "" {
			return chatmodel.SlashCommand{Name: slash.Name, Kind: "skill", Scope: "library"}, nil
		}
		if strings.EqualFold(slash.Name, "wiki") {
			return chatmodel.SlashCommand{Name: "wiki", Kind: "prompt", Builtin: true}, nil
		}
		if native, ok := a.acpNativeCommand(chat, slash.Name); ok {
			return native, nil
		}
		return unavailable()
	}
	catalog, err := a.permissionCatalog(ctx, chat)
	if err != nil {
		return unavailable()
	}
	command, found := chatmodel.FindSlashCommand(catalog.Commands, slash.Name)
	// Wiki 是服务端固定的内置 prompt，不要求提供方安装同名 Skill。
	if strings.EqualFold(slash.Name, "wiki") {
		if _, err := builtinskills.Expand(prompt); err != nil {
			return unavailable()
		}
		command, found = chatmodel.SlashCommand{Name: "wiki", Kind: "prompt", Builtin: true}, true
	}
	if !found || command.Kind != "skill" && command.Kind != "prompt" && command.Kind != "control" {
		return unavailable()
	}
	// 显式 Library token 必须对应已启用、可由用户调用的真实资源；
	// 入队前还需验证项目绑定与运行时限制。
	if _, err = a.store.ChatLibrary(chat.ProjectID, chat.ID, prompt); err != nil {
		return unavailable()
	}
	return command, nil
}

// deliverWhileRunning queues or steers a message sent to a busy chat. It
// reports false when the chat is idle and the message should start a turn.
func (a *App) deliverWhileRunning(ctx context.Context, chat chatmodel.Session, input messageInput, options chatmodel.CodexOptions) (bool, error) {
	if err := validateMessage(input.Message, len(input.files)); err != nil {
		return true, err
	}
	if err := a.validateAgentInput(chat, input, options, ctx); err != nil {
		return true, err
	}
	takeover, err := a.takeOverWorkMandateInput(ctx, chat.ID, input)
	if err != nil {
		return true, err
	}
	command := runningMessageIsCommand(input.Message)
	// 原生命令不能在运行中转向；与提供方当前无法接收转向的普通消息一样，
	// 安全回退到队列首部，等待下一回合。
	front := command && input.Delivery == "steer"
	if !takeover && !command && input.Delivery == "steer" && a.turnRunning(chat.ID) {
		err := a.steerTurn(ctx, chat, &queuedMessage{id: chatmodel.NewID(), input: inheritQueuedPermission(chat, input), options: options, createdAt: time.Now().UnixMilli()}, input.agentIdentity)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, agent.ErrNoActiveTurn) {
			return true, err
		}
		if input.dshWiki != nil {
			return true, agentInputError{err: errors.New("Wiki response is no longer running; submit a new question")}
		}
		// Not steerable right now: next in line once the turn ends.
		front = true
	}
	queued, err := a.queueWhileRunningContext(ctx, chat, input, options, front)
	if queued && err == nil {
		a.queueChanged(chat.ID)
	}
	return queued, err
}

// queueResponse edits, moves, steers or removes one queued message.
func (a *App) queueResponse(w http.ResponseWriter, r *http.Request, chat chatmodel.Session, identity authIdentity) {
	var input struct {
		ID              string   `json:"id"`
		Action          string   `json:"action"`
		BeforeID        string   `json:"before_id"`
		Message         *string  `json:"message"`
		KanbanThreadIDs []string `json:"kanban_item_ids"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	// Only the internal queue drain can select the oldest entry by empty ID.
	switch input.Action {
	case "draft", "voice_draft", "edit", "edit_voice", "move", "delete", "steer":
		if input.ID == "" {
			apiError(w, 409, errQueueMissing.Error())
			return
		}
	default:
		apiError(w, 400, "Invalid queue action")
		return
	}
	respond := func() {
		latest, _ := a.store.Get(chat.ID)
		a.store.setChatCapabilities(&latest, identity.User.ID)
		apiJSON(w, 200, transportWindow(r, a.snapshotForViewer(latest, identity.User.ID)))
	}
	switch input.Action {
	case "draft":
		draft, ok := a.queuedDraft(chat.ID, input.ID)
		if !ok {
			apiError(w, 409, errQueueMissing.Error())
			return
		}
		apiJSON(w, 200, draft)
	case "voice_draft":
		draft, ok := a.voiceQueueDraft(chat.ID, input.ID)
		if !ok {
			apiError(w, 409, errQueueMissing.Error())
			return
		}
		apiJSON(w, 200, draft)
	case "edit", "edit_voice":
		if err := a.editQueued(r.Context(), chat, input.ID, input.Message, input.KanbanThreadIDs, input.Action == "edit_voice", identity); err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, errQueueMissing) || errors.Is(err, errQueueEditVoice) {
				status = http.StatusConflict
			}
			apiError(w, status, err.Error())
			return
		}
		a.queueChanged(chat.ID)
		respond()
	case "move":
		if !a.moveQueued(chat.ID, input.ID, input.BeforeID) {
			apiError(w, 409, errQueueMissing.Error())
			return
		}
		a.queueChanged(chat.ID)
		respond()
	case "delete":
		if entry := a.takeQueued(chat.ID, input.ID); entry != nil {
			a.store.deleteVoiceReceipt(entry.input.voiceReceipt, chat.ID)
			if entry.hasVoice() {
				a.store.deleteVoiceRecord(chat.ID, entry.input.voice.Saved.ID)
			}
			a.queueChanged(chat.ID)
		}
		respond()
	case "steer":
		if host := a.store.dshRunner(); host != nil && chat.Backend == chatmodel.BackendDSH {
			if state := host.DSHSnapshot(chat.ID); state != nil && state.Status == "recovering" {
				apiJSON(w, http.StatusConflict, map[string]string{"code": "dsh_recovering", "error": agent.ErrDSHRecovering.Error()})
				return
			}
		}
		prompt, hasFiles := a.queuedCommand(chat.ID, input.ID)
		command := runningMessageIsCommand(prompt)
		if command {
			if _, err := a.queuedSlashCommand(r.Context(), chat, prompt, hasFiles); err != nil {
				if errors.Is(err, agent.ErrDSHRecovering) {
					apiJSON(w, http.StatusConflict, map[string]string{"code": "dsh_recovering", "error": err.Error()})
				} else {
					apiError(w, 409, err.Error())
				}
				return
			}
			if a.turnRunning(chat.ID) {
				// 保留队列位置和发送者；若在目录发现前取走消息，
				// 当前回合结束后的自动发送可能漏掉这条命令。
				respond()
				return
			}
		}
		entry := a.takeQueued(chat.ID, input.ID)
		if entry == nil {
			apiError(w, 409, errQueueMissing.Error())
			return
		}
		var err error
		if a.turnRunning(chat.ID) {
			err = a.steerTurn(r.Context(), chat, entry, &identity)
		} else {
			input := entry.input
			if input.agentIdentity != nil && agentMCPGrantKey(*input.agentIdentity, chat.ID) != agentMCPGrantKey(identity, chat.ID) {
				input.agentIdentity = nil
			}
			if command && input.Delivery == "" {
				input.Delivery = "queue"
			}
			err = a.startMessageWithQueue(chat, input, entry.options, entry)
		}
		if err != nil {
			if queuedMessageNeedsEdit(err) {
				entry.sendError = err.Error()
			}
			a.restoreQueued(chat.ID, entry)
			a.queueChanged(chat.ID)
			if errors.Is(err, agent.ErrDSHRecovering) {
				apiJSON(w, http.StatusConflict, map[string]string{"code": "dsh_recovering", "error": err.Error()})
			} else if errors.Is(err, agent.ErrNoActiveTurn) {
				if command && entry.input.Message == prompt {
					respond()
					return
				}
				apiError(w, 409, "The running turn cannot take this message yet")
			} else {
				apiError(w, 409, err.Error())
			}
			return
		}
		a.queueChanged(chat.ID)
		respond()
	}
}
