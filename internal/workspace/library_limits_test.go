package workspace

import (
	"strings"
	"testing"

	"spool/internal/library"
)

func TestLibraryRuntimeRejectsOversizeBeforeReadingBody(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	user := testUser(t, store, "library-limit-user")
	project := testProject(t, store, user)
	entry := bindLibraryForTest(t, store, project.ID, library.Entry{
		Kind: library.KindSkill, Enabled: true, Skill: &library.Skill{Files: []library.File{{
			Path: "SKILL.md", Content: []byte("---\nname: bounded-skill\ndescription: Bounded skill\n---\nInspect\n"),
		}}},
	})[0]
	// 小型清单仍按完整资源预算预检，不能用缩小后的 body 长度替代。
	if _, err := store.db.Exec(`UPDATE library_items SET body=json_set(body,'$.skill.serialized_bytes',?) WHERE id=?`, library.MaxRuntimeBytes+1, entry.ID); err != nil {
		t.Fatal(err)
	}
	runtime, err := store.ProjectLibrary(project.ID)
	if err == nil || !strings.Contains(err.Error(), "64 MiB") || len(runtime.Skills) != 0 {
		t.Fatal("超限正文在预算校验前已解码或返回部分运行时", runtime.Revision, err)
	}
	if _, err := store.db.Exec(`UPDATE library_items SET enabled=0 WHERE id=?`, entry.ID); err != nil {
		t.Fatal(err)
	}
	runtime, err = store.ProjectLibrary(project.ID)
	if err != nil || len(runtime.Skills) != 0 || runtime.Revision == "" {
		t.Fatal("停用资源仍读取正文，或未参与版本计算", runtime.Revision, err)
	}
}
