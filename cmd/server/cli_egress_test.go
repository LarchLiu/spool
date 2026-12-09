package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"spool/internal/diagnostics"
	"spool/internal/workspace"
)

func TestConfigRelayEgressBindsExplicitConsentToFinalOrigin(t *testing.T) {
	root := t.TempDir()
	const first = "https://relay.example.test"
	const second = "https://second.example.test:8443"
	show := func(args ...string) workspace.Settings {
		t.Helper()
		return decode[workspace.Settings](t, cliOK(t, root, append([]string{"config"}, args...)...))
	}
	if settings := show("show"); settings.RelayEgressOrigin != "" {
		t.Fatal("egress enabled by default", settings)
	}
	if _, err := invoke(t, root, "config", "set", "--relay-egress=true", "--idle-minutes=23"); err == nil {
		t.Fatal("explicit consent succeeded without a selected origin")
	}
	if settings := show("show"); settings.IdleMinutes != workspace.DefaultSettings().IdleMinutes || settings.RelayEgressOrigin != "" {
		t.Fatal("failed consent changed saved settings", settings)
	}
	if settings := show("set", "--relay-egress", "--relay-url=https://RELAY.example.test:443/", "--idle-minutes=23"); settings.RelayEgressOrigin != first {
		t.Fatal("explicit consent did not bind to the final origin", settings)
	}
	if settings := show("set", "--relay-url="+first); settings.RelayEgressOrigin != first || settings.IdleMinutes != 23 {
		t.Fatal("equivalent origin reset consent or unrelated settings", settings)
	}
	if settings := show("set", "--relay-url="+second); settings.RelayEgressOrigin != "" {
		t.Fatal("another origin inherited consent", settings)
	}
	if settings := show("set", "--relay-url="+first); settings.RelayEgressOrigin != "" {
		t.Fatal("returning to an older origin restored consent", settings)
	}
	if settings := show("set", "--relay-url="+second, "--relay-egress=true"); settings.RelayEgressOrigin != second {
		t.Fatal("explicit consent did not update to the new origin", settings)
	}
	if settings := show("set", "--relay-egress=false"); settings.RelayEgressOrigin != "" || settings.IdleMinutes != 23 {
		t.Fatal("explicit revocation failed or changed unrelated settings", settings)
	}
}

func TestServeRelayEgressFlagsUseFinalOrigin(t *testing.T) {
	for _, command := range []string{"serve", "legacy"} {
		t.Run(command, func(t *testing.T) {
			root := t.TempDir()
			t.Cleanup(func() {
				if err := diagnostics.StopCrashCapture(); err != nil {
					t.Error(err)
				}
			})
			ctx, cancel := context.WithCancel(context.Background())
			cancel() // The foreground command starts and immediately shuts down.
			run := func(want string, flags ...string) {
				t.Helper()
				var out, stderr bytes.Buffer
				args := append([]string{"--data-dir", root, command, "--web=false"}, flags...)
				if err := runCLI(ctx, args, &out, &stderr); err != nil {
					t.Fatalf("%v: %v: %s", args, err, strings.TrimSpace(stderr.String()))
				}
				settings := decode[workspace.Settings](t, cliOK(t, root, "config", "show"))
				if settings.RelayEgressOrigin != want {
					t.Fatalf("%v saved %q, want %q", args, settings.RelayEgressOrigin, want)
				}
			}
			run("https://first.example.test", "--relay-egress=true", "--relay-url=https://first.example.test")
			run("", "--relay-url=https://second.example.test")
			run("https://second.example.test", "--relay-egress=true")
			run("", "--relay-egress=false", "--relay-url=https://first.example.test")
		})
	}
}
