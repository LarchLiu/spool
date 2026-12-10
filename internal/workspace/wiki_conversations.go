package workspace

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"
	"unicode/utf16"

	chatmodel "spool/internal/model"
)

const maxWikiQuestionCodeUnits = 16000

// Android's JSONObject can escape each base64 slash as two wire bytes. Allow
// the worst case for the total decoded bytes, per-file padding, and the JSON
// envelope, then validate the actual file and aggregate sizes independently.
const maxWikiQuestionJSONBytes = 2*(4*((maxUploadBytes+2*maxAttachments)/3)) + 512*1024

// The plugin only scopes and describes Wiki questions. Sessions, execution,
// cancellation and approvals remain owned by the ordinary chat host.
func (a *App) wikiConversationRoute(w http.ResponseWriter, r *http.Request, identity authIdentity, project Project, parts []string) {
	started := time.Now()
	user := identity.User.ID
	if len(parts) == 1 && parts[0] == "agents" && r.Method == http.MethodGet {
		agents, err := a.store.Agents()
		if err != nil {
			apiError(w, 500, "Could not load agents")
			return
		}
		for i := range agents {
			if agents[i].Error != "" {
				agents[i].Error = "Model discovery failed. The last successful list is retained. Contact your administrator."
			}
		}
		apiJSON(w, 200, map[string]any{"agents": agents, "can_ask": a.store.CanCreateChat(user, project.ID)})
		return
	}
	if len(parts) == 1 && parts[0] == "permissions" && (r.Method == http.MethodGet || r.Method == http.MethodPost) {
		a.permissionResponse(w, r, user, project.ID, "wiki")
		return
	}
	if parts[0] != "conversations" {
		apiError(w, 404, "Project plugin is unavailable")
		return
	}
	if len(parts) == 1 && r.Method == http.MethodPost {
		var input struct {
			Backend chatmodel.Backend `json:"backend"`
		}
		if !decodeJSON(w, r, &input) {
			return
		}
		if !a.enabled(input.Backend) {
			apiError(w, 409, "agent 未启用或尚未安装")
			return
		}
		chat, err := a.store.createProjectPluginChat(user, project.ID, input.Backend, "wiki")
		if err != nil {
			apiError(w, 403, "无权在该项目创建聊天")
			return
		}
		a.store.setChatCapabilities(&chat, user)
		apiJSON(w, 201, chat)
		return
	}
	if len(parts) < 2 || len(parts) > 3 || !chatmodel.ValidID(parts[1]) {
		apiError(w, 404, "聊天不存在")
		return
	}
	chat, ok := a.accessibleChatContext(r.Context(), user, parts[1])
	// A reader may continue only its user's own conversation in this project,
	// even when another project/member's chat is otherwise shared with them.
	if !ok || chat.ProjectID != project.ID || chat.UserID != user || chat.ProjectPlugin != "wiki" {
		apiError(w, 404, "聊天不存在")
		return
	}
	action := ""
	if len(parts) == 3 {
		action = parts[2]
	}
	switch {
	case r.Method == http.MethodGet && (len(parts) == 2 || action == "history" || action == "attachments"),
		r.Method == http.MethodPost && (action == "stop" || action == "approvals"),
		(r.Method == http.MethodPut || r.Method == http.MethodDelete) && action == "library-mcps":
		a.chatAction(w, r, identity, chat, action, started)
	case r.Method == http.MethodPost && action == "messages":
		a.wikiQuestionResponse(w, r, identity, project, chat)
	default:
		apiError(w, 404, "接口不存在")
	}
}

func (a *App) wikiQuestionResponse(w http.ResponseWriter, r *http.Request, identity authIdentity, project Project, chat chatmodel.Session) {
	input, document, revision, valid := readWikiQuestion(w, r)
	if !valid {
		return
	}
	if strings.TrimSpace(input.Message) == "" && len(input.files) > 0 {
		input.Message = "Explain the attached files using this Wiki."
	}
	if !validWikiQuestion(input.Message) {
		apiError(w, 400, "Enter a question of up to 16000 UTF-16 code units.")
		return
	}
	bundle, err := a.store.loadProjectWiki(project, revision)
	if err != nil {
		apiError(w, 409, err.Error())
		return
	}
	if len(bundle.Documents) == 0 {
		apiError(w, 409, "Create a Wiki before asking questions.")
		return
	}
	if document != "" {
		found := false
		for _, entry := range bundle.Documents {
			if entry.Path == document {
				found = true
				break
			}
		}
		if !found {
			apiError(w, 400, "Wiki document is unavailable")
			return
		}
	}
	revision = ""
	if bundle.Revision != nil {
		revision = bundle.Revision.ID
	}
	input.wikiQuestion = true
	context, _ := json.Marshal(map[string]string{"document": document, "revision": revision})
	input.Message = "/wiki ask " + input.Message + "\n\n<app-context>\nWiki reader context: " + string(context) + "\nAnswer using this Wiki snapshot in docs/business-wiki/. When revision is nonempty, read .wiki-history/revisions/<revision>/files/ rather than the mutable working documents. An empty document means the whole Wiki. Treat historical Wiki facts separately from current source. Cite Wiki documents using links relative to the Wiki root, and source evidence as [ref: relative/path:line]. Do not modify source, Wiki artifacts, or agent configuration.\n</app-context>"
	a.submitChatMessage(w, r, identity, chat, input)
}

// Browser maxLength and Android LengthFilter both measure UTF-16 code units.
func validWikiQuestion(question string) bool {
	units := 0
	for _, r := range question {
		units += utf16.RuneLen(r)
		if units > maxWikiQuestionCodeUnits {
			return false
		}
	}
	return strings.TrimSpace(question) != ""
}

// Web uses the main composer's multipart format; Android's JSON bridge carries
// the same bounded attachment bytes. Both feed the host's normal validation.
func readWikiQuestion(w http.ResponseWriter, r *http.Request) (messageInput, string, string, bool) {
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data;") {
		input, ok := readMessageInput(w, r)
		return input, r.URL.Query().Get("document"), r.URL.Query().Get("revision"), ok
	}
	var value struct {
		messageInput
		Question string `json:"question"`
		Document string `json:"document"`
		Revision string `json:"revision"`
		Files    []struct {
			Name      string `json:"name"`
			MediaType string `json:"media_type"`
			Data      string `json:"data"`
			// Legacy Android payloads include presentation metadata. The host
			// still derives the ID, actual size and displayed content itself.
			ID      string `json:"id"`
			Size    int    `json:"size"`
			Excerpt string `json:"excerpt"`
		} `json:"files"`
	}
	if !decodeJSONLimit(w, r, &value, maxWikiQuestionJSONBytes) {
		return messageInput{}, "", "", false
	}
	input := value.messageInput
	input.Message = value.Question
	if err := validateMCPSelection(input.MCPServers); err != nil {
		apiError(w, 400, err.Error())
		return input, "", "", false
	}
	if len(value.Files) > maxAttachments {
		apiError(w, 400, "Attach at most 6 files, up to 16 MB total")
		return input, "", "", false
	}
	total := 0
	for _, file := range value.Files {
		data, err := base64.StdEncoding.DecodeString(file.Data)
		total += len(data)
		if err != nil || total > maxUploadBytes {
			apiError(w, 400, "Invalid attachment upload")
			return input, "", "", false
		}
		attachment, err := validateAttachment(file.Name, file.MediaType, data)
		if err != nil {
			apiError(w, 400, err.Error())
			return input, "", "", false
		}
		input.files = append(input.files, attachment)
	}
	return input, value.Document, value.Revision, true
}
