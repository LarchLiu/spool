package main

import (
	"path/filepath"
	"testing"

	"spool/internal/workspace"
)

func TestUserAdministratorCLI(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	t.Setenv("SPOOL_NEW_PASSWORD", "test-password-long-enough")
	first := decode[workspace.User](t, cliOK(t, root, "user", "add", "--username=first"))
	second := decode[workspace.User](t, cliOK(t, root, "user", "add", "--username=second"))
	third := decode[workspace.User](t, cliOK(t, root, "user", "add", "--username=third", "--admin=true"))
	if !first.Admin || second.Admin || !third.Admin {
		t.Fatalf("incorrect default or explicit roles: first=%+v second=%+v third=%+v", first, second, third)
	}
	for _, command := range [][]string{
		{"user", "update", "--user=first", "--nickname=Renamed"},
		{"user", "disable", "--user=first"},
		{"user", "enable", "--user=first"},
		{"user", "update", "--user=first", "--remote-desktop=true"},
		{"-remote-desktop-user", "first", "-remote-desktop=false"},
	} {
		cliOK(t, root, command...)
		users := decode[[]workspace.User](t, cliOK(t, root, "user", "list"))
		for _, user := range users {
			if user.Admin != (user.ID == first.ID || user.ID == third.ID) {
				t.Fatalf("%v changed administrator roles: %+v", command, users)
			}
		}
	}
	first = decode[workspace.User](t, cliOK(t, root, "user", "update", "--user=first", "--admin=false"))
	second = decode[workspace.User](t, cliOK(t, root, "user", "update", "--user=second", "--admin=true"))
	if first.Admin || !second.Admin {
		t.Fatalf("role updates did not persist: first=%+v second=%+v", first, second)
	}
	optOut := decode[workspace.User](t, cliOK(t, filepath.Join(t.TempDir(), "opt-out"), "user", "add", "--username=first", "--admin=false"))
	if optOut.Admin {
		t.Fatal("explicit first-account administrator opt-out ignored")
	}
}
