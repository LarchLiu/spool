package library

import (
	"strings"
	"testing"
)

func TestLibraryRuntimeSizeBoundsAggregateWithoutCopying(t *testing.T) {
	asset := make([]byte, MaxSkillBytes)
	entry := Entry{Skill: &Skill{Files: []File{{Content: asset}}}}
	runtime := Runtime{Skills: []Entry{entry, entry, entry, entry}}
	if err := ValidateRuntimeSize(runtime); err != nil {
		t.Fatal("边界大小应通过", err)
	}
	runtime.Skills = append(runtime.Skills, entry)
	if err := ValidateRuntimeSize(runtime); err == nil || !strings.Contains(err.Error(), "64 MiB") {
		t.Fatal("各自未超限的资源未受总量限制", err)
	}
	if allocations := testing.AllocsPerRun(10, func() { _ = ValidateRuntimeSize(Runtime{Skills: []Entry{entry}}) }); allocations != 0 {
		t.Fatal("大小校验不应复制资源正文", allocations)
	}
	if err := ValidateRuntimeSize(Runtime{MCPs: make([]Entry, MaxRuntimeEntries+1)}); err == nil {
		t.Fatal("资源数量未受限制")
	}
}
