package workspace

import (
	"context"
	"errors"
	"log"
	"maps"
	"slices"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

var errNativePinUnavailable = errors.New("Codex native pinning is unavailable")

type nativePinIntent struct {
	id, user, thread string
}

func saveNativePinChoice(ctx context.Context, db sidebarDB, user, chat, thread string) error {
	_, err := db.ExecContext(ctx, `INSERT INTO sidebar_native_pins(user_id,session_id,thread_id) VALUES(?,?,?)
		ON CONFLICT(user_id,session_id) DO UPDATE SET thread_id=excluded.thread_id`, user, chat, thread)
	return err
}

// 账号意图和偏好投影在同一事务提交。确认不会恢复已取消的意图；绑定变化则保留个人选择。
func consumeNativePinIntents(ctx context.Context, db sidebarDB, user string, p *sidebarRecord, chats map[string]sidebarChat) (bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT i.session_id,i.thread_id,i.migration,
		EXISTS(SELECT 1 FROM users WHERE id=i.user_id AND disabled=0)
		FROM sidebar_native_pin_intents i WHERE i.user_id=? AND i.confirmed=1 ORDER BY i.session_id`, user)
	if err != nil {
		return false, err
	}
	type choice struct {
		chat, thread       string
		migration, enabled bool
	}
	var intents []choice
	for rows.Next() {
		var intent choice
		if err := rows.Scan(&intent.chat, &intent.thread, &intent.migration, &intent.enabled); err != nil {
			rows.Close()
			return false, err
		}
		intents = append(intents, intent)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	for _, intent := range intents {
		id, chat := intent.chat, chats[intent.chat]
		if intent.enabled && (!intent.migration || slices.Contains(p.Account, id)) {
			if chat.thread == intent.thread && (!intent.migration || (chat.control && !p.Private[id])) {
				if err := saveNativePinChoice(ctx, db, user, id, intent.thread); err != nil {
					return false, err
				}
				p.Account = slices.DeleteFunc(p.Account, func(v string) bool { return v == id })
				delete(p.Private, id)
			} else if chat.id != "" || intent.migration {
				if !slices.Contains(p.Account, id) {
					p.Account = append([]string{id}, p.Account...)
				}
				// 不把旧线程的确认自动重放到后来绑定的线程。
				p.Private[id] = true
			}
			if !intent.migration {
				p.LegacyImportPending = false
			}
		}
		if _, err := db.ExecContext(ctx, `DELETE FROM sidebar_native_pin_intents WHERE user_id=? AND session_id=?`, user, id); err != nil {
			return false, err
		}
	}
	return len(intents) > 0, nil
}

// 本地会话 ID 包含项目 ID。只有能访问新项目的账号才继承原选择；
// 其余账号的记录留在旧 ID，以便恢复原项目映射时仍能使用。
func remapLocalNativePinChoices(ctx context.Context, db sidebarDB, chat, thread, project string) error {
	args := []any{chat, thread, project}
	for _, table := range []string{"sidebar_native_pins", "sidebar_native_pin_intents"} {
		_, err := db.ExecContext(ctx, `UPDATE OR REPLACE `+table+` AS pin SET session_id=?1
			WHERE pin.thread_id=?2 AND pin.session_id<>?1
			AND EXISTS(SELECT 1 FROM local_sessions l JOIN sessions s ON s.id=l.session_id
				WHERE s.id=pin.session_id AND s.backend='codex' AND s.native_session_id=?2)
			AND EXISTS(SELECT 1 FROM project_members m JOIN users u ON u.id=m.user_id
				WHERE m.project_id=?3 AND m.user_id=pin.user_id AND u.disabled=0)`, args...)
		if err != nil {
			return err
		}
	}
	return nil
}

func sidebarNativePins(ctx context.Context, db sidebarDB, user string) (map[string]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT session_id,thread_id FROM sidebar_native_pins WHERE user_id=?`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pins := make(map[string]string)
	for rows.Next() {
		var chat, thread string
		if err := rows.Scan(&chat, &thread); err != nil {
			return nil, err
		}
		pins[chat] = thread
	}
	return pins, rows.Err()
}

// 序列化原生分组的编辑，不阻塞个人操作或导航。
func (s *Store) lockNativePinSection(ctx context.Context) (func(), error) {
	s.pinMu.Lock()
	if s.pinSection == nil {
		s.pinSection = make(chan struct{}, 1)
	}
	section := s.pinSection
	s.pinMu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case section <- struct{}{}:
		return func() { <-section }, nil
	}
}

func nativePinHistoryKey(thread string) string { return "codex-native-pin:" + thread }

func saveNativePinHistory(ctx context.Context, db sidebarDB, thread string) error {
	_, err := db.ExecContext(ctx, `INSERT OR IGNORE INTO meta(key,value) VALUES(?, '1')`, nativePinHistoryKey(thread))
	return err
}

// 记录已见过的原生置顶；它消失后，较晚到达的旧偏好也不应把它重新置顶。
// 调用方持有 pinMu；失败时保留待写入的历史，不把后来的快照当作重试的依据。
func (s *Store) rememberNativePin(ctx context.Context, thread string) {
	if err := saveNativePinHistory(ctx, s.db, thread); err != nil {
		if s.pinHistory == nil {
			s.pinHistory = make(map[string]bool)
		}
		s.pinHistory[thread] = true
	} else {
		delete(s.pinHistory, thread)
	}
}

func (s *Store) writeNativePin(ctx context.Context, user, id string, migration bool, attempted map[string]bool) (SidebarPreferences, bool, error) {
	chats, err := s.sidebarChats(ctx, s.db, user, id)
	if err != nil || len(chats) == 0 || chats[0].thread == "" || !chats[0].control {
		return SidebarPreferences{}, false, err
	}
	release, err := s.lockNativePinSection(ctx)
	if err != nil {
		return SidebarPreferences{}, true, err
	}
	defer release()

	sources, sourceErr := s.localSessionSources()
	pinner, available := sources[chatmodel.BackendCodex].(agent.NativeSessionPinner)

	s.pinMu.Lock()
	p, handled, intent, err := s.prepareNativePin(ctx, user, id, migration, attempted, sourceErr, available)
	if err != nil || intent.thread == "" {
		s.pinMu.Unlock()
		return p, handled, err
	}
	s.pinWriting = true
	s.pinEpoch++
	s.pinMu.Unlock()

	moved, err := pinner.SetSessionPinned(ctx, intent.thread, true)
	persist := context.WithoutCancel(ctx)
	s.pinMu.Lock()
	s.pinWriting = false
	s.pinEpoch++
	if err == nil {
		s.applyNativePin(intent.thread, true, moved)
		// 源端已确认；将确认和账号投影分开保存，单个账号的写入失败不阻塞其他账号。
		if s.pinConfirmed == nil {
			s.pinConfirmed = make(map[nativePinIntent]struct{})
		}
		s.pinConfirmed[intent] = struct{}{}
		if err = s.confirmNativePin(persist, intent); err == nil {
			p, err = s.updateSidebar(persist, user, nil)
		}
		if err != nil {
			err = errors.Join(errNativePinProjection, err)
		}
	}
	s.pinMu.Unlock()
	// 即使没有收到响应，Codex 也可能已经执行。只用之后的列表确认，不重放原请求。
	s.refreshAfterNativePinWrite()
	return p, true, err
}

// 仅当该账号确实有原生置顶选择且没有其他可保留该置顶的记录时，才修改 Codex。
// 使用与置顶相同的分组锁，避免并发取消时各自认为对方还在置顶。
func (s *Store) unpinSidebarChat(ctx context.Context, user string, c SidebarPreferenceChange) (SidebarPreferences, error) {
	s.pinMu.Lock()
	thread, err := s.nativeUnpinThread(ctx, user, c.ChatID)
	if err != nil {
		s.pinMu.Unlock()
		return SidebarPreferences{}, err
	}
	if thread == "" {
		return s.clearSidebarPinLocked(ctx, user, c)
	}
	other, err := s.hasOtherNativePinChoice(ctx, user, thread)
	if err != nil {
		s.pinMu.Unlock()
		return SidebarPreferences{}, err
	}
	if other {
		return s.clearSidebarPinLocked(ctx, user, c)
	}
	s.pinMu.Unlock()

	release, err := s.lockNativePinSection(ctx)
	if err != nil {
		return SidebarPreferences{}, err
	}
	defer release()
	sources, sourceErr := s.localSessionSources()
	pinner, _ := sources[chatmodel.BackendCodex].(agent.NativeSessionPinner)

	s.pinMu.Lock()
	// 排队期间可能发生权限、绑定或置顶状态变更，须在 RPC 前重新判断。
	thread, err = s.nativeUnpinThread(ctx, user, c.ChatID)
	if err != nil {
		s.pinMu.Unlock()
		return SidebarPreferences{}, err
	}
	if thread == "" || s.nativePinKnownAbsent(thread) {
		return s.clearSidebarPinLocked(ctx, user, c)
	}
	other, err = s.hasOtherNativePinChoice(ctx, user, thread)
	if err != nil {
		s.pinMu.Unlock()
		return SidebarPreferences{}, err
	}
	if other {
		return s.clearSidebarPinLocked(ctx, user, c)
	}
	if sourceErr != nil || pinner == nil {
		s.pinMu.Unlock()
		if sourceErr != nil {
			return SidebarPreferences{}, sourceErr
		}
		return SidebarPreferences{}, errNativePinUnavailable
	}
	s.pinWriting = true
	s.pinEpoch++
	s.pinMu.Unlock()

	_, err = pinner.SetSessionPinned(ctx, thread, false)
	s.pinMu.Lock()
	s.pinWriting = false
	s.pinEpoch++
	var p SidebarPreferences
	if err == nil {
		s.applyNativePin(thread, false, false)
		p, err = s.updateSidebar(context.WithoutCancel(ctx), user, &c)
		if err != nil {
			err = errors.Join(errNativePinProjection, err)
		}
	}
	s.pinMu.Unlock()
	s.refreshAfterNativePinWrite()
	return p, err
}

// 调用方持有 pinMu；判断和仅清除个人记录在同一临界区完成。
func (s *Store) clearSidebarPinLocked(ctx context.Context, user string, c SidebarPreferenceChange) (SidebarPreferences, error) {
	p, err := s.updateSidebar(ctx, user, &c)
	s.pinMu.Unlock()
	if err == nil {
		s.changes.publish(changeNavigation)
	}
	return p, err
}

func (s *Store) nativePinKnownAbsent(thread string) bool {
	present, observed := s.pinPresent[thread]
	return !present && (s.pinComplete || observed)
}

const nativePinChoicesSQL = `WITH choices AS (
	SELECT user_id,session_id,thread_id FROM sidebar_native_pins WHERE thread_id=?1
	UNION ALL
	SELECT user_id,session_id,thread_id FROM sidebar_native_pin_intents WHERE thread_id=?1 AND confirmed=1
)`

func (s *Store) nativeUnpinThread(ctx context.Context, user, id string) (string, error) {
	chats, err := s.sidebarChats(ctx, s.db, user, id)
	if err != nil || len(chats) == 0 || !chats[0].control || chats[0].thread == "" {
		return "", err
	}
	thread := chats[0].thread
	for intent := range s.pinConfirmed {
		if intent.thread == thread {
			if err := s.confirmNativePin(ctx, intent); err != nil {
				return "", err
			}
		}
	}
	var recorded bool
	err = s.db.QueryRowContext(ctx, nativePinChoicesSQL+`
		SELECT EXISTS(SELECT 1 FROM choices WHERE user_id=?2 AND session_id=?3)`, thread, user, id).Scan(&recorded)
	if !recorded || err != nil {
		return "", err
	}
	return thread, nil
}

func (s *Store) hasOtherNativePinChoice(ctx context.Context, user, thread string) (bool, error) {
	var other bool
	err := s.db.QueryRowContext(ctx, nativePinChoicesSQL+`
		SELECT EXISTS(SELECT 1 FROM choices c JOIN sessions s ON s.id=c.session_id
		WHERE c.user_id<>?2 AND s.backend='codex' AND s.native_session_id=c.thread_id
		AND NOT EXISTS(SELECT 1 FROM deleted_users d WHERE d.user_id=c.user_id))`, thread, user).Scan(&other)
	return other, err
}

func (s *Store) refreshAfterNativePinWrite() {
	s.localMu.Lock()
	s.localScanAt = time.Time{}
	s.localMu.Unlock()
	s.changes.publish(changeNavigation)
}

// 在原生写入前持久化账号意图。调用方持有 pinMu 和分组锁。
func (s *Store) prepareNativePin(ctx context.Context, user, id string, migration bool, attempted map[string]bool, sourceErr error, available bool) (SidebarPreferences, bool, nativePinIntent, error) {
	var empty nativePinIntent
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return SidebarPreferences{}, true, empty, err
	}
	defer tx.Rollback()
	chats, err := s.sidebarChats(ctx, tx, user, id)
	if err != nil || len(chats) == 0 || chats[0].thread == "" || !chats[0].control {
		return SidebarPreferences{}, false, empty, err
	}
	chat := chats[0]
	prefs, err := readSidebarRecord(ctx, tx, user)
	if err != nil {
		return SidebarPreferences{}, true, empty, err
	}
	present := s.pinPresent[chat.thread]
	var seen, pending bool
	if migration {
		if !s.pinComplete || prefs.Private[id] || !slices.Contains(prefs.Account, id) {
			return prefs.SidebarPreferences, true, empty, nil
		}
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM meta WHERE key=?),
			EXISTS(SELECT 1 FROM sidebar_native_pin_intents WHERE thread_id=?)`, nativePinHistoryKey(chat.thread), chat.thread).Scan(&seen, &pending); err != nil {
			return SidebarPreferences{}, true, empty, err
		}
	}
	// 历史只允许登记较晚到达的旧选择，不允许复活确认已经消失的原生置顶。
	settled := migration && (present || seen || s.pinHistory[chat.thread])
	if !settled {
		if migration && (pending || attempted[chat.thread]) {
			return prefs.SidebarPreferences, true, empty, nil
		}
		if sourceErr != nil {
			return SidebarPreferences{}, true, empty, sourceErr
		}
		if !available {
			return SidebarPreferences{}, true, empty, errNativePinUnavailable
		}
	}
	intent := nativePinIntent{id: chatmodel.NewID(), user: user, thread: chat.thread}
	if _, err := tx.ExecContext(ctx, `INSERT INTO sidebar_native_pin_intents(id,user_id,session_id,thread_id,migration,confirmed)
		VALUES(?,?,?,?,?,?) ON CONFLICT(user_id,session_id) DO UPDATE SET id=excluded.id,thread_id=excluded.thread_id,migration=excluded.migration,confirmed=excluded.confirmed`,
		intent.id, user, id, chat.thread, migration, settled); err != nil {
		return SidebarPreferences{}, true, empty, err
	}
	if settled {
		if err = saveNativePinHistory(ctx, tx, chat.thread); err != nil {
			return SidebarPreferences{}, true, empty, err
		}
	}
	if err := tx.Commit(); err != nil {
		return SidebarPreferences{}, true, empty, err
	}
	if settled {
		p, err := s.updateSidebar(ctx, user, nil)
		s.changes.publish(changeNavigation)
		return p, true, empty, err
	}
	if attempted != nil {
		attempted[chat.thread] = true
	}
	return SidebarPreferences{}, true, intent, nil
}

// 独立保存线程历史，即使调用账号已在等待期间取消意图。
func (s *Store) confirmNativePin(ctx context.Context, intent nativePinIntent) error {
	s.rememberNativePin(ctx, intent.thread)
	_, err := s.db.ExecContext(ctx, `UPDATE sidebar_native_pin_intents SET confirmed=1 WHERE id=?`, intent.id)
	if err == nil {
		delete(s.pinConfirmed, intent)
	}
	return err
}

func (s *Store) applyNativePin(thread string, pinned, moved bool) {
	if s.pinPresent == nil {
		s.pinPresent = make(map[string]bool)
	}
	present := s.pinPresent[thread]
	s.pinPresent[thread] = pinned
	if !pinned {
		s.pinOrder = slices.DeleteFunc(s.pinOrder, func(id string) bool { return id == thread })
		delete(s.pinMoved, thread)
	} else if moved {
		if s.pinMoved == nil {
			s.pinMoved = make(map[string]bool)
		}
		s.pinMoved[thread] = true
		s.pinOrder = slices.DeleteFunc(s.pinOrder, func(id string) bool { return id == thread })
		s.pinOrder = append([]string{thread}, s.pinOrder...)
	} else if !present {
		// 原生无移动时，不能把该线程移到已缓存的顺序之前。
		s.pinOrder = append(s.pinOrder, thread)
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

// 调用方持有 pinMu。原生列表只决定顺序和存在性；读取失败时保留已确认的选择。
func (s *Store) projectSidebarNative(previous []string, chats []sidebarChat, owned map[string]string) (active, inactive []string) {
	byThread := make(map[string][]string)
	byID := make(map[string]string, len(owned))
	for _, chat := range chats {
		if chat.thread != "" && owned[chat.id] == chat.thread {
			byThread[chat.thread] = append(byThread[chat.thread], chat.id)
			byID[chat.id] = chat.thread
		}
	}
	seen := make(map[string]bool, len(byID))
	appendID := func(id string) {
		if !seen[id] {
			active = append(active, id)
			seen[id] = true
		}
	}
	for _, thread := range s.pinOrder {
		if s.pinComplete || s.pinMoved[thread] {
			for _, id := range byThread[thread] {
				appendID(id)
			}
		}
	}
	if !s.pinComplete {
		for _, id := range previous {
			if thread := byID[id]; thread != "" && !s.nativePinKnownAbsent(thread) {
				appendID(id)
			}
		}
		for _, thread := range s.pinOrder {
			for _, id := range byThread[thread] {
				appendID(id)
			}
		}
	}
	for _, chat := range chats {
		if byID[chat.id] != "" && !seen[chat.id] {
			inactive = append(inactive, chat.id)
		}
	}
	return active, inactive
}

func (s *Store) nativePinEpoch() (uint64, bool) {
	s.pinMu.Lock()
	defer s.pinMu.Unlock()
	return s.pinEpoch, !s.pinWriting
}

func (s *Store) acceptNativeCatalogue(native map[string]agent.LocalSession, pinned []agent.LocalSession, complete bool, epoch uint64, stable bool, local []agent.LocalSession) {
	s.pinMu.Lock()
	defer s.pinMu.Unlock()
	changed := false
	if complete && stable && epoch == s.pinEpoch && !s.pinWriting {
		order := make([]string, 0, len(pinned))
		present := make(map[string]bool, len(pinned))
		for _, pin := range pinned {
			if !native["codex:"+pin.ID].Archived {
				order = append(order, pin.ID)
				present[pin.ID] = true
			}
		}
		changed = !s.pinComplete || !slices.Equal(s.pinOrder, order)
		s.reconcileNativePinIntents(s.localContext, order, present)
		s.pinComplete, s.pinOrder, s.pinPresent = true, order, present
		clear(s.pinMoved)
	}
	for key, row := range native {
		if row.Backend == chatmodel.BackendCodex {
			present, observed := s.pinPresent[row.ID]
			row.Pinned, row.PinsKnown = present && !row.Archived, s.pinComplete || observed
			native[key] = row
		}
	}
	for i := range local {
		if local[i].Backend == chatmodel.BackendCodex {
			local[i].Pinned = s.pinPresent[local[i].ID]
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

// 用一次完整、未被本地写入跨越的列表处理未收到确认的持久意图。
// 只登记实际存在的原生置顶，不会向 Codex 重发已经尝试过的请求。
func (s *Store) reconcileNativePinIntents(ctx context.Context, order []string, present map[string]bool) {
	for intent := range s.pinConfirmed {
		_ = s.confirmNativePin(ctx, intent)
	}
	for thread := range s.pinHistory {
		s.rememberNativePin(ctx, thread)
	}
	// 只给新出现的原生置顶写历史，避免每次扫描重复写入。
	for _, thread := range order {
		if !s.pinPresent[thread] {
			s.rememberNativePin(ctx, thread)
		}
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,user_id,thread_id FROM sidebar_native_pin_intents WHERE confirmed=0`)
	if err != nil {
		return
	}
	var intents []nativePinIntent
	for rows.Next() {
		var intent nativePinIntent
		if err := rows.Scan(&intent.id, &intent.user, &intent.thread); err != nil {
			rows.Close()
			return
		}
		intents = append(intents, intent)
	}
	rows.Close()
	if rows.Err() != nil {
		return
	}
	for _, intent := range intents {
		if _, confirmed := s.pinConfirmed[intent]; confirmed {
			continue
		}
		if present[intent.thread] {
			_ = s.confirmNativePin(ctx, intent)
		} else {
			_, _ = s.db.ExecContext(ctx, `DELETE FROM sidebar_native_pin_intents WHERE id=?`, intent.id)
		}
	}
	if len(intents) > 0 {
		s.changes.publish(changeNavigation)
	}
}

// 按账号登记选择，每轮对同一线程最多尝试一次原生写入。
func (s *Store) runNativePinMigrations(ctx context.Context) {
	s.pinMu.Lock()
	complete := s.pinComplete
	for intent := range s.pinConfirmed {
		_ = s.confirmNativePin(ctx, intent)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT user_id FROM sidebar_native_pin_intents WHERE confirmed=1`)
	var pending []string
	if err == nil {
		for rows.Next() {
			var user string
			if rows.Scan(&user) == nil {
				pending = append(pending, user)
			}
		}
		rows.Close()
	}
	for _, user := range pending {
		if _, err := s.updateSidebar(ctx, user, nil); err != nil && ctx.Err() == nil {
			log.Print("event=native_pin_preference_retry_failed")
		}
	}
	s.pinMu.Unlock()
	if !complete || ctx.Err() != nil {
		return
	}
	rows, err = s.db.QueryContext(ctx, `SELECT id FROM users WHERE disabled=0 AND EXISTS(SELECT 1 FROM settings WHERE key='sidebar:user:'||users.id) ORDER BY id`)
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
	rows.Close()
	if rows.Err() != nil {
		return
	}
	attempted := make(map[string]bool)
	for _, user := range users {
		// 同时把已失去控制权的旧选择保留为个人置顶。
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
		for i := len(p.Account) - 1; i >= 0; i-- {
			if ctx.Err() != nil {
				return
			}
			id := p.Account[i]
			chat := byID[id]
			if !p.Private[id] && chat.thread != "" && chat.control {
				_, _, _ = s.writeNativePin(ctx, user, id, true, attempted)
			}
		}
	}
}
