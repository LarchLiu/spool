package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

type adminStartupFixture struct {
	enabled atomic.Bool
	writes  atomic.Int32
	blocked atomic.Bool
	fail    atomic.Bool
	before  func(context.Context) error
}

func (fixture *adminStartupFixture) host() AdminHost {
	return AdminHost{
		DesktopSettings: true,
		StartupGet: func(ctx context.Context) (bool, error) {
			return fixture.enabled.Load(), ctx.Err()
		},
		StartupSet: func(ctx context.Context, enabled, expected bool, apply func(func() error) error) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if fixture.before != nil {
				if err := fixture.before(ctx); err != nil {
					return err
				}
			}
			if fixture.enabled.Load() != expected {
				return errors.New("settings_changed")
			}
			return apply(func() error {
				if err := ctx.Err(); err != nil {
					return err
				}
				fixture.writes.Add(1)
				if fixture.fail.Load() {
					return errors.New("system registration failed at /private/fixture with secret-token")
				}
				if !fixture.blocked.Load() {
					fixture.enabled.Store(enabled)
				}
				return nil
			})
		},
	}
}

func readAdminStartupFixture(t *testing.T, f adminCodeModeFixture) map[string]any {
	t.Helper()
	value, err := f.call(t.Context(), "startup.get", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	state := value.(map[string]any)
	if state["scope"] != "host_desktop" || len(state["revision"].(string)) != 64 {
		t.Fatalf("invalid startup state: %+v", state)
	}
	return state
}

func TestAdminStartupReadSupportAndDedicatedRevision(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	state := readAdminStartupFixture(t, f)
	if state["supported"] != false || state["enabled"] != false {
		t.Fatalf("headless startup was advertised: %+v", state)
	}
	if _, err := f.call(t.Context(), "startup.set", map[string]any{"enabled": true, "revision": state["revision"], "request_id": "headless-startup"}); err == nil {
		t.Fatal("headless startup write accepted")
	}
	ordinary, err := f.service.adminSettings()
	if err != nil {
		t.Fatal(err)
	}
	native := &adminStartupFixture{}
	f.service.ConfigureAdminHost(native.host())
	state = readAdminStartupFixture(t, f)
	if state["supported"] != true || state["enabled"] != false {
		t.Fatalf("native startup support missing: %+v", state)
	}
	before := state["revision"]
	native.enabled.Store(true)
	state = readAdminStartupFixture(t, f)
	if state["enabled"] != true || state["revision"] == before {
		t.Fatal("system edit did not invalidate startup revision")
	}
	after, _ := f.service.adminSettings()
	if after["revision"] != ordinary["revision"] {
		t.Fatal("startup changed the revision contract of unrelated settings")
	}
	status, err := f.call(t.Context(), "status", map[string]any{})
	if err != nil || status.(map[string]any)["startup_supported"] != true || native.writes.Load() != 0 {
		t.Fatalf("support query performed a write or omitted support: %+v %v", status, err)
	}
	f.service.ConfigureAdminHost(AdminHost{StartupGet: native.host().StartupGet})
	if state := readAdminStartupFixture(t, f); state["supported"] != false {
		t.Fatal("partial native callbacks advertised startup support")
	}
}

func TestAdminStartupTransportToggleAndIdempotency(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	native := &adminStartupFixture{}
	f.service.ConfigureAdminHost(native.host())
	before, _ := f.service.Store.Settings()
	for _, enabled := range []bool{true, false} {
		state := readAdminStartupFixture(t, f)
		request := "startup-enable"
		if !enabled {
			request = "startup-disable"
		}
		args := map[string]any{"enabled": enabled, "revision": state["revision"], "request_id": request}
		writesBefore := native.writes.Load()
		value, err := f.execute(t, "startup.set", args, func(p *chatmodel.ApprovalRequest) approvalInput {
			for _, text := range []string{"current_startup", "new_startup", "host_desktop", "auto_start"} {
				if !strings.Contains(p.Detail, text) {
					t.Fatalf("startup approval omitted %q: %s", text, p.Detail)
				}
			}
			if native.writes.Load() != writesBefore {
				t.Fatal("system changed before approval")
			}
			return approvalInput{Allow: true}
		}, enabled)
		if err != nil {
			t.Fatal(err)
		}
		operation := f.wait(t, adminOperationID(t, value))
		if operation.Status != "succeeded" {
			t.Fatalf("startup operation failed: %+v", operation)
		}
		var result map[string]any
		if err := json.Unmarshal(operation.Result, &result); err != nil || result["enabled"] != enabled || result["scope"] != "host_desktop" {
			t.Fatalf("operation did not report actual system state: %+v %v", result, err)
		}
		repeat, err := f.call(t.Context(), "startup.set", args)
		if err != nil || adminOperationID(t, repeat) != operation.ID {
			t.Fatalf("idempotent retry changed operation: %+v %v", repeat, err)
		}
		args["enabled"] = !enabled
		if _, err := f.call(t.Context(), "startup.set", args); err == nil {
			t.Fatal("request_id was reused with different startup arguments")
		}
	}
	if native.enabled.Load() || native.writes.Load() != 2 {
		t.Fatalf("startup toggle was not applied exactly once: %v %d", native.enabled.Load(), native.writes.Load())
	}
	if after, _ := f.service.Store.Settings(); after != before {
		t.Fatal("startup modified service auto_start or other settings")
	}
}

func TestAdminStartupSchemaDeclineAndStaleApproval(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	native := &adminStartupFixture{}
	f.service.ConfigureAdminHost(native.host())
	state := readAdminStartupFixture(t, f)
	for _, args := range []map[string]any{
		{"revision": state["revision"], "request_id": "missing-enabled"},
		{"enabled": false, "request_id": "missing-revision"},
		{"enabled": false, "revision": state["revision"]},
		{"enabled": "false", "revision": state["revision"], "request_id": "string-enabled"},
		{"enabled": false, "revision": state["revision"], "request_id": "unknown", "path": "/fixture"},
	} {
		if _, err := f.call(t.Context(), "startup.set", args); err == nil {
			t.Fatalf("invalid startup schema accepted: %+v", args)
		}
	}
	args := map[string]any{"enabled": true, "revision": state["revision"], "request_id": "declined"}
	if _, err := f.execute(t, "startup.set", args, func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{Allow: false} }, false); err == nil {
		t.Fatal("declined startup operation was accepted")
	}
	settings, _ := f.service.adminSettings()
	args["request_id"], args["revision"] = "wrong-revision", settings["revision"]
	if _, err := f.call(t.Context(), "startup.set", args); err == nil {
		t.Fatal("ordinary settings revision authorized a startup change")
	}
	args["request_id"], args["revision"] = "manual-change", state["revision"]
	if _, err := f.execute(t, "startup.set", args, func(*chatmodel.ApprovalRequest) approvalInput {
		native.enabled.Store(true)
		return approvalInput{Allow: true}
	}, false); err == nil {
		t.Fatal("manual startup edit during approval was overwritten")
	}
	state = readAdminStartupFixture(t, f)
	args["request_id"], args["revision"], args["enabled"] = "appearance-change", state["revision"], false
	if _, err := f.execute(t, "startup.set", args, func(*chatmodel.ApprovalRequest) approvalInput {
		if err := f.service.Store.SaveUIPreferences("", UIPreferences{"dark", "ja"}); err != nil {
			t.Fatal(err)
		}
		return approvalInput{Allow: true}
	}, false); err == nil {
		t.Fatal("host appearance edit did not invalidate startup approval")
	}
	if native.writes.Load() != 0 {
		t.Fatal("rejected startup operation reached native setter")
	}
	var count int
	if err := f.service.Store.db.QueryRow(`SELECT count(*) FROM admin_operations`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("rejected startup operation was reserved: %d %v", count, err)
	}
}

func TestAdminStartupExecutionGuardAndRedactedFailure(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"native-error", "unapplied", "changed-at-execution", "revoked-at-execution", "settings-at-execution", "replaced-at-execution"} {
		t.Run(scenario, func(t *testing.T) {
			f := newAdminCodeModeFixture(t)
			native := &adminStartupFixture{}
			switch scenario {
			case "native-error":
				native.fail.Store(true)
			case "unapplied":
				native.blocked.Store(true)
			case "changed-at-execution":
				native.before = func(context.Context) error { native.enabled.Store(true); return nil }
			case "settings-at-execution":
				native.before = func(context.Context) error {
					return f.service.Store.SaveUIPreferences("", UIPreferences{"dark", "ja"})
				}
			case "replaced-at-execution":
				native.before = func(context.Context) error {
					f.service.ConfigureAdminHost((&adminStartupFixture{}).host())
					return nil
				}
			case "revoked-at-execution":
				native.before = func(ctx context.Context) error {
					_, err := f.service.Store.db.ExecContext(ctx, `UPDATE user_administrators SET enabled=0 WHERE user_id=?`, f.user.ID)
					return err
				}
			}
			f.service.ConfigureAdminHost(native.host())
			state := readAdminStartupFixture(t, f)
			value, err := f.execute(t, "startup.set", map[string]any{"enabled": true, "revision": state["revision"], "request_id": scenario}, func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{Allow: true} }, false)
			if err != nil {
				t.Fatal(err)
			}
			operation := f.wait(t, adminOperationID(t, value))
			if operation.Status != "failed" {
				t.Fatalf("failed native operation reported success: %+v", operation)
			}
			if strings.Contains(string(operation.Result), "/private/fixture") || strings.Contains(string(operation.Result), "secret-token") {
				t.Fatalf("native diagnostics leaked into operation: %s", operation.Result)
			}
			if strings.Contains(scenario, "execution") && native.writes.Load() != 0 {
				t.Fatal("execution guard did not prevent a startup write")
			}
		})
	}
}

func TestAdminStartupChineseDiscovery(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	for _, query := range []string{"开机自启", "启动项"} {
		raw, _ := json.Marshal(map[string]any{"query": query, "include_schema": true})
		result, err := f.app.searchCodeMode(f.grant, raw)
		if err != nil {
			t.Fatal(err)
		}
		found := map[string]bool{}
		for _, capability := range result.Capabilities {
			found[capability.ID] = true
			if capability.InputSchema == nil {
				t.Fatal("startup discovery omitted the requested schema")
			}
		}
		for _, id := range []string{"admin.settings.startup.get", "admin.settings.startup.set"} {
			if !found[id] {
				t.Fatalf("Chinese query %q did not discover %s: %+v", query, id, result)
			}
		}
	}
}

func TestAdminStartupExecutionResourcesRejectContentionPromptly(t *testing.T) {
	t.Parallel()
	for _, resource := range []string{"settings-lock", "host-lock", "database-connection"} {
		t.Run(resource, func(t *testing.T) {
			f := newAdminCodeModeFixture(t)
			native := &adminStartupFixture{}
			host := native.host()
			set := host.StartupSet
			elapsed := make(chan time.Duration, 1)
			failures := make(chan error, 1)
			host.StartupSet = func(ctx context.Context, enabled, expected bool, apply func(func() error) error) error {
				switch resource {
				case "settings-lock":
					f.service.Store.settingsMu.Lock()
					defer f.service.Store.settingsMu.Unlock()
				case "host-lock":
					f.service.adminHostMu.Lock()
					defer f.service.adminHostMu.Unlock()
				case "database-connection":
					conn, err := f.service.Store.db.Conn(ctx)
					if err != nil {
						return err
					}
					defer conn.Close()
				}
				started := time.Now()
				err := set(ctx, enabled, expected, apply)
				elapsed <- time.Since(started)
				failures <- err
				return err
			}
			f.service.ConfigureAdminHost(host)
			state := readAdminStartupFixture(t, f)
			value, err := f.execute(t, "startup.set", map[string]any{"enabled": true, "revision": state["revision"], "request_id": resource}, func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{Allow: true} }, false)
			if err != nil {
				t.Fatal(err)
			}
			operation := f.wait(t, adminOperationID(t, value))
			if operation.Status != "failed" || native.writes.Load() != 0 {
				t.Fatalf("busy resource reached startup write: %+v writes=%d", operation, native.writes.Load())
			}
			failure := <-failures
			if resource == "database-connection" {
				if !errors.Is(failure, context.DeadlineExceeded) {
					t.Fatalf("occupied connection did not respect the validation deadline: %v", failure)
				}
			} else if failure == nil || !strings.Contains(failure.Error(), "busy") {
				t.Fatalf("contended lock did not fail promptly as busy: %v", failure)
			}
			select {
			case duration := <-elapsed:
				// 留出调度余量，同时捕获旧实现长达三分钟的 UI 等待。
				if duration > time.Second {
					t.Fatalf("busy startup validation blocked the UI for %s", duration)
				}
			default:
				t.Fatal("execution did not reach the native callback")
			}
		})
	}
}

func TestAdminStartupExecutionProtectsAuthorizationSettingsAndHostThroughWrite(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	native := &adminStartupFixture{}
	host := native.host()
	set := host.StartupSet
	settingsWritten := make(chan error, 1)
	host.StartupSet = func(ctx context.Context, enabled, expected bool, apply func(func() error) error) error {
		return set(ctx, enabled, expected, func(write func() error) error {
			return apply(func() error {
				if f.service.Store.settingsMu.TryLock() {
					f.service.Store.settingsMu.Unlock()
					return errors.New("settings protection ended before the system write")
				}
				if f.service.adminHostMu.TryLock() {
					f.service.adminHostMu.Unlock()
					return errors.New("host replacement was possible during the system write")
				}
				go func() { settingsWritten <- f.service.Store.SaveUIPreferences("", UIPreferences{"dark", "ja"}) }()
				// 超过校验期限后连接仍被保护区持有，撤权写入不能提前提交。
				writer, cancel := context.WithTimeout(ctx, 2*adminStartupValidationTimeout)
				defer cancel()
				_, err := f.service.Store.db.ExecContext(writer, `UPDATE user_administrators SET enabled=0 WHERE user_id=?`, f.user.ID)
				if !errors.Is(err, context.DeadlineExceeded) {
					return errors.New("authorization write crossed the startup protection")
				}
				select {
				case <-settingsWritten:
					return errors.New("settings write crossed the startup protection")
				default:
				}
				return write()
			})
		})
	}
	f.service.ConfigureAdminHost(host)
	state := readAdminStartupFixture(t, f)
	value, err := f.execute(t, "startup.set", map[string]any{"enabled": true, "revision": state["revision"], "request_id": "protected-write"}, func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{Allow: true} }, false)
	if err != nil {
		t.Fatal(err)
	}
	if operation := f.wait(t, adminOperationID(t, value)); operation.Status != "succeeded" || native.writes.Load() != 1 {
		t.Fatalf("protected startup write failed: %+v writes=%d", operation, native.writes.Load())
	}
	if err := authorizeAdminQuery(t.Context(), f.service.Store.db.QueryRowContext, f.grant.identity); err != nil {
		t.Fatalf("concurrent authorization change committed during startup write: %v", err)
	}
	// 保护区结束后并发配置写入恢复，不能泄漏连接或设置锁。
	select {
	case err := <-settingsWritten:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("settings write remained blocked after startup completed")
	}
}

func TestAdminStartupCanceledProtectionKeepsConnectionUntilWriteReturns(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	f.service.ConfigureAdminHost((&adminStartupFixture{}).host())
	before, err := f.service.readAdminOperationSettings(t.Context(), "startup.set")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err = f.service.applyAdminStartup(ctx, f.grant.identity, before, f.service.adminHostSnapshot(), func() error {
		cancel()
		writer, stop := context.WithTimeout(t.Context(), 2*adminStartupValidationTimeout)
		defer stop()
		conn, err := f.service.Store.db.Conn(writer)
		if conn != nil {
			conn.Close()
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("cancellation released the connection inside a native write: %v", err)
		}
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("native cancellation was lost: %v", err)
	}
	if _, err := f.service.Store.Settings(); err != nil {
		t.Fatalf("canceled protection leaked its connection: %v", err)
	}
}

func TestAdminStartupHostGenerationInvalidatesRevisionAndReadback(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	native := &adminStartupFixture{}
	f.service.ConfigureAdminHost(native.host())
	first := readAdminStartupFixture(t, f)
	f.service.ConfigureAdminHost(native.host())
	second := readAdminStartupFixture(t, f)
	if first["revision"] == second["revision"] {
		t.Fatal("replacing a host with the same state preserved a stale revision")
	}
	if _, err := f.call(t.Context(), "startup.set", map[string]any{"enabled": true, "revision": first["revision"], "request_id": "old-host"}); err == nil {
		t.Fatal("old host revision accepted a startup write")
	}

	var replacementReads atomic.Int32
	replacement := (&adminStartupFixture{}).host()
	get := replacement.StartupGet
	replacement.StartupGet = func(ctx context.Context) (bool, error) { replacementReads.Add(1); return get(ctx) }
	host := native.host()
	set := host.StartupSet
	host.StartupSet = func(ctx context.Context, enabled, expected bool, apply func(func() error) error) error {
		if err := set(ctx, enabled, expected, apply); err != nil {
			return err
		}
		f.service.ConfigureAdminHost(replacement)
		return nil
	}
	f.service.ConfigureAdminHost(host)
	state := readAdminStartupFixture(t, f)
	value, err := f.execute(t, "startup.set", map[string]any{"enabled": true, "revision": state["revision"], "request_id": "replaced-before-readback"}, func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{Allow: true} }, false)
	if err != nil {
		t.Fatal(err)
	}
	operation := f.wait(t, adminOperationID(t, value))
	if operation.Status != "failed" || !strings.Contains(string(operation.Result), "settings_changed") || native.writes.Load() != 1 || replacementReads.Load() != 0 {
		t.Fatalf("old operation read a replacement host or reported completion: %+v writes=%d replacement_reads=%d", operation, native.writes.Load(), replacementReads.Load())
	}
}

func TestAdminStartupRejectsHostReplacementDuringRead(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	host := (&adminStartupFixture{}).host()
	host.StartupGet = func(context.Context) (bool, error) {
		f.service.ConfigureAdminHost((&adminStartupFixture{}).host())
		return false, nil
	}
	f.service.ConfigureAdminHost(host)
	if _, err := f.call(t.Context(), "startup.get", map[string]any{}); err == nil || !strings.Contains(err.Error(), "settings_changed") {
		t.Fatalf("inconsistent host read was returned as a usable revision: %v", err)
	}
}

func TestAdminStartupPlanModeAndRevocationDuringApproval(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"plan", "revoked"} {
		t.Run(scenario, func(t *testing.T) {
			f := newAdminCodeModeFixture(t)
			native := &adminStartupFixture{}
			f.service.ConfigureAdminHost(native.host())
			state := readAdminStartupFixture(t, f)
			_, err := f.execute(t, "startup.set", map[string]any{"enabled": true, "revision": state["revision"], "request_id": scenario}, func(*chatmodel.ApprovalRequest) approvalInput {
				if scenario == "plan" {
					f.app.restrictAgentMCPWrites(f.m.config, f.grant.turn)
				} else if _, err := f.service.Store.db.Exec(`UPDATE user_administrators SET enabled=0 WHERE user_id=?`, f.user.ID); err != nil {
					t.Fatal(err)
				}
				return approvalInput{Allow: true}
			}, false)
			if err == nil || native.writes.Load() != 0 {
				t.Fatalf("restricted startup operation executed: writes=%d err=%v", native.writes.Load(), err)
			}
		})
	}
}
