package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"

	chatmodel "spool/internal/model"
)

type dshRemoteEvent struct {
	Type    string          `json:"type"`
	Event   string          `json:"event"`
	EventID string          `json:"eventId"`
	AgentID string          `json:"agentId"`
	Request json.RawMessage `json:"request"`
}

func (r *DSHRunner) events(h *dshHost, stream *dshStream, clientID string) {
	c := stream.client
	defer stream.close()
	active := map[string]context.CancelFunc{}
	var activeMu sync.Mutex
	var tasks sync.WaitGroup
	defer func() {
		activeMu.Lock()
		for _, cancel := range active {
			cancel()
		}
		activeMu.Unlock()
		tasks.Wait()
	}()
	// 活动请求只在这个事件 generation 内有效，断线后不重发旧批准。
	for {
		var event dshRemoteEvent
		if err := stream.next(c.ctx, &event); err != nil {
			if c.ctx.Err() == nil {
				c.fail(errors.New("DSH interaction stream ended"))
			}
			return
		}
		if event.Type == "cancel" {
			activeMu.Lock()
			if cancel := active[event.EventID]; cancel != nil {
				cancel()
				delete(active, event.EventID)
			}
			activeMu.Unlock()
			continue
		}
		if event.Type == "emit" {
			continue
		}
		if event.Type != "waterfall" || !validDSHID(event.EventID) || !validDSHID(event.AgentID) {
			c.fail(errors.New("DSH invalid remote event"))
			return
		}
		activeMu.Lock()
		full, duplicate := len(active) >= 256, active[event.EventID] != nil
		activeMu.Unlock()
		if full || duplicate {
			c.fail(errors.New("DSH pending request limit or duplicate event"))
			return
		}
		r.mu.Lock()
		owner := r.sessions[event.AgentID]
		chat := r.chats[owner]
		var approve chatmodel.ApprovalHandler
		var childOwner *dshChildOwnership
		turnCtx := c.ctx
		if chat != nil && chat.busy && chat.session == event.AgentID {
			approve = chat.approve
			if chat.turnCtx != nil {
				turnCtx = chat.turnCtx
			}
		}
		// 子会话即使已登记，也必须在协程内重新核验来源和父 catalog；缓存不是授权。
		r.mu.Unlock()
		ctx, cancel := context.WithCancel(turnCtx)
		stop := context.AfterFunc(c.ctx, cancel)
		activeMu.Lock()
		active[event.EventID] = cancel
		activeMu.Unlock()
		tasks.Add(1)
		go func(event dshRemoteEvent, approve chatmodel.ApprovalHandler, childOwner *dshChildOwnership, ctx context.Context, cancel context.CancelFunc, stop func() bool) {
			defer tasks.Done()
			defer func() { activeMu.Lock(); delete(active, event.EventID); activeMu.Unlock() }()
			defer cancel()
			defer stop()
			// 若尚未命中 root 或已登记子会话，则在协程内按活跃 root 的父 catalog + Host
			// validateAddress 现场核验归属，绝不把未知/跨聊天/旧 generation 子会话投给前台。
			var childCancel context.CancelFunc
			var childStop func() bool
			if approve == nil {
				resolvedApprove, resolvedTurnCtx, resolvedChild := r.resolveChildForEvent(ctx, c, event.AgentID)
				if resolvedApprove != nil && resolvedChild != nil {
					approve = resolvedApprove
					childOwner = resolvedChild
					if resolvedTurnCtx != nil && resolvedTurnCtx != ctx {
						// 保留原始回合身份，同时让 Host/event 取消仍能撤回子审批。
						eventCtx := ctx
						ctx, childCancel = context.WithCancel(resolvedTurnCtx)
						childStop = context.AfterFunc(eventCtx, childCancel)
						if eventCtx.Err() != nil {
							childCancel()
						}
					}
				}
			}
			if childCancel != nil {
				defer childCancel()
			}
			if childStop != nil {
				defer childStop()
			}
			outcome := map[string]any{"kind": "next"}
			if approve != nil {
				value, err := r.answerDSHEvent(ctx, c, event, approve, childOwner)
				if err != nil {
					outcome = map[string]any{"kind": "rejected", "error": map[string]any{"name": "Error", "message": "DSH interaction could not be answered"}}
				} else if value != nil {
					outcome = map[string]any{"kind": "result", "value": value}
				}
			}
			// Host cancel 或 generation 结束后，不接受这个旧答案。
			if ctx.Err() != nil {
				return
			}
			if err := c.call(ctx, "$events/result", map[string]any{"clientId": clientID, "eventId": event.EventID, "outcome": outcome}, nil); err != nil {
				c.fail(errors.New("DSH interaction result is unconfirmed"))
			}
		}(event, approve, childOwner, ctx, cancel, stop)
	}
}
func (r *DSHRunner) answerDSHEvent(ctx context.Context, c *dshClient, event dshRemoteEvent, approve chatmodel.ApprovalHandler, children ...*dshChildOwnership) (any, error) {
	var child *dshChildOwnership
	if len(children) > 0 {
		child = children[0]
	}
	if child != nil {
		originalApprove := approve
		approve = func(ctx context.Context, form chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
			if err := r.checkChildInteraction(ctx, c, event.AgentID, child); err != nil {
				return chatmodel.ApprovalResponse{}, err
			}
			response, err := originalApprove(ctx, form)
			if err != nil {
				return chatmodel.ApprovalResponse{}, err
			}
			if err := r.checkChildInteraction(ctx, c, event.AgentID, child); err != nil {
				return chatmodel.ApprovalResponse{}, err
			}
			return response, nil
		}
	}
	switch event.Event {
	case "approval/request":
		var request struct {
			ToolName string `json:"toolName"`
			CallID   string `json:"callId"`
			Reason   string `json:"reason"`
		}
		if json.Unmarshal(event.Request, &request) != nil || request.ToolName == "" {
			return "unavailable", nil
		}
		detail := request.Reason
		// 原生审批只给 callId；从同一会话的持久 tool/call 取得准确参数再展示。
		// 子 Agent 审批必须通过 kind:"subagent" 地址读取，绝不回落为 root session。
		if request.CallID != "" {
			var (
				history DSHHistory
				err     error
			)
			if child != nil {
				history, err = dshSubagentHistory(ctx, c, child.parentSessionID, event.AgentID, child.mode)
			} else {
				history, err = dshHistory(ctx, c, event.AgentID)
			}
			if err != nil {
				return "unavailable", nil
			}
			found := false
			for _, part := range history.Parts {
				if part.ID == request.CallID && part.Kind == "tool_use" {
					detail = part.Text
					if request.Reason != "" {
						detail += "\n" + request.Reason
					}
					found = true
					break
				}
			}
			if !found {
				return "unavailable", nil
			}
		}
		title := request.ToolName
		if child != nil {
			if tag := dshSubagentLabel(child); tag != "" {
				title = "Subagent (" + tag + "): " + request.ToolName
			} else {
				title = "Subagent: " + request.ToolName
			}
		}
		form := chatmodel.ApprovalRequest{ID: "dsh:" + event.EventID, Title: title, Detail: detail, Kind: "permission", DefaultToNo: true, Decisions: []chatmodel.ApprovalDecision{{ID: "allow", Label: "Allow once", Kind: "approve"}, {ID: "deny", Label: "Reject", Kind: "deny"}}}
		response, err := approve(ctx, form)
		if err != nil {
			return "unavailable", err
		}
		response, err = form.NormalizeResponse(response)
		if err != nil {
			return "unavailable", err
		}
		if response.Allow {
			return "allowed-once", nil
		}
		return "rejected", nil
	case "user-questions/request":
		return dshAnswerQuestions(ctx, c, event, approve, child)
	default:
		return nil, nil
	}
}

type dshQuestion struct {
	ID       string `json:"id"`
	Question string `json:"question"`
	Detail   string `json:"detail"`
	Options  []struct {
		Label       string `json:"label"`
		Description string `json:"description"`
	} `json:"options"`
	MultiSelect bool `json:"multiSelect"`
	Intent      *struct {
		Kind    string `json:"kind"`
		Approve string `json:"approve"`
		Reject  string `json:"reject"`
	} `json:"intent"`
}

func dshAnswerQuestions(ctx context.Context, c *dshClient, event dshRemoteEvent, approve chatmodel.ApprovalHandler, children ...*dshChildOwnership) (any, error) {
	var child *dshChildOwnership
	if len(children) > 0 {
		child = children[0]
	}
	var request struct {
		Questions []dshQuestion `json:"questions"`
		Wait      *struct {
			CallID string `json:"callId"`
			Timed  bool   `json:"timed"`
		} `json:"wait"`
		Timeout *struct {
			ID string `json:"id"`
		} `json:"timeout"`
	}
	if json.Unmarshal(event.Request, &request) != nil || len(request.Questions) == 0 || len(request.Questions) > 64 {
		return nil, errors.New("DSH questions are invalid")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// 仅正在展示的当前回合回答者 attach；普通恢复/历史读取不会暂停计时器。
	if request.Wait != nil && request.Wait.Timed {
		wait, err := c.open(ctx, "userQuestions/attachWait", map[string]any{"agentId": event.AgentID, "callId": request.Wait.CallID})
		if err != nil {
			return nil, err
		}
		defer wait.close()
		var initial struct {
			RemainingMS float64 `json:"remainingMs"`
		}
		if err = wait.next(ctx, &initial); err != nil {
			return nil, err
		}
		// attach 持有前台 wait；不调用 holdTimeout 修改用户设置。
	}
	if request.Timeout != nil {
		watch, err := c.open(ctx, "userQuestions/watchTimeout", map[string]any{"agentId": event.AgentID, "id": request.Timeout.ID})
		if err != nil {
			return nil, err
		}
		defer watch.close()
		var initial struct {
			RemainingMS float64 `json:"remainingMs"`
			Held        bool    `json:"held"`
		}
		if err = watch.next(ctx, &initial); err != nil {
			return nil, err
		}
		// Another client can hold or extend the native deadline after this
		// snapshot. Keep consuming updates; only the Host's $events cancel can
		// revoke the question without racing a newer held / remainingMs state.
		watchCtx, stopWatch := context.WithCancel(ctx)
		watchDone := make(chan struct{})
		go func() {
			defer close(watchDone)
			for {
				var update struct {
					RemainingMS float64 `json:"remainingMs"`
					Held        bool    `json:"held"`
				}
				if err := watch.next(watchCtx, &update); err != nil {
					if !errors.Is(err, io.EOF) {
						cancel()
					}
					return
				}
			}
		}()
		defer func() { stopWatch(); <-watchDone }()
	}
	title := "Questions"
	if child != nil {
		if tag := dshSubagentLabel(child); tag != "" {
			title = "Subagent (" + tag + "): Questions"
		} else {
			title = "Subagent: Questions"
		}
	}
	form := chatmodel.ApprovalRequest{ID: "dsh:" + event.EventID, Title: title, Kind: "elicitation", Decisions: []chatmodel.ApprovalDecision{{ID: "submit", Label: "Submit", Kind: "submit"}, {ID: "cancel", Label: "Cancel", Kind: "cancel"}}}
	seen := map[string]bool{}
	for i, q := range request.Questions {
		if q.ID == "" || seen[q.ID] {
			return nil, errors.New("DSH question identity is invalid")
		}
		seen[q.ID] = true
		field := chatmodel.ApprovalField{Name: strconv.Itoa(i), Label: q.Question, Description: q.Detail, Type: "string", Required: true, AllowOther: q.Intent == nil}
		if q.MultiSelect {
			field.Type = "array"
		}
		for _, option := range q.Options {
			field.Options = append(field.Options, chatmodel.ApprovalOption{Value: option.Label, Label: option.Label, Description: option.Description})
		}
		if q.Intent != nil {
			field.AllowOther = false
		}
		form.Fields = append(form.Fields, field)
	}
	response, err := approve(ctx, form)
	if err != nil {
		return nil, err
	}
	response, err = form.NormalizeResponse(response)
	if err != nil {
		return nil, err
	}
	answers := []map[string]any{}
	for i, q := range request.Questions {
		selected := []string{}
		custom := ""
		value := response.Content[strconv.Itoa(i)]
		if !response.Allow {
			if q.Intent != nil && q.Intent.Kind == "approval" {
				selected = append(selected, q.Intent.Reject)
			} else {
				return nil, errors.New("DSH questions were cancelled")
			}
		} else {
			values := []string{}
			switch v := value.(type) {
			case string:
				values = append(values, v)
			case []any:
				for _, item := range v {
					if text, ok := item.(string); ok {
						values = append(values, text)
					}
				}
			case []string:
				values = v
			default:
				return nil, fmt.Errorf("DSH question %d has no answer", i)
			}
			for _, text := range values {
				known := false
				for _, option := range q.Options {
					if option.Label == text {
						known = true
						break
					}
				}
				if known {
					selected = append(selected, text)
				} else {
					custom = strings.TrimSpace(custom + " " + text)
				}
			}
		}
		answer := map[string]any{"id": q.ID, "selected": selected}
		if custom != "" {
			answer["custom"] = custom
		}
		answers = append(answers, answer)
	}
	return map[string]any{"answers": answers}, nil
}
