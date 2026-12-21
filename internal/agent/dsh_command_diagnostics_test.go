package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"testing"
)

func TestDSHCommandDiscoveryDiagnostics(t *testing.T) {
	for _, scenario := range []string{"source", "skills", "private-error", "success"} {
		t.Run(scenario, func(t *testing.T) {
			f, r := newDSHCommandsFixture(t)
			q := dshMetadataRequest(f.f)
			switch scenario {
			case "source":
				f.metadata.cwd[q.NativeSessionID] = t.TempDir()
			case "skills":
				f.skills[0].ModelInvocable = nil
			case "private-error":
				q.BeforeTranscript = func(context.Context) error {
					return errors.New("private-session /private/home?token=fixture-private")
				}
			}
			var output bytes.Buffer
			previous := log.Writer()
			log.SetOutput(&output)
			defer log.SetOutput(previous)
			_, _, err := r.Commands(t.Context(), q)
			if scenario == "success" {
				if err != nil || strings.Contains(output.String(), "event=dsh_command_discovery_failed") {
					t.Fatalf("成功目录产生失败诊断: %v %s", err, output.String())
				}
				return
			}
			if err == nil || !strings.Contains(output.String(), "event=dsh_command_discovery_failed") {
				t.Fatalf("失败目录未产生诊断: %v %s", err, output.String())
			}
			stage := map[string]string{"source": "source_session", "skills": "skills_list", "private-error": "authorization"}[scenario]
			if !strings.Contains(output.String(), "stage="+stage) {
				t.Fatalf("错误阶段不匹配: %s", output.String())
			}
			for _, private := range []string{q.ChatID, q.NativeSessionID, q.WorkingDirectory, "private-session", "fixture-private"} {
				if private != "" && strings.Contains(output.String(), private) {
					t.Fatalf("诊断泄露私有信息: %s", output.String())
				}
			}
		})
	}
}

func TestDSHCommandDiscoveryReasonProtectsDynamicErrors(t *testing.T) {
	for _, input := range []error{
		errors.New("DSH secret path /private/home?token=fixture-private"),
		&dshRemoteError{Code: "gateway/internal", Message: "fixture-private", Details: []byte(`{"token":"fixture-private"}`)},
		&dshRemoteError{Code: "fixture-private", Message: "fixture-private"},
		&os.PathError{Op: "open", Path: "/private/home", Err: os.ErrNotExist},
		fmt.Errorf("fixture-private: %w", context.DeadlineExceeded),
	} {
		if reason := dshCommandDiscoveryReason(input); strings.Contains(reason, "fixture-private") || strings.Contains(reason, "/private/home") {
			t.Fatalf("动态上游错误未脱敏: %s", reason)
		}
	}
	for _, fixed := range []string{
		"invalid DSH chat",
		"invalid DSH session ID",
		"DSH command directory does not accept input",
		"DSH command source differs from the authorized chat",
		"DSH command source binding changed",
		"DSH command directory is unavailable",
		"DSH command directory has invalid or conflicting names",
	} {
		if reason := dshCommandDiscoveryReason(dshCommandSourceError(errors.New(fixed))); reason != fixed {
			t.Fatalf("固定诊断错误被降级: got=%q want=%q", reason, fixed)
		}
	}
}
