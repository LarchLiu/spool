package workspace

import (
	"testing"

	"spool/internal/library"
)

func TestDSHLibraryRecheckRejectsPreparationTimeChanges(t *testing.T) {
	for _, change := range []string{"disabled", "deleted", "credentials", "selection", "bridge"} {
		t.Run(change, func(t *testing.T) {
			store, _, project, chat := dshLibraryTestEnv(t, "dsh-library-recheck")
			entry := saveTestLibraryMCP(t, store, "Recheck helper", library.MCPConfig{Transport: "stdio", Command: "/bin/true", Env: map[string]string{"TOKEN": "old-secret"}}, true)
			bindTestProjectLibrary(t, store, project.ID, library.Bindings{MCPs: []string{entry.ID}})
			app := NewApp(store, nil, "", "")
			t.Cleanup(func() { _ = app.Close() })
			app.configMu.Lock()
			app.settings.DSHMCPBridgeEnabled = true
			app.configMu.Unlock()
			expected, err := store.ChatLibrary(project.ID, chat.ID, "hello")
			if err != nil {
				t.Fatal(err)
			}
			if err := app.recheckDSHLibrary(chat, "hello", expected); err != nil {
				t.Fatalf("unchanged selection rejected: %v", err)
			}
			switch change {
			case "disabled":
				entry.Enabled = false
				_, err = store.SaveLibraryItem(entry)
			case "deleted":
				bindTestProjectLibrary(t, store, project.ID, library.Bindings{})
				err = store.DeleteLibraryItem(entry.ID)
			case "credentials":
				entry.MCP.Env["TOKEN"] = "new-secret"
				_, err = store.SaveLibraryItem(entry)
			case "selection":
				_, err = store.UpdateChatLibraryMCP(chat.ID, entry.ID, false)
			case "bridge":
				app.configMu.Lock()
				app.settings.DSHMCPBridgeEnabled = false
				app.configMu.Unlock()
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := app.recheckDSHLibrary(chat, "hello", expected); err == nil {
				t.Fatalf("preparation-time %s did not revoke the old runtime", change)
			}
		})
	}
}
