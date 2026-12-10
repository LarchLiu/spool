package library

import (
	"slices"
	"testing"
)

func TestLibrarySkillRejectsUnicodeEquivalentPaths(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name  string
		paths [2]string
	}{
		{name: "composed-first", paths: [2]string{"café.txt", "café.txt"}},
		{name: "decomposed-first", paths: [2]string{"café.txt", "café.txt"}},
		{name: "nested", paths: [2]string{"references/café.md", "references/café.md"}},
		{name: "case-insensitive", paths: [2]string{"CAFÉ.txt", "café.txt"}},
		{name: "normalize-before-lowercase", paths: [2]string{"İ.txt", "İ.txt"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			skill := librarySkillFixture("描述")
			for _, name := range test.paths {
				skill.Files = append(skill.Files, File{Path: name, Content: []byte(name)})
			}
			if _, err := NormalizeSkill(skill); err == nil {
				t.Fatalf("Unicode 规范等价路径通过了重复校验：%q", test.paths)
			}
		})
	}
}

func TestLibrarySkillRejectsUnicodeEquivalentParentPaths(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		parent string
		child  string
	}{
		{name: "composed-parent", parent: "café", child: "café/readme.txt"},
		{name: "decomposed-parent", parent: "café", child: "café/readme.txt"},
		{name: "case-insensitive", parent: "CAFÉ", child: "café/readme.txt"},
		{name: "nested-ancestor", parent: "references/café", child: "references/café/details/readme.txt"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			for _, order := range []struct {
				name  string
				paths [2]string
			}{
				{name: "parent-first", paths: [2]string{test.parent, test.child}},
				{name: "child-first", paths: [2]string{test.child, test.parent}},
			} {
				t.Run(order.name, func(t *testing.T) {
					t.Parallel()
					skill := librarySkillFixture("描述")
					for _, name := range order.paths {
						skill.Files = append(skill.Files, File{Path: name})
					}
					if _, err := NormalizeSkill(skill); err == nil {
						t.Fatalf("Unicode 规范等价父子路径通过了冲突校验：%q", order.paths)
					}
				})
			}
		})
	}
}

func TestLibrarySkillAllowsSingleUnicodePath(t *testing.T) {
	t.Parallel()
	for _, name := range []string{
		"café.txt", "café.txt",
		"café/readme.txt", "café/readme.txt",
		"İ.txt", "İ.txt",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			skill := librarySkillFixture("描述")
			skill.Files = append(skill.Files, File{Path: name})
			normalized, err := NormalizeSkill(skill)
			if err != nil {
				t.Fatalf("单独的 Unicode 路径被拒绝：%v", err)
			}
			if len(normalized.Files) != 2 || !slices.ContainsFunc(normalized.Files, func(file File) bool { return file.Path == name }) {
				t.Fatalf("快照未保留原始路径：%#v", normalized.Files)
			}
		})
	}
}
