package taskflow

import (
	"errors"
	"strings"
	"testing"

	"spool/internal/avatar"
)

func TestServerSettingsManagesBotsWithoutMemberIdentity(t *testing.T) {
	f := newFixture(t)
	initial, err := f.s.ManagedBots()
	if err != nil {
		t.Fatal(err)
	}
	defaults := 0
	for _, bot := range initial {
		if bot.Owner != BotAdministrator {
			continue
		}
		defaults++
		versions, err := f.s.ManagedBotVersions(bot.ID)
		if err != nil || len(versions) != 1 || versions[0].UpdatedBy != BotAdministrator || versions[0].AvatarConfig.Style != "bottts" || !bot.AllProjects {
			t.Fatalf("initial host Bot: %+v %v", versions, err)
		}
	}
	if defaults != 3 {
		t.Fatalf("expected three managed default Bots, got %d", defaults)
	}
	b, err := f.s.SaveManagedBot(Bot{Name: "Server helper", Backend: "codex", Permission: "ask", Prompt: "managed configuration", AllProjects: true, Roles: []string{"work"}}, false)
	if err != nil || b.Owner != BotAdministrator || b.UpdatedBy != BotAdministrator {
		t.Fatalf("host ownership/audit: %+v %v", b, err)
	}
	visible, err := f.s.Bots("member")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range visible {
		if v.ID == b.ID {
			found = true
			if v.Prompt != "" {
				t.Fatal("shared configuration leaked")
			}
		}
	}
	if !found {
		t.Fatal("host Bot missing from shared project")
	}
	if _, err := f.s.SaveBot("member", b); !errors.Is(err, ErrPermission) {
		t.Fatalf("member changed host configuration: %v", err)
	}
	stale := b
	b.Name = "Updated helper"
	b, err = f.s.SaveManagedBot(b, false)
	if err != nil || b.Version != 2 {
		t.Fatalf("host update: %+v %v", b, err)
	}
	if _, err := f.s.SaveManagedBot(stale, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale host write: %v", err)
	}
	versions, err := f.s.ManagedBotVersions(b.ID)
	if err != nil || len(versions) != 2 || versions[0].Prompt != "managed configuration" || versions[1].UpdatedBy != BotAdministrator {
		t.Fatalf("host history: %+v %v", versions, err)
	}
	imported, err := f.s.SaveManagedBot(b, true)
	if err != nil || imported.ID == b.ID || !imported.Disabled || imported.AllProjects || len(imported.Projects) != 0 || len(imported.Grants) != 0 || imported.Owner != BotAdministrator {
		t.Fatalf("host import: %+v %v", imported, err)
	}
	memberImport, err := f.s.ImportBot("member", b)
	if err != nil || memberImport.AllProjects || !memberImport.Disabled {
		t.Fatalf("member import retained global sharing: %+v %v", memberImport, err)
	}
	if _, err := f.s.SaveBot("member", Bot{Name: "Global helper", Backend: "codex", Permission: "ask", AllProjects: true}); !errors.Is(err, ErrPermission) {
		t.Fatalf("member granted server-wide use: %v", err)
	}
	if visible, err := f.s.Bots("unknown-user"); err != nil || len(visible) != 0 {
		t.Fatalf("global use exposed Bots to unknown identity: %+v %v", visible, err)
	}
	b.Deleted = true
	if _, err = f.s.SaveManagedBot(b, false); err != nil {
		t.Fatal(err)
	}
	managed, err := f.s.ManagedBots()
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range managed {
		if v.ID == b.ID {
			t.Fatal("deleted Bot listed")
		}
	}
}

func TestBotAvatarPresetsPersistAndValidate(t *testing.T) {
	f := newFixture(t)
	for _, style := range []string{"bottts", "bottts-neutral", "pixelbot", "voxel-bot"} {
		b, err := f.s.SaveBot("owner", Bot{Name: "Helper", Backend: "codex", Permission: "ask", Roles: []string{"work"}, AvatarConfig: avatar.Config{Style: style, Seed: "helper:42"}})
		if err != nil {
			t.Fatal(err)
		}
		b.Name = "Renamed"
		b, err = f.s.SaveBot("owner", b)
		if err != nil {
			t.Fatal(err)
		}
		stored, err := f.s.Bot("owner", b.ID)
		if err != nil || stored.AvatarConfig != b.AvatarConfig {
			t.Fatalf("avatar lost: %+v %v", stored, err)
		}
		versions, err := f.s.BotVersions("owner", b.ID)
		if err != nil || len(versions) != 2 || versions[0].AvatarConfig.Seed != "helper:42" {
			t.Fatalf("avatar history lost: %+v %v", versions, err)
		}
	}
	for _, config := range []avatar.Config{{Style: "clay"}, {Style: "unknown"}, {Style: "bottts", Seed: "bad\nseed"}, {Style: "pixelbot", Seed: strings.Repeat("x", 129)}} {
		if _, err := f.s.SaveBot("owner", Bot{Name: "Invalid", Backend: "codex", Permission: "ask", AvatarConfig: config}); err == nil {
			t.Fatalf("invalid preset accepted: %+v", config)
		}
	}
}

func TestBotDefaultAvatarStoredOnCreate(t *testing.T) {
	f := newFixture(t)
	b, err := f.s.SaveBot("owner", Bot{Name: "Helper", Backend: "codex", Permission: "ask", Roles: []string{"work"}})
	if err != nil {
		t.Fatal(err)
	}
	want := avatar.Config{Style: "bottts"}
	if b.AvatarConfig != want {
		t.Fatalf("default avatar: %+v", b.AvatarConfig)
	}
	var stored Bot
	if err := f.s.object("bot", b.ID, &stored); err != nil || stored.AvatarConfig != want {
		t.Fatalf("stored avatar: %+v %v", stored.AvatarConfig, err)
	}
	versions, err := f.s.BotVersions("owner", b.ID)
	if err != nil || len(versions) != 1 || versions[0].AvatarConfig != want {
		t.Fatalf("stored avatar version: %+v %v", versions, err)
	}
}
