package agent

import (
	"testing"
	"time"
)

func TestDSHCompactWaitRejectsRunningFalseMaintenance(t *testing.T) {
	f, r := newCompactProtocolFixture(t)
	f.commands.f.mu.Lock()
	f.maintenance = true
	f.commands.f.mu.Unlock()
	if dshWaitIdle(t.Context(), r.host.client, "source-session", time.Second) == nil {
		t.Fatal("running=false was mistaken for maintenance completion")
	}
	f.commands.f.mu.Lock()
	f.maintenance = false
	f.commands.f.mu.Unlock()
	if err := dshWaitIdle(t.Context(), r.host.client, "source-session", time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestDSHCompactFollowDrainsLongStream(t *testing.T) {
	f, r := newCompactProtocolFixture(t)
	f.noiseEvents = 512
	q := dshMetadataRequest(f.commands.f)
	result, err := r.Compact(t.Context(), q, "/compact", nil)
	if err != nil || result.Status != "completed" || r.host.client.ctx.Err() != nil {
		t.Fatalf("follow overflow or unconfirmed result: %+v %v", result, err)
	}
	if dshCountRPC(f.commands.f, "commands/execute") != 1 {
		t.Fatal("compact was replayed")
	}
}

func TestDSHCompactCleanupUnverifiedBlocksOnlyOwnedChat(t *testing.T) {
	f, r := newCompactProtocolFixture(t)
	f.cancelFailure = true
	q := dshMetadataRequest(f.commands.f)
	result, err := r.Compact(t.Context(), q, "/compact", nil)
	if err == nil || result.Status != "unknown" || result.HistoryStatus != "unverified" || result.AgentState == nil || result.AgentState.Cleanup != "cleanup_unverified" {
		t.Fatalf("cleanup falsely verified: %+v %v", result, err)
	}
	if _, err := r.Compact(t.Context(), q, "/compact", nil); err == nil {
		t.Fatal("cleanup-unverified chat accepted new write")
	}
	if dshCountRPC(f.commands.f, "commands/execute") != 1 || r.host.client.ctx.Err() != nil {
		t.Fatal("cleanup replayed or closed shared host")
	}
	f.commands.metadata.add("other-session", 2, nil)
	other := q
	other.ChatID, other.NativeSessionID = "other-chat", "other-session"
	if _, _, err := r.Commands(t.Context(), other); err != nil {
		t.Fatal("another chat was blocked by owned cleanup failure", err)
	}
}
