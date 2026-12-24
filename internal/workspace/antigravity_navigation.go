package workspace

import (
	"context"
	"path/filepath"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

// Prepare 可能先发布 ACP 身份、稍后才产生原生文件。发现时只定位元信息并
// 关联已有 Spool 行，不读取正文或启动 CLI，也不把已有绑定改写为其他来源。
func (s *Store) associateAntigravitySources(ctx context.Context) error {
	rows, err := s.db.Query(`SELECT ` + sessionColumns + ` FROM sessions WHERE backend='acp:antigravity' AND native_session_id<>'' AND NOT EXISTS(SELECT 1 FROM local_sessions WHERE session_id=sessions.id) AND NOT EXISTS(SELECT 1 FROM antigravity_native_bindings WHERE chat_id=sessions.id)`)
	if err != nil {
		return err
	}
	var chats []chatmodel.Session
	for rows.Next() {
		chat, e := scanSession(rows)
		if e != nil {
			rows.Close()
			return e
		}
		chats = append(chats, chat)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, chat := range chats {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// 文件尚未创建或 profile 不兼容都属于正常发现结果。
		_, _ = s.resolveAntigravitySession(ctx, chat)
	}
	return nil
}

type antigravityNavigationSource struct {
	project, native, path, directory, instance, identity, format, profile string
}

// 仅当前查看者已可见的 canonical 聊天抑制 local 副入口；
// 原始来源句柄与全局 visible 均保持不变。
func (s *Store) filterAntigravityNavigation(chats []chatmodel.Session) ([]chatmodel.Session, error) {
	type localKey struct{ project, native, path string }
	candidates := map[string]chatmodel.Session{}
	localKeys := map[localKey]bool{}
	for _, chat := range chats {
		if chat.Backend != chatmodel.BackendAntigravity || chat.NativeSessionID == "" || chat.NativeSessionPath == "" {
			continue
		}
		if chat.LocalSession {
			localKeys[localKey{chat.ProjectID, chat.NativeSessionID, filepath.Clean(chat.NativeSessionPath)}] = true
		} else {
			candidates[chat.ID] = chat
		}
	}
	if len(candidates) == 0 || len(localKeys) == 0 {
		return chats, nil
	}
	profile, err := antigravityProfileFromReader(s.db)
	if err != nil {
		return chats, nil
	}
	rows, err := s.db.Query(`SELECT chat_id,native_id,path,directory,instance,identity,format,profile_revision FROM antigravity_native_bindings`)
	if err != nil {
		return nil, err
	}
	bindings := map[string]antigravityNavigationSource{}
	for rows.Next() {
		var id string
		var source antigravityNavigationSource
		if err = rows.Scan(&id, &source.native, &source.path, &source.directory, &source.instance, &source.identity, &source.format, &source.profile); err != nil {
			rows.Close()
			return nil, err
		}
		chat, ok := candidates[id]
		if !ok || chat.NativeSessionID != source.native || filepath.Clean(chat.NativeSessionPath) != source.path {
			continue
		}
		if !localKeys[localKey{chat.ProjectID, source.native, source.path}] {
			continue
		}
		source.project = chat.ProjectID
		bindings[id] = source
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(bindings) == 0 {
		return chats, err
	}
	// 对同一个文件／目录在本次过滤内只 stat 与计算 fingerprint 一次。
	type statEntry struct {
		source agent.AntigravityHistorySource
		err    error
	}
	stats := map[string]statEntry{}
	statFile := func(path string) (agent.AntigravityHistorySource, error) {
		if cached, ok := stats[path]; ok {
			return cached.source, cached.err
		}
		src, e := agent.StatAntigravityHistory(s.localContext, path)
		stats[path] = statEntry{src, e}
		return src, e
	}
	revisions := map[string]string{}
	revisionFor := func(directory string) (string, bool) {
		if rev, ok := revisions[directory]; ok {
			return rev, rev != ""
		}
		rev, e := antigravityProfileFingerprint(profile, directory)
		if e != nil {
			revisions[directory] = ""
			return "", false
		}
		revisions[directory] = rev
		return rev, true
	}
	canonical := map[antigravityNavigationSource]bool{}
	for id, source := range bindings {
		chat := candidates[id]
		directory, e := s.sessionDirectory(chat)
		if e != nil || canonicalDirectory(directory) != source.directory {
			continue
		}
		revision, ok := revisionFor(directory)
		if !ok {
			continue
		}
		if revision != source.profile {
			matches, matchErr := antigravityProfileRevisionMatches(profile, directory, source.profile)
			if matchErr != nil || !matches {
				continue
			}
		}
		// 只归一化内存中的比较键，不修改已存储的绑定。
		source.profile = revision
		current, e := statFile(source.path)
		if e != nil || current.SessionID != source.native || canonicalDirectory(current.Directory) != source.directory || current.Instance != source.instance || !current.MatchesIdentity(source.identity) || current.Format != source.format {
			continue
		}
		source.identity = current.Identity
		canonical[source] = true
	}
	if len(canonical) == 0 {
		return chats, nil
	}
	out := make([]chatmodel.Session, 0, len(chats))
	for _, chat := range chats {
		hide := false
		if chat.LocalSession && chat.Backend == chatmodel.BackendAntigravity && chat.NativeSessionPath != "" {
			cleanPath := filepath.Clean(chat.NativeSessionPath)
			directory, e := s.sessionDirectory(chat)
			if e == nil {
				current, e := statFile(cleanPath)
				revision, ok := revisionFor(directory)
				if e == nil && ok && current.SessionID == chat.NativeSessionID && canonicalDirectory(current.Directory) == canonicalDirectory(directory) {
					source := antigravityNavigationSource{chat.ProjectID, chat.NativeSessionID, cleanPath, canonicalDirectory(directory), current.Instance, current.Identity, current.Format, revision}
					hide = canonical[source]
				}
			}
		}
		if !hide {
			out = append(out, chat)
		}
	}
	return out, nil
}
