package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
)

type privateIPCError struct{ formatted int }

func (e *privateIPCError) Error() string {
	e.formatted++
	panic("private-error-token-and-path")
}

type privateIPCValue struct{ formatted int }

func (v *privateIPCValue) String() string {
	v.formatted++
	panic("private-value-token-and-path")
}

func TestDesktopIPCDiagnosticsPreservesCallAndLogsOnlySafeFields(t *testing.T) {
	var output bytes.Buffer
	middleware := desktopIPCDiagnostics(log.New(&output, "", 0))
	ctx := context.WithValue(context.Background(), struct{}{}, "private-context-token")
	argument, result, failure := &privateIPCValue{}, &privateIPCValue{}, &privateIPCError{}
	calls := 0
	value, err := middleware(ctx, mygo.CallInfo{Method: "DesktopSettings.Execute", Args: []any{argument, "secret-password"}}, func(got context.Context) (any, error) {
		calls++
		if got != ctx {
			t.Fatal("middleware replaced the context")
		}
		if _, ok := got.Deadline(); ok {
			t.Fatal("middleware added a deadline")
		}
		return result, failure
	})
	if value != result || err != failure || calls != 1 || argument.formatted != 0 || result.formatted != 0 || failure.formatted != 0 {
		t.Fatalf("middleware changed the business call: value=%T err=%T calls=%d", value, err, calls)
	}
	line := output.String()
	if !strings.Contains(line, "method=DesktopSettings.Execute") || !strings.Contains(line, "outcome=failed") || strings.Count(line, "\n") != 1 {
		t.Fatalf("completion record: %q", line)
	}
	for _, secret := range []string{"private", "secret", "password", "Args", "path"} {
		if strings.Contains(line, secret) {
			t.Fatalf("private data in diagnostic record: %q", line)
		}
	}
}

func TestDesktopIPCDiagnosticsClassifiesErrorsWithoutTheirMessages(t *testing.T) {
	for _, test := range []struct {
		err     error
		outcome string
	}{
		{nil, "success"},
		{errors.New("secret-server-message"), "failed"},
		{fmt.Errorf("secret-cancel-reason: %w", context.Canceled), "cancelled"},
		{fmt.Errorf("secret-timeout-reason: %w", context.DeadlineExceeded), "timeout"},
	} {
		t.Run(test.outcome, func(t *testing.T) {
			var output bytes.Buffer
			middleware := desktopIPCDiagnostics(log.New(&output, "", 0))
			value, err := middleware(context.Background(), mygo.CallInfo{Method: "DesktopScreenshot.Stage"}, func(context.Context) (any, error) { return 42, test.err })
			if value != 42 || err != test.err || !strings.Contains(output.String(), "outcome="+test.outcome) || strings.Contains(output.String(), "secret") {
				t.Fatalf("unsafe or altered completion: value=%v err=%T log=%q", value, err, output.String())
			}
		})
	}
}

func TestDesktopIPCDiagnosticsSafelyRejectsPanic(t *testing.T) {
	var output bytes.Buffer
	panicValue := &privateIPCValue{}
	middleware := desktopIPCDiagnostics(log.New(&output, "", 0))
	value, err := middleware(context.Background(), mygo.CallInfo{Method: "DesktopScreenshot.Stage", Args: []any{"private-screenshot"}}, func(context.Context) (any, error) { panic(panicValue) })
	if value != nil || err != errDesktopIPCPanic || panicValue.formatted != 0 || !strings.Contains(output.String(), "outcome=panic") || strings.Contains(output.String(), "private") {
		t.Fatalf("panic was not safely rejected: value=%T err=%T log=%q", value, err, output.String())
	}
}

func TestDesktopIPCDiagnosticsBypassesWindowPluginsAndUnknownMethods(t *testing.T) {
	for _, method := range []string{"plugin:private-project.Run", "mygo:window.Focus", "DesktopSettings.private-token", "DesktopSettings.Execute\nprivate-path"} {
		var output bytes.Buffer
		middleware := desktopIPCDiagnostics(log.New(&output, "", 0))
		failure := errors.New("private result")
		calls := 0
		value, err := middleware(context.Background(), mygo.CallInfo{Method: method}, func(context.Context) (any, error) { calls++; return 42, failure })
		if value != 42 || err != failure || calls != 1 || output.Len() != 0 {
			t.Fatalf("unknown method was not bypassed: value=%v err=%T calls=%d log=%q", value, err, calls, output.String())
		}
	}
}

func TestDesktopIPCDiagnosticsFiltersFastSuccessfulPollingOnly(t *testing.T) {
	var output bytes.Buffer
	logger := log.New(&output, "", 0)
	for _, method := range []string{"DesktopSettings.Snapshot", "DesktopServers.Snapshot"} {
		logDesktopIPC(logger, method, time.Millisecond, nil, false)
	}
	if output.Len() != 0 {
		t.Fatalf("fast polling wrote synchronous logs: %q", output.String())
	}
	logDesktopIPC(logger, "DesktopSettings.Snapshot", time.Second, nil, false)
	logDesktopIPC(logger, "DesktopSettings.Snapshot", time.Millisecond, errors.New("private failure"), false)
	if strings.Count(output.String(), "\n") != 2 || !strings.Contains(output.String(), "duration_ms=1000.000") || !strings.Contains(output.String(), "outcome=failed") || strings.Contains(output.String(), "private") {
		t.Fatalf("slow/failed polling was not safely recorded: %q", output.String())
	}
}

type failingIPCWriter struct{ panic bool }

func (w failingIPCWriter) Write([]byte) (int, error) {
	if w.panic {
		panic("private-log-sink-path")
	}
	return 0, errors.New("private-log-sink-path")
}

func TestDesktopIPCDiagnosticsWriterFailureDoesNotChangeOutcome(t *testing.T) {
	for _, panics := range []bool{false, true} {
		middleware := desktopIPCDiagnostics(log.New(failingIPCWriter{panic: panics}, "", 0))
		failure := errors.New("private business failure")
		value, err := middleware(context.Background(), mygo.CallInfo{Method: "DesktopSettings.Execute"}, func(context.Context) (any, error) { return 42, failure })
		if value != 42 || err != failure {
			t.Fatalf("diagnostic writer changed the business outcome: value=%v err=%T", value, err)
		}
	}
}

func TestDesktopIPCDiagnosticsConcurrentRecordsAreComplete(t *testing.T) {
	var output bytes.Buffer
	middleware := desktopIPCDiagnostics(log.New(&output, "", 0))
	var workers sync.WaitGroup
	for i := 0; i < 32; i++ {
		workers.Add(1)
		go func(value int) {
			defer workers.Done()
			got, err := middleware(context.Background(), mygo.CallInfo{Method: "DesktopSettings.Execute"}, func(context.Context) (any, error) { return value, nil })
			if got != value || err != nil {
				t.Errorf("concurrent outcome: value=%v err=%T", got, err)
			}
		}(i)
	}
	workers.Wait()
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 32 {
		t.Fatalf("lost concurrent records: %d", len(lines))
	}
	pattern := regexp.MustCompile(`^event=desktop_ipc_completed method=DesktopSettings.Execute duration_ms=[0-9]+\.[0-9]{3} outcome=success$`)
	for _, line := range lines {
		if !pattern.MatchString(line) {
			t.Fatalf("interleaved or unsafe record: %q", line)
		}
	}
}
