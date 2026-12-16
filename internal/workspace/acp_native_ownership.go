package workspace

import (
	"errors"

	chatmodel "spool/internal/model"
)

// 两个入口仍以各自 ChatID 使用 runner。此租约把既有连接所有权延伸到
// 同一原生来源，不锁定外部 CLI，也不停止另一聊天的连接。
var errACPNativeBusy = errors.New("Antigravity native session is busy in another connection")

type acpNativeOwner struct {
	chat string
	busy bool
}

func (a *App) acpSourceConflictLocked(chat chatmodel.Session, key string) bool {
	if owner := a.acpNativeOwners[key]; owner != nil {
		if owner.busy {
			return true
		}
		if owner.chat != chat.ID {
			current, exists := a.store.getSession(owner.chat)
			if exists && current.AgentState != nil && current.AgentState.Connected {
				return true
			}
		}
	}
	// 仅检查尚未登记到 acpNativeByChat 的活跃连接（Prepare 返回后才创建文件的窗口）。
	for id := range a.acpHooked {
		if id == chat.ID {
			continue
		}
		if _, tracked := a.acpNativeByChat[id]; tracked {
			continue
		}
		current, exists := a.store.getSession(id)
		if exists && current.Backend == chat.Backend && current.NativeSessionPath != "" && current.AgentState != nil && current.AgentState.Connected && antigravitySourceKey(current.NativeSessionID, current.NativeSessionPath) == key {
			return true
		}
	}
	return false
}

func (a *App) acquireACPNativeSource(chat chatmodel.Session) (func(), error) {
	if chat.Backend == chatmodel.BackendDSH && chat.NativeSessionID != "" {
		key := "dsh:" + a.store.dshSourceEnvironment() + "\x00" + chat.NativeSessionID
		a.acpMu.Lock()
		defer a.acpMu.Unlock()
		if a.acpNativeOwners == nil {
			a.acpNativeOwners = map[string]*acpNativeOwner{}
		}
		if owner := a.acpNativeOwners[key]; owner != nil && owner.busy {
			return nil, errors.New("DeepSeek Harness native session is busy in another connection")
		}
		owner := &acpNativeOwner{chat: chat.ID, busy: true}
		a.acpNativeOwners[key] = owner
		return func() {
			a.acpMu.Lock()
			defer a.acpMu.Unlock()
			if a.acpNativeOwners[key] == owner {
				delete(a.acpNativeOwners, key)
			}
		}, nil
	}
	if chat.Backend != chatmodel.BackendAntigravity || chat.NativeSessionID == "" || chat.NativeSessionPath == "" {
		return func() {}, nil
	}
	key := antigravitySourceKey(chat.NativeSessionID, chat.NativeSessionPath)
	a.acpMu.Lock()
	defer a.acpMu.Unlock()
	if a.acpNativeOwners == nil {
		a.acpNativeOwners = map[string]*acpNativeOwner{}
	}
	if a.acpNativeByChat == nil {
		a.acpNativeByChat = map[string]string{}
	}
	if a.acpSourceConflictLocked(chat, key) {
		return nil, errACPNativeBusy
	}
	owner := &acpNativeOwner{chat: chat.ID, busy: true}
	a.acpNativeOwners[key] = owner
	a.acpNativeByChat[chat.ID] = key
	return func() {
		a.acpMu.Lock()
		defer a.acpMu.Unlock()
		if a.acpNativeOwners[key] != owner {
			return
		}
		owner.busy = false
		current, exists := a.store.getSession(owner.chat)
		if !exists || current.AgentState == nil || !current.AgentState.Connected {
			delete(a.acpNativeOwners, key)
			if a.acpNativeByChat[owner.chat] == key {
				delete(a.acpNativeByChat, owner.chat)
			}
		}
	}, nil
}

// 新准备的会话可能要等 provider 创建文件后才能定位路径；来源出现时
// 显式保留其已建立连接的所有权，不绕道 acquire+release。
func (a *App) rememberACPNativeConnection(chatID string) error {
	chat, ok := a.store.getSession(chatID)
	if !ok || chat.Backend != chatmodel.BackendAntigravity || chat.NativeSessionID == "" || chat.NativeSessionPath == "" || chat.AgentState == nil || !chat.AgentState.Connected {
		return nil
	}
	key := antigravitySourceKey(chat.NativeSessionID, chat.NativeSessionPath)
	a.acpMu.Lock()
	defer a.acpMu.Unlock()
	if a.acpNativeOwners == nil {
		a.acpNativeOwners = map[string]*acpNativeOwner{}
	}
	if a.acpNativeByChat == nil {
		a.acpNativeByChat = map[string]string{}
	}
	if a.acpSourceConflictLocked(chat, key) {
		return errACPNativeBusy
	}
	a.acpNativeOwners[key] = &acpNativeOwner{chat: chat.ID, busy: false}
	a.acpNativeByChat[chat.ID] = key
	return nil
}
