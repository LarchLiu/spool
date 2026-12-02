package workspace

import (
	"container/list"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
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
	mu       sync.Mutex
	files    map[string]*nativeHistory
	fileLRU  list.List
	bytes    int
	maxFiles int
	maxBytes int
	index    func(chatmodel.Backend, string, io.Reader) (agent.NativeSessionIndex, error)
	readTurn func(chatmodel.Backend, string, io.ReaderAt, agent.NativeTurn) (chatmodel.Transcript, error)
	titles   agent.CodexSessionTitles
}

type nativeHistory struct {
	gate        chan struct{}
	key         string
	backend     chatmodel.Backend
	path        string
	input       io.ReaderAt // scoped to a complete history read while gate is held
	info        os.FileInfo
	indexed     bool
	index       []agent.NativeTurn
	codex       *agent.CodexMetadata
	title       string
	directory   string
	readParts   []chatmodel.Transcript
	readDetails map[string]string
	parts       []chatmodel.Transcript
	details     map[string]string
	bytes       int
	lru         *list.Element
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
	if previous := c.files[key]; previous != nil {
		if sameHistoryFile(previous.info, info) {
			c.fileLRU.MoveToFront(previous.lru)
			return previous
		}
		// This reader validates file identity and append boundaries itself.
		// Keep it across generations so growth only scans appended records.
		codex = previous.codex
		c.removeFile(previous)
	}
	if c.files == nil {
		c.files = make(map[string]*nativeHistory)
	}
	if codex == nil {
		codex = &agent.CodexMetadata{}
	}
	file := &nativeHistory{gate: make(chan struct{}, 1), key: key, backend: backend, path: path, info: info, codex: codex}
	file.lru = c.fileLRU.PushFront(file)
	c.files[key] = file
	limit := c.maxFiles
	if limit <= 0 {
		limit = historyCacheFiles
	}
	for len(c.files) > limit {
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
			if input == nil {
				err = source.WithDecodedRecords(ctx, index)
			} else {
				err = index(io.NewSectionReader(input, 0, size))
			}
			if err != nil {
				return err
			}
			file.index, file.title, file.directory = snapshot.Turns, snapshot.Title, snapshot.Directory
			file.indexed = true
		}
		return use(file)
	}
	var err error
	if withParts && cached == nil {
		err = source.WithRandomAccess(ctx, read)
	} else {
		err = read(nil, 0)
	}
	info, statErr := os.Stat(file.path)
	if statErr == nil && sameHistoryFile(file.info, info) {
		return err
	}
	c.mu.Lock()
	// 较早开始的读者不能逐出较新的文件版本。
	if c.files[file.key] == file {
		c.removeFile(file)
	}
	c.mu.Unlock()
	return errHistoryChanged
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
		if c.readTurn != nil {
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
			if toolPart(*part) {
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
	c.mu.Lock()
	limit := c.maxBytes
	if limit <= 0 {
		limit = historyCacheBytes
	}
	if c.files[file.key] != file {
		c.mu.Unlock()
		return restoreToolBodies(transcripts, details), nil
	}
	// Retain an entire session together. Evicting its early turns while filling
	// a large snapshot would make every subsequent full read decode it again.
	c.fileLRU.MoveToFront(file.lru)
	for c.bytes+bytes > limit && c.fileLRU.Len() > 1 {
		c.removeFile(c.fileLRU.Back().Value.(*nativeHistory))
	}
	file.parts, file.details, file.bytes = transcripts, details, bytes
	c.bytes += bytes
	c.mu.Unlock()
	return restoreToolBodies(transcripts, details), nil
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
