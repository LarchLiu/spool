package agent

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func TestDSHArchiveRegressionMigrationIdentityWithoutCWD(t *testing.T) {
	for _, cwd := range []string{"", "relative/project"} {
		for _, archived := range []bool{false, true} {
			t.Run(cwd+map[bool]string{false: "/restored", true: "/archived"}[archived], func(t *testing.T) {
				f, m, r := newDSHSessionFixture(t)
				m.add("current", 2, []dshRecord{})
				m.add("legacy", 1, []dshRecord{})
				m.items[1].FormatStatus = "migration-required"
				m.archived["legacy"] = true
				var index LocalSessionIndex
				sources := map[chatmodel.Backend]SessionLister{chatmodel.BackendDSH: r}
				if _, err := index.Discover(t.Context(), sources); err != nil {
					t.Fatal(err)
				}
				f.mu.Lock()
				m.items[1].CWD = cwd
				if archived {
					m.archived["legacy"] = true
				} else {
					delete(m.archived, "legacy")
				}
				f.mu.Unlock()
				local, err := index.Discover(t.Context(), sources)
				if err != nil || len(local) != 1 || local[0].ID != "current" || len(index.Failing()) != 0 {
					t.Fatal("旧格式影响了正常发现", local, err)
				}
				found := false
				for _, row := range index.Snapshot() {
					if row.ID == "legacy" {
						found = true
						if row.Directory != cwd || !row.RequiresMigration || !row.FormatKnown || row.Archived != archived {
							t.Fatalf("成功快照丢失旧格式身份或归档真值：%+v", row)
						}
					}
				}
				if !found {
					t.Fatal("成功快照删除了已知旧格式身份")
				}
				f.mu.Lock()
				defer f.mu.Unlock()
				for _, open := range f.opens {
					if open.Endpoint == "session/follow" {
						var request struct {
							Address struct {
								SessionID string `json:"sessionId"`
							} `json:"address"`
						}
						if err := json.Unmarshal(open.Args["request"], &request); err != nil {
							t.Fatal(err)
						}
						if request.Address.SessionID == "legacy" {
							t.Fatal("旧格式发现读取了可能准备迁移的 follow")
						}
					}
				}
			})
		}
	}
}

func TestDSHArchiveRegressionCompleteSetRetainsFailureAndFormat(t *testing.T) {
	now := time.Unix(1000, 0)
	index := LocalSessionIndex{now: func() time.Time { return now }}
	failure := false
	sources := map[chatmodel.Backend]SessionLister{chatmodel.BackendDSH: SessionListerFunc(func(context.Context, ListSessionsOptions) ([]LocalSession, error) {
		if failure {
			return nil, errors.New("无关目录读取失败")
		}
		return []LocalSession{
			{ID: "archive", Directory: t.TempDir(), FormatKnown: true},
			{ID: "restore", Archived: true, FormatKnown: true},
			{ID: "legacy", Archived: true, RequiresMigration: true, FormatKnown: true},
		}, nil
	})}
	if _, err := index.Discover(t.Context(), sources); err != nil {
		t.Fatal(err)
	}
	failure = true
	if _, err := index.Discover(t.Context(), sources); err != nil {
		t.Fatal(err)
	}
	now = now.Add(localSessionStaleAfter)
	index.ObserveArchiveSet(chatmodel.BackendDSH, map[string]bool{"archive": true, "legacy": true, "unknown": true})
	if _, err := index.Discover(t.Context(), sources); err != nil {
		t.Fatal(err)
	}
	rows := map[string]LocalSession{}
	for _, row := range index.Snapshot() {
		rows[row.ID] = row
	}
	if len(rows) != 4 || !rows["archive"].Archived || rows["restore"].Archived || !rows["legacy"].RequiresMigration || !rows["legacy"].Archived || !rows["unknown"].Archived || rows["unknown"].FormatKnown || len(index.Failing()) != 1 {
		t.Fatal("完整归档观察丢失真值、格式边界或失败状态", rows, index.Failing())
	}
	now = now.Add(localSessionStaleAfter)
	if _, err := index.Discover(t.Context(), sources); err != nil || len(index.Snapshot()) != 0 {
		t.Fatal("完整归档观察未遵守过期上限", index.Snapshot(), err)
	}
}

func TestDSHArchiveRegressionSuccessfulOperationClearsMigration(t *testing.T) {
	for _, archive := range []bool{false, true} {
		t.Run(map[bool]string{false: "restore", true: "archive"}[archive], func(t *testing.T) {
			f, m, r := newDSHSessionFixture(t)
			m.add("source-session", 1, []dshRecord{})
			m.items[0].FormatStatus = "migration-required"
			m.archived["source-session"] = true
			var index LocalSessionIndex
			sources := map[chatmodel.Backend]SessionLister{chatmodel.BackendDSH: r}
			if _, err := index.Discover(t.Context(), sources); err != nil {
				t.Fatal(err)
			}
			f.mu.Lock()
			m.items[0].FormatStatus = "current"
			m.archived["source-session"] = !archive
			f.mu.Unlock()
			q := dshMetadataRequest(f)
			var err error
			if archive {
				err = r.ArchiveSession(t.Context(), q)
			} else {
				err = r.UnarchiveSession(t.Context(), q)
			}
			if err != nil {
				t.Fatal(err)
			}
			index.ObserveArchive(LocalSession{ID: q.NativeSessionID, Backend: q.Backend, Directory: f.cwd, Archived: archive})
			f.mu.Lock()
			m.listFailure = true
			f.mu.Unlock()
			local, err := index.Discover(t.Context(), sources)
			rows := index.Snapshot()
			if err != nil || len(rows) != 1 || rows[0].RequiresMigration || !rows[0].FormatKnown || rows[0].Archived != archive || len(local) != map[bool]int{false: 1, true: 0}[archive] {
				t.Fatal("成功格式预检未清除旧迁移标记", local, rows, err)
			}
			assertDSHMetadataPassive(t, f)
		})
	}
}
