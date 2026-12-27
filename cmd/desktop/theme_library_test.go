package main

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"sync"
	"testing"

	"github.com/egoist/mygo"
	"spool/internal/workspace"
)

func TestDesktopThemeLibraryHostOrdersRevisionsAndAtomicSelection(t *testing.T) {
	t.Parallel()
	store := typographyStore(t)
	dispatched := make(chan func(), 1)
	var events []desktopThemeLibrarySnapshot
	host := newDesktopThemeLibraryHost(store, func(fn func()) { dispatched <- fn }, func(snapshot desktopThemeLibrarySnapshot) { events = append(events, snapshot) })
	if initial := host.Snapshot(); initial.Sequence != 1 || len(initial.Themes) != 0 || initial.Error != "" {
		t.Fatal("initial", initial)
	}
	authorize := func() error { return nil }
	first := host.enqueue(desktopThemeLibraryRequest{kind: "create", theme: json.RawMessage(`{"version":1,"name":"first","base":"forest"}`), authorize: authorize})
	second := host.enqueue(desktopThemeLibraryRequest{kind: "create", theme: json.RawMessage(`{"version":1,"name":"first","base":"paper"}`), authorize: authorize})
	if len(dispatched) != 1 {
		t.Fatal("multiple drains")
	}
	(<-dispatched)()
	one, two := <-first, <-second
	if one.err != nil || two.err != nil || one.result.Sequence != 2 || two.result.Sequence != 3 || one.result.Record.ID == two.result.Record.ID {
		t.Fatal("ordered creates", one, two)
	}
	id := one.result.Record.ID
	rename := host.enqueue(desktopThemeLibraryRequest{kind: "rename", id: id, name: "changed", revision: 1, authorize: authorize})
	stale := host.enqueue(desktopThemeLibraryRequest{kind: "remove", id: id, revision: 1, authorize: authorize})
	(<-dispatched)()
	if result := <-rename; result.err != nil || result.result.Record.Revision != 2 || result.result.Sequence != 4 {
		t.Fatal("rename", result)
	}
	if result := <-stale; !errors.Is(result.err, workspace.ErrDesktopThemeConflict) {
		t.Fatal("stale delete", result)
	}
	if len(events) != 3 {
		t.Fatal("failed write broadcast", len(events))
	}
	copy := host.Snapshot()
	copy.Themes[0].Theme.Name = "mutated"
	events[0].Themes[0].Theme.Name = "event mutation"
	if host.Snapshot().Themes[0].Theme.Name != "changed" {
		t.Fatal("mutable snapshot escaped")
	}
	var appearanceEvents []desktopAppearanceSnapshot
	appearance, err := newDesktopAppearanceHost(store, func(fn func()) { dispatched <- fn }, func(snapshot desktopAppearanceSnapshot) { appearanceEvents = append(appearanceEvents, snapshot) })
	if err != nil {
		t.Fatal(err)
	}
	selectTheme := appearance.enqueueSavedTheme(id, authorize)
	(<-dispatched)()
	if result := <-selectTheme; result.err != nil || result.snapshot.Sequence != 2 || result.snapshot.Preferences.Palette.ThemeStyle != "custom" || result.snapshot.Preferences.Palette.ActiveThemeID != id || result.snapshot.Preferences.Palette.CustomColors.Base != "forest" {
		t.Fatal("atomic saved theme selection", result)
	}
	if len(appearanceEvents) != 1 {
		t.Fatal("selection emitted more than one palette commit", len(appearanceEvents))
	}
}
func TestDesktopThemeLibraryHostConcurrentQueueAndAuthorization(t *testing.T) {
	t.Parallel()
	store := typographyStore(t)
	dispatch := make(chan func(), 1)
	events := 0
	host := newDesktopThemeLibraryHost(store, func(fn func()) { dispatch <- fn }, func(desktopThemeLibrarySnapshot) { events++ })
	var wg sync.WaitGroup
	replies := make(chan (<-chan desktopThemeLibraryReply), 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			replies <- host.enqueue(desktopThemeLibraryRequest{kind: "create", theme: json.RawMessage(`{"version":1,"name":"parallel","base":"spool"}`), authorize: func() error { return nil }})
		}()
	}
	wg.Wait()
	close(replies)
	(<-dispatch)()
	for reply := range replies {
		if result := <-reply; result.err != nil {
			t.Fatal(result.err)
		}
	}
	if events != 8 || len(host.Snapshot().Themes) != 8 {
		t.Fatal("queued request lost", events)
	}
	// 授权在排队后、真正保存前重验；聊天、外部和已经退役的设置页不得写入。
	for _, scenario := range []string{"private", "chat", "retired", "canceled", "quitting"} {
		p := &panel{}
		caller := &mygo.Page{}
		current := caller
		address := settingsPageURL
		ctx, cancel := context.WithCancel(t.Context())
		reply := host.enqueue(desktopThemeLibraryRequest{kind: "create", theme: json.RawMessage(`{"version":1,"name":"permission","base":"spool"}`), authorize: func() error {
			_, err := settingsUIRequest(ctx, p, caller, current, address, func() (bool, error) { return true, nil })
			return err
		}})
		switch scenario {
		case "chat":
			address = "http://127.0.0.1:8787/"
		case "retired":
			current = &mygo.Page{}
		case "canceled":
			cancel()
		case "quitting":
			p.quitting = true
		}
		(<-dispatch)()
		result := <-reply
		cancel()
		if (result.err == nil) != (scenario == "private") {
			t.Fatal("permission", scenario, result.err)
		}
	}
}
func TestDesktopThemeLibraryApplySavedThemeRechecksWriter(t *testing.T) {
	t.Parallel()
	store := typographyStore(t)
	_, record, err := store.CreateDesktopTheme(json.RawMessage(`{"version":1,"name":"saved","base":"forest"}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, allowed := range []bool{true, false} {
		var drain func()
		events := 0
		host, err := newDesktopAppearanceHost(store, func(fn func()) { drain = fn }, func(desktopAppearanceSnapshot) { events++ })
		if err != nil {
			t.Fatal(err)
		}
		reply := host.enqueueSavedTheme(record.ID, func() error {
			if !allowed {
				return errors.New("writer retired")
			}
			return nil
		})
		drain()
		result := <-reply
		if (result.err == nil) != allowed || (!allowed && events != 0) {
			t.Fatal("select authorization", allowed, result, events)
		}
	}
	for _, bridge := range []*desktopSettings{{}, {panel: &panel{}}} {
		if _, err := bridge.CreateTheme(t.Context(), json.RawMessage(`{}`)); err == nil {
			t.Fatal("missing settings page created theme")
		}
		if _, err := bridge.ApplySavedTheme(t.Context(), record.ID); err == nil {
			t.Fatal("missing settings page selected theme")
		}
	}
}

type reloadDesktopThemeLibraryStore struct {
	desktopThemeLibraryStore
	readErr error
}

func (s *reloadDesktopThemeLibraryStore) DesktopThemeLibrary() ([]workspace.ThemeLibraryRecord, bool, error) {
	if s.readErr != nil {
		return nil, false, s.readErr
	}
	return s.desktopThemeLibraryStore.DesktopThemeLibrary()
}

func TestDesktopThemeLibraryRefreshReadsAuthorityAndRecovers(t *testing.T) {
	t.Parallel()
	store := &reloadDesktopThemeLibraryStore{desktopThemeLibraryStore: typographyStore(t), readErr: errors.New("temporary read failure")}
	var events []desktopThemeLibrarySnapshot
	host := newDesktopThemeLibraryHost(store, func(fn func()) { fn() }, func(snapshot desktopThemeLibrarySnapshot) { events = append(events, snapshot) })
	if host.Snapshot().Error == "" {
		t.Fatal("initial failure missing")
	}
	store.readErr = nil
	if snapshot := host.Refresh(); snapshot.Error != "" || snapshot.Sequence != 2 || len(events) != 1 {
		t.Fatal("recovery", snapshot, events)
	}
	_, record, err := store.CreateDesktopTheme(json.RawMessage(`{"version":1,"name":"external","base":"forest"}`))
	if err != nil {
		t.Fatal(err)
	}
	if snapshot := host.Refresh(); len(snapshot.Themes) != 1 || snapshot.Themes[0].ID != record.ID || snapshot.Sequence != 3 {
		t.Fatal("external change not read", snapshot)
	}
	if snapshot := host.Refresh(); snapshot.Sequence != 3 || len(events) != 2 {
		t.Fatal("unchanged refresh published", snapshot, events)
	}
	store.readErr = errors.New("temporary read failure")
	if snapshot := host.Refresh(); snapshot.Error == "" || len(snapshot.Themes) != 1 || snapshot.Sequence != 4 {
		t.Fatal("failed refresh discarded themes", snapshot)
	}
	store.readErr = nil
	if snapshot := host.Refresh(); snapshot.Error != "" || len(snapshot.Themes) != 1 || snapshot.Sequence != 5 {
		t.Fatal("second recovery", snapshot)
	}
}

func TestDesktopThemeLibraryPreloadImmutableSequencedAndIndependent(t *testing.T) {
	t.Parallel()
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("Bun unavailable")
	}
	source := `const listeners=new Map(),events=[];
const window={mygo:{on:(name,fn)=>listeners.set(name,fn)},dispatchEvent:event=>events.push(event)};
class CustomEvent{constructor(type,init){this.type=type;this.detail=init.detail}}
` + desktopThemeLibraryPreload + `
const emit=listeners.get("spool:theme-library-changed");
const record={id:"stable",revision:1,theme:{version:1,name:"saved",base:"forest",light:{accent:"#AABBCC"}}};
emit({themes:[record],sequence:2});
if(window.spoolDesktopThemeLibrary.sequence!==2||events.length!==1)throw Error("initial snapshot");
record.theme.name="caller mutation";
try{window.spoolDesktopThemeLibrary.themes[0].theme.light.accent="#000000"}catch{}
if(window.spoolDesktopThemeLibrary.themes[0].theme.name!=="saved"||window.spoolDesktopThemeLibrary.themes[0].theme.light.accent!=="#AABBCC")throw Error("mutable snapshot");
emit({themes:[],sequence:1});emit({themes:[],sequence:2});
if(events.length!==1)throw Error("stale snapshot accepted");
emit({themes:[{...record,theme:{...record.theme,css:"body{}"}}],sequence:3});
if(events.length!==1)throw Error("executable field accepted");
emit({themes:[],sequence:3,read_only:true});
if(!window.spoolDesktopThemeLibrary.read_only||events.length!==2)throw Error("future readonly");
emit({themes:[],sequence:4,error:"unavailable"});
if(window.spoolDesktopThemeLibrary.error!=="unavailable"||events.length!==3)throw Error("error snapshot lost");
if(window.spoolDesktopAppearancePreferences!==undefined||window.spoolDesktopTypography!==undefined)throw Error("unrelated channel changed");
`
	if out, err := exec.CommandContext(t.Context(), bun, "-e", source).CombinedOutput(); err != nil {
		t.Fatalf("preload: %v\n%s", err, out)
	}
}
