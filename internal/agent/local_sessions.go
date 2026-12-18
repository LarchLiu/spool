package agent

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"time"

	chatmodel "spool/internal/model"
)

// LocalSession is provider-owned metadata. Transcript bodies stay in the native
// history store and are read only when a chat is opened.
type LocalSession struct {
	ID, Path, Directory, Title string
	CustomTitle, FirstPrompt   string
	GitBranch, Tag             string
	FileSize                   int64
	Generation                 string
	Backend                    chatmodel.Backend
	CreatedAt, UpdatedAt       int64
	TitleAuthoritative         bool
	Archived                   bool
	// 旧格式仅保留目录身份与归档真值，不进入可打开或导入的会话列表。
	RequiresMigration bool
	// DSH 的归档集合只确认归档状态，不能据此推断会话格式。
	FormatKnown       bool
	Pinned, PinsKnown bool
}

type ListSessionsOptions struct {
	Directory           string
	Limit, Offset       int
	IncludeWorktrees    *bool // Claude only: nil means true, matching its SDK
	IncludeProgrammatic *bool // Claude only: nil means true, matching its SDK
	// Claude only: keep sessions without any derivable title (Title is empty).
	// The SDK omits them; Spool lists them under the provider label.
	IncludeUntitled bool
}

// SessionLister lets each provider own discovery, filtering and pagination.
// An empty Directory lists all projects; Limit <= 0 means no limit. Codex uses
// an exact cwd filter; Claude optionally includes the directory's git worktrees.
type SessionLister interface {
	ListSessions(context.Context, ListSessionsOptions) ([]LocalSession, error)
}

// Codex lists archives separately; Claude returns their native archived flag
// in ListSessions. Both feed the same provider-owned catalogue.
type ArchivedSessionLister interface {
	ListArchivedSessions(context.Context) ([]LocalSession, error)
}

// NativeSessionPinner uses provider-owned metadata without resuming a chat.
type NativeSessionPinner interface {
	// SetSessionPinned returns whether it moved the thread. A newly pinned
	// thread goes first, while an idempotent request preserves its position.
	SetSessionPinned(context.Context, string, bool) (bool, error)
	// ListPinnedSessions returns the complete, ordered native pinned section.
	ListPinnedSessions(context.Context) ([]LocalSession, error)
}

type SessionListerFunc func(context.Context, ListSessionsOptions) ([]LocalSession, error)

func (f SessionListerFunc) ListSessions(ctx context.Context, options ListSessionsOptions) ([]LocalSession, error) {
	return f(ctx, options)
}

type localSessionFile struct {
	info    os.FileInfo
	session LocalSession
}

const (
	// Bound recent-session discovery to the newest entries. Native archive
	// metadata is listed separately so older archived chats stay hidden.
	localSessionDiscoveryLimit = 2000
	// A failing provider (missing, hung, or outdated CLI) is not retried on
	// every refresh, and its last snapshot is withdrawn once it is this stale.
	localSessionRetryInterval = time.Minute
	localSessionStaleAfter    = 5 * time.Minute
)

type localSessionProvider struct {
	sessions          []LocalSession
	archiveObservedAt map[string]time.Time
	failedAt, retryAt time.Time
	pins              []LocalSession
	pinsKnown         bool
	pinFailedAt       time.Time
	pinRetryAt        time.Time
}

func (p *localSessionProvider) catalogue() []LocalSession {
	if !p.pinsKnown && len(p.pins) == 0 {
		// A recent listing is not evidence that the entire pinned section was
		// read. Do not turn tentative or expired observations into native pins.
		rows := append([]LocalSession(nil), p.sessions...)
		for i := range rows {
			rows[i].Pinned, rows[i].PinsKnown = false, false
		}
		return rows
	}
	byID := make(map[string]LocalSession, len(p.pins))
	for _, pin := range p.pins {
		byID[pin.ID] = pin
	}
	rows := make([]LocalSession, 0, len(p.sessions)+len(p.pins))
	for _, session := range p.sessions {
		_, pinned := byID[session.ID]
		delete(byID, session.ID)
		session.Pinned, session.PinsKnown = pinned && !session.Archived, p.pinsKnown
		rows = append(rows, session)
	}
	for _, pin := range p.pins {
		if _, ok := byID[pin.ID]; ok {
			pin.Pinned, pin.PinsKnown = true, p.pinsKnown
			rows = append(rows, pin)
		}
	}
	return rows
}

// LocalSessionIndex only tracks generations of metadata returned by providers.
// Callers serialize discovery. A failed provider retains its last successful
// snapshot for a bounded time, so a transient CLI failure cannot withdraw its
// chats, while a permanently broken one cannot show deleted chats forever.
type LocalSessionIndex struct {
	files     map[string]localSessionFile
	providers map[chatmodel.Backend]*localSessionProvider
	now       func() time.Time
}

// Failing reports providers whose latest listing failed, for diagnostics.
func (index *LocalSessionIndex) Failing() []chatmodel.Backend {
	var failing []chatmodel.Backend
	for _, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendClaude, chatmodel.BackendAntigravity, chatmodel.BackendDSH} {
		if provider := index.providers[backend]; provider != nil && !provider.failedAt.IsZero() {
			failing = append(failing, backend)
		}
	}
	return failing
}

func (index *LocalSessionIndex) Discover(ctx context.Context, sources map[chatmodel.Backend]SessionLister) ([]LocalSession, error) {
	if index.providers == nil {
		index.providers = make(map[chatmodel.Backend]*localSessionProvider)
	}
	now := time.Now()
	if index.now != nil {
		now = index.now()
	}
	for _, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendClaude, chatmodel.BackendAntigravity, chatmodel.BackendDSH} {
		source := sources[backend]
		if source == nil {
			// A provider that is no longer listed (disabled) owns no snapshot.
			delete(index.providers, backend)
			continue
		}
		provider := index.providers[backend]
		if provider == nil {
			provider = &localSessionProvider{}
			index.providers[backend] = provider
		}
		if !now.Before(provider.retryAt) {
			sessions, err := source.ListSessions(ctx, ListSessionsOptions{Limit: localSessionDiscoveryLimit, IncludeUntitled: true})
			if archived, ok := source.(ArchivedSessionLister); ok && err == nil {
				var archivedSessions []LocalSession
				archivedSessions, err = archived.ListArchivedSessions(ctx)
				sessions = append(sessions, archivedSessions...)
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err == nil {
				provider.sessions = sessions
				provider.archiveObservedAt = nil
				provider.failedAt, provider.retryAt = time.Time{}, time.Time{}
			} else {
				if provider.failedAt.IsZero() {
					provider.failedAt = now
				}
				provider.retryAt = now.Add(localSessionRetryInterval)
			}
		}
		if !provider.failedAt.IsZero() && now.Sub(provider.failedAt) >= localSessionStaleAfter {
			// 长期目录故障期间新确认的归档观察，单独遵守相同过期上限。
			var recent []LocalSession
			for _, session := range provider.sessions {
				if observed, ok := provider.archiveObservedAt[session.ID]; ok && now.Sub(observed) < localSessionStaleAfter {
					recent = append(recent, session)
				} else {
					delete(provider.archiveObservedAt, session.ID)
				}
			}
			provider.sessions = recent
		}
		provider.pinsKnown = false
		if pins, ok := source.(NativeSessionPinner); !ok {
			provider.pins = nil
		} else if !now.Before(provider.pinRetryAt) {
			pinned, err := pins.ListPinnedSessions(ctx)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err == nil {
				provider.pins, provider.pinsKnown = pinned, true
				provider.pinFailedAt, provider.pinRetryAt = time.Time{}, time.Time{}
			} else {
				if provider.pinFailedAt.IsZero() {
					provider.pinFailedAt = now
				}
				provider.pinRetryAt = now.Add(localSessionRetryInterval)
			}
		}
		if !provider.pinFailedAt.IsZero() && now.Sub(provider.pinFailedAt) >= localSessionStaleAfter {
			provider.pins = nil
		}
	}
	files := make(map[string]localSessionFile)
	var sessions []LocalSession
	for backend, provider := range index.providers {
		for _, v := range provider.catalogue() {
			validID := chatmodel.ValidID(v.ID)
			if backend == chatmodel.BackendDSH {
				validID = validDSHID(v.ID)
			}
			if v.Archived || v.RequiresMigration || !validID || !filepath.IsAbs(v.Directory) || (v.Path != "" && !filepath.IsAbs(v.Path)) {
				continue
			}
			if v.Title == "" {
				v.Title, v.TitleAuthoritative = backend.Label(), false
			}
			v.Backend = backend
			key := string(backend) + ":" + v.ID
			if backend == chatmodel.BackendAntigravity {
				key += ":" + v.Path
			}
			var info os.FileInfo
			if v.Path != "" {
				info, _ = os.Stat(v.Path)
			}
			cached, ok := index.files[key]
			sameFile := info == nil && cached.info == nil || info != nil && cached.info != nil && info.Size() == cached.info.Size() && info.ModTime().Equal(cached.info.ModTime()) && os.SameFile(info, cached.info)
			if backend != chatmodel.BackendAntigravity && backend != chatmodel.BackendDSH {
				if ok && sameFile && v.Path == cached.session.Path && v.UpdatedAt == cached.session.UpdatedAt {
					v.Generation = cached.session.Generation
				} else {
					v.Generation = chatmodel.NewID()
				}
			}
			files[key] = localSessionFile{info: info, session: v}
			sessions = append(sessions, v)
		}
	}
	index.files = files
	sort.Slice(sessions, func(i, j int) bool {
		if sessions[i].UpdatedAt != sessions[j].UpdatedAt {
			return sessions[i].UpdatedAt > sessions[j].UpdatedAt
		}
		if sessions[i].Backend != sessions[j].Backend {
			return sessions[i].Backend < sessions[j].Backend
		}
		return sessions[i].ID < sessions[j].ID
	})
	return sessions, nil
}

// Snapshot returns native metadata, including archives, from the latest
// successful provider listings. Callers serialize it with Discover.
func (index *LocalSessionIndex) Snapshot() []LocalSession {
	var sessions []LocalSession
	for backend, provider := range index.providers {
		for _, session := range provider.catalogue() {
			session.Backend = backend
			sessions = append(sessions, session)
		}
	}
	return sessions
}

// PinnedSnapshot distinguishes a newly read empty section from a failed
// listing, even when discovery retained older pin metadata for local chats.
func (index *LocalSessionIndex) PinnedSnapshot(backend chatmodel.Backend) ([]LocalSession, bool) {
	provider := index.providers[backend]
	if provider == nil || !provider.pinsKnown {
		return nil, false
	}
	return provider.pins, true
}

// ResetBackend withdraws one provider's catalogue and file generations after a
// source-home change. Callers serialize this with Discover and Snapshot.
func (index *LocalSessionIndex) ResetBackend(backend chatmodel.Backend) {
	delete(index.providers, backend)
	for key, file := range index.files {
		if file.session.Backend == backend {
			delete(index.files, key)
		}
	}
}

func (index *LocalSessionIndex) RetryNow() {
	for _, provider := range index.providers {
		provider.retryAt, provider.pinRetryAt = time.Time{}, time.Time{}
	}
}

// Forget evicts metadata after a successful native deletion, so an outage
// cannot restore the deleted session from a previous discovery snapshot.
func (index *LocalSessionIndex) Forget(backend chatmodel.Backend, id string) {
	delete(index.files, string(backend)+":"+id)
	if provider := index.providers[backend]; provider != nil {
		delete(provider.archiveObservedAt, id)
		keep := func(rows []LocalSession) []LocalSession {
			kept := make([]LocalSession, 0, len(rows))
			for _, session := range rows {
				if session.ID != id {
					kept = append(kept, session)
				}
			}
			return kept
		}
		provider.sessions, provider.pins = keep(provider.sessions), keep(provider.pins)
	}
}

// ObserveArchive 合并已由原生写操作完整回读确认的单条元信息。
// 不清除全局列表的失败状态，也不将该观察持久化为另一份归档真值。
// 调用者与 Discover、Snapshot 串行。
func (index *LocalSessionIndex) ObserveArchive(session LocalSession) {
	// 单条成功写操作已通过当前格式预检，旧迁移标记不再成立。
	if session.Backend == chatmodel.BackendDSH {
		session.RequiresMigration, session.FormatKnown = false, true
	}
	if index.providers == nil {
		index.providers = make(map[chatmodel.Backend]*localSessionProvider)
	}
	provider := index.providers[session.Backend]
	if provider == nil {
		provider = &localSessionProvider{}
		index.providers[session.Backend] = provider
	}
	if provider.archiveObservedAt == nil {
		provider.archiveObservedAt = make(map[string]time.Time)
	}
	now := time.Now()
	if index.now != nil {
		now = index.now()
	}
	provider.archiveObservedAt[session.ID] = now
	for i, previous := range provider.sessions {
		if previous.ID == session.ID {
			provider.sessions[i].Archived = session.Archived
			if session.Backend == chatmodel.BackendDSH {
				provider.sessions[i].RequiresMigration, provider.sessions[i].FormatKnown = false, true
				provider.sessions[i].Directory = session.Directory
			}
			return
		}
	}
	provider.sessions = append(provider.sessions, session)
}

// ObserveArchiveSet 合并同来源的完整归档集合，不改变格式判断或全局发现失败状态。
// 调用者与 Discover、Snapshot 串行；不在集合中的已知身份也确认未归档。
func (index *LocalSessionIndex) ObserveArchiveSet(backend chatmodel.Backend, archived map[string]bool) {
	if index.providers == nil {
		index.providers = make(map[chatmodel.Backend]*localSessionProvider)
	}
	provider := index.providers[backend]
	if provider == nil {
		provider = &localSessionProvider{}
		index.providers[backend] = provider
	}
	if provider.archiveObservedAt == nil {
		provider.archiveObservedAt = make(map[string]time.Time)
	}
	now := time.Now()
	if index.now != nil {
		now = index.now()
	}
	seen := make(map[string]bool, len(provider.sessions))
	for i, session := range provider.sessions {
		provider.sessions[i].Archived = archived[session.ID]
		provider.archiveObservedAt[session.ID] = now
		seen[session.ID] = true
	}
	for id := range archived {
		if !seen[id] {
			provider.sessions = append(provider.sessions, LocalSession{ID: id, Backend: backend, Archived: true})
			provider.archiveObservedAt[id] = now
		}
	}
}

func (index *LocalSessionIndex) ListingSucceeded(backend chatmodel.Backend) bool {
	provider := index.providers[backend]
	return provider != nil && provider.failedAt.IsZero()
}
