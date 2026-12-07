package main

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPushConfigurationPaths(t *testing.T) {
	if sender, err := loadPushSender("", ""); err != nil || sender != nil {
		t.Fatalf("omitting both paths must disable push: %v", err)
	}
	if _, err := loadPushSender("", "client.json"); err == nil || !strings.Contains(err.Error(), "SPOOL_RELAY_FCM_CREDENTIALS") {
		t.Fatalf("client configuration alone must not enable push: %v", err)
	}
	dir := t.TempDir()
	credentials := filepath.Join(dir, "credentials.json")
	if err := os.WriteFile(credentials, []byte(`{"project_id":"spool-example","private_key":"not-a-key"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPushSender(credentials, ""); err == nil || err.Error() != "invalid Firebase credentials" {
		t.Fatalf("service-account-only path must still load credentials: %v", err)
	}
	if _, err := loadPushSender(credentials, filepath.Join(dir, "missing-client.json")); err == nil || err.Error() != "could not read Firebase Android client configuration" {
		t.Fatalf("unreadable client config must prevent startup without disclosing its path: %v", err)
	}
}

func TestRegistrationTokenConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name, environment string
		args              []string
		want              bool
		invalid           bool
	}{
		{name: "secure default", want: true},
		{name: "empty environment", environment: "  ", want: true},
		{name: "automatic registration", environment: "false"},
		{name: "required token", environment: "true", want: true},
		{name: "trim whitespace", environment: " false\n"},
		{name: "invalid environment", environment: "automatic", invalid: true},
		{name: "flag requires token", environment: "false", args: []string{"-require-registration-token=true"}, want: true},
		{name: "flag allows registration", environment: "true", args: []string{"-require-registration-token=false"}},
		{name: "explicit flag overrides invalid environment", environment: "invalid", args: []string{"-require-registration-token=true"}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flags := flag.NewFlagSet("spool-relay", flag.ContinueOnError)
			required := flags.Bool("require-registration-token", true, "")
			if err := flags.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			got, err := registrationTokenRequired(flags, *required, tc.environment)
			if tc.invalid {
				if err == nil {
					t.Fatal("invalid configuration must prevent startup")
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("require token = %t, error = %v; want %t", got, err, tc.want)
			}
		})
	}
}
