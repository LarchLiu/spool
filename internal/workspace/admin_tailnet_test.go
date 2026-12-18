package workspace

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	chatmodel "spool/internal/model"
	"spool/internal/tailnet"
)

func TestAdminTailnetLoginRequiresAppliedHostnameAndPort(t *testing.T) {
	t.Parallel()
	for _, enabled := range []bool{false, true} {
		name := "disabled-login-only"
		if enabled {
			name = "enabled-ingress"
		}
		t.Run(name, func(t *testing.T) {
			f := newAdminCodeModeFixture(t)
			var opened, logins atomic.Int32
			options := make(chan tailnet.Options, 10)
			const address = "https://login.tailscale.com/a/approved-runtime"
			f.service.openTailnet = func(ctx context.Context, _ string, input tailnet.Options, report func(tailnet.Status)) (tailnetConnection, error) {
				opened.Add(1)
				options <- input
				report(tailnet.Status{State: "NeedsLogin", AuthURL: address})
				<-ctx.Done()
				return nil, ctx.Err()
			}
			f.service.openTailnetLogin = func(_ context.Context, _ string, input tailnet.Options, _ func(tailnet.Status)) (tailnetLoginConnection, error) {
				opened.Add(1)
				options <- input
				return &testTailnetLoginConnection{login: func(context.Context) (string, error) {
					logins.Add(1)
					return address, nil
				}, close: func() {}}, nil
			}
			if enabled {
				adminSettingsWrite(t, f, "update", map[string]any{"patch": map[string]any{"tsnet_enabled": true}}, true)
				adminSettingsWrite(t, f, "service.apply", map[string]any{"target": "tsnet"}, true)
			}
			adminSettingsWrite(t, f, "tailscale.login", nil, true)
			<-options
			for _, field := range []string{"hostname", "port"} {
				if err := f.service.UpdateSettings(func(v *Settings) error {
					if field == "hostname" {
						v.TSNetHostname = "new-approved-host"
					} else {
						v.TSNetPort = 9443
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				// 原生公开接口保留历史行为，管理员入口必须拒绝未应用的节点身份。
				if got, err := f.service.TSNetLoginURL(t.Context()); err != nil || got != address {
					t.Fatalf("native login behavior changed: %q %v", got, err)
				}
				beforeOpened, beforeLogins := opened.Load(), logins.Load()
				settings, err := f.service.adminSettings()
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.call(t.Context(), "tailscale.login", map[string]any{"request_id": "unapplied-" + field, "revision": settings["revision"]}); err == nil || !strings.Contains(err.Error(), "target=tsnet") {
					t.Fatalf("administrator used a stale %s: %v", field, err)
				}
				if opened.Load() != beforeOpened || logins.Load() != beforeLogins {
					t.Fatal("unapplied login opened or reauthenticated a node")
				}
				f.app.liveMu.Lock()
				pending := f.app.live[f.grant.chat].PendingApproval
				f.app.liveMu.Unlock()
				if pending != nil {
					t.Fatal("unapplied node reached administrator confirmation")
				}
				adminSettingsWrite(t, f, "service.apply", map[string]any{"target": "tsnet"}, true)
				operation := adminSettingsWrite(t, f, "tailscale.login", nil, true)
				if !strings.Contains(string(operation.Result), address) {
					t.Fatal("applied node did not return its login link")
				}
				actual, saved := <-options, Settings{}
				saved, err = f.service.Store.Settings()
				if err != nil || actual.Hostname != saved.TSNetHostname || actual.Port != saved.TSNetPort {
					t.Fatalf("login did not use approved identity: %+v %+v %v", actual, saved, err)
				}
			}
		})
	}
}

func TestAdminTailnetLoginRechecksRuntimeAfterApproval(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	f.service.openTailnet = func(ctx context.Context, _ string, _ tailnet.Options, report func(tailnet.Status)) (tailnetConnection, error) {
		report(tailnet.Status{State: "NeedsLogin", AuthURL: "https://login.tailscale.com/a/runtime-check"})
		<-ctx.Done()
		return nil, ctx.Err()
	}
	adminSettingsWrite(t, f, "update", map[string]any{"patch": map[string]any{"tsnet_enabled": true}}, true)
	adminSettingsWrite(t, f, "service.apply", map[string]any{"target": "tsnet"}, true)
	waitTailnet(t, f.service, func(status ServiceStatus) bool { return status.TSNet.State == "NeedsLogin" })
	settings, err := f.service.adminSettings()
	if err != nil {
		t.Fatal(err)
	}
	value, err := f.execute(t, "tailscale.login", map[string]any{"request_id": "runtime-changed-during-approval", "revision": settings["revision"]}, func(*chatmodel.ApprovalRequest) approvalInput {
		f.service.mu.Lock()
		other := f.service.activeSettings
		other.TSNetHostname = "unapproved-runtime"
		f.service.startTailnetLocked(other)
		f.service.mu.Unlock()
		return approvalInput{Allow: true}
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	operation := f.wait(t, adminOperationID(t, value))
	if operation.Status != "failed" || !strings.Contains(string(operation.Result), "target=tsnet") || strings.Contains(string(operation.Result), "login_url") {
		t.Fatalf("changed runtime escaped the execution check: %+v", operation)
	}
}
