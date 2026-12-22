package workspace

import (
	"container/list"
	"context"
	"maps"
	"path/filepath"
	"sync"

	"spool/internal/agent"
	"spool/internal/library"
	chatmodel "spool/internal/model"
)

const (
	antigravityHistoryCacheFiles = historyCacheFiles
	antigravityHistoryCacheBytes = historyCacheBytes
)

type antigravityHistoryCacheKey struct {
	path       string
	generation string
	identity   string
	instance   string
	protection string
}

// antigravityHistoryCache caches projected Antigravity native histories keyed
// by canonical file path, verified DB/WAL generation, native identity/instance,
// and redaction fingerprint. Entries are deep-cloned on read so callers can
// attach per-chat capabilities, actions, and live overlays without mutating
// shared state.
type antigravityHistoryCache struct {
	mu       sync.Mutex
	entries  map[string]*antigravityHistoryCacheEntry
	lru      list.List
	gates    map[string]*antigravityHistoryGate
	bytes    int
	maxFiles int
	maxBytes int
	read     func(context.Context, string, agent.ACPProfile, library.Runtime) (agent.AntigravityHistory, error)
}

type antigravityHistoryGate struct {
	ch   chan struct{}
	refs int
}

type antigravityHistoryCacheEntry struct {
	key     antigravityHistoryCacheKey
	history agent.AntigravityHistory
	bytes   int
	lru     *list.Element
}

func (c *antigravityHistoryCache) lock(ctx context.Context, path string) (func(), error) {
	clean := filepath.Clean(path)
	c.mu.Lock()
	if c.gates == nil {
		c.gates = make(map[string]*antigravityHistoryGate)
	}
	gate := c.gates[clean]
	if gate == nil {
		gate = &antigravityHistoryGate{ch: make(chan struct{}, 1)}
		c.gates[clean] = gate
	}
	gate.refs++
	c.mu.Unlock()

	releaseRef := func() {
		c.mu.Lock()
		gate.refs--
		if gate.refs == 0 && c.gates[clean] == gate {
			delete(c.gates, clean)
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

func (c *antigravityHistoryCache) limitBytesLocked() int {
	if c.maxBytes > 0 {
		return c.maxBytes
	}
	return antigravityHistoryCacheBytes
}

func (c *antigravityHistoryCache) limitFilesLocked() int {
	if c.maxFiles > 0 {
		return c.maxFiles
	}
	return antigravityHistoryCacheFiles
}

func (c *antigravityHistoryCache) get(key antigravityHistoryCacheKey) (agent.AntigravityHistory, bool) {
	key.path = filepath.Clean(key.path)
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.entries[key.path]
	if entry == nil || entry.key != key {
		return agent.AntigravityHistory{}, false
	}
	c.lru.MoveToFront(entry.lru)
	return cloneAntigravityHistory(entry.history), true
}

func (c *antigravityHistoryCache) put(key antigravityHistoryCacheKey, history agent.AntigravityHistory) {
	if key.path == "" || key.generation == "" || key.identity == "" {
		return
	}
	key.path = filepath.Clean(key.path)
	stored := cloneAntigravityHistory(history)
	size := antigravityHistoryBytes(stored)
	c.mu.Lock()
	defer c.mu.Unlock()
	if prev := c.entries[key.path]; prev != nil {
		c.removeLocked(prev)
	}
	limitBytes := c.limitBytesLocked()
	if size > limitBytes {
		return
	}
	if c.entries == nil {
		c.entries = make(map[string]*antigravityHistoryCacheEntry)
	}
	limitFiles := c.limitFilesLocked()
	for (c.bytes+size > limitBytes || len(c.entries) >= limitFiles) && c.lru.Len() > 0 {
		c.removeLocked(c.lru.Back().Value.(*antigravityHistoryCacheEntry))
	}
	entry := &antigravityHistoryCacheEntry{
		key:     key,
		history: stored,
		bytes:   size,
	}
	entry.lru = c.lru.PushFront(entry)
	c.entries[key.path] = entry
	c.bytes += size
}

func (c *antigravityHistoryCache) setMaxBytes(limit int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.maxBytes = limit
	effective := c.limitBytesLocked()
	for c.bytes > effective && c.lru.Len() > 0 {
		c.removeLocked(c.lru.Back().Value.(*antigravityHistoryCacheEntry))
	}
}

func (c *antigravityHistoryCache) forget(path string) {
	if path == "" {
		return
	}
	clean := filepath.Clean(path)
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry := c.entries[clean]; entry != nil {
		c.removeLocked(entry)
	}
}

func (c *antigravityHistoryCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, entry := range c.entries {
		c.removeLocked(entry)
	}
}

func (c *antigravityHistoryCache) removeLocked(entry *antigravityHistoryCacheEntry) {
	if entry == nil {
		return
	}
	c.bytes -= entry.bytes
	delete(c.entries, entry.key.path)
	if entry.lru != nil {
		c.lru.Remove(entry.lru)
		entry.lru = nil
	}
}

func cloneAntigravityHistory(src agent.AntigravityHistory) agent.AntigravityHistory {
	dst := src
	if src.Turns != nil {
		dst.Turns = make([]chatmodel.Turn, len(src.Turns))
		for i, turn := range src.Turns {
			dst.Turns[i] = cloneAntigravityTurn(turn)
		}
	}
	if src.TurnSteps != nil {
		dst.TurnSteps = maps.Clone(src.TurnSteps)
	}
	if src.TurnStarts != nil {
		dst.TurnStarts = maps.Clone(src.TurnStarts)
	}
	if src.Steps != nil {
		dst.Steps = make(map[int64]agent.AntigravityHistoryStep, len(src.Steps))
		for k, step := range src.Steps {
			copied := agent.AntigravityHistoryStep{TurnID: step.TurnID}
			if step.Parts != nil {
				copied.Parts = make([]chatmodel.Part, len(step.Parts))
				for i, part := range step.Parts {
					copied.Parts[i] = cloneAntigravityPart(part)
				}
			}
			dst.Steps[k] = copied
		}
	}
	return dst
}

func cloneAntigravityTurn(turn chatmodel.Turn) chatmodel.Turn {
	turn = cloneACPTurn(turn)
	for i, part := range turn.Parts {
		if part.Attachment != nil || part.NativeAttachment != nil {
			turn.Parts[i] = cloneAntigravityPart(part)
		}
	}
	return turn
}

func cloneAntigravityPart(part chatmodel.Part) chatmodel.Part {
	part = cloneACPPart(part)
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
	return part
}

func antigravityHistoryBytes(history agent.AntigravityHistory) int {
	size := 512 + len(history.SessionID) + len(history.Directory) + len(history.Title) +
		len(history.Instance) + len(history.Identity) + len(history.Generation) + len(history.Format) + len(history.Status)
	for _, turn := range history.Turns {
		size += acpTurnBytes(turn)
	}
	size += len(history.TurnSteps)*48 + len(history.TurnStarts)*48
	for _, step := range history.Steps {
		size += 48 + len(step.TurnID)
		for _, part := range step.Parts {
			size += acpPartBytes(part)
		}
	}
	return max(size, 256)
}
