package workspace

import (
	"context"
	"errors"
	"log"
	"maps"
	"slices"
	"sync"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

var errNativePinUnavailable = errors.New("Codex native pinning is unavailable")

func nativePinMigrationKey(id string) string { return "codex-native-pin:" + id }

// Serialize only competing operations on the same native thread. A blocked
// provider must not hold up another thread or a purely personal sidebar edit.
type nativePinGate struct {
	ready chan struct{}
	refs  int
}

func (s *Store) lockNativePin(ctx context.Context, thread string, wait bool) (func(), error) {
	s.pinMu.Lock()
	gate := s.pinGates[thread]
	if gate != nil && !wait {
		s.pinMu.Unlock()
		return nil, nil
	}
	if gate == nil {
		gate = &nativePinGate{ready: make(chan struct{}, 1)}
		gate.ready <- struct{}{}
		if s.pinGates == nil {
			s.pinGates = map[string]*nativePinGate{}
		}
		s.pinGates[thread] = gate
	}
	gate.refs++
	s.pinMu.Unlock()
	releaseRef := func() {
		s.pinMu.Lock()
		if gate.refs--; gate.refs == 0 {
			delete(s.pinGates, thread)
		}
		s.pinMu.Unlock()
	}
	select {
	case <-ctx.Done():
		releaseRef()
		return nil, ctx.Err()
	case <-gate.ready:
	}
	return func() { gate.ready <- struct{}{}; releaseRef() }, nil
}

// Returns without native I/O for read-only chats and account-owned pins. The
// imminent write rechecks permissions and the binding after waiting on a thread.
func (s *Store) writeNativePin(ctx context.Context, user, id string, pinned, migration bool, confirmed func() error) error {
	chats, err := s.sidebarChats(ctx, s.db, user, id)
	if err != nil || len(chats) == 0 || chats[0].thread == "" || !chats[0].control {
		return err
	}
	thread := chats[0].thread
	unlock, err := s.lockNativePin(ctx, thread, !migration)
	if err != nil || unlock == nil {
		return err
	}
	defer unlock()
	// Moving different threads still modifies one ordered Codex section.
	// Serialize only that provider's read-first/move, never personal edits,
	// navigation or discovery. The empty key is reserved for the section.
	unlockSection, err := s.lockNativePin(ctx, "", true)
	if err != nil {
		return err
	}
	defer unlockSection()
	chats, err = s.sidebarChats(ctx, s.db, user, id)
	if err != nil || len(chats) == 0 || chats[0].thread != thread || !chats[0].control {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Validate the record before issuing a command; migration also rechecks
	// that its candidate still exists, rather than replaying an old read.
	s.pinMu.Lock()
	p, err := readSidebarRecord(ctx, s.db, user)
	_, personal := p.Private[id]
	settled := chats[0].settled || s.pinSettled[thread]
	if err != nil || (migration && (settled || personal || !slices.Contains(p.Account, id))) {
		s.pinMu.Unlock()
		return err
	}
	if migration && !s.pinComplete {
		s.pinMu.Unlock()
		return nil
	}
	s.pinMu.Unlock()
	sources, err := s.localSessionSources()
	if err != nil {
		return err
	}
	pinner, ok := sources[chatmodel.BackendCodex].(agent.NativeSessionPinner)
	if !ok {
		return errNativePinUnavailable
	}
	s.pinMu.Lock()
	s.pinWriting++
	s.pinEpoch++
	s.pinMu.Unlock()
	moved, err := pinner.SetSessionPinned(ctx, thread, pinned)
	s.pinMu.Lock()
	s.pinWriting--
	s.pinEpoch++
	if err == nil {
		s.applyNativePin(thread, pinned, moved)
		// Once the provider has acknowledged a mutation, record it even if
		// its HTTP caller has disconnected. A failed SQLite write is retried
		// by the worker, without replaying the native command.
		s.pinSettled[thread] = true
		if markerErr := s.persistNativePinMarkers(context.WithoutCancel(ctx)); markerErr != nil {
			log.Print("event=native_pin_marker_write_failed")
		}
		if confirmed != nil {
			err = confirmed()
		}
	}
	s.pinMu.Unlock()
	// Even a cancelled RPC may have reached Codex. Fence the old discovery
	// and let another clean listing establish the actual result.
	s.localMu.Lock()
	s.localScanAt = time.Time{}
	s.localMu.Unlock()
	s.changes.publish(changeNavigation)
	return err
}

// The caller holds pinMu. Keep provider confirmation in memory if SQLite is
// unavailable, and retry persisting the marker before attempting other migration.
func (s *Store) persistNativePinMarkers(ctx context.Context) error {
	if len(s.pinSettled) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for thread := range s.pinSettled {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO meta(key,value) VALUES(?, '1')`, nativePinMigrationKey(thread)); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	clear(s.pinSettled)
	return nil
}

func (s *Store) applyNativePin(thread string, pinned, moved bool) {
	if s.pinEdits == nil {
		s.pinEdits = map[string]bool{}
	}
	if s.pinSettled == nil {
		s.pinSettled = map[string]bool{}
	}
	s.pinEdits[thread] = pinned
	if !pinned || moved {
		s.pinOrder = slices.DeleteFunc(s.pinOrder, func(id string) bool { return id == thread })
	}
	if pinned && !slices.Contains(s.pinOrder, thread) {
		s.pinOrder = append([]string{thread}, s.pinOrder...)
	}
	s.nativeMu.Lock()
	if s.nativeSessions == nil {
		s.nativeSessions = map[string]agent.LocalSession{}
	}
	key := "codex:" + thread
	native := s.nativeSessions[key]
	native.ID, native.Backend, native.Pinned, native.PinsKnown = thread, chatmodel.BackendCodex, pinned, true
	s.nativeSessions[key] = native
	s.nativeMu.Unlock()
}

// The caller holds pinMu. A failed listing keeps the last reliable order; a
// complete empty listing is authoritative. Pending account candidates never
// come from the projection, even after native pins are removed or reordered.
func (s *Store) projectSidebarNative(previous []string, chats []sidebarChat) []string {
	byThread := make(map[string][]string)
	byID := make(map[string]string, len(chats))
	for _, chat := range chats {
		if chat.thread != "" {
			byThread[chat.thread] = append(byThread[chat.thread], chat.id)
			byID[chat.id] = chat.thread
		}
	}
	var next []string
	for _, thread := range s.pinOrder {
		next = append(next, byThread[thread]...)
	}
	if !s.pinComplete {
		for _, id := range previous {
			if thread := byID[id]; thread != "" {
				if _, edited := s.pinEdits[thread]; !edited {
					next = append(next, id)
				}
			}
		}
	}
	return next
}

// Capture and validate an epoch around provider discovery, without a lock held
// across provider calls. Archive metadata remains independently useful.
func (s *Store) nativePinEpoch() (uint64, bool) {
	s.pinMu.Lock()
	defer s.pinMu.Unlock()
	return s.pinEpoch, s.pinWriting == 0
}

func (s *Store) acceptNativeCatalogue(native map[string]agent.LocalSession, pinned []agent.LocalSession, complete bool, epoch uint64, stable bool, local []agent.LocalSession) {
	s.pinMu.Lock()
	defer s.pinMu.Unlock()
	changed := false
	if complete && stable && epoch == s.pinEpoch && s.pinWriting == 0 {
		order := make([]string, 0, len(pinned))
		for _, pin := range pinned {
			if !native["codex:"+pin.ID].Archived {
				order = append(order, pin.ID)
			}
		}
		changed = !s.pinComplete || !slices.Equal(s.pinOrder, order)
		if changed {
			prior := make(map[string]bool, len(s.pinOrder))
			for _, id := range s.pinOrder {
				prior[id] = true
			}
			for _, id := range order {
				if !prior[id] {
					if s.pinSettled == nil {
						s.pinSettled = map[string]bool{}
					}
					s.pinSettled[id] = true
				}
			}
		}
		s.pinComplete, s.pinOrder = true, order
		clear(s.pinEdits)
	}
	known := make(map[string]bool, len(s.pinOrder))
	for _, id := range s.pinOrder {
		known[id] = true
	}
	for key, row := range native {
		if row.Backend == chatmodel.BackendCodex {
			_, edited := s.pinEdits[row.ID]
			row.Pinned, row.PinsKnown = known[row.ID] && !row.Archived, s.pinComplete || edited
			native[key] = row
		}
	}
	for i := range local {
		if local[i].Backend == chatmodel.BackendCodex {
			local[i].Pinned = known[local[i].ID]
		}
	}
	s.nativeMu.Lock()
	changed = changed || !maps.EqualFunc(s.nativeSessions, native, func(a, b agent.LocalSession) bool { return a.Archived == b.Archived && a.Pinned == b.Pinned })
	s.nativeSessions = native
	s.nativeMu.Unlock()
	if changed {
		s.changes.publish(changeNavigation)
	}
}

type nativePinCandidate struct{ user, chat string }

// Migrations are independent per thread. A malformed account, a missing thread,
// or a provider failure cannot stop navigation or drop other accounts' pins.
func (s *Store) runNativePinMigrations(ctx context.Context) {
	s.pinMu.Lock()
	complete := s.pinComplete
	err := s.persistNativePinMarkers(ctx)
	s.pinMu.Unlock()
	if err != nil {
		if ctx.Err() == nil {
			log.Print("event=native_pin_marker_retry_failed")
		}
	}
	if !complete || ctx.Err() != nil {
		return
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM users WHERE disabled=0 AND EXISTS(SELECT 1 FROM settings WHERE key='sidebar:user:'||users.id) ORDER BY id`)
	if err != nil {
		return
	}
	var users []string
	for rows.Next() {
		var user string
		if rows.Scan(&user) == nil {
			users = append(users, user)
		}
	}
	if rows.Err() != nil {
		rows.Close()
		return
	}
	rows.Close()
	candidates := map[string]nativePinCandidate{}
	for _, user := range users {
		// First preserve read-only account pins as personal, so another
		// account's migration of the same thread cannot erase their choice.
		if _, err := s.sidebarPreferences(user); err != nil {
			continue
		}
		p, err := readSidebarRecord(ctx, s.db, user)
		if err != nil || len(p.Account) == 0 {
			continue
		}
		chats, err := s.sidebarChats(ctx, s.db, user, "")
		if err != nil {
			continue
		}
		byID := make(map[string]sidebarChat, len(chats))
		for _, chat := range chats {
			byID[chat.id] = chat
		}
		for _, id := range p.Account {
			chat := byID[id]
			if _, personal := p.Private[id]; personal || chat.thread == "" || !chat.control || chat.settled {
				continue
			}
			candidates[chat.thread] = nativePinCandidate{user, id}
		}
	}
	jobs := make(chan nativePinCandidate)
	var workers sync.WaitGroup
	for range min(4, len(candidates)) {
		workers.Go(func() {
			for job := range jobs {
				if ctx.Err() != nil {
					return
				}
				// The account candidate remains durable on failure, and the
				// next pass retries it without undoing completed threads.
				if err := s.writeNativePin(ctx, job.user, job.chat, true, true, nil); err == nil {
					_, _ = s.sidebarPreferences(job.user)
				}
			}
		})
	}
	defer workers.Wait()
	defer close(jobs)
	for _, job := range candidates {
		select {
		case jobs <- job:
		case <-ctx.Done():
			return
		}
	}
}
