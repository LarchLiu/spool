package library

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
	"gopkg.in/yaml.v3"
)

const (
	MaxSkillFiles         = 256
	MaxSkillMarkdownBytes = 1 << 20
	MaxSkillFileBytes     = 16 << 20
	MaxSkillBytes         = 16 << 20
)

var skillName = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// ImportSkill 只读取目录，不执行脚本；根目录约束与文件身份复核避免越界和链接替换。
func ImportSkill(directory string) (Skill, error) {
	if strings.TrimSpace(directory) == "" {
		return Skill{}, fmt.Errorf("Skill 导入目录必填")
	}
	directory = filepath.Clean(directory)
	info, err := os.Lstat(directory)
	if err != nil {
		return Skill{}, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return Skill{}, fmt.Errorf("Skill 导入来源必须为普通目录，不能是链接")
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return Skill{}, err
	}
	defer root.Close()
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		return Skill{}, fmt.Errorf("Skill 导入目录在读取期间发生变化")
	}
	return ImportSkillRoot(root)
}

// ImportSkillRoot 从调用者已经验证并持有的目录句柄读取，不重新解析绝对路径。
// root 由调用者关闭；内容仍执行与本机目录导入相同的边界校验。
func ImportSkillRoot(root *os.Root) (Skill, error) {
	skill := Skill{Files: []File{}}
	total, count := 0, 0
	err := fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if name == "." {
			return nil
		}
		count++
		// 240 字节路径最多有 120 个非空分量；合法文件清单的隐式目录也须能读回。
		if count > MaxSkillFiles*120 {
			return fmt.Errorf("Skill 目录条目过多")
		}
		if err := validateSkillPath(name); err != nil {
			return err
		}
		stat, err := root.Lstat(filepath.FromSlash(name))
		if err != nil {
			return err
		}
		if stat.Mode()&os.ModeSymlink != 0 || (!stat.IsDir() && !stat.Mode().IsRegular()) {
			return fmt.Errorf("Skill 不能包含链接或特殊文件：%s", name)
		}
		if stat.IsDir() {
			return nil
		}
		limit := min(MaxSkillFileBytes, MaxSkillBytes-total)
		if name == "SKILL.md" {
			limit = min(limit, MaxSkillMarkdownBytes)
		}
		if len(skill.Files) >= MaxSkillFiles || stat.Size() > int64(limit) {
			return fmt.Errorf("Skill 文件数量或大小超过限制")
		}
		file, err := openSkillFile(root, filepath.FromSlash(name))
		if err != nil {
			return err
		}
		actual, statErr := file.Stat()
		if statErr != nil || !actual.Mode().IsRegular() || !os.SameFile(stat, actual) {
			file.Close()
			return fmt.Errorf("Skill 文件在读取期间发生变化：%s", name)
		}
		current, currentErr := root.Lstat(filepath.FromSlash(name))
		if currentErr != nil || !current.Mode().IsRegular() || !os.SameFile(actual, current) {
			file.Close()
			return fmt.Errorf("Skill 文件在读取期间发生变化：%s", name)
		}
		content, readErr := io.ReadAll(io.LimitReader(file, int64(limit)+1))
		closeErr := file.Close()
		if readErr != nil {
			return readErr
		}
		if closeErr != nil {
			return closeErr
		}
		if len(content) > limit {
			return fmt.Errorf("Skill 文件大小超过限制")
		}
		total += len(content)
		skill.Files = append(skill.Files, File{Path: name, Content: content, Executable: actual.Mode()&0111 != 0})
		return nil
	})
	if err != nil {
		return Skill{}, err
	}
	return NormalizeSkill(skill)
}

func validateSkillPath(name string) error {
	if !fs.ValidPath(name) || name == "." || len(name) > 240 || !utf8.ValidString(name) || hasControl(name) || strings.ContainsAny(name, "\\:<>\"|?*") {
		return fmt.Errorf("Skill 文件路径无效")
	}
	for _, part := range strings.Split(name, "/") {
		if strings.TrimSpace(part) != part || strings.HasSuffix(part, ".") {
			return fmt.Errorf("Skill 文件路径不兼容：%s", name)
		}
		base := strings.ToUpper(strings.SplitN(part, ".", 2)[0])
		if base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" || (len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9') {
			return fmt.Errorf("Skill 文件路径不兼容：%s", name)
		}
	}
	return nil
}

// NormalizeSkill 校验所有资源以及 SKILL.md 的真实 YAML frontmatter，生成独立且稳定排序的快照。
func NormalizeSkill(s Skill) (Skill, error) {
	if len(s.Files) == 0 || len(s.Files) > MaxSkillFiles {
		return s, fmt.Errorf("Skill 必须包含 SKILL.md，且最多 %d 个文件", MaxSkillFiles)
	}
	files := make([]File, len(s.Files))
	seen := map[string]bool{}
	total := 0
	var markdown []byte
	for i, file := range s.Files {
		if err := validateSkillPath(file.Path); err != nil {
			return s, err
		}
		key := strings.ToLower(norm.NFC.String(file.Path))
		if seen[key] {
			return s, fmt.Errorf("Skill 文件路径重复：%s", file.Path)
		}
		seen[key] = true
		if len(file.Content) > MaxSkillFileBytes || len(file.Content) > MaxSkillBytes-total {
			return s, fmt.Errorf("Skill 文件大小超过限制")
		}
		total += len(file.Content)
		files[i] = File{Path: file.Path, Content: bytes.Clone(file.Content), Executable: file.Executable}
		if file.Path == "SKILL.md" {
			if len(file.Content) > MaxSkillMarkdownBytes {
				return s, fmt.Errorf("SKILL.md 超过 1 MiB 限制")
			}
			markdown = file.Content
		}
	}
	for key := range seen {
		for parent := path.Dir(key); parent != "."; parent = path.Dir(parent) {
			if seen[parent] {
				return s, fmt.Errorf("Skill 文件与目录路径冲突")
			}
		}
	}
	if markdown == nil {
		return s, fmt.Errorf("Skill 缺少根目录 SKILL.md")
	}
	name, description, err := parseFrontmatter(markdown)
	if err != nil {
		return s, err
	}
	if s.Name != "" && s.Name != name || s.Description != "" && s.Description != description {
		return s, fmt.Errorf("Skill 元数据与 SKILL.md frontmatter 不一致")
	}
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	return Skill{Name: name, Description: description, Files: files}, nil
}

// UserInvocable reads only the immutable frontmatter; native discovery still validates support.
func UserInvocable(skill Skill) bool {
	for _, file := range skill.Files {
		if file.Path == "SKILL.md" {
			metadata, err := skillMetadata(file.Content)
			if err != nil {
				return false
			}
			value, exists := metadata["user-invocable"]
			return !exists || value == true
		}
	}
	return false
}

func parseFrontmatter(markdown []byte) (string, string, error) {
	metadata, err := skillMetadata(markdown)
	if err != nil {
		return "", "", err
	}
	name, nameOK := metadata["name"].(string)
	description, descriptionOK := metadata["description"].(string)
	description = strings.TrimSpace(description)
	if !nameOK || len(name) > 64 || !skillName.MatchString(name) {
		return "", "", fmt.Errorf("Skill name 必须为最多 64 字节的小写字母、数字和单个连字符")
	}
	if !descriptionOK || description == "" || len(description) > 1024 || strings.ContainsRune(description, 0) {
		return "", "", fmt.Errorf("Skill description 必填且最多 1024 字节")
	}
	return name, description, nil
}

func skillMetadata(markdown []byte) (map[string]any, error) {
	if !utf8.Valid(markdown) {
		return nil, fmt.Errorf("SKILL.md 必须为 UTF-8 文本")
	}
	lines := bytes.Split(markdown, []byte("\n"))
	if len(lines) < 3 || string(bytes.TrimSuffix(lines[0], []byte("\r"))) != "---" {
		return nil, fmt.Errorf("SKILL.md 必须以 YAML frontmatter 开始")
	}
	end := 0
	for i := 1; i < len(lines); i++ {
		if string(bytes.TrimSuffix(lines[i], []byte("\r"))) == "---" {
			end = i
			break
		}
	}
	if end == 0 {
		return nil, fmt.Errorf("SKILL.md frontmatter 缺少结束标记")
	}
	var metadata map[string]any
	decoder := yaml.NewDecoder(bytes.NewReader(bytes.Join(lines[1:end], []byte("\n"))))
	if err := decoder.Decode(&metadata); err != nil {
		return nil, fmt.Errorf("SKILL.md frontmatter YAML 无效")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("SKILL.md frontmatter 只能包含一个 YAML 文档")
	}
	return metadata, nil
}
