package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"spool/internal/codemode"
	"spool/internal/library"
	chatmodel "spool/internal/model"
)

// 只投影配置状态，不向 Agent 回传可执行参数、URL 或凭据值。
type adminLibraryMCPDetail struct {
	library.Summary
	MCP struct {
		Transport         string   `json:"transport"`
		HasCommand        bool     `json:"has_command"`
		HasURL            bool     `json:"has_url"`
		ArgsCount         int      `json:"args_count"`
		EnvKeys           []string `json:"env_keys"`
		HeaderKeys        []string `json:"header_keys"`
		EnvTotal          int      `json:"env_total"`
		HeaderTotal       int      `json:"header_total"`
		NextEnvOffset     *int     `json:"next_env_offset,omitempty"`
		NextHeaderOffset  *int     `json:"next_header_offset,omitempty"`
		EnvKeysOmitted    int      `json:"env_keys_omitted,omitempty"`
		HeaderKeysOmitted int      `json:"header_keys_omitted,omitempty"`
	} `json:"mcp"`
}

const (
	adminLibraryResultBytes    = codemode.MaxCallBytes - (4 << 10) // 为桥接编码留出余量。
	adminLibraryOperationBytes = codemode.MaxCallBytes / 12        // operations.list 十项及数组编码仍可传输。
	adminLibraryPrivateBytes   = 1 << 20                           // 私密答案的 JSON 编码总量，不是字符数。
)

// 按编码后的字节数分页；异常超长的单个键明确计为 omitted，游标仍前进。
func adminLibraryKeyPage(values map[string]string, offset, limit, budget int) ([]string, *int, int) {
	keys := slices.Sorted(maps.Keys(values))
	index := min(offset, len(keys))
	page, used, omitted := []string{}, 2, 0
	for index < len(keys) && len(page) < limit {
		encoded, _ := json.Marshal(keys[index])
		size := len(encoded) + 1
		if size+2 > budget {
			omitted++
			index++
			continue
		}
		if used+size > budget {
			break
		}
		page, used = append(page, keys[index]), used+size
		index++
	}
	if index < len(keys) {
		return page, &index, omitted
	}
	return page, nil, omitted
}

func adminLibraryDetailPage(entry library.Entry, envOffset, headerOffset, limit, budget int) adminLibraryMCPDetail {
	out := adminLibraryMCPDetail{Summary: entry.Summary()}
	out.MCP.Transport = entry.MCP.Transport
	out.MCP.HasCommand, out.MCP.HasURL = entry.MCP.Command != "", entry.MCP.URL != ""
	out.MCP.ArgsCount = len(entry.MCP.Args)
	out.MCP.EnvTotal, out.MCP.HeaderTotal = len(entry.MCP.Env), len(entry.MCP.Headers)
	out.MCP.EnvKeys, out.MCP.NextEnvOffset, out.MCP.EnvKeysOmitted = adminLibraryKeyPage(entry.MCP.Env, envOffset, limit, budget)
	out.MCP.HeaderKeys, out.MCP.NextHeaderOffset, out.MCP.HeaderKeysOmitted = adminLibraryKeyPage(entry.MCP.Headers, headerOffset, limit, budget)
	return out
}

func adminLibraryDetail(entry library.Entry) adminLibraryMCPDetail {
	return adminLibraryDetailPage(entry, 0, 0, 100, 16<<10)
}

// 成功记录保持紧凑；完整说明和后续键名页由 read 返回，保证十项恢复结果也可传输。
func adminLibraryOperationDetail(entry library.Entry) adminLibraryMCPDetail {
	out := adminLibraryDetailPage(entry, 0, 0, 100, (adminLibraryOperationBytes-2048)/2)
	out.Description = ""
	return out
}

func adminLibraryEncodedWithin(value any, budget int) bool {
	body, err := json.Marshal(value)
	return err == nil && len(body) <= budget
}

type adminLibraryMCPPatch struct {
	Transport *string   `json:"transport,omitempty"`
	Command   *string   `json:"command,omitempty"`
	Args      *[]string `json:"args,omitempty"`
	URL       *string   `json:"url,omitempty"`
}

type adminLibraryPrivateCredentials struct {
	Env         []string `json:"env,omitempty"`
	Headers     []string `json:"headers,omitempty"`
	BearerToken bool     `json:"bearer_token,omitempty"`
}

type adminLibraryItemPatch struct {
	Name               *string                         `json:"name,omitempty"`
	Description        *string                         `json:"description,omitempty"`
	Enabled            *bool                           `json:"enabled,omitempty"`
	MCP                *adminLibraryMCPPatch           `json:"mcp,omitempty"`
	Credentials        *LibraryCredentialPatch         `json:"credentials,omitempty"`
	PrivateCredentials *adminLibraryPrivateCredentials `json:"private_credentials,omitempty"`
}

type adminLibraryOperationInput struct {
	RequestID string                 `json:"request_id"`
	ID        string                 `json:"id,omitempty"`
	Revision  string                 `json:"revision,omitempty"`
	Item      *adminLibraryItemPatch `json:"item,omitempty"`
	Patch     *adminLibraryItemPatch `json:"patch,omitempty"`
}

func adminLibraryItemSchema(create bool) map[string]any {
	text := func(max int) map[string]any { return map[string]any{"type": "string", "maxLength": max} }
	mcp := codeModeSchema(map[string]any{
		"transport": map[string]any{"type": "string", "enum": []string{"http", "stdio"}},
		"command":   text(4096), "url": text(8192),
		"args": map[string]any{"type": "array", "maxItems": 256, "items": text(32768)},
	})
	mcp["minProperties"] = 1
	if create {
		mcp["required"] = []string{"transport"}
	}
	credentialMap := func(max int) map[string]any {
		return map[string]any{"type": "object", "maxProperties": max, "additionalProperties": map[string]any{"type": []string{"string", "null"}, "maxLength": 32768}}
	}
	keys := func(max int) map[string]any {
		return map[string]any{"type": "array", "maxItems": max, "uniqueItems": true, "items": text(256)}
	}
	credentials := codeModeSchema(map[string]any{"env": credentialMap(256), "headers": credentialMap(128)})
	credentials["minProperties"] = 1
	private := codeModeSchema(map[string]any{"env": keys(256), "headers": keys(128), "bearer_token": map[string]any{"type": "boolean"}})
	private["minProperties"] = 1
	item := codeModeSchema(map[string]any{
		"name": text(120), "description": text(4096), "enabled": map[string]any{"type": "boolean"},
		"mcp": mcp, "credentials": credentials, "private_credentials": private,
	})
	item["minProperties"] = 1
	if create {
		item["required"] = []string{"name", "mcp"}
	}
	return item
}

func (a *App) adminLibraryCodeModeCapabilities(grant agentMCPGrant) []codeModeCapability {
	id := map[string]any{"type": "string", "minLength": 1, "maxLength": 128}
	revision := map[string]any{"type": "string", "minLength": 64, "maxLength": 64}
	menu := "Admin / settings / Library / MCP / 管理员 / 资源库 / MCP 服务"
	var caps []codeModeCapability
	read := func(name, summary string, schema map[string]any, call func(context.Context, json.RawMessage) (any, error)) {
		caps = append(caps, codeModeCapability{ID: "admin.settings.library.mcp." + name, Menu: menu, Access: "read", Summary: summary, InputSchema: schema, Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
			if err := a.authorizeAdmin(ctx, grant); err != nil {
				return nil, err
			}
			value, err := call(ctx, raw)
			if err != nil {
				return nil, err
			}
			if err := a.authorizeAdmin(ctx, grant); err != nil {
				return nil, err
			}
			return value, nil
		}})
	}
	read("list", "List this server's reusable MCP resources with safe metadata and resource revisions. 资源库 MCP 服务列表。 Does not return configurations or credentials.", codeModeSchema(map[string]any{
		"offset": map[string]any{"type": "integer", "minimum": 0}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
	}), func(ctx context.Context, raw json.RawMessage) (any, error) {
		var input struct{ Offset, Limit int }
		if err := decodeCodeModeArgs(raw, &input); err != nil {
			return nil, err
		}
		items, err := a.store.LibraryItems()
		if err != nil {
			return nil, err
		}
		items = slices.DeleteFunc(items, func(item library.Summary) bool { return item.Kind != library.KindMCP })
		if input.Limit == 0 {
			input.Limit = 50
		}
		start := min(input.Offset, len(items))
		end := start
		result := map[string]any{"items": items[start:end], "total": len(items)}
		for end < len(items) && end-start < input.Limit {
			candidate := map[string]any{"items": items[start : end+1], "total": len(items), "next_offset": end + 1}
			if !adminLibraryEncodedWithin(candidate, adminLibraryResultBytes) {
				break
			}
			end++
		}
		result["items"] = items[start:end]
		if end < len(items) {
			result["next_offset"] = end
		}
		if end == start && end < len(items) {
			return nil, errors.New("MCP resource metadata exceeds the result budget")
		}
		return result, nil
	})
	read("read", "Read a reusable MCP resource's revision, transport, configuration flags and byte-bounded credential key pages. Follow next_env_offset/next_header_offset using env_offset/header_offset. Individual oversized keys are counted as omitted. No URL, command, arguments or credential values are returned. Use this resource revision for update/delete, not the host settings revision.", codeModeSchema(map[string]any{"id": id, "env_offset": map[string]any{"type": "integer", "minimum": 0}, "header_offset": map[string]any{"type": "integer", "minimum": 0}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 100}}, "id"), func(ctx context.Context, raw json.RawMessage) (any, error) {
		var input struct {
			ID           string `json:"id"`
			EnvOffset    int    `json:"env_offset"`
			HeaderOffset int    `json:"header_offset"`
			Limit        int    `json:"limit"`
		}
		if err := decodeCodeModeArgs(raw, &input); err != nil {
			return nil, err
		}
		entry, err := readAdminLibraryMCP(ctx, a.store.db.QueryRowContext, input.ID)
		if err != nil {
			return nil, err
		}
		if input.Limit == 0 {
			input.Limit = 100
		}
		result := adminLibraryDetailPage(entry, input.EnvOffset, input.HeaderOffset, input.Limit, 96<<10)
		if !adminLibraryEncodedWithin(result, adminLibraryResultBytes) {
			return nil, errors.New("MCP resource metadata exceeds the result budget")
		}
		return result, nil
	})
	for _, action := range []string{"create", "update", "delete"} {
		fields := map[string]any{"request_id": id}
		required := []string{"request_id"}
		summary := ""
		switch action {
		case "create":
			fields["item"] = adminLibraryItemSchema(true)
			required = append(required, "item")
			summary = "Add a reusable HTTP/stdio MCP service to this server's library. 添加资源库 MCP 服务。 Defaults to enabled. Does not connect, execute commands, bind projects or select it in chats."
		case "update":
			fields["id"], fields["revision"], fields["patch"] = id, revision, adminLibraryItemSchema(false)
			required = append(required, "id", "revision", "patch")
			summary = "Update only supplied MCP resource fields. Read its resource revision first. Omitted credentials are preserved; null removes a key and an empty string explicitly sets it empty. Transport changes clear incompatible fields and credentials."
		case "delete":
			fields["id"], fields["revision"] = id, revision
			required = append(required, "id", "revision")
			summary = "Delete the exact MCP resource at its current resource revision. References from any project, including archived projects, block deletion. Never automatically unbinds projects."
		}
		caps = append(caps, codeModeCapability{ID: "admin.settings.library.mcp." + action, Menu: menu, Access: "write", Summary: summary + " Requires originating administrator confirmation in chat. Returns a completed succeeded operation, recoverable through admin.settings.operations.get/list. Request private_credentials for secret form input; omit unused/default optional fields.", InputSchema: codeModeSchema(fields, required...), AllowSchemaNull: action != "delete", Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
			return a.requestAdminLibraryOperation(ctx, grant, action, raw)
		}})
	}
	return caps
}

func readAdminLibraryMCP(ctx context.Context, query func(context.Context, string, ...any) *sql.Row, id string) (library.Entry, error) {
	var body string
	if err := query(ctx, `SELECT body FROM library_items WHERE id=? AND kind='mcp'`, id).Scan(&body); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return library.Entry{}, errors.New("MCP resource not found")
		}
		return library.Entry{}, errors.New("MCP library storage unavailable")
	}
	var entry library.Entry
	if err := json.Unmarshal([]byte(body), &entry); err != nil || entry.ID != id || entry.Kind != library.KindMCP || entry.MCP == nil {
		return library.Entry{}, errors.New("Invalid stored MCP resource")
	}
	return entry, nil
}

// 从最新完整条目应用字段 patch，避免把脱敏详情当成完整配置回存。
func applyAdminLibraryPatch(before library.Entry, patch adminLibraryItemPatch) (library.Entry, error) {
	entry := before
	if entry.Kind == "" {
		entry.Kind, entry.Enabled, entry.MCP = library.KindMCP, true, &library.MCPConfig{}
	}
	config := *entry.MCP
	if patch.Name != nil {
		entry.Name = *patch.Name
	}
	if patch.Description != nil {
		entry.Description = *patch.Description
	}
	if patch.Enabled != nil {
		entry.Enabled = *patch.Enabled
	}
	if mcp := patch.MCP; mcp != nil {
		if mcp.Transport != nil && *mcp.Transport != config.Transport {
			// 非 nil 空映射防止存储层重新保留旧传输的凭据。
			config = library.MCPConfig{Transport: *mcp.Transport, Env: map[string]string{}, Headers: map[string]string{}}
		}
		if mcp.Command != nil {
			config.Command = *mcp.Command
		}
		if mcp.Args != nil {
			config.Args = slices.Clone(*mcp.Args)
		}
		if mcp.URL != nil {
			config.URL = *mcp.URL
		}
	}
	entry.MCP = &config
	if patch.Credentials != nil {
		credentialEntry := entry
		credentialConfig := config
		credentialConfig.Env, credentialConfig.Headers = nil, nil
		credentialEntry.MCP = &credentialConfig
		if err := validateLibraryCredentialPatch(credentialEntry, *patch.Credentials); err != nil {
			return entry, err
		}
		config.Env = applyLibraryCredentialPatch(config.Env, patch.Credentials.Env, false)
		config.Headers = applyLibraryCredentialPatch(config.Headers, patch.Credentials.Headers, true)
	}
	return library.NormalizeEntry(entry)
}

func adminLibraryPatchChanged(patch adminLibraryItemPatch) bool {
	if patch.Name != nil || patch.Description != nil || patch.Enabled != nil {
		return true
	}
	if mcp := patch.MCP; mcp != nil && (mcp.Transport != nil || mcp.Command != nil || mcp.Args != nil || mcp.URL != nil) {
		return true
	}
	if c := patch.Credentials; c != nil && (len(c.Env) != 0 || len(c.Headers) != 0) {
		return true
	}
	if c := patch.PrivateCredentials; c != nil && (len(c.Env) != 0 || len(c.Headers) != 0 || c.BearerToken) {
		return true
	}
	return false
}

// 私密字段只有键名进入工具参数；占位值仅用于批准前校验，不会被保存。
func adminLibraryPrivateInput(patch adminLibraryItemPatch, content map[string]any) (adminLibraryItemPatch, []chatmodel.ApprovalField, error) {
	private := patch.PrivateCredentials
	if private == nil {
		return patch, nil, nil
	}
	credentials := LibraryCredentialPatch{}
	if patch.Credentials != nil {
		credentials.Env, credentials.Headers = maps.Clone(patch.Credentials.Env), maps.Clone(patch.Credentials.Headers)
	}
	patch.Credentials = &credentials
	var fields []chatmodel.ApprovalField
	maxLength := 32768
	add := func(keys []string, values *map[string]*string, prefix string, fold bool) error {
		if *values == nil {
			*values = map[string]*string{}
		}
		seen := map[string]bool{}
		for key := range *values {
			if fold {
				key = strings.ToLower(key)
			}
			seen[key] = true
		}
		for index, key := range keys {
			canonical := key
			if fold {
				canonical = strings.ToLower(key)
			}
			if seen[canonical] {
				return errors.New("Conflicting MCP credential inputs")
			}
			seen[canonical] = true
			name := fmt.Sprintf("mcp_%s_%d", prefix, index)
			value := ""
			if content != nil {
				var ok bool
				value, ok = content[name].(string)
				if !ok {
					return errors.New("Missing private MCP credential")
				}
			}
			(*values)[key] = &value
			fields = append(fields, chatmodel.ApprovalField{Name: name, Label: key, Type: "string", Required: true, Secret: true, Multiline: prefix == "env", MaxLength: &maxLength})
		}
		return nil
	}
	if err := add(private.Env, &credentials.Env, "env", false); err != nil {
		return patch, nil, err
	}
	if err := add(private.Headers, &credentials.Headers, "header", true); err != nil {
		return patch, nil, err
	}
	if private.BearerToken {
		for key := range credentials.Headers {
			if strings.EqualFold(key, "Authorization") {
				return patch, nil, errors.New("Bearer Token conflicts with Authorization header input")
			}
		}
		value := "Bearer private-input"
		if content != nil {
			token, ok := content["mcp_bearer_token"].(string)
			if !ok || strings.TrimSpace(token) == "" {
				return patch, nil, errors.New("Bearer Token is required")
			}
			value = "Bearer " + strings.TrimSpace(token)
		}
		credentials.Headers["Authorization"] = &value
		minLength := 1
		fields = append(fields, chatmodel.ApprovalField{Name: "mcp_bearer_token", Label: "Bearer Token", Type: "string", Required: true, Secret: true, MinLength: &minLength, MaxLength: &maxLength})
	}
	return patch, fields, nil
}

func adminLibraryLoginExpiry(ctx context.Context, query func(context.Context, string, ...any) *sql.Row, identity authIdentity) (time.Time, error) {
	var expires int64
	if err := query(ctx, `SELECT expires_at FROM auth_sessions WHERE token_hash=? AND user_id=?`, identity.TokenHash, identity.User.ID).Scan(&expires); err != nil {
		return time.Time{}, errAdminRequired
	}
	deadline := time.UnixMilli(expires)
	if !time.Now().Before(deadline) {
		return time.Time{}, errAdminRequired
	}
	return deadline, nil
}

func (a *App) requestAdminLibraryOperation(ctx context.Context, grant agentMCPGrant, action string, raw json.RawMessage) (value any, resultErr error) {
	if err := a.authorizeAdmin(ctx, grant); err != nil {
		return nil, err
	}
	if !a.agentMCP.writesAllowed(grant) {
		return nil, errAgentMCPWriteRestricted
	}
	expires, err := adminLibraryLoginExpiry(ctx, a.store.db.QueryRowContext, grant.identity)
	if err != nil {
		return nil, err
	}
	// 原登录的期限覆盖审批、资源锁等待和事务，不随续期延长本次写权限。
	ctx, cancel := context.WithDeadline(ctx, expires)
	defer cancel()
	var input adminLibraryOperationInput
	if err := decodeCodeModeArgs(raw, &input); err != nil {
		return nil, err
	}
	kind := "library.mcp." + action
	digest := adminDigest(struct {
		Kind  string
		Input adminLibraryOperationInput
	}{kind, input})
	s := a.adminService
	key := adminOperationRequestKey{user: grant.identity.User.ID, request: input.RequestID}
	call, owner, err := s.beginAdminOperationCall(key, digest)
	if err != nil {
		return nil, err
	}
	if !owner {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-call.done:
			if err := a.authorizeAdmin(ctx, grant); err != nil {
				return nil, err
			}
			if !a.agentMCP.writesAllowed(grant) {
				return nil, errAgentMCPWriteRestricted
			}
			return call.value, call.err
		}
	}
	defer func() { s.finishAdminOperationCall(key, call, value, resultErr) }()
	if operation, ok, err := existingAdminOperation(ctx, a.store.db.QueryRowContext, key.user, key.request, digest); err != nil || ok {
		return operation, err
	}
	var before library.Entry
	if action != "create" {
		before, err = readAdminLibraryMCP(ctx, a.store.db.QueryRowContext, input.ID)
		if err != nil {
			return nil, err
		}
		if before.Revision != input.Revision {
			return nil, errors.New("MCP resource changed; read library.mcp.read and retry")
		}
	}
	patch := input.Patch
	if action == "create" {
		patch = input.Item
	}
	var fields []chatmodel.ApprovalField
	preview := map[string]any{"operation": kind}
	if action == "delete" {
		preview["resource"] = adminLibraryDetail(before)
	} else {
		if patch == nil || !adminLibraryPatchChanged(*patch) {
			return nil, errors.New("Provide at least one MCP resource field")
		}
		prepared, privateFields, err := adminLibraryPrivateInput(*patch, nil)
		if err != nil {
			return nil, err
		}
		after, err := applyAdminLibraryPatch(before, prepared)
		if err != nil {
			return nil, err
		}
		detail := adminLibraryDetail(after)
		preview["resource"] = map[string]any{"name": detail.Name, "description": detail.Description, "enabled": detail.Enabled, "mcp": detail.MCP}
		if after.MCP.Transport == "http" || after.MCP.Transport == "sse" {
			address, _ := url.Parse(after.MCP.URL)
			preview["service_origin"] = address.Scheme + "://" + address.Host
		}
		// 可执行内容必须完整可审查；这份预览仅发起管理员可见，不进入共享审计或结果。
		if after.MCP.Transport == "stdio" {
			preview["executable"] = map[string]any{"command": after.MCP.Command, "args": after.MCP.Args}
		}
		if action == "update" {
			preview["before"] = adminLibraryDetail(before)
			if before.MCP.Transport == "stdio" {
				preview["before_executable"] = map[string]any{"command": before.MCP.Command, "args": before.MCP.Args}
			}
			if before.MCP.Transport != after.MCP.Transport {
				preview["clears_incompatible_transport_fields"] = true
			}
		}
		// 不把包含 URL、环境变量或请求头凭据的完整 patch 放进审批。
		var patchFields map[string]json.RawMessage
		body, _ := json.Marshal(patch)
		_ = json.Unmarshal(body, &patchFields)
		preview["changed_fields"] = slices.Sorted(maps.Keys(patchFields))
		fields = privateFields
	}
	body, _ := json.MarshalIndent(preview, "", "  ")
	if len(body) > chatmodel.MaxMessageBytes {
		return nil, errors.New("MCP configuration is too large for a complete approval preview")
	}
	request := chatmodel.ApprovalRequest{Kind: "permission", Title: "Manage host settings", Detail: string(body), DetailI18n: []chatmodel.ApprovalMessage{{Key: "Host administration request: {details}", Args: map[string]string{"details": string(body)}}}, Fields: fields}
	if len(fields) != 0 {
		// 只为本次私密 MCP 审批绑定更大的有界请求解码预算。
		ctx = context.WithValue(ctx, approvalBodyLimitKey{}, int64(6*adminLibraryPrivateBytes+16384))
	}
	validate := func(response chatmodel.ApprovalResponse) error {
		if !response.Allow || patch == nil {
			return nil
		}
		if !adminLibraryEncodedWithin(response.Content, adminLibraryPrivateBytes) {
			return errors.New("Private MCP credentials exceed the 1 MiB total JSON budget")
		}
		prepared, _, err := adminLibraryPrivateInput(*patch, response.Content)
		if err != nil {
			return err
		}
		_, err = applyAdminLibraryPatch(before, prepared)
		return err
	}
	answer, err := a.requestValidatedScopedApproval(ctx, grant.chat, grant.turn, grant.identity.User.ID, request, validate)
	if err != nil {
		return nil, err
	}
	if !answer.Allow {
		return nil, errors.New("The administrator declined the operation")
	}
	if err := a.authorizeAdmin(ctx, grant); err != nil {
		return nil, err
	}
	var prepared adminLibraryItemPatch
	if patch != nil {
		prepared, _, err = adminLibraryPrivateInput(*patch, answer.Content)
		if err != nil {
			return nil, err
		}
	}
	// 先资源锁后 SQL；审批等待期间没有占用这些锁或唯一数据库连接。
	unlock, err := a.store.lockLibraryStorageContext(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("MCP library storage unavailable")
	}
	defer unlock()
	if !s.mu.TryLock() {
		return nil, errors.New("Host is busy; retry with the same request_id")
	}
	defer s.mu.Unlock()
	if s.closed || s.updating || s.app != a {
		return nil, errors.New("Host is stopping or updating")
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := authorizeAdminQuery(ctx, tx.QueryRowContext, grant.identity); err != nil {
		return nil, err
	}
	currentExpiry, err := adminLibraryLoginExpiry(ctx, tx.QueryRowContext, grant.identity)
	if err != nil {
		return nil, err
	}
	if currentExpiry.Before(expires) {
		expires = currentExpiry
	}
	if operation, ok, err := existingAdminOperation(ctx, tx.QueryRowContext, key.user, key.request, digest); err != nil || ok {
		return operation, err
	}
	if action != "create" {
		before, err = readAdminLibraryMCP(ctx, tx.QueryRowContext, input.ID)
		if err != nil {
			return nil, err
		}
		if before.Revision != input.Revision {
			return nil, errors.New("MCP resource changed during confirmation; read library.mcp.read and retry")
		}
	}
	fileTransaction := false
	result := map[string]any{}
	if action == "delete" {
		if err := a.store.deleteLibraryItemInTransaction(ctx, tx, input.ID, &fileTransaction); err != nil {
			return nil, err
		}
		result["id"], result["deleted"] = input.ID, true
	} else {
		entry, err := applyAdminLibraryPatch(before, prepared)
		if err != nil {
			return nil, err
		}
		entry, err = a.store.saveLibraryItemInTransaction(ctx, tx, entry, nil, &fileTransaction)
		if err != nil {
			return nil, err
		}
		result["item"] = adminLibraryOperationDetail(entry)
	}
	resultBody, _ := json.Marshal(result)
	operation := adminOperation{ID: chatmodel.NewID(), RequestID: input.RequestID, Kind: kind, Status: "succeeded", CreatedAt: time.Now().UnixMilli(), Result: resultBody}
	// 在提交前验证实际成功返回体，不能先落盘再让传输层报超限。
	if !adminLibraryEncodedWithin(operation, adminLibraryOperationBytes) {
		return nil, errors.New("MCP operation exceeds the recoverable result budget")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO admin_operations(id,user_id,request_id,digest,kind,status,result,created_at) VALUES(?,?,?,?,?,?,?,?)`, operation.ID, key.user, key.request, digest, kind, operation.Status, string(resultBody), operation.CreatedAt); err != nil {
		return nil, errors.New("MCP operation could not be saved")
	}
	if err := a.agentMCP.commitWrite(ctx, grant, func() error {
		// 在回合写保护区内再次检查墙钟，覆盖计时器通知尚未调度的自然过期。
		if !time.Now().Before(expires) {
			return errAdminRequired
		}
		return tx.Commit()
	}); err != nil {
		return nil, err
	}
	a.store.changes.publish(changeNavigation)
	return operation, nil
}
