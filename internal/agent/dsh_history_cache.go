package agent

import (
	"container/list"
	"context"
	"maps"
	"slices"
	"sync"

	chatmodel "spool/internal/model"
)

const (
	dshHistoryCacheEntries = 64
	dshHistoryCacheBytes   = 64 * 1024 * 1024
)

// dshHistoryCache 缓存当前 host 连接的 DSH 根历史投影。
// client 标识来源连接的代次，清缓存后晚到的旧读取不能被新 host/home 复用。
// 条目还按会话的有序投影游标和原始投影摘要校验，连接或配置变化时清除。
type dshHistoryCache struct {
	mu       sync.Mutex
	entries  map[dshHistoryCacheKey]*dshHistoryCacheEntry
	lru      list.List
	gates    map[dshHistoryCacheKey]*dshHistoryGate
	bytes    int
	maxBytes int
	maxItems int
}

type dshHistoryCacheKey struct {
	source    *dshClient
	sessionID string
}

type dshHistoryGate struct {
	ch   chan struct{}
	refs int
}

type dshHistoryCacheEntry struct {
	source          *dshClient
	sessionID       string
	cursor          int64
	digest          [32]byte
	opening         dshFollowFrame
	anchors         map[string]dshHistoryCatalogAnchor
	fallbackEntries []dshCatalogEntry
	hasSubagents    bool
	base            DSHHistory
	bytes           int
	lru             *list.Element
}

func (c *dshHistoryCache) lock(ctx context.Context, source *dshClient, sessionID string) (func(), error) {
	key := dshHistoryCacheKey{source: source, sessionID: sessionID}
	c.mu.Lock()
	if c.gates == nil {
		c.gates = make(map[dshHistoryCacheKey]*dshHistoryGate)
	}
	gate := c.gates[key]
	if gate == nil {
		gate = &dshHistoryGate{ch: make(chan struct{}, 1)}
		c.gates[key] = gate
	}
	gate.refs++
	c.mu.Unlock()

	releaseRef := func() {
		c.mu.Lock()
		gate.refs--
		if gate.refs == 0 && c.gates[key] == gate {
			delete(c.gates, key)
		}
		c.mu.Unlock()
	}

	select {
	case gate.ch <- struct{}{}:
		return func() {
			<-gate.ch
			releaseRef()
		}, nil
	case <-ctx.Done():
		releaseRef()
		return nil, ctx.Err()
	}
}

func (c *dshHistoryCache) limitBytesLocked() int {
	if c.maxBytes > 0 {
		return c.maxBytes
	}
	return dshHistoryCacheBytes
}

func (c *dshHistoryCache) limitItemsLocked() int {
	if c.maxItems > 0 {
		return c.maxItems
	}
	return dshHistoryCacheEntries
}

func (c *dshHistoryCache) get(source *dshClient, sessionID string, cursor int64, digest [32]byte) (*dshHistoryCacheEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.entries[dshHistoryCacheKey{source: source, sessionID: sessionID}]
	if entry == nil || entry.cursor != cursor || entry.digest != digest {
		return nil, false
	}
	c.lru.MoveToFront(entry.lru)
	return entry, true
}

func (c *dshHistoryCache) put(entry *dshHistoryCacheEntry) {
	if entry == nil || entry.sessionID == "" {
		return
	}
	entry.bytes = dshHistoryEntryBytes(entry)
	key := dshHistoryCacheKey{source: entry.source, sessionID: entry.sessionID}
	c.mu.Lock()
	defer c.mu.Unlock()
	if prev := c.entries[key]; prev != nil {
		c.removeLocked(prev)
	}
	limitBytes := c.limitBytesLocked()
	if entry.bytes > limitBytes {
		return
	}
	if c.entries == nil {
		c.entries = make(map[dshHistoryCacheKey]*dshHistoryCacheEntry)
	}
	limitItems := c.limitItemsLocked()
	for (c.bytes+entry.bytes > limitBytes || len(c.entries) >= limitItems) && c.lru.Len() > 0 {
		c.removeLocked(c.lru.Back().Value.(*dshHistoryCacheEntry))
	}
	entry.lru = c.lru.PushFront(entry)
	c.entries[key] = entry
	c.bytes += entry.bytes
}

func (c *dshHistoryCache) setMaxBytes(limit int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.maxBytes = limit
	effective := c.limitBytesLocked()
	for c.bytes > effective && c.lru.Len() > 0 {
		c.removeLocked(c.lru.Back().Value.(*dshHistoryCacheEntry))
	}
}

func (c *dshHistoryCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, entry := range c.entries {
		c.removeLocked(entry)
	}
}

func (c *dshHistoryCache) removeLocked(entry *dshHistoryCacheEntry) {
	if entry == nil {
		return
	}
	c.bytes -= entry.bytes
	delete(c.entries, dshHistoryCacheKey{source: entry.source, sessionID: entry.sessionID})
	if entry.lru != nil {
		c.lru.Remove(entry.lru)
		entry.lru = nil
	}
}

func dshCachedOpening(opening dshFollowFrame) dshFollowFrame {
	cached := dshFollowFrame{
		Type:   opening.Type,
		Header: opening.Header,
		Cursor: opening.Cursor,
	}
	if opening.Projections.Values.WorkingDirectory != nil {
		dir := *opening.Projections.Values.WorkingDirectory
		cached.Projections.Values.WorkingDirectory = &dir
	}
	return cached
}

func cloneDSHHistory(src DSHHistory) DSHHistory {
	dst := src
	if src.State != nil {
		state := *src.State
		if src.State.ReplacedTurns != nil {
			state.ReplacedTurns = maps.Clone(src.State.ReplacedTurns)
		}
		dst.State = &state
	}
	if src.Parts != nil {
		dst.Parts = make([]chatmodel.Part, len(src.Parts))
		for i, part := range src.Parts {
			dst.Parts[i] = cloneDSHPart(part)
		}
	}
	if src.Turns != nil {
		dst.Turns = make([]chatmodel.Turn, len(src.Turns))
		for i, turn := range src.Turns {
			dst.Turns[i] = cloneDSHTurn(turn)
			// Preserve the invariant turn.Parts == history.Parts[PartStart:PartEnd]
			// when bounds refer to the cloned global slice.
			if dst.Parts != nil && turn.PartStart >= 0 && turn.PartEnd >= turn.PartStart && turn.PartEnd <= len(dst.Parts) && len(turn.Parts) == turn.PartEnd-turn.PartStart {
				dst.Turns[i].Parts = dst.Parts[turn.PartStart:turn.PartEnd:turn.PartEnd]
			}
		}
	}
	if src.ConfigOptions != nil {
		dst.ConfigOptions = make([]chatmodel.AgentConfigOption, len(src.ConfigOptions))
		for i, opt := range src.ConfigOptions {
			if opt.Options != nil {
				opt.Options = slices.Clone(opt.Options)
			}
			dst.ConfigOptions[i] = opt
		}
	}
	return dst
}

func cloneDSHTurn(turn chatmodel.Turn) chatmodel.Turn {
	turn.NativeTurnIDs = slices.Clone(turn.NativeTurnIDs)
	turn.Actions = slices.Clone(turn.Actions)
	turn.Attachments = slices.Clone(turn.Attachments)
	turn.Activities = slices.Clone(turn.Activities)
	if turn.ConfigOptions != nil {
		turn.ConfigOptions = maps.Clone(turn.ConfigOptions)
	}
	turn.PendingApproval = nil
	if turn.Parts != nil {
		parts := make([]chatmodel.Part, len(turn.Parts))
		for i, part := range turn.Parts {
			parts[i] = cloneDSHPart(part)
		}
		turn.Parts = parts
	}
	return turn
}

func cloneDSHPart(part chatmodel.Part) chatmodel.Part {
	if part.Attachment != nil {
		a := *part.Attachment
		part.Attachment = &a
	}
	if part.NativeAttachment != nil {
		a := *part.NativeAttachment
		if a.OriginalDimensions != nil {
			dims := *a.OriginalDimensions
			a.OriginalDimensions = &dims
		}
		part.NativeAttachment = &a
	}
	part.Images = slices.Clone(part.Images)
	if part.Voice != nil {
		v := *part.Voice
		part.Voice = &v
	}
	if part.Tool != nil {
		t := *part.Tool
		t.ImagePaths = slices.Clone(t.ImagePaths)
		t.ImageURLs = slices.Clone(t.ImageURLs)
		t.Operations = slices.Clone(t.Operations)
		t.Files = slices.Clone(t.Files)
		if t.Changes != nil {
			c := *t.Changes
			t.Changes = &c
		}
		if t.ExitCode != nil {
			code := *t.ExitCode
			t.ExitCode = &code
		}
		if t.Task != nil {
			t.Task = cloneDSHTaskProgress(t.Task)
		}
		if t.SourceNative != nil {
			t.SourceNative = cloneDSHToolNative(t.SourceNative)
		}
		part.Tool = &t
	}
	if part.Native != nil {
		part.Native = cloneDSHToolNative(part.Native)
	}
	return part
}

func cloneDSHToolNative(src *chatmodel.ToolNative) *chatmodel.ToolNative {
	n := *src
	if n.ExitCode != nil {
		code := *n.ExitCode
		n.ExitCode = &code
	}
	n.Operations = slices.Clone(n.Operations)
	n.Files = slices.Clone(n.Files)
	if n.Task != nil {
		n.Task = cloneDSHTaskProgress(n.Task)
	}
	return &n
}

func cloneDSHTaskProgress(src *chatmodel.TaskProgress) *chatmodel.TaskProgress {
	t := *src
	t.Steps = slices.Clone(t.Steps)
	return &t
}

func dshHistoryEntryBytes(entry *dshHistoryCacheEntry) int {
	size := 512 + len(entry.sessionID) + len(entry.base.WorkingDirectory) + len(entry.base.Title) + len(entry.base.Version)
	for _, turn := range entry.base.Turns {
		size += 128 + len(turn.ID) + len(turn.NativeTurnID) + len(turn.Prompt) + len(turn.Reply) + len(turn.Error)
		for _, a := range turn.Activities {
			size += len(a) + 16
		}
	}
	for _, part := range entry.base.Parts {
		size += dshPartBytes(part)
	}
	for _, opt := range entry.base.ConfigOptions {
		size += 64 + len(opt.ID) + len(opt.Name) + len(opt.Description) + len(opt.Options)*48
	}
	if entry.base.State != nil {
		size += 64 + len(entry.base.State.ReplacedTurns)*48
	}
	size += len(entry.opening.Type) + len(entry.opening.Header.ID) + len(entry.opening.Header.CWD) + len(entry.opening.Header.Origin) + len(entry.opening.Header.ParentSession)
	if dir := entry.opening.Projections.Values.WorkingDirectory; dir != nil {
		size += 16 + len(*dir)
	}
	for id, anchor := range entry.anchors {
		// 包括 map 键、归属身份和目录的字符串；不能只按条目数量计费。
		size += 48 + len(id) + len(anchor.owner) + dshCatalogEntryBytes(anchor.entry)
	}
	for _, fallback := range entry.fallbackEntries {
		size += dshCatalogEntryBytes(fallback)
	}
	return max(size, 256)
}

func dshCatalogEntryBytes(entry dshCatalogEntry) int {
	return 80 + len(entry.ID) + len(entry.Mode) + len(entry.Name) + len(entry.Label)
}

func dshPartBytes(part chatmodel.Part) int {
	size := 96 + len(part.ID) + len(part.NativeTurnID) + len(part.Name) + len(part.Text) + len(part.ImageURL) + len(part.FilePath)
	for _, image := range part.Images {
		size += len(image) + 16
	}
	if part.Attachment != nil {
		size += 64 + len(part.Attachment.Name) + len(part.Attachment.MediaType) + len(part.Attachment.PreviewURL) + len(part.Attachment.DownloadURL)
	}
	if part.NativeAttachment != nil {
		size += 64 + len(part.NativeAttachment.ID) + len(part.NativeAttachment.Name) + len(part.NativeAttachment.MediaType)
	}
	if part.Native != nil {
		size += 64 + len(part.Native.Path) + len(part.Native.Query) + len(part.Native.Operations)*64 + len(part.Native.Files)*64
		if part.Native.Task != nil {
			size += 128 + len(part.Native.Task.Prompt) + len(part.Native.Task.Summary)
			for _, step := range part.Native.Task.Steps {
				size += 64 + len(step.Text) + len(step.Input) + len(step.Path) + len(step.Query)
			}
		}
	}
	return size
}
