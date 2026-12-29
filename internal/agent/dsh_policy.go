package agent

import (
	"bytes"
	"context"
	"crypto/rand"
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
	"time"

	chatmodel "spool/internal/model"
)

//go:embed dshbridge/policy.mjs dshbridge/package.json
var dshPolicyFS embed.FS

const dshPolicySecretEnv = "SPOOL_DSH_POLICY_SECRET"

type dshPolicyAttempt struct {
	sessionID string
	lease     string
}

type dshPolicyCleanupError struct{ err error }

func (e *dshPolicyCleanupError) Error() string { return "DSH workflow cleanup is unconfirmed" }
func (e *dshPolicyCleanupError) Unwrap() error { return e.err }

func (r *DSHRunner) markPolicyCleanup(chat *dshChat, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if chat == nil {
		return
	}
	if errors.Is(err, errDSHEphemeralCleanupUnverified) {
		// 独立内存 Host 未确认退出，不能用共享 Host 的退出清除此门控。
		chat.cleanupErr = errors.Join(chat.cleanupErr, err)
	} else {
		chat.cleanupErr = errors.Join(chat.cleanupErr, &dshPolicyCleanupError{err: err})
	}
	chat.state.Cleanup, chat.state.Status = "cleanup_unverified", "unavailable"
}

func dshNeedsPolicy(q AgentRequest) bool {
	return q.SystemPrompt != "" || q.DSHNoTools || q.NotesOnly || q.ReapAfterTurn
}

func dshNeedsMemory(q AgentRequest) bool {
	return q.SummaryOnly || q.NotesOnly && q.ephemeralMeetingSession()
}

func validateDSHPolicy(q AgentRequest) error {
	if err := validateMeetingNotesRequest(q); err != nil {
		return err
	}
	if q.MeetingReceiver != "" || len(q.WritableDirectories) > 0 || q.StageReadOnly && !q.NotesOnly && !q.DSHNoTools && !q.SummaryOnly {
		return errors.New("DSH cannot confirm this file isolation policy; no input was submitted")
	}
	if q.SummaryOnly || q.NotesOnly || q.DSHNoTools {
		if q.MCP != nil || len(q.Library.MCPs) > 0 || len(q.Library.Skills) > 0 || len(q.Attachments) > 0 || len(q.Files) > 0 {
			return errors.New("DSH no-tools workflows cannot use resources or attachments")
		}
	}
	if q.SummaryOnly && (q.NativeSessionID != "" || q.NativeSessionPath != "" || q.SystemPrompt == "") {
		return errors.New("DSH summaries require a fresh session and a trusted system prompt")
	}
	return nil
}

// Preflight 不创建原生会话，不提交输入；已有来源始终校验，执行策略另需检查空闲归属。
func (r *DSHRunner) Preflight(ctx context.Context, q AgentRequest) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if q.Backend != chatmodel.BackendDSH {
		return errors.New("invalid DSH workflow backend")
	}
	if err := validateDSHPolicy(q); err != nil {
		return err
	}
	cwd, err := WorkingDirectory(q.WorkingDirectory)
	if err != nil {
		return err
	}
	if q.NativeSessionID != "" && !validDSHID(q.NativeSessionID) {
		return errors.New("invalid DSH workflow session identity")
	}
	if err := q.checkBeforeTranscript(ctx); err != nil {
		return err
	}
	if dshNeedsMemory(q) {
		// 内存预检也创建自有进程；与 Close 互斥准入并等待本次清理结束。
		r.mu.Lock()
		if r.closed || r.ephemeralCleanupErr != nil {
			err := r.ephemeralCleanupErr
			if err == nil {
				err = errors.New("DSH runner is closed")
			}
			r.mu.Unlock()
			return err
		}
		r.operations.Add(1)
		r.mu.Unlock()
		defer r.operations.Done()
		err := r.preflightDSHEphemeral(ctx, q)
		if errors.Is(err, errDSHEphemeralCleanupUnverified) {
			r.mu.Lock()
			r.ephemeralCleanupErr = errors.Join(r.ephemeralCleanupErr, err)
			r.mu.Unlock()
		}
		return err
	}
	h, unref, err := r.acquire(ctx)
	if err != nil {
		return err
	}
	defer unref()
	if dshNeedsPolicy(q) {
		if err := h.handshakePolicy(ctx); err != nil {
			return err
		}
		if q.NativeSessionID != "" {
			if err := h.inspectPolicy(ctx, q, cwd); err != nil {
				return err
			}
		}
	} else if q.NativeSessionID != "" {
		// 运行中只被动复验来源、目录与归档状态，不检查空闲归属或占用当前执行槽。
		if _, err := dshSourceSnapshot(ctx, h.client, q.NativeSessionID, cwd, 1, false); err != nil {
			return err
		}
	}
	return q.checkBeforeTranscript(ctx)
}

func prepareDSHPolicyAssets() (*dshBridgeAssets, error) {
	base, err := dshBridgeTempBase()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(base, "dsh-policy.")
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(dir)
		}
	}()
	for _, name := range []string{"policy.mjs", "package.json"} {
		body, err := dshPolicyFS.ReadFile("dshbridge/" + name)
		if err != nil {
			return nil, err
		}
		if err = os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
			return nil, err
		}
	}
	patch := filepath.Join(dir, "policy.patch.yml")
	if err = os.WriteFile(patch, []byte("- insert:\n    - name: ./policy.mjs\n"), 0o600); err != nil {
		return nil, err
	}
	var secret [32]byte
	if _, err = rand.Read(secret[:]); err != nil {
		return nil, err
	}
	ok = true
	return &dshBridgeAssets{dir: dir, patchPath: patch, secret: hex.EncodeToString(secret[:])}, nil
}

func (h *dshHost) policyAvailable() bool {
	return h != nil && h.policyEnabled && h.policySecret != "" && h.client != nil && h.client.http != nil && h.client.origin != nil
}

// 只接收 companion 的固定错误码和旧版的标准异常类别，不回显任意原生错误文本。
func dshPolicyReason(reason string) string {
	switch reason {
	case "RequestTooLarge", "InvalidRequest", "InvalidLease", "InvalidSessionIdentity", "InvalidPolicy", "InvalidDirectory",
		"SessionAlreadyOwned", "OwnershipUnavailable", "SessionNotIdle", "LeaseConflict", "DirectoryMismatch", "ExecutionModeMismatch", "ForeignSession",
		"NoToolsUnconfirmed", "OwnershipUnconfirmed", "CleanupUnconfirmed", "DisposalUnconfirmed", "OwnerDisposed", "UnsupportedOperation",
		"OwnerCheckFailed", "PresetResolutionFailed", "PresetMountFailed", "SessionCreateFailed", "SessionResumeFailed", "SessionDisposeFailed",
		"Error", "TypeError", "RangeError", "SyntaxError", "AbortError", "UnknownError":
		return reason
	default:
		return "UnknownError"
	}
}

func (h *dshHost) policyCall(ctx context.Context, payload map[string]any, out any) error {
	action, _ := payload["action"].(string)
	switch action {
	case "handshake", "inspect", "prepare", "release":
	default:
		action = "unknown"
	}
	failure := func(message string) error { return fmt.Errorf("DSH execution policy %s (action=%s)", message, action) }
	if !h.policyAvailable() {
		return failure("is unavailable")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return failure("request could not be encoded")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	endpoint := h.client.origin.ResolveReference(&url.URL{Path: "/api/spool/execution-policy"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return failure("request could not be created")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", h.client.origin.String())
	req.Header.Set("X-Spool-Policy-Secret", h.policySecret)
	response, err := h.client.http.Do(req)
	if err != nil {
		return failure("transport is unconfirmed")
	}
	defer response.Body.Close()
	body, err = io.ReadAll(io.LimitReader(response.Body, 512<<10))
	if err != nil {
		return failure("response is unavailable")
	}
	var envelope struct {
		OK     bool   `json:"ok"`
		Reason string `json:"reason"`
	}
	decodeErr := json.Unmarshal(body, &envelope)
	if decodeErr != nil || response.StatusCode != http.StatusOK || !envelope.OK {
		reason := "UnknownError"
		if decodeErr == nil {
			reason = dshPolicyReason(envelope.Reason)
		}
		return fmt.Errorf("DSH execution policy could not be confirmed (action=%s, HTTP %d, reason=%s)", action, response.StatusCode, reason)
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return failure("response is invalid")
		}
	}
	return nil
}

func (h *dshHost) handshakePolicy(ctx context.Context) error {
	var result struct {
		Runtime  string `json:"runtimeVersion"`
		Protocol int    `json:"protocol"`
		NoTools  bool   `json:"noTools"`
		Prompt   bool   `json:"trustedPrompt"`
		Reap     bool   `json:"reap"`
	}
	if err := h.policyCall(ctx, map[string]any{"action": "handshake"}, &result); err != nil {
		return err
	}
	if result.Runtime != dshBridgeExpectedRuntime || result.Protocol != 1 || !result.NoTools || !result.Prompt || !result.Reap {
		return errors.New("DSH execution policy protocol is unsupported")
	}
	return nil
}

// inspectPolicy 只观察 cold/live 身份，不激活 Agent；实际 prepare 仍重新核验。
func (h *dshHost) inspectPolicy(ctx context.Context, q AgentRequest, cwd string) error {
	if !validDSHID(q.NativeSessionID) {
		return errors.New("invalid DSH workflow session identity")
	}
	var inspected struct {
		SessionID string `json:"sessionId"`
		Eligible  bool   `json:"eligible"`
	}
	if err := h.policyCall(ctx, map[string]any{"action": "inspect", "sessionId": q.NativeSessionID, "cwd": cwd,
		"noTools": q.DSHNoTools || q.NotesOnly}, &inspected); err != nil {
		return err
	}
	if inspected.SessionID != q.NativeSessionID || !inspected.Eligible {
		return errors.New("DSH workflow owner is unavailable")
	}
	// 先用 projections 拒绝旧／未知格式，再被动 follow；不触发迁移或接管。
	if _, err := dshSourceSnapshot(ctx, h.client, q.NativeSessionID, cwd, 1, false); err != nil {
		return err
	}
	state, err := dshReadSubagentState(ctx, h.client, q.NativeSessionID)
	if err != nil || state.Running || dshQueueHasWork(state.Queue) || len(state.PendingInput) != 0 {
		return errors.New("DSH workflow session is not idle")
	}
	return nil
}

func dshPolicyLease(q AgentRequest) string {
	if q.InputID != "" {
		return q.InputID
	}
	return q.TurnID
}

func (h *dshHost) preparePolicy(ctx context.Context, q AgentRequest, sessionID, cwd string) (string, error) {
	lease := dshPolicyLease(q)
	if !validDSHID(lease) {
		return "", errors.New("DSH workflow requires an internal input identity")
	}
	if !h.policyAvailable() {
		return "", errors.New("DSH execution policy is unavailable")
	}
	create := sessionID == ""
	if create {
		// 在发送前分配身份，响应丢失时也只能释放本次身份和 lease。
		sessionID = "session-" + chatmodel.NewID()
	} else if !validDSHID(sessionID) {
		return "", errors.New("invalid DSH workflow session identity")
	}
	payload := map[string]any{"action": "prepare", "sessionId": sessionID, "lease": lease, "cwd": cwd, "systemPrompt": q.SystemPrompt,
		"noTools": q.DSHNoTools || q.NotesOnly, "reap": q.ReapAfterTurn}
	if create {
		payload["create"] = true
	}
	var result struct {
		SessionID string `json:"sessionId"`
		Lease     string `json:"lease"`
		NoTools   bool   `json:"noTools"`
		Reap      bool   `json:"reap"`
		Prompt    bool   `json:"systemPrompt"`
	}
	if err := h.policyCall(ctx, payload, &result); err != nil {
		return sessionID, err
	}
	if result.SessionID != sessionID || result.Lease != lease ||
		result.NoTools != (q.DSHNoTools || q.NotesOnly) || result.Reap != q.ReapAfterTurn || result.Prompt != (q.SystemPrompt != "") {
		return sessionID, errors.New("DSH workflow ownership or policy is unconfirmed")
	}
	return result.SessionID, nil
}

// releasePolicyAttempt 只清理当前 reservation 的 prepare 尝试；失败仍保留 chat 门控。
func (r *DSHRunner) releasePolicyAttempt(h *dshHost, q AgentRequest, chat *dshChat) error {
	r.mu.Lock()
	attempt := chat.policyAttempt
	if attempt == nil || attempt.lease != dshPolicyLease(q) {
		r.mu.Unlock()
		return nil
	}
	chat.policyAttempt = nil
	r.mu.Unlock()
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := h.releasePolicy(cleanupCtx, q, attempt.sessionID); err != nil {
		r.markPolicyCleanup(chat, err)
		return err
	}
	return nil
}

func (h *dshHost) releasePolicy(ctx context.Context, q AgentRequest, sessionID string) error {
	var result struct {
		SessionID string `json:"sessionId"`
		Lease     string `json:"lease"`
		Released  bool   `json:"released"`
	}
	if err := h.policyCall(ctx, map[string]any{"action": "release", "sessionId": sessionID, "lease": dshPolicyLease(q), "reap": q.ReapAfterTurn}, &result); err != nil {
		return err
	}
	if result.SessionID != sessionID || result.Lease != dshPolicyLease(q) || !result.Released {
		return errors.New("DSH workflow cleanup is unconfirmed")
	}
	return nil
}
