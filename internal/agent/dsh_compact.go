package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"
)

const dshCompactTimeout = 10 * time.Minute

// wait 的 idle 观察 maintenance 收敛；state.running 本身不包含维护任务。
func dshWaitIdle(ctx context.Context, c *dshClient, id string, timeout time.Duration) error {
	var value struct {
		Reason string `json:"reason"`
		State  struct {
			Cursor  *int64 `json:"cursor"`
			Running *bool  `json:"running"`
		} `json:"state"`
	}
	args := dshArgs(map[string]any{"sessionId": id, "timeoutMs": timeout.Milliseconds(), "maxMessages": 1})
	if err := c.call(ctx, "session/wait", args, &value); err != nil {
		return err
	}
	if value.Reason != "idle" || value.State.Cursor == nil || *value.State.Cursor < -1 || *value.State.Cursor > dshMaxSafeInteger || value.State.Running == nil || *value.State.Running {
		return errors.New("DSH maintenance is not confirmed idle")
	}
	return nil
}

func (r *DSHRunner) cancelMaintenance(c *dshClient, id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.call(ctx, "session/cancel", dshArgs(map[string]any{"sessionId": id}), nil); err != nil {
		return err
	}
	for {
		var state dshSessionState
		if err := c.call(ctx, "session/state", dshArgs(map[string]any{"sessionId": id}), &state); err != nil {
			return err
		}
		for _, item := range state.Queue {
			if err := c.call(ctx, "session/updateQueue", dshArgs(map[string]any{"sessionId": id, "itemId": item.ID, "action": map[string]any{"kind": "remove"}}), nil); err != nil {
				return err
			}
		}
		if err := dshWaitIdle(ctx, c, id, 500*time.Millisecond); err == nil {
			if err := c.call(ctx, "session/state", dshArgs(map[string]any{"sessionId": id}), &state); err != nil {
				return err
			}
			if !state.Running && len(state.Queue) == 0 && len(state.PendingInput) == 0 {
				// 再用完整 schema 校验，损坏／缺字段的 state 不能证明清理完成。
				return dshCommandIdle(ctx, c, id, false)
			}
		}
		select {
		case <-ctx.Done():
			return errors.New("DSH maintenance cancellation is unconfirmed")
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// Compact 使用独立执行入口；短控制路径不能绕过 operation 协商执行维护。
func (r *DSHRunner) Compact(parent context.Context, q AgentRequest, command string, started func()) (result DSHCommandResult, err error) {
	result.Status, result.HistoryStatus = "failed", "unverified"
	ctx, cancel := context.WithTimeout(parent, dshCompactTimeout)
	defer cancel()
	lease, err := r.directorySession(ctx, q)
	if err != nil {
		return result, err
	}
	defer lease.release()
	ctx, h := lease.ctx, lease.host
	stream, _, err := r.activateSession(ctx, q, lease.chat, h.client)
	if err != nil {
		return result, err
	}
	// 始终消费 active follow，确认从独立固定快照读取，不依赖此流的增量完整性。
	drainCtx, stopDrain := context.WithCancel(ctx)
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for {
			if stream.next(drainCtx, nil) != nil {
				if drainCtx.Err() == nil {
					cancel()
				}
				return
			}
		}
	}()
	defer func() { stopDrain(); stream.close(); <-drained }()
	attempted, quiescent := false, false
	defer func() {
		settled := quiescent
		if attempted && !quiescent {
			cleanupErr := r.cancelMaintenance(h.client, q.NativeSessionID)
			settled = cleanupErr == nil
			if cleanupErr != nil {
				r.mu.Lock()
				lease.chat.cleanupErr = cleanupErr
				lease.chat.state.Cleanup, lease.chat.state.Status = "cleanup_unverified", "unavailable"
				r.mu.Unlock()
				result.Status = "unknown"
				err = errors.Join(err, cleanupErr)
			}
		}
		// 错误、取消也可能已经替换历史。独立 context 不继承取消信号。
		if attempted && result.HistoryStatus != "confirmed" {
			readCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
			defer stop()
			if lease.check(readCtx, false) == nil {
				if _, _, readErr := dshCompactHistory(readCtx, h.client, q.NativeSessionID); readErr == nil && settled {
					result.HistoryStatus = "confirmed"
				}
			}
		} else if !attempted && ctx.Err() != nil {
			result.Status = "stopped"
		}
		result.AgentState = r.Snapshot(q.ChatID)
		if result.Text == "" {
			switch result.Status {
			case "stopped":
				result.Text = "Context compaction stopped."
			case "unknown":
				result.Text = "Context compaction result is unknown; the native history may have changed."
			default:
				result.Text = "Context compaction failed; the native history may have changed."
			}
		}
	}()
	if err = lease.check(ctx, false); err != nil {
		return result, err
	}
	descriptors, err := r.refreshCommands(ctx, q, h)
	if err != nil {
		return result, err
	}
	skills, err := dshReadSkills(ctx, h.client, q.NativeSessionID)
	if err != nil {
		return result, err
	}
	line, name, spec, _, err := dshControlLine(strings.TrimSpace(command), descriptors, skills)
	if err != nil {
		return result, err
	}
	if spec.definitionID != dshCompactDefinition {
		return result, fmt.Errorf("%w: this command is not compact", ErrDSHCommandRejected)
	}
	if err = dshCommandIdle(ctx, h.client, q.NativeSessionID, true); err != nil {
		return result, err
	}
	if err = dshWaitIdle(ctx, h.client, q.NativeSessionID, time.Second); err != nil {
		return result, err
	}
	before, err := dshPassiveSnapshot(ctx, h.client, q.NativeSessionID, 1)
	if err != nil {
		return result, err
	}
	if err = lease.check(ctx, false); err != nil {
		return result, err
	}
	if started != nil {
		started()
	}
	attempted = true
	result.Status = "unknown"
	var receipt struct {
		CommandID string                 `json:"commandId"`
		Result    dshNativeCommandResult `json:"result"`
	}
	if err = h.client.callWithTimeout(ctx, "commands/execute", map[string]any{"agentId": q.NativeSessionID, "line": line, "submittedAttachments": []any{}}, &receipt, dshCompactTimeout); err != nil {
		return result, err
	}
	if !validDSHID(receipt.CommandID) || receipt.Result.Kind != "success" && receipt.Result.Kind != "error" || receipt.Result.Kind == "error" && receipt.Result.Text == nil {
		return result, errors.New("DSH compact receipt is unconfirmed")
	}
	result.CommandID = receipt.CommandID
	if err = dshWaitIdle(ctx, h.client, q.NativeSessionID, 5*time.Second); err != nil {
		return result, err
	}
	quiescent = true
	records, err := dshConfirmedCompactJournal(ctx, h.client, q.NativeSessionID, before.Cursor, name, line, receipt.CommandID, receipt.Result)
	if err != nil {
		return result, err
	}
	if err = lease.check(ctx, false); err != nil {
		return result, err
	}
	_, _, projectionErr := projectDSHHistory(q.NativeSessionID, records)
	if projectionErr == nil {
		result.HistoryStatus = "confirmed"
	}
	if receipt.Result.Kind == "error" {
		result.Status = "failed"
		if receipt.Result.Text != nil && *receipt.Result.Text == "Compaction cancelled." {
			result.Status = "stopped"
		}
		return result, errors.Join(errors.New("DSH compact failed"), projectionErr)
	}
	result.Status = "completed"
	result.Text = "Context compaction completed."
	if receipt.Result.SourceEventSeq == nil {
		result.Text = "No compactable history yet."
	}
	// 已关联的原生成功与历史投影失败分开呈现，只能重读历史，不能重放命令。
	return result, projectionErr
}

// appendLogOnly 可在 execute 返回、maintenance idle 后才可读；只重读固定快照，
// 不重放 compact。确认窗口与短命令一致，并受调用者取消约束。
func dshConfirmedCompactJournal(ctx context.Context, c *dshClient, id string, before int64, name, line, commandID string, expected dshNativeCommandResult) ([]dshRecord, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		records, _, err := dshCompactJournal(ctx, c, id)
		if err != nil {
			return nil, err
		}
		err = dshConfirmCompact(records, before, name, line, commandID, expected)
		if err == nil {
			return records, nil
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("DSH compact journal is unconfirmed; command was not retried: %w", errors.Join(err, ctx.Err()))
		case <-ticker.C:
		}
	}
}

func dshCompactJournal(ctx context.Context, c *dshClient, id string) ([]dshRecord, dshFollowFrame, error) {
	opening, err := dshPassiveSnapshot(ctx, c, id, 1000)
	if err != nil {
		return nil, opening, err
	}
	records, err := dshHistoryRecords(ctx, c, id, opening)
	return records, opening, err
}

func dshCompactHistory(ctx context.Context, c *dshClient, id string) ([]dshRecord, dshFollowFrame, error) {
	records, opening, err := dshCompactJournal(ctx, c, id)
	if err == nil {
		_, _, err = projectDSHHistory(id, records)
	}
	return records, opening, err
}

// 关联日志只读取字段，不公开或保存摘要正文。
func dshConfirmCompact(records []dshRecord, before int64, name, line, id string, expected dshNativeCommandResult) error {
	bad := func() error { return errors.New("DSH compact journal does not confirm the result") }
	run, done, start, summary, end := int64(-1), int64(-1), int64(-1), int64(-1), int64(-1)
	compactionID := ""
	summaryIndex := -1
	var shadowed []int64
	var startSeq, endSeq int64
	for index, record := range records {
		e := record.Event
		if e.Seq <= before {
			continue
		}
		if e.Type == "command/run" || e.Type == "command/done" {
			var data struct {
				CommandID string  `json:"commandId"`
				Name      string  `json:"name"`
				Args      *string `json:"args"`
				dshNativeCommandResult
			}
			if json.Unmarshal(e.Data, &data) != nil {
				return bad()
			}
			if data.CommandID != id {
				continue
			}
			if e.Type == "command/run" {
				if run >= 0 || data.Name != name || data.Args == nil || *data.Args != line[len(name)+1:] {
					return bad()
				}
				run = e.Seq
			} else {
				if done >= 0 || !reflect.DeepEqual(data.dshNativeCommandResult, expected) {
					return bad()
				}
				done = e.Seq
			}
		}
		if e.Type != "compaction/start" && e.Type != "compaction/summary" && e.Type != "compaction/end" {
			continue
		}
		var data struct {
			CommandID    string          `json:"sourceCommandId"`
			CompactionID string          `json:"compactionId"`
			Turn         json.RawMessage `json:"turn"`
			Error        *string         `json:"error"`
			Shadowed     []int64         `json:"shadowedSeqs"`
			Range        struct {
				Start int64 `json:"start"`
				End   int64 `json:"end"`
			} `json:"shadowedRange"`
		}
		if json.Unmarshal(e.Data, &data) != nil {
			return bad()
		}
		if data.CommandID != id {
			continue
		}
		if data.CompactionID == "" {
			return bad()
		}
		if e.Type == "compaction/start" {
			if start >= 0 || !bytes.Equal(bytes.TrimSpace(data.Turn), []byte("null")) {
				return bad()
			}
			start, compactionID = e.Seq, data.CompactionID
		} else if data.CompactionID != compactionID {
			return bad()
		} else if e.Type == "compaction/summary" {
			if summary >= 0 || len(data.Shadowed) == 0 {
				return bad()
			}
			summary, summaryIndex, shadowed = e.Seq, index, data.Shadowed
			startSeq, endSeq = data.Range.Start, data.Range.End
		} else {
			if end >= 0 || !bytes.Equal(bytes.TrimSpace(data.Turn), []byte("null")) || expected.Kind == "success" && data.Error != nil {
				return bad()
			}
			end = e.Seq
		}
	}
	if run < 0 || done <= run {
		return bad()
	}
	if expected.Kind == "error" {
		if start >= 0 && (end <= start || done <= end) {
			return bad()
		}
		return nil
	}
	if expected.SourceEventSeq == nil {
		if expected.Text == nil || *expected.Text != "No compactable history yet." || start >= 0 || summary >= 0 || end >= 0 {
			return bad()
		}
		return nil
	}
	if !dshSafeNumber(*expected.SourceEventSeq) || summary != *expected.SourceEventSeq || start <= run || summary <= start || end <= summary || done <= end || summaryIndex+1 >= len(records) {
		return bad()
	}
	replacement := records[summaryIndex+1].Event
	if replacement.Type != "user/message" || replacement.Seq <= summary || replacement.Seq >= end {
		return bad()
	}
	var data struct {
		Source struct {
			Kind         string `json:"kind"`
			CompactionID string `json:"compactionId"`
			CommandID    string `json:"sourceCommandId"`
		} `json:"source"`
	}
	var op struct {
		Op    string `json:"op"`
		Start int64  `json:"startSeq"`
		End   int64  `json:"endSeq"`
	}
	var refs []int64
	if json.Unmarshal(replacement.Data, &data) != nil || json.Unmarshal(replacement.SurfaceOp, &op) != nil || json.Unmarshal(replacement.SourceEventSeqs, &refs) != nil || data.Source.Kind != "compact-checkpoint" || data.Source.CompactionID != compactionID || data.Source.CommandID != id || op.Op != "replace" || op.Start != startSeq || op.End != endSeq {
		return bad()
	}
	// 原生 replacement 同时引用事务 start、summary 和被遮蔽 surface；
	// 前两者是 log-only 关联，不属于 shadowedSeqs。
	set := map[int64]bool{start: true, summary: true}
	for _, seq := range shadowed {
		if !dshSafeNumber(seq) || seq >= start || set[seq] {
			return bad()
		}
		set[seq] = true
	}
	if len(refs) != len(set) {
		return bad()
	}
	for _, seq := range refs {
		if !set[seq] {
			return bad()
		}
		delete(set, seq)
	}
	if len(set) != 0 {
		return bad()
	}
	return nil
}
