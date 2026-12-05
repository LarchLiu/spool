package workspace

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

func (s *Store) remoteAgentHistory(chat chatmodel.Session) ([]remoteAgentCall, error) {
	var calls []remoteAgentCall
	// Read the complete cached rollout, independent of the currently loaded
	// history page. The native UI history can also omit lazy tool bodies.
	err := s.readNativeTranscript(context.Background(), chat, true, func(file *nativeHistory) error {
		transcripts, err := s.historyCache.transcripts(file)
		if err != nil {
			return err
		}
		chat.Transcript = chatmodel.Transcript{}
		for _, transcript := range transcripts {
			chat.Transcript.Parts = append(chat.Transcript.Parts, transcript.Parts...)
		}
		calls = remoteCallsFromHistory(chat)
		if snapshots := sharedFederationSnapshots(chat, file); len(snapshots) > 0 {
			// Keep the most recently observed tasks from either format. On
			// equal timestamps, prefer host-generated snapshots over legacy data.
			snapshots = append(snapshots, calls...)
			slices.SortStableFunc(snapshots, func(a, b remoteAgentCall) int { return cmp.Compare(b.Task.UpdatedAt, a.Task.UpdatedAt) })
			calls = mergeFederationSnapshots(snapshots, nil)
		}
		for i := range calls {
			calls[i].HistoryOnly, calls[i].OriginChat = true, chat.ID
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return calls, nil
}

const federationHistoryDir = ".spool-federation"

// Use the native transcript's initial bytes to distinguish recycled paths and
// native IDs. The same prefix survives normal append and Codex compression.
func federationHistoryAnchor(ctx context.Context, file *agent.SessionTranscript) (string, error) {
	const prefix = 512
	return file.BoundaryAnchor(ctx, prefix)
}

func sharedFederationSnapshots(chat chatmodel.Session, file *nativeHistory) []remoteAgentCall {
	directory, name, err := federationHistoryLocation(chat, file.path, false)
	if err != nil {
		return nil
	}
	defer directory.Close()
	source, err := agent.OpenSessionTranscript(chat.Backend, file.path)
	if err != nil {
		return nil
	}
	defer source.Close()
	if !sameHistoryFile(source.Info(), file.info) {
		return nil
	}
	anchor, err := federationHistoryAnchor(context.Background(), source)
	if err != nil {
		return nil
	}
	calls, _ := readFederationSnapshots(directory, name+"-"+anchor+".json")
	return calls
}

// The native OS profile is the trust boundary. A sidecar is associated only
// with a validated standard provider transcript, not a native ID by itself.
func federationHistoryLocation(chat chatmodel.Session, path string, create bool) (*os.Root, string, error) {
	if runtime.GOOS == "windows" || !agent.IsStandardSessionTranscript(chat.Backend, chat.NativeSessionID, path) {
		return nil, "", os.ErrNotExist
	}
	base, err := agent.SessionTranscriptRoot(chat.Backend)
	if err != nil {
		return nil, "", err
	}
	base, err = filepath.EvalSymlinks(base)
	if err != nil {
		return nil, "", err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return nil, "", err
	}
	rel, err := filepath.Rel(base, parent)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return nil, "", os.ErrNotExist
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	folder, err := root.OpenRoot(rel)
	if err != nil {
		return nil, "", err
	}
	defer folder.Close()
	directory, err := openMeetingAudioDir(folder, federationHistoryDir, create) // private, same-UID, no links
	if err == nil && create {
		if err = syncMeetingAudioDir(folder); err != nil {
			directory.Close()
			return nil, "", err
		}
	}
	name := tokenHash(filepath.Base(agent.LogicalSessionTranscriptPath(chat.Backend, path)))
	return directory, name, err
}

func readFederationSnapshots(directory *os.Root, name string) ([]remoteAgentCall, error) {
	file, err := openMeetingAudioFile(directory, name) // no links or blocking special files
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > federationCodeModeMaxResult {
		return nil, errors.New("Invalid federation history file")
	}
	data, err := io.ReadAll(io.LimitReader(file, federationCodeModeMaxResult+1))
	if err != nil || len(data) > federationCodeModeMaxResult {
		return nil, errors.New("Invalid federation history content")
	}
	var calls []remoteAgentCall
	reader := json.NewDecoder(strings.NewReader(string(data)))
	reader.DisallowUnknownFields()
	if !json.Valid(data) || reader.Decode(&calls) != nil || len(calls) > 20 {
		return nil, errors.New("Invalid federation history content")
	}
	for _, call := range calls {
		if call.Message != "" || call.Task.Progress != "" || call.Task.Approval != nil || call.Task.Status != "completed" && call.Task.Text != "" {
			return nil, errors.New("Invalid federation history content")
		}
	}
	return calls, nil
}

func mergeFederationSnapshots(newer, older []remoteAgentCall) []remoteAgentCall {
	items := make([]remoteAgentCall, 0, min(20, len(newer)+len(older)))
	known := map[[2]string]bool{}
	for _, group := range [][]remoteAgentCall{newer, older} {
		for _, call := range group {
			key := [2]string{call.Server, call.Task.ID}
			if len(items) >= 20 {
				return items
			}
			if !known[key] {
				known[key] = true
				items = append(items, call)
			}
		}
	}
	return items
}

// Record only data from an authenticated federation response, after its local
// receipt is recorded. Code Mode's JS, including its return value, is not input.
// Failure to write optional display history does not roll back a remote task.
func (a *App) saveFederationCodeModeSnapshot(ctx context.Context, chat, turn, peer string, task remoteAgentTask) {
	if runtime.GOOS == "windows" || !chatmodel.ValidID(task.Project) || !task.Backend.Valid() {
		return
	}
	switch task.Status {
	case "running", "awaiting_approval", "completed", "failed", "stopped", "interrupted":
	default:
		return
	}
	parent, ok := a.store.getSession(chat)
	if !ok || !chatmodel.ValidID(parent.NativeSessionID) {
		return
	}
	var native string
	if err := a.store.db.QueryRowContext(ctx, `SELECT native_session_id FROM turn_actors WHERE session_id=? AND turn_id=?`, chat, turn).Scan(&native); err != nil || native != parent.NativeSessionID {
		return
	}
	file, err := a.store.openNativeTranscript(ctx, parent, false)
	if err != nil {
		return
	}
	defer file.Close()
	want, err := a.store.sessionDirectory(parent)
	if err != nil {
		return
	}
	if cwd, err := file.Inspect(ctx, native); err != nil || cwd == "" || canonicalDirectory(cwd) != canonicalDirectory(want) {
		return
	}
	anchor, err := federationHistoryAnchor(ctx, file)
	if err != nil {
		return
	}
	directory, name, err := federationHistoryLocation(parent, file.Path(), true)
	if err != nil {
		return
	}
	defer directory.Close()
	name += "-" + anchor + ".json"
	guard, err := directory.OpenFile(".writer.lock", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if errors.Is(err, os.ErrExist) {
		guard, err = openMeetingAudioFile(directory, ".writer.lock")
	}
	if err != nil {
		return
	}
	defer guard.Close()
	if info, err := guard.Stat(); err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return
	}
	if err := lockMeetingAudio(guard); err != nil {
		return // never wait for another instance's optional history write
	}
	calls, err := readFederationSnapshots(directory, name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return
	}
	result := remoteAgentTaskContext(task, 1024, 512)
	snapshot := remoteAgentCall{Server: peer, RequestID: result.RequestID, Task: remoteAgentTask{
		ID: result.ID, RequestID: result.RequestID, Conversation: result.Conversation, Project: result.Project,
		Backend: task.Backend, Model: result.Model, Effort: result.Effort, Status: result.Status,
		Text: result.Text, Truncated: result.Truncated, Error: result.Error, UpdatedAt: task.UpdatedAt,
	}}
	if !chatmodel.ValidID(result.RequestID) {
		snapshot.RequestID, snapshot.Task.RequestID = "", ""
	}
	// Give host-produced metadata the same per-item budgets as local calls;
	// leave room for all references even when every text field needs escaping.
	calls = mergeFederationSnapshots([]remoteAgentCall{snapshot}, calls)
	body, err := marshalFederationCodeMode(calls)
	if err != nil {
		for i := range calls {
			t := &calls[i].Task
			var clipped bool
			t.Text, clipped = clipCodeModeJSONText(t.Text, 512)
			t.Truncated = t.Truncated || clipped
			t.Error, _ = clipCodeModeJSONText(t.Error, 256)
		}
		body, err = marshalFederationCodeMode(calls)
	}
	if err != nil {
		return
	}
	tmp := ".pending-" + chatmodel.NewID()
	out, err := directory.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer directory.Remove(tmp)
	_, err = out.Write(body)
	if err == nil {
		err = out.Sync()
	}
	if err := errors.Join(err, out.Close()); err != nil {
		return
	}
	if err := directory.Rename(tmp, name); err == nil {
		_ = syncMeetingAudioDir(directory)
	}
}

// remoteHistoryResult accepts the native MCP result envelopes, including the
// timing prefix written by older Codex versions. It never searches prose for
// embedded JSON: the complete tool output must be one recognizable envelope.
func remoteHistoryResult(text string) json.RawMessage {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "Wall time: ") {
		_, text, _ = strings.Cut(text, "\nOutput:\n")
	}
	data := json.RawMessage(text)
	for range 5 {
		if len(data) > remoteAgentMaxBody || !json.Valid(data) {
			return nil
		}
		var envelope struct {
			Result     json.RawMessage `json:"result"`
			Structured json.RawMessage `json:"structuredContent"`
			IsError    bool            `json:"isError"`
			Content    []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(data, &envelope) != nil {
			return data // discovery and calls return arrays
		}
		if envelope.IsError {
			return nil
		}
		switch {
		case len(envelope.Structured) > 0:
			data = envelope.Structured
		case len(envelope.Result) > 0:
			data = envelope.Result
		case len(envelope.Content) == 1 && envelope.Content[0].Type == "text":
			data = json.RawMessage(envelope.Content[0].Text)
		default:
			return data
		}
	}
	return nil
}

// Native transcripts are reference material, not proof of a delegation by this
// server. These snapshots stay out of the database and grant no remote actions.
func remoteCallsFromHistory(chat chatmodel.Session) []remoteAgentCall {
	uses := map[string]remoteAgentOperation{}
	servers := map[string]string{}
	projects := map[string]string{}
	calls := map[string]remoteAgentCall{}
	order := []string{}
	remember := func(call remoteAgentCall) {
		task := &call.Task
		if call.Server == "" || !chatmodel.ValidID(task.ID) || !chatmodel.ValidID(task.Conversation) || !chatmodel.ValidID(task.Project) || !task.Backend.Valid() {
			return
		}
		switch task.Status {
		case "running", "awaiting_approval", "completed", "failed", "stopped", "interrupted":
		default:
			return
		}
		key := call.Server + ":" + task.ID
		prior := calls[key]
		if call.Message == "" {
			call.Message = prior.Message
		}
		call.HistoryOnly, call.OriginChat = true, chat.ID
		call.RequestID = task.RequestID
		call.Message = chatmodel.Clip(call.Message, 8192)
		task.Approval, task.Progress = nil, ""
		if task.Status != "completed" {
			task.Text = ""
		}
		if len(task.Text) > 8192 {
			task.Text = chatmodel.Clip(task.Text, 8192)
			task.Truncated = true
		}
		if _, exists := calls[key]; !exists {
			order = append(order, key)
		}
		calls[key] = call
	}
	for _, part := range chat.Transcript.Parts {
		if part.ID == "" {
			continue
		}
		if part.Role == "assistant" && part.Kind == "tool_use" {
			name := strings.TrimPrefix(part.Name, "mcp__spool_federation__")
			name = strings.TrimPrefix(name, "mcp.spool_federation.")
			name = strings.TrimPrefix(name, "spool_federation.")
			op, ok := strings.CutPrefix(name, "spool_")
			if !ok {
				continue
			}
			var input remoteAgentOperation
			if json.Unmarshal([]byte(part.Text), &input) == nil {
				input.Operation = op
				uses[part.ID] = input
			}
			continue
		}
		input, ok := uses[part.ID]
		if !ok || part.Role != "tool" || part.Kind != "tool_result" {
			continue
		}
		result := remoteHistoryResult(part.Text)
		switch input.Operation {
		case "servers":
			var items []struct{ ID, Name string }
			if json.Unmarshal(result, &items) == nil {
				for _, item := range items {
					servers[item.ID] = item.Name
				}
			}
		case "projects":
			var items []struct{ ID, Name string }
			if json.Unmarshal(result, &items) == nil {
				for _, item := range items {
					projects[input.Server+":"+item.ID] = item.Name
				}
			}
		case "delegate", "task", "cancel":
			var task remoteAgentTask
			if json.Unmarshal(result, &task) != nil || input.TaskID != "" && input.TaskID != task.ID || input.Project != "" && input.Project != task.Project {
				continue
			}
			remember(remoteAgentCall{Server: input.Server, Message: input.Message, Task: task})
		case "calls":
			var items []remoteAgentCall
			if json.Unmarshal(result, &items) == nil {
				for _, item := range items {
					remember(item)
				}
			}
		}
	}
	slices.Reverse(order)
	items := make([]remoteAgentCall, 0, min(20, len(order)))
	for _, key := range order[:min(20, len(order))] {
		call := calls[key]
		call.ServerName = servers[call.Server]
		if call.Task.ProjectName == "" {
			call.Task.ProjectName = projects[call.Server+":"+call.Task.Project]
		}
		items = append(items, call)
	}
	return items
}
