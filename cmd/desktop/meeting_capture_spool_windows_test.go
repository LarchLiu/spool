package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
	"spool/internal/asr"
	"spool/internal/privatedir"
)

const desktopMeetingTestSpoolID = "8a0ceb2c-5534-4dc0-83b6-02ab9bed2777"

func desktopMeetingTestWindowsDACL(t *testing.T, path, grants string) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	flags := ""
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.IsDir() {
		flags = "OICI"
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;" + flags + ";FA;;;" + user.User.Sid.String() + ")(A;" + flags + ";FA;;;SY)" + grants)
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
}

func desktopMeetingTestWindowsAssertProtected(t *testing.T, path string) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := sd.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("%s does not have a protected ACL: %s (%v)", path, sd.String(), err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil || !user.User.Sid.Equals(owner) {
		t.Fatalf("%s not owned by the recording user: %s (%v)", path, sd.String(), err)
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount != 2 {
		t.Fatalf("%s does not grant access only to the recording user and SYSTEM: %s (%v)", path, sd.String(), err)
	}
	var userAllowed, systemAllowed bool
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			t.Fatal(err)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			t.Fatalf("unexpected ACE for %s: %s", path, sd.String())
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		userAllowed = userAllowed || user.User.Sid.Equals(sid)
		systemAllowed = systemAllowed || system.Equals(sid)
	}
	if !userAllowed || !systemAllowed {
		t.Fatalf("missing current-user/SYSTEM ACE for %s: %s", path, sd.String())
	}
}

func desktopMeetingTestWindowsOpenSpool(t *testing.T, path string) *os.Root {
	t.Helper()
	root, lock, err := desktopMeetingOpenSpool(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close(); root.Close() })
	return root
}

func TestWindowsMeetingSpoolCreatesProtectedCacheUnderSharedDataDir(t *testing.T) {
	parent := t.TempDir()
	desktopMeetingTestWindowsDACL(t, parent, "(A;OICI;FR;;;WD)")
	path := filepath.Join(parent, "recordings")
	root := desktopMeetingTestWindowsOpenSpool(t, path)
	dir := desktopMeetingTestSpoolID
	if err := desktopMeetingMakeSessionDir(root, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := desktopMeetingWriteManifest(root, dir, desktopMeetingManifest{Title: "Private recording title"}); err != nil {
		t.Fatal(err)
	}
	wav := asr.EncodePCM16WAV([]int16{0, 1, 2}, desktopMeetingRate)
	wavName := filepath.Join(dir, "0001.wav")
	if _, err := desktopMeetingAtomicWrite(root, wavName, wav); err != nil {
		t.Fatal(err)
	}
	if got, err := desktopMeetingReadFile(root, wavName, 8192); err != nil || !bytes.Equal(got, wav) {
		t.Fatalf("reading newly published WAV: %v", err)
	}
	for _, name := range []string{".", ".lock", dir, filepath.Join(dir, desktopMeetingManifestName), wavName} {
		desktopMeetingTestWindowsAssertProtected(t, filepath.Join(path, name))
	}
}

func TestWindowsMeetingSpoolReopensEquivalentInheritedACLs(t *testing.T) {
	parent := t.TempDir()
	desktopMeetingTestWindowsDACL(t, parent, "(A;OICI;FA;;;BA)")
	path := filepath.Join(parent, "recordings")
	dir := filepath.Join(path, desktopMeetingTestSpoolID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	manifest := desktopMeetingManifest{
		Version: 1, Title: "Recoverable old recording", Project: "project", Stopping: true, Interrupted: true,
		Server: desktopMeetingKey("server"), Account: desktopMeetingKey("account"),
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	// Use pre-hardening creation semantics to populate inherited fixtures.
	for name, contents := range map[string][]byte{
		filepath.Join(path, ".lock"):                   nil,
		filepath.Join(dir, desktopMeetingManifestName): raw,
		filepath.Join(dir, "0001.wav"):                 asr.EncodePCM16WAV(make([]int16, 1600), desktopMeetingRate),
	} {
		if err := os.WriteFile(name, contents, 0600); err != nil {
			t.Fatal(err)
		}
	}
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	if ctrl, _, err := sd.Control(); err != nil || ctrl&windows.SE_DACL_PROTECTED != 0 {
		t.Fatalf("legacy fixture has no inherited ACL: %s (%v)", sd.String(), err)
	}
	r, err := newDesktopMeetingRecorderWithConfig(path, desktopMeetingDefaults())
	if err != nil {
		t.Fatal(err)
	}
	defer r.shutdown()
	state, err := r.snapshot(desktopMeetingScope{Server: "server", Account: "account", Project: "project"})
	if err != nil || !state.NeedsAttach || state.PendingMS != 100 {
		t.Fatalf("could not recover equivalent inherited ACLs: %+v, %v", state, err)
	}
}

func TestWindowsMeetingSpoolRejectsUnsafeExistingEntries(t *testing.T) {
	for _, where := range []string{"root", "lock", "session", "manifest", "WAV", "temporary file", "unpublished manifest"} {
		t.Run(where, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "recordings")
			root, lock, err := desktopMeetingOpenSpool(path)
			if err != nil {
				t.Fatal(err)
			}
			lock.Close()
			defer root.Close()
			dir := desktopMeetingTestSpoolID
			if err := desktopMeetingMakeSessionDir(root, dir); err != nil {
				t.Fatal(err)
			}
			m := desktopMeetingManifest{
				Version: 1, Title: "Private recording title", Project: "project", Stopping: true, Interrupted: true,
				Server: desktopMeetingKey("server"), Account: desktopMeetingKey("account"),
			}
			if where != "unpublished manifest" {
				if _, err := desktopMeetingWriteManifest(root, dir, m); err != nil {
					t.Fatal(err)
				}
			}
			var name string
			switch where {
			case "root":
				name = "."
			case "lock":
				name = ".lock"
			case "session":
				name = dir
			case "manifest":
				name = filepath.Join(dir, desktopMeetingManifestName)
			case "WAV", "temporary file", "unpublished manifest":
				leaf := "0001.wav"
				if where == "temporary file" {
					leaf += ".tmp"
				} else if where == "unpublished manifest" {
					leaf = desktopMeetingManifestName + ".tmp"
				}
				name = filepath.Join(dir, leaf)
				if err := root.WriteFile(name, asr.EncodePCM16WAV([]int16{1, 2, 3}, desktopMeetingRate), 0600); err != nil {
					t.Fatal(err)
				}
			}
			unsafePath := filepath.Join(path, name)
			desktopMeetingTestWindowsDACL(t, unsafePath, "(A;;FR;;;WD)")
			if where == "root" || where == "lock" {
				reopened, l, err := desktopMeetingOpenSpool(path)
				if err == nil {
					l.Close()
					reopened.Close()
				}
				if !errors.Is(err, privatedir.ErrNotPrivate) {
					t.Fatalf("want unsafe permissions, got %v", err)
				}
			} else {
				r := &desktopMeetingRecorder{root: root}
				if err := r.recoverSpool(dir); !errors.Is(err, privatedir.ErrNotPrivate) {
					t.Fatalf("want unsafe permissions, got %v", err)
				}
				if len(r.sessions) != 0 || r.bytes != 0 {
					t.Fatal("unsafe recording was recovered")
				}
			}
			if _, err := os.Stat(unsafePath); err != nil {
				t.Fatalf("unsafe cached entry was not preserved: %v", err)
			}
		})
	}
}

func TestWindowsMeetingSpoolRejectsJunctionsAndHardLinks(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	targetRoot := desktopMeetingTestWindowsOpenSpool(t, target)
	if err := desktopMeetingMakeSessionDir(targetRoot, desktopMeetingTestSpoolID); err != nil {
		t.Fatal(err)
	}
	root := desktopMeetingTestWindowsOpenSpool(t, filepath.Join(base, "spool"))
	makeJunction := func(link, dest string) {
		t.Helper()
		if out, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/j", link, dest).CombinedOutput(); err != nil {
			t.Fatalf("make junction: %v: %s", err, out)
		}
	}
	junction := filepath.Join(base, "junction")
	makeJunction(junction, target)
	if _, err := desktopMeetingOpenSpoolRoot(junction); !errors.Is(err, privatedir.ErrNotPrivate) {
		t.Fatalf("spool root junction error = %v", err)
	}
	dir := desktopMeetingTestSpoolID
	makeJunction(filepath.Join(root.Name(), dir), filepath.Join(target, dir))
	if _, err := desktopMeetingReadDir(root, dir); !errors.Is(err, privatedir.ErrNotPrivate) {
		t.Fatalf("session junction error = %v", err)
	}
	if _, err := desktopMeetingWriteManifest(root, dir, desktopMeetingManifest{}); !errors.Is(err, privatedir.ErrNotPrivate) {
		t.Fatalf("writing through a session junction: %v", err)
	}
	if err := root.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := desktopMeetingMakeSessionDir(root, dir); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, desktopMeetingManifestName)
	if _, err := desktopMeetingAtomicWrite(root, file, []byte("private")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(root.Name(), file), filepath.Join(base, "outside-hard-link")); err != nil {
		t.Fatal(err)
	}
	if _, err := desktopMeetingReadFile(root, file, 8192); !errors.Is(err, privatedir.ErrNotPrivate) {
		t.Fatalf("linked recording entry error = %v", err)
	}
}
