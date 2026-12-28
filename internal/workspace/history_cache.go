package workspace

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sync"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

const (
	historyCacheFiles = 64
	historyCacheBytes = 64 * 1024 * 1024
)

var errHistoryChanged = errors.New("native session changed while reading history")

// Only provider-owned data is shared. Chat IDs, permissions and live state are
// applied after the cached parts have been copied into a response.
type nativeHistoryCache struct {
	mu          sync.Mutex
	files       map[string]*nativeHistory
	fileLRU     list.List
	bytes       int
	maxFiles    int
	maxBytes    int
	index       func(chatmodel.Backend, string, io.Reader) (agent.NativeSessionIndex, error)
	appendIndex func(chatmodel.Backend, string, agent.NativeSessionIndex, io.Reader) (agent.NativeSessionIndex, error)
	readTurn    func(chatmodel.Backend, string, io.ReaderAt, agent.NativeTurn) (chatmodel.Transcript, error)
	titles      agent.CodexSessionTitles
}

type nativeHistory struct {
	gate            chan struct{}
	key             string
	backend         chatmodel.Backend
	path            string
	input           io.ReaderAt // scoped to a complete history read while gate is held
	info            os.FileInfo
	indexed         bool
	index           []agent.NativeTurn
	codex           *agent.CodexMetadata
	title           string
	directory       string
	readParts       []chatmodel.Transcript
	readDetails     map[string]string
	parts           []chatmodel.Transcript
	details         map[string]string
	bytes           int
	lru             *list.Element
	snapshot        *nativeHistorySnapshot // 读取校验成功后发布，由 c.mu 保护
	previous        *nativeHistorySnapshot // 本次读取持有的不可变旧代快照
	previousBytes   int                    // 旧代引用释放前仍计入缓存预算
	indexedSnapshot agent.NativeSessionIndex
	end             int64 // 完整解码记录前缀，不使用后续 Stat 的增长长度
	indexBytes      int
	digest          [sha256.Size]byte
	plain           bool
	terminated      bool // 无换行的完整 EOF JSON 可读取，但不可作为续接边界
}

type nativeHistorySnapshot struct {
	index      agent.NativeSessionIndex
	terminated bool
	end        int64
	digest     [sha256.Size]byte
	parts      []chatmodel.Transcript
	details    map[string]string
}

func sameHistoryFile(a, b os.FileInfo) bool {
	return a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && os.SameFile(a, b)
}

func (c *nativeHistoryCache) file(backend chatmodel.Backend, source *agent.SessionTranscript) *nativeHistory {
	path, info := source.Path(), source.Info()
	if absolute, err := filepath.Abs(path); err == nil {
		path = absolute
	}
	key := string(backend) + ":" + path
	c.mu.Lock()
	defer c.mu.Unlock()
	var codex *agent.CodexMetadata
	var predecessor *nativeHistorySnapshot
	var predecessorBytes int
	plain := !agent.CompressedSessionTranscript(backend, path)
	if previous := c.files[key]; previous != nil {
		// 未解析的末尾仍可能在相同大小和时间戳下被修复，必须重新检查。
		if sameHistoryFile(previous.info, info) && !(plain && previous.snapshot != nil && previous.snapshot.end < info.Size()) {
			c.fileLRU.MoveToFront(previous.lru)
			return previous
		}
		// This reader validates file identity and append boundaries itself.
		// Keep it across generations so growth only scans appended records.
		codex = previous.codex
		if plain && os.SameFile(previous.info, info) && info.Size() >= previous.info.Size() {
			predecessor = previous.snapshot
			if predecessor != nil {
				predecessorBytes = previous.bytes - previous.previousBytes
			}
		}
		c.removeFile(previous)
	}
	if c.files == nil {
		c.files = make(map[string]*nativeHistory)
	}
	if codex == nil {
		codex = &agent.CodexMetadata{}
	}
	file := &nativeHistory{gate: make(chan struct{}, 1), key: key, backend: backend, path: path, info: info, codex: codex, plain: plain, previous: predecessor, previousBytes: predecessorBytes, bytes: predecessorBytes}
	file.lru = c.fileLRU.PushFront(file)
	c.files[key] = file
	c.bytes += predecessorBytes
	limit := c.maxFiles
	if limit <= 0 {
		limit = historyCacheFiles
	}
	for len(c.files) > limit {
		c.removeFile(c.fileLRU.Back().Value.(*nativeHistory))
	}
	byteLimit := c.maxBytes
	if byteLimit <= 0 {
		byteLimit = historyCacheBytes
	}
	for c.bytes > byteLimit && c.fileLRU.Len() > 1 {
		c.removeFile(c.fileLRU.Back().Value.(*nativeHistory))
	}
	return file
}

func (c *nativeHistoryCache) codexTurnMetadata(ctx context.Context, source *agent.SessionTranscript, turns []agent.CodexHistoryTurn) (map[string]agent.CodexTurnContext, error) {
	file := c.file(chatmodel.BackendCodex, source)
	return file.codex.ReadTranscript(ctx, source, turns)
}

// 同一文件的读者共享索引和解析结果。每个读者都保留自己已校验的文件句柄。
func (c *nativeHistoryCache) read(ctx context.Context, backend chatmodel.Backend, source *agent.SessionTranscript, withParts bool, use func(*nativeHistory) error) error {
	file := c.file(backend, source)
	select {
	case file.gate <- struct{}{}:
		defer func() { <-file.gate }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	// 保留当前读者的缓存引用，避免索引完成后被其他文件的 LRU 逐出。
	cached, details := file.parts, file.details
	c.mu.Unlock()
	file.readParts, file.readDetails = cached, details
	defer func() { file.readParts, file.readDetails = nil, nil }()
	read := func(input io.ReaderAt, size int64) error {
		file.input = input
		defer func() { file.input = nil }()
		if !file.indexed {
			var snapshot agent.NativeSessionIndex
			var err error
			index := func(reader io.Reader) error {
				var err error
				if c.index != nil {
					snapshot, err = c.index(backend, file.path, reader)
				} else {
					snapshot, err = agent.IndexSessionReader(backend, reader)
				}
				return err
			}
			if file.plain {
				size, file.terminated, err = completeHistoryPrefix(input, size)
				if err != nil {
					return err
				}
				file.end = size
				file.digest, err = historyPrefixDigest(input, size)
				if err != nil {
					return err
				}
			}
			previous := file.previous
			if file.plain && previous != nil && previous.terminated && previous.end <= size && previous.index.CanAppend(backend, previous.end) {
				var digest [sha256.Size]byte
				digest, err = historyPrefixDigest(input, previous.end)
				if err == nil && digest == previous.digest {
					reader := io.NewSectionReader(input, previous.end, size-previous.end)
					if c.appendIndex != nil {
						snapshot, err = c.appendIndex(backend, file.path, previous.index, reader)
					} else {
						snapshot, err = agent.AppendSessionIndex(backend, previous.index, reader)
					}
				} else {
					file.previous = nil
				}
			} else {
				file.previous = nil
			}
			if err != nil {
				return err
			}
			if file.previous == nil {
				if input == nil {
					err = source.WithDecodedRecords(ctx, index)
				} else {
					err = index(io.NewSectionReader(input, 0, size))
				}
			}
			if err != nil {
				return err
			}
			file.indexedSnapshot = snapshot
			file.index, file.title, file.directory = snapshot.Turns, snapshot.Title, snapshot.Directory
			file.indexed = true
			file.indexBytes = snapshot.RetainedBytes()
			c.retain(file, nil, nil, file.indexBytes)
		}
		return use(file)
	}
	defer c.releasePrevious(file)
	var err error
	var validated, checked bool
	validate := func(input io.ReaderAt) {
		checked = true
		info, statErr := os.Stat(file.path)
		validated = statErr == nil && sameHistoryFile(file.info, info)
		if statErr == nil && file.plain && file.indexed && input != nil && os.SameFile(file.info, info) && info.Size() >= file.info.Size() && (file.terminated || info.Size() == file.info.Size()) {
			// 校验已解析前缀的全部字节，不能只验证边界锚点。
			// 增长或仅元信息变化不使固定快照失效。
			digest, digestErr := historyPrefixDigest(input, file.end)
			final, finalErr := os.Stat(file.path)
			validated = digestErr == nil && digest == file.digest && finalErr == nil && os.SameFile(file.info, final) && (sameHistoryFile(info, final) || final.Size() > info.Size())
		}
	}
	if (withParts && cached == nil) || (file.plain && !file.indexed) {
		err = source.WithRandomAccess(ctx, func(input io.ReaderAt, size int64) error {
			err := read(input, size)
			validate(input)
			return err
		})
	} else {
		err = read(nil, 0)
		if file.plain {
			_ = source.WithRandomAccess(ctx, func(input io.ReaderAt, _ int64) error { validate(input); return nil })
		} else {
			validate(nil)
		}
	}
	if !checked {
		validate(nil)
	}
	cancelled := ctx.Err()
	if validated && err == nil && cancelled == nil {
		c.mu.Lock()
		if c.files[file.key] == file {
			file.snapshot = &nativeHistorySnapshot{index: file.indexedSnapshot, terminated: file.terminated, end: file.end, digest: file.digest, parts: file.parts, details: file.details}
		}
		c.mu.Unlock()
		return nil
	}
	c.mu.Lock()
	// 较早开始的读者不能逐出较新的文件版本。
	if c.files[file.key] == file {
		c.removeFile(file)
	}
	c.mu.Unlock()
	if cancelled != nil {
		return cancelled
	}
	if validated {
		return err
	}
	return errHistoryChanged
}

// completeHistoryPrefix 将未完成的末尾记录推迟到下一次读取。静态文件末尾的
// 完整 JSON 对象即使没有换行也可读取，但追加字节仍可能延长该行，不可续接。
func completeHistoryPrefix(input io.ReaderAt, size int64) (int64, bool, error) {
	buffer := make([]byte, 64<<10)
	boundary := int64(0)
	for end := size; end > 0; {
		start := max(int64(0), end-int64(len(buffer)))
		chunk := buffer[:end-start]
		if _, err := input.ReadAt(chunk, start); err != nil {
			return 0, false, err
		}
		if i := bytes.LastIndexByte(chunk, '\n'); i >= 0 {
			boundary = start + int64(i) + 1
			break
		}
		end = start
	}
	if boundary == size {
		return size, true, nil
	}
	tail, err := io.ReadAll(io.NewSectionReader(input, boundary, size-boundary))
	if err != nil {
		return 0, false, err
	}
	if trimmed := bytes.TrimSpace(tail); len(trimmed) > 0 && trimmed[0] == '{' && json.Valid(trimmed) {
		return size, false, nil
	}
	return boundary, true, nil
}

func historyPrefixDigest(input io.ReaderAt, end int64) ([sha256.Size]byte, error) {
	digest := sha256.New()
	n, err := io.Copy(digest, io.NewSectionReader(input, 0, end))
	if err == nil && n != end {
		err = io.ErrUnexpectedEOF
	}
	var sum [sha256.Size]byte
	copy(sum[:], digest.Sum(nil))
	return sum, err
}

// 调用者持有 file.gate，返回值独立于共享缓存。
func (c *nativeHistoryCache) transcripts(file *nativeHistory) ([]chatmodel.Transcript, error) {
	if file.readParts != nil {
		return restoreToolBodies(file.readParts, file.readDetails), nil
	}
	if file.input == nil {
		return nil, errors.New("native history body reader is unavailable")
	}
	transcripts := make([]chatmodel.Transcript, len(file.index))
	details := make(map[string]string)
	outputs := make(map[string]*chatmodel.ToolSummary)
	bytes := 0
	for i, turn := range file.index {
		var transcript chatmodel.Transcript
		var err error
		previous := file.previous
		reused := previous != nil && i < len(previous.parts) && i < len(previous.index.Turns) && reflect.DeepEqual(turn, previous.index.Turns[i])
		if reused {
			transcript = previous.parts[i]
			for _, part := range transcript.Parts {
				if part.Tool != nil {
					details[part.Tool.Version] = previous.details[part.Tool.Version]
				}
			}
		} else if c.readTurn != nil {
			transcript, err = c.readTurn(file.backend, file.path, file.input, turn)
		} else {
			transcript, err = agent.ReadSessionTurnAt(file.backend, file.input, turn)
		}
		if err != nil {
			return nil, err
		}
		// The browsing cache retains small parts separately from tool bodies.
		// Internal consumers can reattach immutable strings without parsing JSON.
		for j := range transcript.Parts {
			part := &transcript.Parts[j]
			if !reused && toolPart(*part) {
				if part.Kind == "tool_result" && len(part.Images) == 0 && part.Native == nil {
					version := toolBodyVersion(part.Text)
					if summary := outputs[version]; summary != nil {
						copy := *summary
						part.Tool = &copy
					} else {
						part.Tool = summarizeToolChanges(part.Text, &chatmodel.ToolSummary{Version: version, Bytes: len(part.Text), Kind: "other"})
						outputs[version] = part.Tool
					}
				} else {
					part.Tool = summarizeTool(*part)
				}
				details[part.Tool.Version] = part.Text
				part.Tool.SourceText, part.Text = "", ""
			}
		}
		transcripts[i] = transcript
		bytes += 128
		for _, part := range transcript.Parts {
			bytes += 128 + len(part.Role) + len(part.Kind) + len(part.Name) + len(part.Model) + len(part.Text) + len(part.ImageURL) + len(part.FilePath)
			for _, image := range part.Images {
				bytes += 16 + len(image)
			}
			if part.Tool != nil {
				bytes += 256 + len(part.Tool.Path) + len(part.Tool.Query) + len(part.Tool.Preview) + len(part.Tool.Stats)
				for _, path := range part.Tool.ImagePaths {
					bytes += 16 + len(path)
				}
				for _, operation := range part.Tool.Operations {
					bytes += 64 + len(operation.Kind) + len(operation.Command) + len(operation.Path) + len(operation.Query)
				}
				for _, file := range part.Tool.Files {
					bytes += 64 + len(file.Path) + len(file.MovePath)
				}
			}
		}
	}
	for _, text := range details {
		bytes += 64 + len(text)
	}
	c.retain(file, transcripts, details, file.indexBytes+bytes)
	return restoreToolBodies(transcripts, details), nil
}

// retain 按索引与正文的总保留成本更新差额；逐出或清理后的旧代不能重新计入。
// 仅保留一份超限会话，其他会话仍按 LRU 逐出。
func (c *nativeHistoryCache) retain(file *nativeHistory, parts []chatmodel.Transcript, details map[string]string, bytes int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.files[file.key] != file {
		return
	}
	limit := c.maxBytes
	if limit <= 0 {
		limit = historyCacheBytes
	}
	bytes += file.previousBytes
	delta := bytes - file.bytes
	// Retain an entire session together. Evicting its early turns while filling
	// a large snapshot would make every subsequent full read decode it again.
	c.fileLRU.MoveToFront(file.lru)
	for c.bytes+delta > limit && c.fileLRU.Len() > 1 {
		c.removeFile(c.fileLRU.Back().Value.(*nativeHistory))
	}
	file.parts, file.details, file.bytes = parts, details, bytes
	c.bytes += delta
}

func (c *nativeHistoryCache) releasePrevious(file *nativeHistory) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.files[file.key] == file {
		file.bytes -= file.previousBytes
		c.bytes -= file.previousBytes
	}
	file.previous, file.previousBytes = nil, 0
}

func restoreToolBodies(transcripts []chatmodel.Transcript, details map[string]string) []chatmodel.Transcript {
	clones := cloneTranscripts(transcripts)
	for i := range clones {
		for j := range clones[i].Parts {
			part := &clones[i].Parts[j]
			if part.Tool != nil {
				part.Text = details[part.Tool.Version]
				part.Tool.SourceText = part.Text
			}
		}
	}
	return clones
}

func cloneTranscripts(transcripts []chatmodel.Transcript) []chatmodel.Transcript {
	clones := make([]chatmodel.Transcript, len(transcripts))
	for i, transcript := range transcripts {
		clones[i] = cloneTranscript(transcript)
	}
	return clones
}

// The caller holds c.mu for all LRU and cache membership changes.
func (c *nativeHistoryCache) removeFile(file *nativeHistory) {
	c.bytes -= file.bytes
	file.parts, file.details, file.bytes = nil, nil, 0
	file.snapshot = nil
	delete(c.files, file.key)
	c.fileLRU.Remove(file.lru)
}

func (c *nativeHistoryCache) setMaxBytes(limit int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.maxBytes = limit
	for c.bytes > limit && c.fileLRU.Len() > 1 {
		c.removeFile(c.fileLRU.Back().Value.(*nativeHistory))
	}
}

func (c *nativeHistoryCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, file := range c.files {
		c.removeFile(file)
	}
}

func (c *nativeHistoryCache) forget(backend chatmodel.Backend, path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if file := c.files[string(backend)+":"+path]; file != nil {
		c.removeFile(file)
	}
}

// 每次重试都重新解析并校验文件来源。
func (s *Store) readNativeTranscript(ctx context.Context, chat chatmodel.Session, withParts bool, use func(*nativeHistory) error) error {
	for range 3 {
		source, err := s.openNativeTranscript(ctx, chat, true)
		if err != nil {
			return err
		}
		err = s.historyCache.read(ctx, chat.Backend, source, withParts, use)
		_ = source.Close()
		if !errors.Is(err, errHistoryChanged) {
			return err
		}
	}
	return errHistoryChanged
}
