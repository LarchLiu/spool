package workspace

import (
	"database/sql"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"golang.org/x/crypto/bcrypt"

	chatmodel "spool/internal/model"
)

func TestUserAdministratorDefaultsAndUpdates(t *testing.T) {
	t.Parallel()
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	first := testUser(t, s, "first")
	second := testUser(t, s, "second")
	if !first.Admin || second.Admin || first.CreatedAt == 0 {
		t.Fatalf("incorrect initial roles: first=%+v second=%+v", first, second)
	}
	_, identity, err := s.login(first.Username, "test-password-2026")
	if err != nil || !identity.User.Admin {
		t.Fatalf("administrator role missing from login: %+v, %v", identity.User, err)
	}
	input := UserInput{ID: first.ID, Username: first.Username, Nickname: "Renamed"}
	first, err = s.SaveUser(input)
	if err != nil || !first.Admin {
		t.Fatalf("legacy edit cleared administrator: %+v, %v", first, err)
	}
	if _, err := s.authenticateHash(identity.TokenHash); err == nil {
		t.Fatal("member update retained an existing login session")
	}
	admin := false
	input.Admin = &admin
	first, err = s.SaveUser(input)
	if err != nil || first.Admin {
		t.Fatalf("could not revoke administrator: %+v, %v", first, err)
	}
	// An empty administrator set is intentional; neither new accounts nor startup
	// may grant the role again just because the previous role was revoked.
	if third := testUser(t, s, "third"); third.Admin {
		t.Fatal("later account was automatically promoted")
	}
	root := s.Root()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	users, err := s.Users()
	if err != nil {
		t.Fatal(err)
	}
	for _, user := range users {
		if user.Admin {
			t.Fatalf("startup restored a revoked administrator: %+v", user)
		}
	}
	admin = true
	second, err = s.SaveUser(UserInput{ID: second.ID, Username: second.Username, Nickname: second.Nickname, Admin: &admin})
	if err != nil || !second.Admin {
		t.Fatalf("could not grant administrator: %+v, %v", second, err)
	}
	_, identity, err = s.login(second.Username, "test-password-2026")
	if err != nil || !identity.User.Admin {
		t.Fatalf("updated role missing from authenticated user: %+v, %v", identity.User, err)
	}
}

func TestUserAdministratorExplicitFirstAccountOptOut(t *testing.T) {
	t.Parallel()
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	admin := false
	first, err := s.saveUserWithPasswordCost(UserInput{Username: "first", Nickname: "First", Password: "test-password-2026", Admin: &admin}, bcrypt.MinCost)
	if err != nil || first.Admin {
		t.Fatalf("explicit administrator opt-out ignored: %+v, %v", first, err)
	}
	if second := testUser(t, s, "second"); second.Admin {
		t.Fatal("second account was promoted after an explicit opt-out")
	}
}

func TestUserAdministratorConcurrentFirstAccounts(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	var wg sync.WaitGroup
	results := make(chan User, 2)
	errors := make(chan error, 2)
	for _, name := range []string{"first", "second"} {
		wg.Go(func() {
			user, err := s.saveUserWithPasswordCost(UserInput{Username: name, Nickname: name, Password: "test-password-2026"}, bcrypt.MinCost)
			results <- user
			errors <- err
		})
	}
	wg.Wait()
	close(results)
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	admins := 0
	for user := range results {
		if user.Admin {
			admins++
		}
	}
	if admins != 1 {
		t.Fatalf("concurrent first accounts created %d administrators", admins)
	}
}

func TestUserAdministratorDefaultAfterRemovingAllLocalMembers(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	if admin, err := s.DefaultNewUserAdmin(); err != nil || !admin {
		t.Fatalf("first member default: admin=%v err=%v", admin, err)
	}
	first := testUser(t, s, "first")
	if err := s.DeleteUser(first.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveDisabledUser(first.ID); err != nil {
		t.Fatal(err)
	}
	if users, err := s.Users(); err != nil || len(users) != 0 {
		t.Fatalf("removed member remained visible: %+v, %v", users, err)
	}
	if admin, err := s.DefaultNewUserAdmin(); err != nil || admin {
		t.Fatalf("removed member reset the default: admin=%v err=%v", admin, err)
	}
	if next := testUser(t, s, "next"); next.Admin {
		t.Fatal("removing all members promoted the next member")
	}
}

func TestUserAdministratorMigration(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"creation time", "same millisecond", "disabled first account", "external accounts only"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Dir(databasePath(root)), 0700); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", databasePath(root))
			if err != nil {
				t.Fatal(err)
			}
			// A database from before the administrator feature, not a current
			// testStore fixture with its migration marker already populated.
			_, err = db.Exec(`CREATE TABLE users(id TEXT PRIMARY KEY,username TEXT NOT NULL UNIQUE COLLATE NOCASE,nickname TEXT NOT NULL,password_hash TEXT NOT NULL,disabled INTEGER NOT NULL DEFAULT 0,created_at INTEGER NOT NULL);
				CREATE TABLE deleted_users(user_id TEXT PRIMARY KEY REFERENCES users(id));
				CREATE TABLE federation_users(peer_id TEXT NOT NULL,subject TEXT NOT NULL,user_id TEXT NOT NULL UNIQUE REFERENCES users(id),PRIMARY KEY(peer_id,subject));`)
			if err != nil {
				_ = db.Close()
				t.Fatal(err)
			}
			add := func(id, name string, created int64, disabled bool) {
				t.Helper()
				if _, err := db.Exec(`INSERT INTO users VALUES(?,?,?,'',?,?)`, id, name, name, disabled, created); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(func() { _ = db.Close() })
			external := chatmodel.NewID()
			add(external, "external", 1, false)
			if _, err := db.Exec(`INSERT INTO federation_users VALUES('source','subject',?)`, external); err != nil {
				t.Fatal(err)
			}
			earliest := ""
			if scenario != "external accounts only" {
				deleted := chatmodel.NewID()
				add(deleted, "deleted", 2, true)
				if _, err := db.Exec(`INSERT INTO deleted_users VALUES(?)`, deleted); err != nil {
					t.Fatal(err)
				}
				firstID, secondID := "ffffffffffffffffffffffffffffffff", "00000000000000000000000000000000"
				firstTime, secondTime := int64(200), int64(100)
				earliest = secondID
				if scenario == "same millisecond" || scenario == "disabled first account" {
					firstTime = 100
					earliest = firstID
				}
				add(firstID, "zulu", firstTime, scenario == "disabled first account")
				add(secondID, "alpha", secondTime, false)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			s, err := OpenStore(root)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			for range 2 {
				users, err := s.Users()
				if err != nil {
					t.Fatal(err)
				}
				for _, user := range users {
					if user.Admin != (user.ID == earliest) {
						t.Fatalf("wrong migrated role for %s: admin=%v, expected administrator=%s", user.Username, user.Admin, earliest)
					}
				}
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
				s, err = OpenStore(root)
				if err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "external accounts only" {
				if first := testUser(t, s, "local"); !first.Admin {
					t.Fatal("external accounts prevented bootstrapping the first local administrator")
				}
			}
		})
	}
}
