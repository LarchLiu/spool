package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"spool/internal/kanban"
	chatmodel "spool/internal/model"
	"spool/internal/wiki"
)

const (
	codeModeWikiPathLimit  = 4096
	codeModeWikiChunkBytes = 4096
	codeModeCardTextLimit  = 8 << 10
	codeModeCardPreview    = 256
	codeModeWikiMenu       = "wiki/Wiki"
	codeModeCardsMenu      = "kanban/看板"
)

// The project always comes from the current chat, never from tool arguments.
func (a *App) codeModeChatProject(grant agentMCPGrant) (string, error) {
	user := grant.identity.User
	if user.SourceServerID != "" || !a.store.CanControlChat(user.ID, grant.chat) {
		return "", kanban.ErrPermission
	}
	chat, ok := a.store.getSession(grant.chat)
	if !ok || !allowsAgentCodeMode(chat) || chat.ProjectID == "" {
		return "", kanban.ErrPermission
	}
	return chat.ProjectID, nil
}

func (a *App) projectCodeModeCapabilities(grant agentMCPGrant) []codeModeCapability {
	project, err := a.codeModeChatProject(grant)
	if err != nil {
		return nil
	}
	text := func(max int) map[string]any { return map[string]any{"type": "string", "maxLength": max} }
	integer := func(min, max int) map[string]any {
		return map[string]any{"type": "integer", "minimum": min, "maximum": max}
	}
	enum := func(values ...string) map[string]any { return map[string]any{"type": "string", "enum": values} }
	capability := func(id, menu, summary, access, signature string, required []string, fields map[string]any, call func(context.Context, string, json.RawMessage) (any, error)) codeModeCapability {
		return codeModeCapability{
			ID: id, Menu: menu, Summary: summary, Access: access, Signature: signature,
			InputSchema: codeModeSchema(fields, required...),
			Call: func(ctx context.Context, args json.RawMessage) (any, error) {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				current, err := a.codeModeChatProject(grant)
				if err != nil || current != project {
					return nil, kanban.ErrPermission
				}
				if access != "read" && !a.agentMCP.writesAllowed(grant) {
					return nil, kanban.ErrPermission
				}
				return call(ctx, current, args)
			},
		}
	}
	user := grant.identity.User.ID
	board := a.kanbanStore()
	caps := []codeModeCapability{
		capability("wiki.search", codeModeWikiMenu, "Find Wiki documents in this project's published or legacy snapshot. If has_more is true, use the last hit's path as after and pass the returned revision to stay on the same snapshot.", "read",
			"wiki.search({query, revision?, after?})", []string{"query"},
			map[string]any{"query": text(256), "revision": text(96), "after": text(codeModeWikiPathLimit)}, a.codeModeWikiSearch),
		capability("wiki.read", codeModeWikiMenu, "Read one document from this project's Wiki. Pass the revision from search to pin the snapshot. To continue reading, pass the returned revision with next_offset as offset. If a legacy revision changed, restart from the first page.", "read",
			"wiki.read({path, revision?, offset?})", []string{"path"},
			map[string]any{"path": text(codeModeWikiPathLimit), "revision": text(96), "offset": integer(0, 2<<20)}, a.codeModeWikiRead),
		a.wikiSkillCodeModeCapability(grant),
		capability("kanban.list", codeModeCardsMenu, "List this project's Kanban cards with requirements previews, status and version. Filter by draft or ready to see only unarchived cards in that state. Use next_cursor as after to continue.", "read",
			"kanban.list({after?, limit?, status?})", []string{}, map[string]any{"after": text(128), "limit": integer(1, 10), "status": enum("draft", "ready")},
			func(ctx context.Context, project string, raw json.RawMessage) (any, error) {
				return listCodeModeCards(ctx, board, user, project, raw)
			}),
		capability("kanban.read", codeModeCardsMenu, kanbanReadSummary, "read",
			kanbanReadSignature, []string{"id"}, kanbanReadFields(),
			func(ctx context.Context, project string, raw json.RawMessage) (any, error) {
				return readCodeModeCard(ctx, board, user, project, raw)
			}),
	}
	if board.CanEditPlanning(user, project) {
		description := text(codeModeCardTextLimit)
		description["description"] = "Feature or task requirements, up to 8 KiB of UTF-8 text."
		acceptance := text(codeModeCardTextLimit)
		acceptance["description"] = "Acceptance criteria, up to 8 KiB of UTF-8 text."
		initialStatus := enum("draft", "ready")
		initialStatus["default"] = "draft"
		caps = append(caps,
			capability("kanban.create", codeModeCardsMenu, "Create a feature draft or another Kanban planning card with a title, description, and acceptance criteria. Status defaults to draft.", "write",
				"kanban.create({title, description?, acceptance?, status?, priority?})", []string{"title"},
				map[string]any{"title": text(640), "description": description, "acceptance": acceptance, "status": initialStatus, "priority": enum("P1", "P2", "P3")},
				func(ctx context.Context, project string, raw json.RawMessage) (any, error) {
					return createCodeModeCard(ctx, board, user, project, raw, a.codeModeCardWriteAuthorization(ctx, grant, project))
				}),
			capability("kanban.update", codeModeCardsMenu, "Edit a Kanban card using its current version. Omitted fields are preserved; pass an empty string to clear description or acceptance criteria. Editing updates the planning card.", "write",
				"kanban.update({id, version, title?, description?, acceptance?, status?, priority?})", []string{"id", "version"},
				map[string]any{"id": text(128), "version": map[string]any{"type": "integer", "minimum": 1}, "title": text(640),
					"description": description, "acceptance": acceptance, "status": enum("draft", "ready", "running", "review", "done", "canceled"), "priority": enum("P1", "P2", "P3")},
				func(ctx context.Context, project string, raw json.RawMessage) (any, error) {
					return updateCodeModeCard(ctx, board, user, project, raw, a.codeModeCardWriteAuthorization(ctx, grant, project))
				}),
		)
	}
	return caps
}

func (a *App) codeModeWikiBundle(ctx context.Context, project, revision string) (wiki.Bundle, error) {
	if len(revision) > 96 {
		return wiki.Bundle{}, wiki.ErrRevision
	}
	p, err := a.store.Project(project)
	if err != nil {
		return wiki.Bundle{}, kanban.ErrNotFound
	}
	requested := revision
	if strings.HasPrefix(revision, "legacy:") {
		requested = ""
	}
	bundle, err := a.store.loadProjectWiki(p, requested)
	if err != nil {
		return wiki.Bundle{}, err
	}
	if requested != revision && (bundle.Revision != nil || codeModeWikiRevision(bundle) != revision) {
		return wiki.Bundle{}, wiki.ErrRevision
	}
	return bundle, ctx.Err()
}

func codeModeWikiRevision(bundle wiki.Bundle) string {
	if bundle.Revision != nil {
		return bundle.Revision.ID
	}
	if bundle.Status != "unversioned" {
		return ""
	}
	// Only Markdown documents feed these operations. Hash the exact, path-ordered
	// bytes already read, so a successful continuation never mixes versions.
	h := sha256.New()
	for _, doc := range bundle.Documents {
		fmt.Fprintf(h, "%d:%s%d:%s", len(doc.Path), doc.Path, len(doc.Content), doc.Content)
	}
	// A colon cannot occur in a published revision ID.
	return fmt.Sprintf("legacy:%x", h.Sum(nil))
}

type codeModeWikiHit struct {
	Path  string `json:"path"`
	Title string `json:"title"`
}

func (a *App) codeModeWikiSearch(ctx context.Context, project string, raw json.RawMessage) (any, error) {
	var input struct {
		Query    string `json:"query"`
		Revision string `json:"revision"`
		After    string `json:"after"`
	}
	if err := decodeCodeModeArgs(raw, &input); err != nil {
		return nil, err
	}
	query := strings.ToLower(strings.TrimSpace(input.Query))
	if query == "" || len(input.Query) > 256 || len(input.After) > codeModeWikiPathLimit {
		return nil, fmt.Errorf("Invalid Wiki search arguments")
	}
	bundle, err := a.codeModeWikiBundle(ctx, project, input.Revision)
	if err != nil {
		return nil, err
	}
	result := struct {
		Revision string            `json:"revision"`
		Status   string            `json:"status"`
		Hits     []codeModeWikiHit `json:"hits"`
		HasMore  bool              `json:"has_more"`
	}{Revision: codeModeWikiRevision(bundle), Status: bundle.Status, Hits: []codeModeWikiHit{}}
	// The reader returns documents in path order. Bound the page by both hit
	// count and encoded size, including JSON escaping for filenames and titles.
	const hitBudget = 32 << 10
	used := 0
	for _, doc := range bundle.Documents {
		if doc.Path <= input.After || len(doc.Path) > codeModeWikiPathLimit {
			continue
		}
		if !strings.Contains(strings.ToLower(doc.Title), query) && !strings.Contains(strings.ToLower(doc.Path), query) && !strings.Contains(strings.ToLower(doc.Content), query) {
			continue
		}
		hit := codeModeWikiHit{doc.Path, codeModeTextPrefix(doc.Title, 256)}
		encoded, err := json.Marshal(hit)
		if err != nil {
			return nil, err
		}
		used += len(encoded) + 1
		if len(result.Hits) == 10 || used > hitBudget {
			result.HasMore = true
			break
		}
		result.Hits = append(result.Hits, hit)
	}
	return result, ctx.Err()
}

func (a *App) codeModeWikiRead(ctx context.Context, project string, raw json.RawMessage) (any, error) {
	var input struct {
		Path     string `json:"path"`
		Revision string `json:"revision"`
		Offset   int    `json:"offset"`
	}
	if err := decodeCodeModeArgs(raw, &input); err != nil {
		return nil, err
	}
	if input.Path == "" || len(input.Path) > codeModeWikiPathLimit || input.Offset < 0 || input.Offset > 2<<20 {
		return nil, fmt.Errorf("Invalid Wiki read arguments")
	}
	bundle, err := a.codeModeWikiBundle(ctx, project, input.Revision)
	if err != nil {
		return nil, err
	}
	if input.Offset > 0 && input.Revision == "" {
		return nil, wiki.ErrRevision
	}
	for _, doc := range bundle.Documents {
		if doc.Path != input.Path {
			continue
		}
		if input.Offset > len(doc.Content) || input.Offset < len(doc.Content) && !utf8.RuneStart(doc.Content[input.Offset]) {
			return nil, fmt.Errorf("Use a UTF-8 byte offset returned by wiki.read")
		}
		content := codeModeTextPrefix(doc.Content[input.Offset:], codeModeWikiChunkBytes)
		result := map[string]any{
			"path": doc.Path, "title": codeModeTextPrefix(doc.Title, 256), "revision": codeModeWikiRevision(bundle),
			"status": bundle.Status, "content": content,
		}
		if next := input.Offset + len(content); next < len(doc.Content) {
			result["next_offset"] = next
		}
		return result, nil
	}
	return nil, fmt.Errorf("Wiki document is unavailable")
}

func codeModeTextPrefix(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	for !utf8.RuneStart(value[limit]) {
		limit--
	}
	return value[:limit]
}

type codeModeCardRef struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
}

type codeModeCardCard struct {
	codeModeCardRef
	Number               int    `json:"number"`
	Title                string `json:"title"`
	Description          string `json:"description"`
	DescriptionTruncated bool   `json:"description_truncated,omitempty"`
	Acceptance           string `json:"acceptance"`
	AcceptanceTruncated  bool   `json:"acceptance_truncated,omitempty"`
	Status               string `json:"status"`
	Priority             string `json:"priority"`
	Archived             bool   `json:"archived"`
}

func listCodeModeCards(ctx context.Context, store *kanban.Store, user, project string, raw json.RawMessage) (any, error) {
	var input struct {
		After  string `json:"after"`
		Limit  *int   `json:"limit"`
		Status string `json:"status"`
	}
	if err := decodeCodeModeArgs(raw, &input); err != nil {
		return nil, err
	}
	limit := 10
	if input.Limit != nil {
		limit = *input.Limit
	}
	if limit < 1 || limit > 10 || input.After != "" && !chatmodel.ValidID(input.After) {
		return nil, fmt.Errorf("Invalid Kanban list arguments")
	}
	page, err := store.PlanningItemsPage(ctx, user, project, input.After, input.Status, limit)
	if err != nil {
		return nil, err
	}
	result := kanban.Page[codeModeCardCard]{Items: make([]codeModeCardCard, 0, len(page.Items)), Next: page.Next}
	// Escaping user text in JSON can expand it. Leave room for the page and
	// cursor outside the cards, under the 64 KiB Code Mode response limit.
	const cardBudget = 60 << 10
	used := 0
	for _, item := range page.Items {
		description := codeModeTextPrefix(item.Description, codeModeCardPreview)
		acceptance := codeModeTextPrefix(item.Acceptance, codeModeCardPreview)
		card := codeModeCardCard{
			codeModeCardRef: codeModeCardRef{item.ID, item.Version}, Number: item.Number, Title: item.Title, Status: item.Status,
			Description: description, DescriptionTruncated: description != item.Description,
			Acceptance: acceptance, AcceptanceTruncated: acceptance != item.Acceptance,
			Priority: item.Priority, Archived: item.Archived,
		}
		encoded, err := json.Marshal(card)
		if err != nil {
			return nil, err
		}
		used += len(encoded) + 1 // Account for the comma between cards.
		if used > cardBudget {
			if len(result.Items) == 0 {
				return nil, fmt.Errorf("Kanban card exceeds the list response size limit")
			}
			result.Next = result.Items[len(result.Items)-1].ID
			break
		}
		result.Items = append(result.Items, card)
	}
	return result, nil
}

const kanbanReadSummary = "Read a Kanban card's requirements and acceptance criteria before deciding whether it can be implemented. Use next_offset (UTF-8 bytes) with the same field and version to read more."
const kanbanReadSignature = "kanban.read({id, field?, offset?, version?})"

func kanbanReadFields() map[string]any {
	return map[string]any{
		"id":      map[string]any{"type": "string", "maxLength": 128},
		"field":   map[string]any{"type": "string", "enum": []string{"description", "acceptance"}},
		"offset":  map[string]any{"type": "integer", "minimum": 0, "maximum": 65536},
		"version": map[string]any{"type": "integer", "minimum": 1},
	}
}

type kanbanReadInput struct {
	ID      string `json:"id"`
	Field   string `json:"field"`
	Offset  int    `json:"offset"`
	Version int    `json:"version"`
}

func readCodeModeCard(ctx context.Context, store *kanban.Store, user, project string, raw json.RawMessage) (any, error) {
	var input kanbanReadInput
	if err := decodeCodeModeArgs(raw, &input); err != nil {
		return nil, err
	}
	if !chatmodel.ValidID(input.ID) {
		return nil, kanban.ErrNotFound
	}
	item, err := store.PlanningItem(ctx, user, project, input.ID)
	if err != nil {
		return nil, err
	}
	return kanbanReadPage(item, input)
}

func kanbanReadPage(item kanban.Item, input kanbanReadInput) (any, error) {
	if input.Version != 0 && input.Version != item.Version || input.Offset > 0 && input.Version != item.Version {
		return nil, kanban.ErrConflict
	}
	field, text := "description", item.Description
	if input.Field == "acceptance" {
		field, text = input.Field, item.Acceptance
	}
	if input.Offset > len(text) || input.Offset < len(text) && !utf8.RuneStart(text[input.Offset]) {
		return nil, fmt.Errorf("Use a UTF-8 byte offset returned by kanban.read")
	}
	chunk := codeModeTextPrefix(text[input.Offset:], 4096)
	out := map[string]any{"id": item.ID, "version": item.Version, "title": item.Title, "field": field, "text": chunk}
	if next := input.Offset + len(chunk); next < len(text) {
		out["next_offset"] = next
	}
	return out, nil
}

func createCodeModeCard(ctx context.Context, store *kanban.Store, user, project string, raw json.RawMessage, auth kanban.WriteAuthorization) (any, error) {
	var input struct {
		Title       string  `json:"title"`
		Description string  `json:"description"`
		Acceptance  string  `json:"acceptance"`
		Status      *string `json:"status"`
		Priority    *string `json:"priority"`
	}
	if err := decodeCodeModeArgs(raw, &input); err != nil {
		return nil, err
	}
	if len(input.Description) > codeModeCardTextLimit || len(input.Acceptance) > codeModeCardTextLimit {
		return nil, fmt.Errorf("Description and acceptance criteria must each be at most 8 KiB")
	}
	if input.Status != nil && *input.Status == "" || input.Priority != nil && *input.Priority == "" {
		return nil, fmt.Errorf("Invalid task fields")
	}
	item := kanban.Item{Title: input.Title, Description: input.Description, Acceptance: input.Acceptance, Priority: "P2"}
	if input.Status != nil {
		item.Status = *input.Status
	}
	if input.Priority != nil {
		item.Priority = *input.Priority
	}
	item, err := store.SaveItemContext(ctx, user, project, item, auth)
	if err != nil {
		return nil, err
	}
	return codeModeCardRef{item.ID, item.Version}, nil
}

func updateCodeModeCard(ctx context.Context, store *kanban.Store, user, project string, raw json.RawMessage, auth kanban.WriteAuthorization) (any, error) {
	var input struct {
		ID          string  `json:"id"`
		Version     int     `json:"version"`
		Title       *string `json:"title"`
		Description *string `json:"description"`
		Acceptance  *string `json:"acceptance"`
		Status      *string `json:"status"`
		Priority    *string `json:"priority"`
	}
	if err := decodeCodeModeArgs(raw, &input); err != nil {
		return nil, err
	}
	if !chatmodel.ValidID(input.ID) || input.Version < 1 {
		return nil, fmt.Errorf("A task ID and current version are required")
	}
	if input.Title == nil && input.Description == nil && input.Acceptance == nil && input.Status == nil && input.Priority == nil {
		return nil, fmt.Errorf("Provide at least one field to update")
	}
	if input.Description != nil && len(*input.Description) > codeModeCardTextLimit || input.Acceptance != nil && len(*input.Acceptance) > codeModeCardTextLimit {
		return nil, fmt.Errorf("Description and acceptance criteria must each be at most 8 KiB")
	}
	if input.Status != nil && *input.Status == "" || input.Priority != nil && *input.Priority == "" {
		return nil, fmt.Errorf("Invalid task fields")
	}
	item, err := store.PatchPlanningItem(ctx, user, project, input.ID, input.Version, kanban.PlanningItemPatch{
		Title: input.Title, Description: input.Description, Acceptance: input.Acceptance, Status: input.Status, Priority: input.Priority,
	}, auth)
	if err != nil {
		return nil, err
	}
	return codeModeCardRef{item.ID, item.Version}, nil
}
