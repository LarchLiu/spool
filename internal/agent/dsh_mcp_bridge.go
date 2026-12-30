package agent

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed dshbridge/package.json dshbridge/bridge.patch.yml dshbridge/index.mjs
var dshBridgeFS embed.FS

const (
	dshBridgeName                  = "@spool/dsh-mcp-bridge"
	dshBridgeVersion               = "0.3.0-rc.3-bridge.1"
	dshBridgeProtocolVersion       = 1
	dshBridgeExpectedRuntime       = "0.3.0-rc.3"
	dshBridgeRoutePath             = "/api/spool/mcp-bridge"
	dshBridgeSecretEnv             = "SPOOL_DSH_MCP_BRIDGE_SECRET"
	dshBridgeLifecycleEnv          = "SPOOL_DSH_MCP_BRIDGE_LIFECYCLE"
	dshBridgeLifecycleFile         = "disposed"
	dshBridgeDisposalMessage       = "spool-mcp-bridge:disposed"
	dshBridgeSecretHeader          = "X-Spool-Bridge-Secret"
	dshBridgeDefaultCallTimeout    = 60 * time.Second
	dshMCPMaxTimerDelayMs          = 2147483647
	dshMCPMaxCatalogDescriptionLen = 65536
)

var (
	dshMCPServerNamePattern         = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
	dshMCPHeaderNamePattern         = regexp.MustCompile("^[!#$%&'*+\\-.^_`|~0-9A-Za-z]+$")
	dshMCPTemplateSuspectPattern    = regexp.MustCompile(`\$\{[^}]*\}`)
	dshMCPCredentialTemplatePattern = regexp.MustCompile(`\$\{credential:[^}]*\}`)
)

// DSHMCPServerSpec 描述单个 DSH session-scoped MCP 服务的挂载规格。
// Headers 和 Env 中的敏感值仅用于通过 loopback 控制端点向内存隔离的
// CredentialProvider 注入，绝不写入日志、持久化文件或公共状态。
type DSHMCPServerSpec struct {
	ServerName                  string            `json:"serverName"`
	Transport                   string            `json:"transport"`
	URL                         string            `json:"url,omitempty"`
	Headers                     map[string]string `json:"headers,omitempty"`
	Command                     string            `json:"command,omitempty"`
	Args                        []string          `json:"args,omitempty"`
	Env                         map[string]string `json:"env,omitempty"`
	Cwd                         string            `json:"cwd,omitempty"`
	ToolLoading                 string            `json:"toolLoading,omitempty"`
	ResourceRevision            string            `json:"resourceRevision,omitempty"`
	CredentialRevision          string            `json:"credentialRevision,omitempty"`
	StartupTimeoutMs            int               `json:"startupTimeoutMs,omitempty"`
	ToolCallTimeoutMs           int               `json:"toolCallTimeoutMs,omitempty"`
	CloseTimeoutMs              int               `json:"closeTimeoutMs,omitempty"`
	CatalogDescriptionMaxLength int               `json:"catalogDescriptionMaxLength,omitempty"`
}

// DSHMCPBridgeInfo 描述当前 DSH Host 的 MCP 桥接握手状态。
type DSHMCPBridgeInfo struct {
	Enabled             bool     `json:"enabled"`
	Ready               bool     `json:"ready"`
	BridgeName          string   `json:"bridgeName,omitempty"`
	BridgeVersion       string   `json:"bridgeVersion,omitempty"`
	ProtocolVersion     int      `json:"protocolVersion,omitempty"`
	DSHRuntimeVersion   string   `json:"dshRuntimeVersion,omitempty"`
	SupportedTransports []string `json:"supportedTransports,omitempty"`
}

// DSHMCPMountedServer 是单个 session 内已挂载 MCP 服务的脱敏状态视图。
type DSHMCPMountedServer struct {
	ServerName  string `json:"serverName"`
	Transport   string `json:"transport"`
	ToolLoading string `json:"toolLoading"`
	ReuseKey    string `json:"reuseKey"`
	State       string `json:"state"`
	ToolCount   int    `json:"toolCount"`
}

// DSHMCPSessionStatus 是某个 DSH session 当前的桥接挂载状态。
type DSHMCPSessionStatus struct {
	SessionID         string                `json:"sessionId"`
	AgentPresent      bool                  `json:"agentPresent"`
	AgentStatus       string                `json:"agentStatus"`
	Servers           []DSHMCPMountedServer `json:"servers"`
	CleanupUnverified map[string]string     `json:"cleanupUnverified,omitempty"`
}

// DSHMCPBridgeSyncResult 是单次 sync 操作的收敛结果。
type DSHMCPBridgeSyncResult struct {
	DSHMCPSessionStatus
	Reused  []string `json:"reused"`
	Mounted []string `json:"mounted"`
	Removed []string `json:"removed"`
}

// DSHMCPBridgeUnmountResult 是单次 unmount 操作的清理确认结果。
type DSHMCPBridgeUnmountResult struct {
	SessionID         string            `json:"sessionId"`
	Unmounted         []string          `json:"unmounted"`
	CloseConfirmed    bool              `json:"closeConfirmed"`
	CleanupUnverified map[string]string `json:"cleanupUnverified,omitempty"`
}

// DSHMCPBridgeError 携带桥接结构化错误码与已脱敏消息。
type DSHMCPBridgeError struct {
	Code              string
	Message           string
	CleanupUnverified map[string]string
}

func (e *DSHMCPBridgeError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code == "" {
		return "DSH MCP bridge: " + e.Message
	}
	return fmt.Sprintf("DSH MCP bridge (%s): %s", e.Code, e.Message)
}

// ReuseKey 计算该规格的确定性摘要，用于幂等复用与 revision／凭据变化时的空闲替换。
// 所有字段采用显式长度前缀编码，消除分隔符碰撞；HTTP Header 键按小写规范化。
func (s DSHMCPServerSpec) ReuseKey() string {
	h := sha256.New()
	writeField := func(label, value string) {
		_, _ = fmt.Fprintf(h, "%d:%s=%d:%s;", len(label), label, len(value), value)
	}
	toolLoading := strings.TrimSpace(s.ToolLoading)
	if toolLoading == "" {
		toolLoading = "eager"
	}
	writeField("serverName", strings.TrimSpace(s.ServerName))
	writeField("transport", strings.TrimSpace(s.Transport))
	writeField("url", strings.TrimSpace(s.URL))
	writeField("command", strings.TrimSpace(s.Command))
	writeField("cwd", s.Cwd)
	writeField("toolLoading", toolLoading)
	writeField("resourceRevision", strings.TrimSpace(s.ResourceRevision))
	writeField("credentialRevision", strings.TrimSpace(s.CredentialRevision))
	writeField("startupTimeoutMs", strconv.Itoa(s.StartupTimeoutMs))
	writeField("toolCallTimeoutMs", strconv.Itoa(s.ToolCallTimeoutMs))
	writeField("closeTimeoutMs", strconv.Itoa(s.CloseTimeoutMs))
	writeField("catalogDescriptionMaxLength", strconv.Itoa(s.CatalogDescriptionMaxLength))
	writeField("args.len", strconv.Itoa(len(s.Args)))
	for i, arg := range s.Args {
		writeField("arg["+strconv.Itoa(i)+"]", arg)
	}
	if len(s.Headers) > 0 {
		type headerEntry struct {
			norm  string
			raw   string
			value string
		}
		entries := make([]headerEntry, 0, len(s.Headers))
		for k, v := range s.Headers {
			trimmed := strings.TrimSpace(k)
			entries = append(entries, headerEntry{
				norm:  strings.ToLower(trimmed),
				raw:   trimmed,
				value: v,
			})
		}
		sort.Slice(entries, func(i, j int) bool {
			if entries[i].norm != entries[j].norm {
				return entries[i].norm < entries[j].norm
			}
			if entries[i].value != entries[j].value {
				return entries[i].value < entries[j].value
			}
			return entries[i].raw < entries[j].raw
		})
		writeField("headers.len", strconv.Itoa(len(entries)))
		for _, entry := range entries {
			writeField("header:"+entry.norm, entry.value)
		}
	}
	if len(s.Env) > 0 {
		keys := make([]string, 0, len(s.Env))
		for k := range s.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		writeField("env.len", strconv.Itoa(len(keys)))
		for _, k := range keys {
			writeField("env:"+k, s.Env[k])
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func containsASCIIControl(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func validateDSHMCPNonSecretField(serverName, fieldName, value string, expandTemplates bool) error {
	if dshMCPCredentialTemplatePattern.MatchString(value) {
		return &DSHMCPBridgeError{
			Code:    "invalid_spec",
			Message: fmt.Sprintf("server %q: %s must not contain credential template tokens", serverName, fieldName),
		}
	}
	if expandTemplates && dshMCPTemplateSuspectPattern.MatchString(value) {
		return &DSHMCPBridgeError{
			Code:    "invalid_spec",
			Message: fmt.Sprintf("server %q: %s cannot contain ${...} literals when headers or env credentials are configured", serverName, fieldName),
		}
	}
	return nil
}

func validateDSHMCPServerSpec(spec DSHMCPServerSpec) error {
	name := strings.TrimSpace(spec.ServerName)
	if !dshMCPServerNamePattern.MatchString(name) {
		return &DSHMCPBridgeError{Code: "invalid_spec", Message: fmt.Sprintf("invalid serverName %q", name)}
	}
	if spec.StartupTimeoutMs < 0 || spec.StartupTimeoutMs > dshMCPMaxTimerDelayMs {
		return &DSHMCPBridgeError{Code: "invalid_spec", Message: fmt.Sprintf("server %q has out-of-range startupTimeoutMs", name)}
	}
	if spec.ToolCallTimeoutMs < 0 || spec.ToolCallTimeoutMs > dshMCPMaxTimerDelayMs {
		return &DSHMCPBridgeError{Code: "invalid_spec", Message: fmt.Sprintf("server %q has out-of-range toolCallTimeoutMs", name)}
	}
	if spec.CloseTimeoutMs < 0 || spec.CloseTimeoutMs > dshMCPMaxTimerDelayMs {
		return &DSHMCPBridgeError{Code: "invalid_spec", Message: fmt.Sprintf("server %q has out-of-range closeTimeoutMs", name)}
	}
	if spec.CatalogDescriptionMaxLength < 0 || (spec.CatalogDescriptionMaxLength > 0 && (spec.CatalogDescriptionMaxLength < 4 || spec.CatalogDescriptionMaxLength > dshMCPMaxCatalogDescriptionLen)) {
		return &DSHMCPBridgeError{Code: "invalid_spec", Message: fmt.Sprintf("server %q has out-of-range catalogDescriptionMaxLength", name)}
	}
	transport := strings.TrimSpace(spec.Transport)
	switch transport {
	case "streamable-http":
		rawURL := strings.TrimSpace(spec.URL)
		if rawURL == "" || containsASCIIControl(rawURL) {
			return &DSHMCPBridgeError{Code: "invalid_spec", Message: fmt.Sprintf("server %q requires a valid http(s) url", name)}
		}
		parsed, err := url.Parse(rawURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return &DSHMCPBridgeError{Code: "invalid_spec", Message: fmt.Sprintf("server %q url must use http or https with a host", name)}
		}
		seenHeaders := make(map[string]struct{}, len(spec.Headers))
		hasSecrets := false
		for rawKey, val := range spec.Headers {
			key := strings.TrimSpace(rawKey)
			if !dshMCPHeaderNamePattern.MatchString(key) {
				return &DSHMCPBridgeError{Code: "invalid_spec", Message: fmt.Sprintf("server %q has invalid header name %q", name, rawKey)}
			}
			lower := strings.ToLower(key)
			if _, dup := seenHeaders[lower]; dup {
				return &DSHMCPBridgeError{Code: "invalid_spec", Message: fmt.Sprintf("server %q has duplicate header name %q", name, key)}
			}
			seenHeaders[lower] = struct{}{}
			if strings.ContainsAny(val, "\r\n\x00") {
				return &DSHMCPBridgeError{Code: "invalid_spec", Message: fmt.Sprintf("server %q header %q contains invalid control characters", name, key)}
			}
			if val != "" {
				hasSecrets = true
			}
		}
		if err := validateDSHMCPNonSecretField(name, "url", rawURL, hasSecrets); err != nil {
			return err
		}
	case "stdio":
		cmd := strings.TrimSpace(spec.Command)
		if cmd == "" || strings.ContainsAny(cmd, "\r\n\x00") {
			return &DSHMCPBridgeError{Code: "invalid_spec", Message: fmt.Sprintf("server %q requires a valid command", name)}
		}
		if strings.ContainsRune(spec.Cwd, '\x00') {
			return &DSHMCPBridgeError{Code: "invalid_spec", Message: fmt.Sprintf("server %q cwd contains NUL byte", name)}
		}
		hasSecrets := false
		for k, val := range spec.Env {
			if k == "" || strings.ContainsAny(k, "=\r\n\x00") {
				return &DSHMCPBridgeError{Code: "invalid_spec", Message: fmt.Sprintf("server %q has invalid env key %q", name, k)}
			}
			if strings.ContainsRune(val, '\x00') {
				return &DSHMCPBridgeError{Code: "invalid_spec", Message: fmt.Sprintf("server %q env %q contains NUL byte", name, k)}
			}
			if val != "" {
				hasSecrets = true
			}
		}
		if err := validateDSHMCPNonSecretField(name, "command", cmd, hasSecrets); err != nil {
			return err
		}
		for i, arg := range spec.Args {
			if strings.ContainsRune(arg, '\x00') {
				return &DSHMCPBridgeError{Code: "invalid_spec", Message: fmt.Sprintf("server %q args[%d] contains NUL byte", name, i)}
			}
			if err := validateDSHMCPNonSecretField(name, fmt.Sprintf("args[%d]", i), arg, hasSecrets); err != nil {
				return err
			}
		}
		if spec.Cwd != "" {
			if err := validateDSHMCPNonSecretField(name, "cwd", spec.Cwd, hasSecrets); err != nil {
				return err
			}
		}
	default:
		return &DSHMCPBridgeError{Code: "invalid_spec", Message: fmt.Sprintf("server %q has unsupported transport %q", name, transport)}
	}
	tl := strings.TrimSpace(spec.ToolLoading)
	if tl != "" && tl != "eager" && tl != "on-demand" {
		return &DSHMCPBridgeError{Code: "invalid_spec", Message: fmt.Sprintf("server %q has invalid toolLoading %q", name, tl)}
	}
	return nil
}

type dshBridgeAssets struct {
	dir       string
	patchPath string
	secret    string
}

func dshBridgeTempBase() (string, error) {
	base := os.TempDir()
	if os.Getenv("SPOOL_RUN_ROOT") != "" {
		return base, nil
	}
	var userTag string
	if runtime.GOOS == "windows" || os.Getuid() < 0 {
		raw := strings.TrimSpace(os.Getenv("USERNAME"))
		if raw == "" {
			raw = strings.TrimSpace(os.Getenv("USER"))
		}
		var b strings.Builder
		for _, r := range raw {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
				b.WriteRune(r)
			}
		}
		userTag = b.String()
		if userTag == "" {
			userTag = "user"
		}
	} else {
		userTag = strconv.Itoa(os.Getuid())
	}
	base = filepath.Join(base, "spool-"+userTag, "spool")
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", err
	}
	return base, nil
}

func prepareDSHBridgeAssets() (*dshBridgeAssets, error) {
	base, err := dshBridgeTempBase()
	if err != nil {
		return nil, fmt.Errorf("create DSH MCP bridge temp namespace: %w", err)
	}
	dir, err := os.MkdirTemp(base, "dsh-mcp-bridge.")
	if err != nil {
		return nil, fmt.Errorf("create DSH MCP bridge directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("chmod DSH MCP bridge directory: %w", err)
	}
	files := []struct {
		embedPath string
		name      string
	}{
		{"dshbridge/package.json", "package.json"},
		{"dshbridge/bridge.patch.yml", "bridge.patch.yml"},
		{"dshbridge/index.mjs", "index.mjs"},
	}
	for _, f := range files {
		data, readErr := dshBridgeFS.ReadFile(f.embedPath)
		if readErr != nil {
			_ = os.RemoveAll(dir)
			return nil, fmt.Errorf("read embedded DSH MCP bridge asset %s: %w", f.name, readErr)
		}
		if writeErr := os.WriteFile(filepath.Join(dir, f.name), data, 0o600); writeErr != nil {
			_ = os.RemoveAll(dir)
			return nil, fmt.Errorf("write DSH MCP bridge asset %s: %w", f.name, writeErr)
		}
	}
	var rawSecret [32]byte
	if _, err := rand.Read(rawSecret[:]); err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("generate DSH MCP bridge secret: %w", err)
	}
	return &dshBridgeAssets{
		dir:       dir,
		patchPath: filepath.Join(dir, "bridge.patch.yml"),
		secret:    hex.EncodeToString(rawSecret[:]),
	}, nil
}

func dshBridgeDisposalEvidence(secret string) []byte {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(dshBridgeDisposalMessage))
	return []byte(hex.EncodeToString(mac.Sum(nil)))
}

// 路由移除后的 HTTP 错误不是失效凭据；只信任当前 Host 私有目录中由其桥接签名的标记。
func (h *dshHost) bridgeDisposalConfirmed() bool {
	h.bridgeMu.RLock()
	secret := h.bridgeSecret
	h.bridgeMu.RUnlock()
	if h.bridgeDir == "" || secret == "" {
		return false
	}
	path := filepath.Join(h.bridgeDir, dshBridgeLifecycleFile)
	expected := dshBridgeDisposalEvidence(secret)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(expected)) {
		return false
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	actual, err := io.ReadAll(io.LimitReader(file, int64(len(expected)+1)))
	return err == nil && hmac.Equal(actual, expected)
}

func (h *dshHost) bridgeCall(ctx context.Context, payload any, out any) error {
	if !h.bridgeEnabled {
		return &DSHMCPBridgeError{Code: "bridge_disabled", Message: "DSH MCP bridge is not enabled on this host"}
	}
	client := h.client
	h.bridgeMu.RLock()
	secret := h.bridgeSecret
	h.bridgeMu.RUnlock()
	request, _ := payload.(map[string]any)
	cleanup := request["action"] == "unmount"
	// mux 断开不代表 Host 进程退出；认证的 HTTP 卸载仍需尝试并取得确认。
	if client == nil || client.http == nil || client.origin == nil || client.ctx == nil || !cleanup && client.ctx.Err() != nil || secret == "" {
		return &DSHMCPBridgeError{Code: "host_not_connected", Message: "DSH host client is not connected"}
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal DSH MCP bridge request: %w", err)
	}
	var callCtx context.Context
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		callCtx, cancel = context.WithCancel(ctx)
	} else {
		callCtx, cancel = context.WithTimeout(ctx, dshBridgeDefaultCallTimeout)
	}
	defer cancel()
	if !cleanup {
		stopWatch := context.AfterFunc(client.ctx, cancel)
		defer stopWatch()
	}

	endpoint := client.origin.ResolveReference(&url.URL{Path: dshBridgeRoutePath})
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, endpoint.String(), bytes.NewReader(bodyBytes))
	if err != nil {
		return fmt.Errorf("build DSH MCP bridge request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", client.origin.String())
	req.Header.Set(dshBridgeSecretHeader, secret)
	resp, err := client.http.Do(req)
	if err != nil {
		return &DSHMCPBridgeError{Code: "transport_error", Message: "failed to reach DSH MCP bridge endpoint"}
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return &DSHMCPBridgeError{Code: "transport_error", Message: "failed to read DSH MCP bridge response"}
	}
	var envelope struct {
		OK                bool              `json:"ok"`
		Code              string            `json:"code"`
		Error             string            `json:"error"`
		CleanupUnverified map[string]string `json:"cleanupUnverified"`
	}
	if err := json.Unmarshal(respBody, &envelope); err != nil {
		return &DSHMCPBridgeError{
			Code:    "invalid_response",
			Message: fmt.Sprintf("DSH MCP bridge returned HTTP %d with non-JSON payload", resp.StatusCode),
		}
	}
	if resp.StatusCode != http.StatusOK || !envelope.OK {
		code := envelope.Code
		if code == "" {
			code = fmt.Sprintf("http_%d", resp.StatusCode)
		}
		msg := strings.TrimSpace(envelope.Error)
		if msg == "" {
			msg = fmt.Sprintf("bridge request rejected with HTTP %d", resp.StatusCode)
		}
		return &DSHMCPBridgeError{
			Code:              code,
			Message:           msg,
			CleanupUnverified: envelope.CleanupUnverified,
		}
	}
	if out != nil {
		if err := json.Unmarshal(respBody, out); err != nil {
			return &DSHMCPBridgeError{Code: "invalid_response", Message: "failed to decode DSH MCP bridge payload"}
		}
	}
	return nil
}

func (h *dshHost) handshakeBridge(ctx context.Context) error {
	if !h.bridgeEnabled {
		return nil
	}
	var resp struct {
		BridgeName          string   `json:"bridgeName"`
		BridgeVersion       string   `json:"bridgeVersion"`
		ProtocolVersion     int      `json:"protocolVersion"`
		DSHRuntimeVersion   string   `json:"dshRuntimeVersion"`
		SupportedTransports []string `json:"supportedTransports"`
	}
	if err := h.bridgeCall(ctx, map[string]any{"action": "handshake"}, &resp); err != nil {
		return fmt.Errorf("DSH MCP bridge handshake failed: %w", err)
	}
	if resp.BridgeName != dshBridgeName {
		return &DSHMCPBridgeError{Code: "handshake_mismatch", Message: fmt.Sprintf("unexpected bridge name %q", resp.BridgeName)}
	}
	if resp.BridgeVersion != dshBridgeVersion {
		return &DSHMCPBridgeError{Code: "handshake_mismatch", Message: fmt.Sprintf("unexpected bridge version %q", resp.BridgeVersion)}
	}
	if resp.ProtocolVersion != dshBridgeProtocolVersion {
		return &DSHMCPBridgeError{Code: "handshake_mismatch", Message: fmt.Sprintf("unexpected bridge protocol version %d", resp.ProtocolVersion)}
	}
	if resp.DSHRuntimeVersion != dshBridgeExpectedRuntime {
		return &DSHMCPBridgeError{Code: "handshake_mismatch", Message: fmt.Sprintf("unexpected DSH runtime version %q", resp.DSHRuntimeVersion)}
	}
	if !slices.Contains(resp.SupportedTransports, "streamable-http") || !slices.Contains(resp.SupportedTransports, "stdio") {
		return &DSHMCPBridgeError{Code: "handshake_mismatch", Message: "DSH MCP bridge does not advertise required transports"}
	}
	h.bridgeInfo = DSHMCPBridgeInfo{
		Enabled:             true,
		Ready:               true,
		BridgeName:          resp.BridgeName,
		BridgeVersion:       resp.BridgeVersion,
		ProtocolVersion:     resp.ProtocolVersion,
		DSHRuntimeVersion:   resp.DSHRuntimeVersion,
		SupportedTransports: append([]string(nil), resp.SupportedTransports...),
	}
	return nil
}

type dshBridgeWireSpec struct {
	ServerName                  string            `json:"serverName"`
	Transport                   string            `json:"transport"`
	URL                         string            `json:"url,omitempty"`
	Headers                     map[string]string `json:"headers,omitempty"`
	Command                     string            `json:"command,omitempty"`
	Args                        []string          `json:"args,omitempty"`
	Env                         map[string]string `json:"env,omitempty"`
	Cwd                         string            `json:"cwd,omitempty"`
	ToolLoading                 string            `json:"toolLoading,omitempty"`
	ReuseKey                    string            `json:"reuseKey"`
	StartupTimeoutMs            int               `json:"startupTimeoutMs,omitempty"`
	ToolCallTimeoutMs           int               `json:"toolCallTimeoutMs,omitempty"`
	CloseTimeoutMs              int               `json:"closeTimeoutMs,omitempty"`
	CatalogDescriptionMaxLength int               `json:"catalogDescriptionMaxLength,omitempty"`
}

func (h *dshHost) bridgeSync(ctx context.Context, sessionID string, specs []DSHMCPServerSpec) (DSHMCPBridgeSyncResult, error) {
	wire := make([]dshBridgeWireSpec, 0, len(specs))
	for _, s := range specs {
		tl := strings.TrimSpace(s.ToolLoading)
		if tl == "" {
			tl = "eager"
		}
		var headers map[string]string
		if len(s.Headers) > 0 {
			headers = make(map[string]string, len(s.Headers))
			for k, v := range s.Headers {
				headers[strings.TrimSpace(k)] = v
			}
		}
		wire = append(wire, dshBridgeWireSpec{
			ServerName:                  strings.TrimSpace(s.ServerName),
			Transport:                   strings.TrimSpace(s.Transport),
			URL:                         strings.TrimSpace(s.URL),
			Headers:                     headers,
			Command:                     strings.TrimSpace(s.Command),
			Args:                        s.Args,
			Env:                         s.Env,
			Cwd:                         s.Cwd,
			ToolLoading:                 tl,
			ReuseKey:                    s.ReuseKey(),
			StartupTimeoutMs:            s.StartupTimeoutMs,
			ToolCallTimeoutMs:           s.ToolCallTimeoutMs,
			CloseTimeoutMs:              s.CloseTimeoutMs,
			CatalogDescriptionMaxLength: s.CatalogDescriptionMaxLength,
		})
	}
	var result DSHMCPBridgeSyncResult
	err := h.bridgeCall(ctx, map[string]any{
		"action":    "sync",
		"sessionId": sessionID,
		"servers":   wire,
	}, &result)
	return result, err
}

func (h *dshHost) bridgeStatus(ctx context.Context, sessionID string) (DSHMCPSessionStatus, error) {
	var status DSHMCPSessionStatus
	err := h.bridgeCall(ctx, map[string]any{
		"action":    "status",
		"sessionId": sessionID,
	}, &status)
	return status, err
}

func (h *dshHost) bridgeUnmount(ctx context.Context, sessionID string, force bool) (DSHMCPBridgeUnmountResult, error) {
	var result DSHMCPBridgeUnmountResult
	err := h.bridgeCall(ctx, map[string]any{
		"action":    "unmount",
		"sessionId": sessionID,
		"force":     force,
	}, &result)
	return result, err
}

// ConfigureDSHMCPBridge 设置是否由管理员显式启用 DSH session-scoped MCP 桥接。
// 默认关闭；变更后将在 Host 空闲时生效，活动期间不会静默破坏正在运行的会话。
func (r *DSHRunner) ConfigureDSHMCPBridge(enabled bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mcpBridgeEnabled = enabled
}

// DSHMCPBridgeEnabled 返回当前配置的管理员 MCP 桥接启用状态。
func (r *DSHRunner) DSHMCPBridgeEnabled() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.mcpBridgeEnabled
}

// DSHMCPBridgeStatus 返回桥接状态；未启用时直接返回 Disabled，不额外拉起 Host。
func (r *DSHRunner) DSHMCPBridgeStatus(ctx context.Context) (DSHMCPBridgeInfo, error) {
	if !r.DSHMCPBridgeEnabled() {
		return DSHMCPBridgeInfo{Enabled: false, Ready: false}, nil
	}
	h, release, err := r.acquire(ctx)
	if err != nil {
		return DSHMCPBridgeInfo{Enabled: true, Ready: false}, err
	}
	defer release()
	info := h.bridgeInfo
	r.mu.Lock()
	info.Ready = info.Ready && !h.bridgeDisposed
	r.mu.Unlock()
	info.SupportedTransports = slices.Clone(info.SupportedTransports)
	return info, nil
}

// DSHSyncSessionMCPs 将目标 session 的 MCP 挂载收敛到 specs，按 reuseKey 幂等复用或空闲替换。
func (r *DSHRunner) DSHSyncSessionMCPs(ctx context.Context, sessionID string, specs []DSHMCPServerSpec) (DSHMCPBridgeSyncResult, error) {
	if !r.DSHMCPBridgeEnabled() {
		return DSHMCPBridgeSyncResult{}, &DSHMCPBridgeError{
			Code:    "bridge_disabled",
			Message: "DSH session-scoped MCP bridge is disabled by administrator settings",
		}
	}
	sessionID = strings.TrimSpace(sessionID)
	if !validDSHID(sessionID) {
		return DSHMCPBridgeSyncResult{}, &DSHMCPBridgeError{
			Code:    "invalid_session_id",
			Message: "session ID is invalid",
		}
	}
	seen := make(map[string]struct{}, len(specs))
	for _, spec := range specs {
		if err := validateDSHMCPServerSpec(spec); err != nil {
			return DSHMCPBridgeSyncResult{}, err
		}
		name := strings.TrimSpace(spec.ServerName)
		if _, dup := seen[name]; dup {
			return DSHMCPBridgeSyncResult{}, &DSHMCPBridgeError{
				Code:    "duplicate_server",
				Message: fmt.Sprintf("duplicate serverName %q", name),
			}
		}
		seen[name] = struct{}{}
	}
	releaseSession, err := r.reserveBridgeSession(sessionID, false, false)
	if err != nil {
		return DSHMCPBridgeSyncResult{}, err
	}
	defer releaseSession()
	h, release, err := r.acquireHost(ctx, true)
	if err != nil {
		return DSHMCPBridgeSyncResult{}, err
	}
	defer release()
	result, err := h.bridgeSync(ctx, sessionID, specs)
	if err != nil {
		r.recordBridgeCleanupFailure(sessionID, h, err)
		return DSHMCPBridgeSyncResult{}, err
	}
	return result, nil
}

// DSHSessionMCPStatus 查询指定 session 当前的 MCP 桥接挂载状态。
func (r *DSHRunner) DSHSessionMCPStatus(ctx context.Context, sessionID string) (DSHMCPSessionStatus, error) {
	if !r.DSHMCPBridgeEnabled() {
		return DSHMCPSessionStatus{}, &DSHMCPBridgeError{
			Code:    "bridge_disabled",
			Message: "DSH session-scoped MCP bridge is disabled by administrator settings",
		}
	}
	sessionID = strings.TrimSpace(sessionID)
	if !validDSHID(sessionID) {
		return DSHMCPSessionStatus{}, &DSHMCPBridgeError{
			Code:    "invalid_session_id",
			Message: "session ID is invalid",
		}
	}
	h, release, err := r.acquire(ctx)
	if err != nil {
		return DSHMCPSessionStatus{}, err
	}
	defer release()
	return h.bridgeStatus(ctx, sessionID)
}

// DSHUnmountSessionMCPs 卸载指定 session 上挂载的全部 MCP 服务，并校验传输关闭确认。
// 仅作用于当前已在线且启用了桥接的 Host，即使管理员刚刚关闭桥接开关也仍会卸载旧 Host 上的挂载，
// 且绝不为了卸载而冷启动一个新的 Host。
func (r *DSHRunner) DSHUnmountSessionMCPs(ctx context.Context, sessionID string, force bool) (DSHMCPBridgeUnmountResult, error) {
	sessionID = strings.TrimSpace(sessionID)
	if !validDSHID(sessionID) {
		return DSHMCPBridgeUnmountResult{}, &DSHMCPBridgeError{
			Code:    "invalid_session_id",
			Message: "session ID is invalid",
		}
	}
	releaseSession, err := r.reserveBridgeSession(sessionID, true, force)
	if err != nil {
		return DSHMCPBridgeUnmountResult{}, err
	}
	defer releaseSession()

	h, release, err := r.acquireExistingBridgeHost()
	if err != nil {
		return DSHMCPBridgeUnmountResult{}, err
	}
	if h == nil {
		return DSHMCPBridgeUnmountResult{
			SessionID:      sessionID,
			Unmounted:      []string{},
			CloseConfirmed: true,
		}, nil
	}
	defer release()

	result, err := h.bridgeUnmount(ctx, sessionID, force)
	if err != nil {
		r.recordBridgeCleanupFailure(sessionID, h, err)
		return result, err
	}
	return result, nil
}

// acquireExistingBridgeHost 在持有门闩的前提下检查当前在线 Host 是否承载桥接并递增引用计数。
// 不会冷启动新 Host，也不会与 acquire/retire/Close 的 Host 销毁路径产生竞态。
func (r *DSHRunner) acquireExistingBridgeHost() (*dshHost, func(), error) {
	r.gate.Lock()
	defer r.gate.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, nil, errors.New("DSH runner is closed")
	}
	if r.cleanupErr != nil {
		return nil, nil, r.cleanupErr
	}
	h := r.host
	if h == nil || !h.bridgeEnabled || h.client == nil || h.client.ctx == nil || h.client.ctx.Err() != nil {
		return nil, nil, nil
	}
	select {
	case <-h.done:
		return nil, nil, nil
	default:
	}
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	r.operations.Add(1)
	r.refs++
	var once sync.Once
	release := func() {
		once.Do(func() {
			r.mu.Lock()
			r.refs--
			if r.refs == 0 && !r.closed {
				idle := r.idle
				r.timer = time.AfterFunc(idle, func() { r.retire(h) })
			}
			r.mu.Unlock()
			r.operations.Done()
		})
	}
	return h, release, nil
}

func (r *DSHRunner) reserveBridgeSession(sessionID string, forUnmount, force bool) (func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, &DSHMCPBridgeError{Code: "runner_closed", Message: "DSH runner is closed"}
	}
	if r.cleanupErr != nil {
		return nil, &DSHMCPBridgeError{Code: "cleanup_unverified", Message: r.cleanupErr.Error()}
	}
	if !forUnmount {
		if err := r.bridgeCleanupErr[sessionID]; err != nil {
			var bridgeErr *DSHMCPBridgeError
			if errors.As(err, &bridgeErr) {
				return nil, bridgeErr
			}
			return nil, &DSHMCPBridgeError{Code: "cleanup_unverified", Message: err.Error()}
		}
	}
	checkChat := func(c *dshChat) error {
		if c == nil {
			return nil
		}
		if !forUnmount && c.cleanupErr != nil {
			return &DSHMCPBridgeError{Code: "cleanup_unverified", Message: c.cleanupErr.Error()}
		}
		if !force && c.busy {
			return &DSHMCPBridgeError{Code: "session_busy", Message: fmt.Sprintf("session %q has an active turn", sessionID)}
		}
		return nil
	}
	if chatID, ok := r.sessions[sessionID]; ok {
		if err := checkChat(r.chats[chatID]); err != nil {
			return nil, err
		}
	}
	for _, c := range r.chats {
		if c != nil && c.session == sessionID {
			if err := checkChat(c); err != nil {
				return nil, err
			}
		}
	}
	// force 仅允许在活跃 turn 期间执行强制卸载，不能绕过同 session 正在进行的桥接写操作，
	// 否则 unmount(force=true) 可能抢在冷启动或飞行中的 sync 之前误报 CloseConfirmed=true。
	if r.bridgeBusy[sessionID] > 0 {
		return nil, &DSHMCPBridgeError{Code: "session_busy", Message: fmt.Sprintf("session %q already has a bridge operation in progress", sessionID)}
	}
	if r.bridgeBusy == nil {
		r.bridgeBusy = map[string]int{}
	}
	r.bridgeBusy[sessionID]++
	var once sync.Once
	release := func() {
		once.Do(func() {
			r.mu.Lock()
			if r.bridgeBusy[sessionID] <= 1 {
				delete(r.bridgeBusy, sessionID)
			} else {
				r.bridgeBusy[sessionID]--
			}
			r.mu.Unlock()
		})
	}
	return release, nil
}

func (r *DSHRunner) recordBridgeCleanupFailure(sessionID string, h *dshHost, err error) {
	var bridgeErr *DSHMCPBridgeError
	if !errors.As(err, &bridgeErr) {
		return
	}
	if bridgeErr.Code != "cleanup_unverified" && len(bridgeErr.CleanupUnverified) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if h != nil && r.host != h {
		return
	}
	if r.bridgeCleanupErr == nil {
		r.bridgeCleanupErr = map[string]error{}
	}
	r.bridgeCleanupErr[sessionID] = bridgeErr
	markChat := func(c *dshChat) {
		if c == nil {
			return
		}
		if c.cleanupErr == nil {
			c.cleanupErr = bridgeErr
		} else {
			c.cleanupErr = errors.Join(c.cleanupErr, bridgeErr)
		}
		c.state.Cleanup = "cleanup_unverified"
		c.state.Status = "unavailable"
	}
	if chatID, ok := r.sessions[sessionID]; ok {
		markChat(r.chats[chatID])
	}
	for _, c := range r.chats {
		if c != nil && c.session == sessionID {
			markChat(c)
		}
	}
}

func isBridgeOnlyCleanupError(err error) bool {
	if err == nil {
		return false
	}
	var bridgeErr *DSHMCPBridgeError
	if errors.As(err, &bridgeErr) && err == bridgeErr {
		return true
	}
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		children := multi.Unwrap()
		if len(children) == 0 {
			return false
		}
		for _, child := range children {
			if !isBridgeOnlyCleanupError(child) {
				return false
			}
		}
		return true
	}
	return false
}

// Host 已确认退出后，桥接与子生命周期的未确认状态不再有存活对象；根输入身份错误仍保留。
func remainingDSHCleanupAfterHostExit(err error) error {
	if err == nil {
		return nil
	}
	switch err.(type) {
	case *DSHMCPBridgeError, *dshSubagentCleanupError, *dshPolicyCleanupError:
		return nil
	}
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		var remaining []error
		for _, child := range multi.Unwrap() {
			if child = remainingDSHCleanupAfterHostExit(child); child != nil {
				remaining = append(remaining, child)
			}
		}
		return errors.Join(remaining...)
	}
	return err
}

func (r *DSHRunner) clearBridgeCleanupStateLocked() {
	// 仅在已确认旧 Host 终止后执行，仍在使用的 Skill 文件不能提前删除。
	for _, cleanup := range r.retainedLibrary {
		cleanup()
	}
	r.retainedLibrary = nil
	clear(r.bridgeCleanupErr)
	for _, chat := range r.chats {
		if chat == nil {
			continue
		}
		chat.mcpMounted = false
		if chat.cleanupErr == nil {
			continue
		}
		chat.cleanupErr = remainingDSHCleanupAfterHostExit(chat.cleanupErr)
		if chat.cleanupErr == nil {
			chat.state.Cleanup = ""
			chat.state.Status = "disconnected"
		}
	}
}
