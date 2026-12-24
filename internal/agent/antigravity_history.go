package agent

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"spool/internal/library"
	chatmodel "spool/internal/model"

	_ "modernc.org/sqlite"
)

const (
	antigravityMaxSnapshotBytes       = 256 << 20
	antigravityMaxStepBytes           = 24 << 20
	antigravityMaxSteps               = 100000
	antigravityMaxMetadataBytes       = 64 << 10
	antigravityMaxProjectedMediaBytes = 32 << 20
)

var (
	ErrAntigravityHistoryChanged     = errors.New("Antigravity history changed during reading")
	ErrAntigravityHistoryUnavailable = errors.New("Antigravity native history is unavailable")
	ErrAntigravityHistoryUnindexed   = errors.New("Antigravity history has no verified working directory")
	ErrAntigravityHistoryConflict    = errors.New("Antigravity native history has conflicting sources")
	ErrAntigravityDirectoryMismatch  = errors.New("Antigravity history working directory does not match")
	errAntigravitySummaryInvalid     = errors.New("Antigravity history summary is invalid or conflicting")
)

// AntigravityHistorySource 只供可信宿主使用；路径、目录和实例指纹不直接下发客户端。
type AntigravityHistorySource struct {
	SessionID, Directory, Title            string
	Instance, Identity, Generation, Format string
	CreatedAt, UpdatedAt, FileSize         int64
	fileInfo, walInfo                      os.FileInfo
}

// AntigravityHistoryStep 是成功展示的原生消息步骤，不是合成的 ACP 身份。
// Parts 仅用于已由 wire messageId 绑定的消息完整性检查，不持久化。
type AntigravityHistoryStep struct {
	TurnID string
	Parts  []chatmodel.Part
}

// AntigravityHistory 保留原生 step 身份；未知记录只计入部分读取状态，不伪造正文。
type AntigravityHistory struct {
	AntigravityHistorySource
	Turns            []chatmodel.Turn
	Status           string
	SkippedSteps     int
	LastIndex        int64
	InvokedSubagents bool
	// TurnSteps maps display turn IDs only to verified native user-step indices.
	// It is not a JSONL offset or an ACP message/cursor identity.
	TurnSteps map[string]int64
	// Steps 只包含成功投影的消息／思考步骤，真实 idx 不因坏行而重编号。
	Steps map[int64]AntigravityHistoryStep
	// TurnStarts 是展示分界，包含没有用户输入的原生回合，不用于认领操作者。
	TurnStarts map[string]int64
}

// AntigravitySessionLister 不启动 CLI。Root 是 GEMINI_HOME，而不是 conversations 目录。
type AntigravitySessionLister struct{ Root string }

func (l AntigravitySessionLister) ListSessions(ctx context.Context, options ListSessionsOptions) ([]LocalSession, error) {
	root, err := antigravityRoot(l.Root)
	if err != nil {
		return nil, err
	}
	var candidates []LocalSession
	seen := make(map[string]bool)
	for _, format := range []string{"antigravity-cli", "antigravity-acp"} {
		directory := filepath.Join(root, format, "conversations")
		entries, err := os.ReadDir(directory)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("Antigravity history directory is unavailable")
		}
		if err := rejectAntigravitySymlinks(root, directory); err != nil {
			return nil, err
		}
		type candidate struct {
			path     string
			modified time.Time
		}
		files := make([]candidate, 0, len(entries))
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || !strings.HasSuffix(entry.Name(), ".db") {
				continue
			}
			id := strings.TrimSuffix(entry.Name(), ".db")
			if !safeAntigravityNativeID(id) || seen[format+"\x00"+id] {
				continue
			}
			info, err := entry.Info()
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			files = append(files, candidate{filepath.Join(directory, entry.Name()), info.ModTime()})
		}
		sort.Slice(files, func(i, j int) bool { return files[i].modified.After(files[j].modified) })
		if len(files) > localSessionDiscoveryLimit {
			files = files[:localSessionDiscoveryLimit]
		}
		metadata, err := loadAntigravitySummary(ctx, root, format)
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			source, err := statAntigravityHistory(ctx, file.path, metadata)
			if err != nil {
				continue
			}
			seen[format+"\x00"+source.SessionID] = true
			if options.Directory != "" && canonicalAntigravityDirectory(options.Directory) != canonicalAntigravityDirectory(source.Directory) {
				continue
			}
			candidates = append(candidates, LocalSession{ID: source.SessionID, Path: file.path, Directory: source.Directory, Title: source.Title,
				FileSize: source.FileSize, Generation: source.Generation, Backend: chatmodel.BackendAntigravity,
				CreatedAt: source.CreatedAt, UpdatedAt: source.UpdatedAt, TitleAuthoritative: source.Title != ""})
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].UpdatedAt != candidates[j].UpdatedAt {
			return candidates[i].UpdatedAt > candidates[j].UpdatedAt
		}
		return candidates[i].ID < candidates[j].ID
	})
	offset := max(options.Offset, 0)
	if offset >= len(candidates) {
		return []LocalSession{}, nil
	}
	candidates = candidates[offset:]
	if options.Limit > 0 && len(candidates) > options.Limit {
		candidates = candidates[:options.Limit]
	}
	return candidates, nil
}

// StatAntigravityHistory 不解析 steps，供导入提交前与恢复准入再次检查源绑定。
func StatAntigravityHistory(ctx context.Context, path string) (AntigravityHistorySource, error) {
	root, format, _, err := antigravityPath(path)
	if err != nil {
		return AntigravityHistorySource{}, err
	}
	metadata, err := loadAntigravitySummary(ctx, root, format)
	if err != nil {
		return AntigravityHistorySource{}, err
	}
	return statAntigravityHistory(ctx, path, metadata)
}

func ReadAntigravityHistory(ctx context.Context, path string) (AntigravityHistory, error) {
	return ReadAntigravityHistoryForProfile(ctx, path, ACPProfile{Backend: chatmodel.BackendAntigravity}, library.Runtime{})
}

// AntigravityProtectionFingerprint hashes the exact redacted values applied
// by ReadAntigravityHistoryForProfile so memory caches invalidate whenever
// profile environment or Library secrets change.
func AntigravityProtectionFingerprint(profile ACPProfile, resources library.Runtime) string {
	profile.Env = antigravityProfileEnv(profile)
	protected := protectedACPValues(profile, MCPServer{}, resources)
	h := sha256.New()
	for _, value := range protected {
		_, _ = fmt.Fprintf(h, "%d:%s\x00", len(value), value)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ReadAntigravityHistoryForProfile supplies the effective profile environment and
// Library secrets to the pure projection before any text is exposed. No CLI or
// business hook is invoked; the path must still be verified by the trusted host.
func ReadAntigravityHistoryForProfile(ctx context.Context, path string, profile ACPProfile, resources library.Runtime) (AntigravityHistory, error) {
	if err := ctx.Err(); err != nil {
		return AntigravityHistory{}, err
	}
	if profile.Backend != chatmodel.BackendAntigravity {
		return AntigravityHistory{}, errors.New("invalid Antigravity history profile")
	}
	profile.Env = antigravityProfileEnv(profile)
	protected := protectedACPValues(profile, MCPServer{}, resources)
	for range 3 {
		history, err := readAntigravityHistory(ctx, path, protected)
		if errors.Is(err, ErrAntigravityHistoryChanged) {
			continue
		}
		return history, err
	}
	return AntigravityHistory{}, ErrAntigravityHistoryChanged
}

func readAntigravityHistory(ctx context.Context, path string, protected []string) (AntigravityHistory, error) {
	source, err := StatAntigravityHistory(ctx, path)
	if err != nil {
		return AntigravityHistory{}, err
	}
	history := AntigravityHistory{AntigravityHistorySource: source, Turns: []chatmodel.Turn{}, Status: "complete", LastIndex: -1, TurnSteps: map[string]int64{}}
	history.Title = cleanACPVisible(source.Title, protected)
	if source.FileSize == 0 {
		return history, nil
	}
	db, cleanup, err := snapshotAntigravityDB(ctx, path, source.fileInfo, source.walInfo)
	if err != nil {
		return AntigravityHistory{}, err
	}
	defer cleanup()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return AntigravityHistory{}, errors.New("Antigravity history snapshot is unavailable")
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT idx, step_payload FROM steps ORDER BY idx`)
	if err != nil {
		var count int
		if scanErr := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`).Scan(&count); scanErr == nil && count == 0 {
			return history, nil
		}
		history.Status, history.SkippedSteps = "partial", 1
		return history, nil
	}
	defer rows.Close()
	projection := newAntigravityProjection(source.SessionID, source.Instance+"\x00"+source.Format)
	var total int64
	count := 0
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return AntigravityHistory{}, err
		}
		var idx int64
		var payload []byte
		if err := rows.Scan(&idx, &payload); err != nil {
			return AntigravityHistory{}, errors.New("Antigravity history row is invalid")
		}
		history.LastIndex = max(history.LastIndex, idx)
		count++
		total += int64(len(payload))
		if count > antigravityMaxSteps || total > antigravityMaxSnapshotBytes {
			history.Status = "partial"
			history.SkippedSteps++
			break
		}
		if idx < 0 || len(payload) > antigravityMaxStepBytes {
			history.Status = "partial"
			history.SkippedSteps++
			continue
		}
		step, err := decodeAntigravityStep(payload)
		if err != nil || step.unknown {
			history.Status = "partial"
			history.SkippedSteps++
			if err != nil {
				continue
			}
		}
		projection.add(idx, step)
	}
	if err := rows.Err(); err != nil {
		return AntigravityHistory{}, errors.New("Antigravity history snapshot could not be read")
	}
	if err := rows.Close(); err != nil {
		return AntigravityHistory{}, err
	}
	if err := tx.Commit(); err != nil {
		return AntigravityHistory{}, err
	}
	latest, err := StatAntigravityHistory(ctx, path)
	if err != nil {
		return AntigravityHistory{}, err
	}
	if latest.Generation != source.Generation {
		return AntigravityHistory{}, ErrAntigravityHistoryChanged
	}
	history.Turns, history.TurnSteps = projection.project(protected)
	history.InvokedSubagents = projection.invokedSubagents
	history.Steps = projection.steps
	history.TurnStarts = projection.starts
	if projection.limited || projection.mediaLimited {
		history.Status = "partial"
		history.SkippedSteps++
	}
	if err := ctx.Err(); err != nil {
		return AntigravityHistory{}, err
	}
	return history, nil
}

func antigravityProfileEnv(profile ACPProfile) []string {
	keyOf := func(key string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(key)
		}
		return key
	}
	remove := map[string]bool{"SPOOL_AGENT_MCP_AUTHORIZATION": true}
	for _, key := range profile.RemoveEnv {
		remove[keyOf(key)] = true
	}
	for _, entry := range profile.Env {
		key, _, _ := strings.Cut(entry, "=")
		remove[keyOf(key)] = true
	}
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool { key, _, _ := strings.Cut(entry, "="); return remove[keyOf(key)] })
	for _, entry := range profile.Env {
		key, _, _ := strings.Cut(entry, "=")
		if keyOf(key) != "SPOOL_AGENT_MCP_AUTHORIZATION" {
			env = append(env, entry)
		}
	}
	return env
}

// AntigravityHistoryRoot 解析 profile 实际对应的 provider 根目录，不启动 CLI 或计算代理环境。
func AntigravityHistoryRoot(profile ACPProfile, cwd string) (string, error) {
	if profile.Backend != chatmodel.BackendAntigravity || !filepath.IsAbs(cwd) || strings.ContainsAny(cwd, "\x00\r\n") {
		return "", errors.New("invalid Antigravity history profile or working directory")
	}
	env := antigravityProfileEnv(profile)
	value := func(name string) string {
		for i := len(env) - 1; i >= 0; i-- {
			key, value, _ := strings.Cut(env[i], "=")
			if key == name || runtime.GOOS == "windows" && strings.EqualFold(key, name) {
				return value
			}
		}
		return ""
	}
	root := value("GEMINI_HOME")
	if root == "" {
		home := value("HOME")
		if runtime.GOOS == "windows" {
			home = value("USERPROFILE")
		}
		if home == "" {
			return "", errors.New("Antigravity effective provider home is unavailable")
		}
		if !filepath.IsAbs(home) || strings.ContainsAny(home, "\x00\r\n") {
			return "", errors.New("invalid Antigravity effective home")
		}
		root = filepath.Join(home, ".gemini")
	}
	if !filepath.IsAbs(root) || strings.ContainsAny(root, "\x00\r\n") {
		return "", errors.New("invalid Antigravity effective provider home")
	}
	return filepath.Clean(root), nil
}

// LocateAntigravityHistory 按固定目录布局定位原生会话文件；若新旧布局同时存在则报冲突。
func LocateAntigravityHistory(ctx context.Context, profile ACPProfile, nativeID, cwd string) (string, AntigravityHistorySource, error) {
	if err := ctx.Err(); err != nil {
		return "", AntigravityHistorySource{}, err
	}
	if !safeAntigravityNativeID(nativeID) {
		return "", AntigravityHistorySource{}, ErrAntigravityHistoryUnavailable
	}
	root, err := AntigravityHistoryRoot(profile, cwd)
	if err != nil {
		return "", AntigravityHistorySource{}, err
	}
	var paths []string
	var statErr error
	for _, format := range []string{"antigravity-cli", "antigravity-acp"} {
		if err := ctx.Err(); err != nil {
			return "", AntigravityHistorySource{}, err
		}
		path := filepath.Join(root, format, "conversations", nativeID+".db")
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			statErr = err
			continue
		}
		paths = append(paths, path)
	}
	if len(paths) > 1 {
		return "", AntigravityHistorySource{}, ErrAntigravityHistoryConflict
	}
	if statErr != nil {
		return "", AntigravityHistorySource{}, statErr
	}
	if len(paths) == 0 {
		return "", AntigravityHistorySource{}, ErrAntigravityHistoryUnavailable
	}
	path := paths[0]
	source, err := StatAntigravityHistory(ctx, path)
	if err != nil {
		if errors.Is(err, ErrAntigravityHistoryUnindexed) {
			return "", AntigravityHistorySource{}, fmt.Errorf("%w: %w", ErrAntigravityHistoryUnavailable, err)
		}
		return "", AntigravityHistorySource{}, err
	}
	if source.SessionID != nativeID || source.Instance == "" || source.Identity == "" {
		return "", AntigravityHistorySource{}, ErrAntigravityHistoryUnavailable
	}
	if canonicalAntigravityDirectory(source.Directory) != canonicalAntigravityDirectory(cwd) {
		return "", AntigravityHistorySource{}, ErrAntigravityDirectoryMismatch
	}
	return path, source, nil
}

func canonicalAntigravityDirectory(path string) string {
	if path == "" {
		return ""
	}
	clean := filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	return clean
}

func antigravityRoot(root string) (string, error) {
	if root == "" {
		root = os.Getenv("GEMINI_HOME")
	}
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		root = filepath.Join(home, ".gemini")
	}
	if !filepath.IsAbs(root) || strings.ContainsAny(root, "\x00\r\n") {
		return "", errors.New("invalid Antigravity provider home")
	}
	return filepath.Clean(root), nil
}

func safeAntigravityNativeID(id string) bool {
	if id == "" || len(id) > 256 || id == "." || id == ".." || strings.HasPrefix(id, ".") {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func antigravityPath(path string) (root, format, id string, err error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsAny(path, "\x00\r\n") || filepath.Ext(path) != ".db" {
		err = errors.New("invalid Antigravity history path")
		return
	}
	id = strings.TrimSuffix(filepath.Base(path), ".db")
	parent := filepath.Dir(path)
	format = filepath.Base(filepath.Dir(parent))
	root = filepath.Dir(filepath.Dir(parent))
	if filepath.Base(parent) != "conversations" || format != "antigravity-cli" && format != "antigravity-acp" || !safeAntigravityNativeID(id) {
		err = errors.New("invalid Antigravity history source")
		return
	}
	err = rejectAntigravitySymlinks(root, path)
	return
}

func rejectAntigravitySymlinks(root, path string) error {
	relative, err := filepath.Rel(root, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return errors.New("Antigravity history path escapes provider home")
	}
	current := root
	for _, component := range append([]string{""}, strings.Split(relative, string(filepath.Separator))...) {
		if component != "" {
			current = filepath.Join(current, component)
		}
		info, err := os.Lstat(current)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("Antigravity history symlinks are not accepted")
		}
	}
	return nil
}

type antigravitySummary struct {
	directory, title string
	invalid          bool
}

type antigravitySummaryCacheEntry struct {
	fingerprint string
	summaries   map[string]antigravitySummary
}

var (
	antigravitySummaryCacheMu sync.Mutex
	antigravitySummaryCache   = map[string]antigravitySummaryCacheEntry{}
)

func antigravitySummaryFingerprint(path string) (string, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if info.Size() == 0 {
		return "", false, nil
	}
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "%d:%d:%s;", info.Size(), info.ModTime().UnixNano(), antigravityLegacyFileIdentity(info))
	if wal, err := os.Lstat(path + "-wal"); err == nil {
		_, _ = fmt.Fprintf(&b, "%d:%d:%s", wal.Size(), wal.ModTime().UnixNano(), antigravityLegacyFileIdentity(wal))
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", false, err
	}
	return b.String(), true, nil
}

func loadAntigravitySummary(ctx context.Context, root, format string) (map[string]antigravitySummary, error) {
	out := make(map[string]antigravitySummary)
	if format != "antigravity-cli" {
		return out, nil
	}
	path := filepath.Join(root, format, "conversation_summaries.db")
	fingerprint, present, err := antigravitySummaryFingerprint(path)
	if err != nil || !present {
		return out, err
	}
	if err := rejectAntigravitySymlinks(root, path); err != nil {
		return nil, err
	}
	antigravitySummaryCacheMu.Lock()
	if cached, ok := antigravitySummaryCache[path]; ok && cached.fingerprint == fingerprint {
		antigravitySummaryCacheMu.Unlock()
		return cached.summaries, nil
	}
	antigravitySummaryCacheMu.Unlock()
	db, cleanup, err := snapshotAntigravityDB(ctx, path)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	rows, err := db.QueryContext(ctx, `SELECT conversation_id, title, workspace_uris FROM conversation_summaries LIMIT 100000`)
	if err != nil {
		return nil, errors.New("unsupported Antigravity summary schema")
	}
	defer rows.Close()
	conflicting := make(map[string]bool)
	for rows.Next() {
		var id string
		var title, workspace sql.NullString
		if err := rows.Scan(&id, &title, &workspace); err != nil {
			return nil, errors.New("invalid Antigravity summary")
		}
		if !safeAntigravityNativeID(id) || conflicting[id] {
			continue
		}
		var uris []string
		if len(workspace.String) > antigravityMaxMetadataBytes || json.Unmarshal([]byte(workspace.String), &uris) != nil || len(uris) == 0 {
			out[id] = antigravitySummary{invalid: true}
			conflicting[id] = true
			continue
		}
		directory := antigravityFileURI(uris[0])
		if directory == "" {
			out[id] = antigravitySummary{invalid: true}
			conflicting[id] = true
			continue
		}
		if previous, exists := out[id]; exists && previous.directory != directory {
			out[id] = antigravitySummary{invalid: true}
			conflicting[id] = true
			continue
		}
		out[id] = antigravitySummary{directory: directory, title: chatmodel.Clip(strings.Join(strings.Fields(title.String), " "), 200)}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	antigravitySummaryCacheMu.Lock()
	if len(antigravitySummaryCache) >= 8 {
		clear(antigravitySummaryCache)
	}
	antigravitySummaryCache[path] = antigravitySummaryCacheEntry{fingerprint: fingerprint, summaries: out}
	antigravitySummaryCacheMu.Unlock()
	return out, nil
}

func antigravityFileURI(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "file" || u.Host != "" && u.Host != "localhost" || u.RawQuery != "" || u.Fragment != "" || !filepath.IsAbs(u.Path) || strings.ContainsAny(u.Path, "\x00\r\n") {
		return ""
	}
	return filepath.Clean(u.Path)
}

func statAntigravityHistory(ctx context.Context, path string, summaries map[string]antigravitySummary) (AntigravityHistorySource, error) {
	if err := ctx.Err(); err != nil {
		return AntigravityHistorySource{}, err
	}
	root, format, id, err := antigravityPath(path)
	if err != nil {
		return AntigravityHistorySource{}, err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return AntigravityHistorySource{}, errors.New("Antigravity history file is unavailable")
	}
	metadata := summaries[id]
	var sidecar []byte
	if format == "antigravity-acp" {
		metaPath := strings.TrimSuffix(path, ".db") + ".meta"
		if err := rejectAntigravitySymlinks(root, metaPath); err != nil {
			return AntigravityHistorySource{}, err
		}
		file, err := os.Open(metaPath)
		if err != nil {
			return AntigravityHistorySource{}, err
		}
		sidecar, err = io.ReadAll(io.LimitReader(file, antigravityMaxMetadataBytes+1))
		_ = file.Close()
		var meta struct {
			CWD       string `json:"cwd"`
			Title     string `json:"title"`
			SessionID string `json:"session_id"`
			ParentID  string `json:"parent_id"`
			Parent    string `json:"parentId"`
		}
		if err != nil || len(sidecar) > antigravityMaxMetadataBytes || json.Unmarshal(sidecar, &meta) != nil || meta.SessionID != "" && meta.SessionID != id || meta.ParentID != "" || meta.Parent != "" {
			return AntigravityHistorySource{}, errors.New("invalid Antigravity legacy metadata")
		}
		if !filepath.IsAbs(meta.CWD) || strings.ContainsAny(meta.CWD, "\x00\r\n") {
			return AntigravityHistorySource{}, errors.New("invalid Antigravity legacy metadata")
		}
		metadata.directory = filepath.Clean(meta.CWD)
		metadata.title = chatmodel.Clip(strings.Join(strings.Fields(meta.Title), " "), 200)
		metadata.invalid = false
	}
	if metadata.invalid {
		return AntigravityHistorySource{}, errAntigravitySummaryInvalid
	}
	if metadata.directory == "" {
		return AntigravityHistorySource{}, ErrAntigravityHistoryUnindexed
	}
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%s\x00", path, id, format, metadata.directory, metadata.title)
	_, _ = h.Write(sidecar)
	updated := info.ModTime()
	var walInfo os.FileInfo
	var dbIdentity string
	for _, suffix := range []string{"", "-wal"} {
		fileInfo, err := os.Lstat(path + suffix)
		if errors.Is(err, os.ErrNotExist) && suffix != "" {
			_, _ = io.WriteString(h, "no-wal\x00")
			continue
		}
		if err != nil || !fileInfo.Mode().IsRegular() || fileInfo.Mode()&os.ModeSymlink != 0 {
			return AntigravityHistorySource{}, errors.New("Antigravity source is not a regular file")
		}
		if suffix == "" && (!os.SameFile(info, fileInfo) || info.Size() != fileInfo.Size() || !info.ModTime().Equal(fileInfo.ModTime())) {
			return AntigravityHistorySource{}, ErrAntigravityHistoryChanged
		}
		fileIdentity, err := antigravityPathFileIdentity(path+suffix, fileInfo)
		if err != nil {
			return AntigravityHistorySource{}, err
		}
		_, _ = fmt.Fprintf(h, "%s\x00%d\x00%d\x00%s\x00", suffix, fileInfo.Size(), fileInfo.ModTime().UnixNano(), fileIdentity)
		if fileInfo.ModTime().After(updated) {
			updated = fileInfo.ModTime()
		}
		if suffix == "" {
			dbIdentity = fileIdentity
		}
		if suffix == "-wal" {
			walInfo = fileInfo
		}
	}
	instance := sha256.Sum256([]byte(root))
	// Identity 只绑定跨重启稳定的 DB 文件身份；正常追加、WAL 提交、mtime 变化和重启不改变它。
	identity := ""
	if dbIdentity != "" {
		hash := sha256.Sum256([]byte(dbIdentity))
		identity = antigravityIdentityPrefix + hex.EncodeToString(hash[:])
	}
	return AntigravityHistorySource{SessionID: id, Directory: metadata.directory, Title: metadata.title,
		Instance: hex.EncodeToString(instance[:]), Identity: identity, Generation: hex.EncodeToString(h.Sum(nil)), Format: format,
		CreatedAt: info.ModTime().UnixMilli(), UpdatedAt: updated.UnixMilli(), FileSize: info.Size(), fileInfo: info, walInfo: walInfo}, nil
}

const antigravityIdentityPrefix = "antigravity-file-v1:"

type antigravityLegacyIdentityCacheKey struct {
	stored   string
	identity string
	dev      uint64
	signed32 bool
}

var (
	antigravityLegacyIdentityMu    sync.Mutex
	antigravityLegacyIdentityCache = map[antigravityLegacyIdentityCacheKey]bool{}
	antigravityLegacyDevHints      = map[uint64][]uint64{}
)

// MatchesIdentity 检查已持久化的来源身份是否仍对应当前原生 DB 文件。
// 除匹配当前无 Dev 的稳定格式外，还兼容旧版本写入的 SHA256("Dev=...;Ino=...;") 哈希：
// 在 macOS/Linux 上仅接受同一设备主号、相近次号且精确匹配当前 Ino 的历史哈希，
// 既能恢复跨重启 st_dev 变化的旧绑定，又不放过文件替换（Ino 变化）或伪造身份。
func (s AntigravityHistorySource) MatchesIdentity(stored string) bool {
	if s.Identity == "" || stored == "" {
		return false
	}
	if stored == s.Identity {
		return true
	}
	if s.fileInfo == nil {
		return false
	}
	target, ok := decodeAntigravityLegacyIdentityHex(stored)
	if !ok {
		return false
	}
	if legacy := antigravityLegacyFileIdentity(s.fileInfo); legacy != "" && sha256.Sum256([]byte(legacy)) == target {
		return true
	}
	dev, ino, signed32, ok := antigravityUnixDevIno(s.fileInfo)
	if !ok {
		return false
	}
	key := antigravityLegacyIdentityCacheKey{stored: stored, identity: s.Identity, dev: dev, signed32: signed32}
	antigravityLegacyIdentityMu.Lock()
	if matched, exists := antigravityLegacyIdentityCache[key]; exists {
		antigravityLegacyIdentityMu.Unlock()
		return matched
	}
	hints := slices.Clone(antigravityLegacyDevHints[dev])
	antigravityLegacyIdentityMu.Unlock()

	matched, matchedDev := matchAntigravityLegacyUnixDev(runtime.GOOS, target, dev, ino, signed32, hints)

	antigravityLegacyIdentityMu.Lock()
	if len(antigravityLegacyIdentityCache) >= 1024 {
		clear(antigravityLegacyIdentityCache)
	}
	antigravityLegacyIdentityCache[key] = matched
	if matched {
		if _, exists := antigravityLegacyDevHints[dev]; !exists && len(antigravityLegacyDevHints) >= 64 {
			clear(antigravityLegacyDevHints)
		}
		if !slices.Contains(antigravityLegacyDevHints[dev], matchedDev) {
			if len(antigravityLegacyDevHints[dev]) >= 16 {
				antigravityLegacyDevHints[dev] = antigravityLegacyDevHints[dev][1:]
			}
			antigravityLegacyDevHints[dev] = append(antigravityLegacyDevHints[dev], matchedDev)
		}
	}
	antigravityLegacyIdentityMu.Unlock()
	return matched
}

func decodeAntigravityLegacyIdentityHex(stored string) ([sha256.Size]byte, bool) {
	var target [sha256.Size]byte
	if len(stored) != sha256.Size*2 {
		return target, false
	}
	for i := 0; i < len(stored); i++ {
		c := stored[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return target, false
		}
	}
	decoded, err := hex.DecodeString(stored)
	if err != nil || len(decoded) != sha256.Size {
		return target, false
	}
	copy(target[:], decoded)
	return target, true
}

func matchAntigravityLegacyUnixDev(goos string, target [sha256.Size]byte, currentDev, ino uint64, signed32 bool, hints []uint64) (bool, uint64) {
	major, currentMinor, maxMinor, mkdev, ok := antigravityUnixDevMajorMinor(goos, currentDev)
	if !ok {
		return false, 0
	}
	for _, hint := range hints {
		hintMajor, _, _, _, hintOK := antigravityUnixDevMajorMinor(goos, hint)
		if hintOK && hintMajor == major && hint != currentDev && antigravityLegacyDevInoMatches(hint, ino, signed32, target) {
			return true, hint
		}
	}
	const (
		scanLimit      = 1024
		neighborRadius = 512
	)
	for minor := uint64(0); minor < scanLimit; minor++ {
		if minor == currentMinor {
			continue
		}
		candidate := mkdev(major, minor)
		if antigravityLegacyDevInoMatches(candidate, ino, signed32, target) {
			return true, candidate
		}
	}
	if currentMinor+neighborRadius >= scanLimit {
		start := uint64(scanLimit)
		if currentMinor > neighborRadius && currentMinor-neighborRadius > start {
			start = currentMinor - neighborRadius
		}
		end := maxMinor
		if currentMinor <= maxMinor-neighborRadius {
			end = currentMinor + neighborRadius
		}
		for minor := start; minor <= end; minor++ {
			if minor == currentMinor {
				continue
			}
			candidate := mkdev(major, minor)
			if antigravityLegacyDevInoMatches(candidate, ino, signed32, target) {
				return true, candidate
			}
			if minor == maxMinor {
				break
			}
		}
	}
	return false, 0
}

func antigravityUnixDevMajorMinor(goos string, dev uint64) (uint64, uint64, uint64, func(major, minor uint64) uint64, bool) {
	switch goos {
	case "darwin":
		return (dev >> 24) & 0xff, dev & 0xffffff, 0xffffff, func(major, minor uint64) uint64 {
			return ((major & 0xff) << 24) | (minor & 0xffffff)
		}, true
	case "linux":
		major := ((dev & 0x00000000000fff00) >> 8) | ((dev & 0xfffff00000000000) >> 32)
		minor := (dev & 0x00000000000000ff) | ((dev & 0x00000ffffff00000) >> 12)
		return major, minor, 0xffffffff, func(major, minor uint64) uint64 {
			return ((major & 0x00000fff) << 8) |
				((major & 0xfffff000) << 32) |
				((minor & 0x000000ff) << 0) |
				((minor & 0xffffff00) << 12)
		}, true
	default:
		return 0, 0, 0, nil, false
	}
}

func antigravityLegacyDevInoMatches(dev, ino uint64, signed32 bool, target [sha256.Size]byte) bool {
	var buf [64]byte
	b := append(buf[:0], "Dev="...)
	if signed32 {
		b = strconv.AppendInt(b, int64(int32(uint32(dev))), 10)
	} else {
		b = strconv.AppendUint(b, dev, 10)
	}
	b = append(b, ";Ino="...)
	b = strconv.AppendUint(b, ino, 10)
	b = append(b, ';')
	return sha256.Sum256(b) == target
}

func antigravityUnixDevIno(info os.FileInfo) (uint64, uint64, bool, bool) {
	v := reflect.ValueOf(info.Sys())
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return 0, 0, false, false
	}
	dev, signed32, ok := antigravityReflectDev(v.FieldByName("Dev"))
	if !ok {
		return 0, 0, false, false
	}
	ino, ok := antigravityReflectNonNegUint(v.FieldByName("Ino"))
	if !ok {
		return 0, 0, false, false
	}
	return dev, ino, signed32, true
}

func antigravityReflectDev(v reflect.Value) (uint64, bool, bool) {
	if !v.IsValid() {
		return 0, false, false
	}
	switch v.Kind() {
	case reflect.Int32:
		return uint64(uint32(v.Int())), true, true
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int64:
		n := v.Int()
		if n < 0 {
			return 0, false, false
		}
		return uint64(n), false, true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return v.Uint(), false, true
	default:
		return 0, false, false
	}
}

func antigravityReflectNonNegUint(v reflect.Value) (uint64, bool) {
	if !v.IsValid() {
		return 0, false
	}
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n := v.Int()
		if n < 0 {
			return 0, false
		}
		return uint64(n), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return v.Uint(), true
	default:
		return 0, false
	}
}

// antigravityFileIdentity 只提取跨重启稳定的文件身份字段，不含 Unix st_dev
// （macOS APFS、Linux Btrfs/ZFS/FUSE 等在重启或挂载变化时可能重新分配设备号）。
func antigravityFileIdentity(info os.FileInfo) string {
	return antigravityFileIdentityFields(info, "Ino", "CreationTime", "FileIndexHigh", "FileIndexLow", "VolumeSerialNumber")
}

func antigravityLegacyFileIdentity(info os.FileInfo) string {
	return antigravityFileIdentityFields(info, "Dev", "Ino", "CreationTime", "FileIndexHigh", "FileIndexLow", "VolumeSerialNumber")
}

func antigravityFileIdentityFields(info os.FileInfo, names ...string) string {
	v := reflect.ValueOf(info.Sys())
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return ""
	}
	var identity strings.Builder
	for _, name := range names {
		field := v.FieldByName(name)
		if field.IsValid() && field.CanInterface() {
			_, _ = fmt.Fprintf(&identity, "%s=%v;", name, field.Interface())
		}
	}
	return identity.String()
}

// 在私有副本中由 SQLite 处理 WAL，源文件从不交给 SQLite 打开。
func snapshotAntigravityDB(ctx context.Context, path string, expected ...os.FileInfo) (*sql.DB, func(), error) {
	root, err := antigravityScratchRoot()
	if err != nil {
		return nil, nil, err
	}
	directory, err := os.MkdirTemp(root, "snapshot.")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(directory) }
	failed := true
	defer func() {
		if failed {
			cleanup()
		}
	}()
	var before []os.FileInfo
	for i, suffix := range []string{"", "-wal"} {
		info, err := os.Lstat(path + suffix)
		if len(expected) > i {
			if expected[i] == nil {
				if !errors.Is(err, os.ErrNotExist) {
					return nil, nil, ErrAntigravityHistoryChanged
				}
			} else if err != nil || !os.SameFile(expected[i], info) || expected[i].Size() != info.Size() || !expected[i].ModTime().Equal(info.ModTime()) {
				return nil, nil, ErrAntigravityHistoryChanged
			}
		}
		if errors.Is(err, os.ErrNotExist) && suffix != "" {
			before = append(before, nil)
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > antigravityMaxSnapshotBytes {
			return nil, nil, errors.New("Antigravity snapshot source is unavailable or exceeds the limit")
		}
		before = append(before, info)
		input, err := os.Open(path + suffix)
		if err != nil {
			return nil, nil, err
		}
		opened, err := input.Stat()
		if err != nil || !os.SameFile(info, opened) {
			_ = input.Close()
			return nil, nil, ErrAntigravityHistoryChanged
		}
		output, err := os.OpenFile(filepath.Join(directory, "history.db"+suffix), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			_ = input.Close()
			return nil, nil, err
		}
		_, err = copyAntigravityFile(ctx, output, io.LimitReader(input, antigravityMaxSnapshotBytes+1))
		closeErr := output.Close()
		_ = input.Close()
		if err != nil {
			return nil, nil, err
		}
		if closeErr != nil {
			return nil, nil, closeErr
		}
	}
	for i, suffix := range []string{"", "-wal"} {
		after, err := os.Lstat(path + suffix)
		if before[i] == nil {
			if !errors.Is(err, os.ErrNotExist) {
				return nil, nil, ErrAntigravityHistoryChanged
			}
		} else if err != nil || !os.SameFile(before[i], after) || before[i].Size() != after.Size() || !before[i].ModTime().Equal(after.ModTime()) {
			return nil, nil, ErrAntigravityHistoryChanged
		}
	}
	dsn := (&url.URL{Scheme: "file", Path: filepath.Join(directory, "history.db")}).String() + "?mode=rw&_pragma=busy_timeout(1000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `PRAGMA query_only=ON`); err != nil {
		_ = db.Close()
		return nil, nil, errors.New("Antigravity snapshot could not be opened")
	}
	failed = false
	return db, func() { _ = db.Close(); cleanup() }, nil
}

func copyAntigravityFile(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	buffer := make([]byte, 64<<10)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, err := src.Read(buffer)
		if n != 0 {
			total += int64(n)
			if total > antigravityMaxSnapshotBytes {
				return total, errors.New("Antigravity snapshot exceeds the limit")
			}
			if _, writeErr := dst.Write(buffer[:n]); writeErr != nil {
				return total, writeErr
			}
		}
		if errors.Is(err, io.EOF) {
			return total, nil
		}
		if err != nil {
			return total, err
		}
	}
}

func antigravityScratchRoot() (string, error) {
	if run := os.Getenv("SPOOL_RUN_ROOT"); run != "" {
		root := filepath.Join(run, "agy-history")
		if err := os.MkdirAll(root, 0700); err != nil {
			return "", err
		}
		return root, nil
	}
	name := strconv.Itoa(os.Getuid())
	if current, err := user.Current(); err == nil && current.Uid != "" {
		name = current.Uid
	}
	name = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, name)
	root := filepath.Join(os.TempDir(), "spool-"+name, "spool")
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	if err := rejectAntigravitySymlinks(filepath.Dir(root), root); err != nil {
		return "", err
	}
	return root, nil
}
