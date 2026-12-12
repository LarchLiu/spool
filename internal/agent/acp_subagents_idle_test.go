package agent

import (
	"context"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func TestACPSubagentsIdleTimerHonorsActivityAndPermissions(t *testing.T) {
	log := &acpObservedLog{}
	p, _ := observedProcess(t, ACPChatHooks{OnEvent: log.emit})
	r := acpTestRunner(t)
	id := chatmodel.NewID()
	p.observer.r, p.observer.chatID = r, id
	r.mu.Lock()
	r.chats[id] = &acpChat{process: p, idleSince: time.Now()}
	r.mu.Unlock()
	r.SetIdleTimeout(35 * time.Millisecond)
	subagentUpdate(t, p, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","state":{"state":"running"}}`)
	select {
	case <-p.ctx.Done():
		t.Fatal("idle timer killed confirmed running child")
	case <-time.After(70 * time.Millisecond):
	}
	subagentUpdate(t, p, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","state":{"state":"requires_action"}}`)
	select {
	case <-p.ctx.Done():
		t.Fatal("requires_action was treated as idle")
	case <-time.After(70 * time.Millisecond):
	}
	prepared := p.observer.preparePermission(t.Context(), testACPPermission("child", "tool"), 200)
	subagentUpdate(t, p, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","state":{"state":"idle"}}`)
	select {
	case <-p.ctx.Done():
		t.Fatal("pending permission was reaped")
	case <-time.After(70 * time.Millisecond):
	}
	prepared.Done()
	select {
	case <-p.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("idle process wasn't reaped after permissions settled")
	}
}

func TestACPSubagentsIdleTimerDeadlineChangesAndStop(t *testing.T) {
	log := &acpObservedLog{}
	p, _ := observedProcess(t, ACPChatHooks{OnEvent: log.emit})
	r := acpTestRunner(t)
	id := chatmodel.NewID()
	p.observer.r, p.observer.chatID = r, id
	r.mu.Lock()
	r.chats[id] = &acpChat{process: p, idleSince: time.Now()}
	r.mu.Unlock()
	r.SetIdleTimeout(time.Second)
	for i := 0; i < 20; i++ {
		done := make(chan struct{})
		go func() { p.observer.activity(); close(done) }()
		r.SetIdleTimeout(time.Second)
		<-done
	}
	started := make(chan struct{})
	p.observer.hooks.Approve = func(ctx context.Context, _ ACPPermissionRequest) (chatmodel.ApprovalResponse, error) {
		close(started)
		<-ctx.Done()
		return chatmodel.ApprovalResponse{}, ctx.Err()
	}
	subagentUpdate(t, p, "root", `{"sessionUpdate":"subagent_update","sessionId":"child","state":{"state":"unknown"}}`)
	prepared := p.observer.preparePermission(t.Context(), testACPPermission("child", "background"), 200)
	finished := make(chan struct{})
	go func() { _, _ = prepared.Run(); prepared.Done(); close(finished) }()
	<-started
	r.Stop(id)
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("idle Stop retained background approval")
	}
	if p.ctx.Err() == nil {
		t.Fatal("idle Stop didn't stop owned process")
	}
}
