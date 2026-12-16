package workspace

import (
	"errors"
	"fmt"

	chatmodel "spool/internal/model"
)

// 两个入口仍以各自 ChatID 使用 runner。此租约把既有连接所有权延伸到
// 同一原生来源，不锁定外部 CLI，也不停止另一聊天的连接。
var (
	errNativeSessionBusy     = errors.New("native session is busy in another connection")
	errAntigravityNativeBusy = fmt.Errorf("Antigravity %w", errNativeSessionBusy)
	errDSHNativeBusy         = fmt.Errorf("DeepSeek Harness %w", errNativeSessionBusy)
)

type nativeSessionOwner struct {
	chat string
	busy bool
}

func (a *App) antigravitySourceConflictLocked(chat chatmodel.Session, key string) bool {
	if owner := a.nativeSessionOwners[key]; owner != nil {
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
	// 仅检查尚未登记到 nativeSessionByChat 的活跃连接（Prepare 返回后才创建文件的窗口）。
	for id := range a.acpHooked {
		if id == chat.ID {
			continue
		}
		if _, tracked := a.nativeSessionByChat[id]; tracked {
			continue
		}
		current, exists := a.store.getSession(id)
		if exists && current.Backend == chat.Backend && current.NativeSessionPath != "" && current.AgentState != nil && current.AgentState.Connected && antigravitySourceKey(current.NativeSessionID, current.NativeSessionPath) == key {
			return true
		}
	}
	return false
}

func (a *App) acquireNativeSessionLease(chat chatmodel.Session) (func(), error) {
	if chat.Backend == chatmodel.BackendDSH && chat.NativeSessionID != "" {
		key := "dsh:" + a.store.dshSourceEnvironment() + "\x00" + chat.NativeSessionID
		a.agentMu.Lock()
		defer a.agentMu.Unlock()
		if a.nativeSessionOwners == nil {
			a.nativeSessionOwners = map[string]*nativeSessionOwner{}
		}
		if owner := a.nativeSessionOwners[key]; owner != nil && owner.busy {
			return nil, errDSHNativeBusy
		}
		owner := &nativeSessionOwner{chat: chat.ID, busy: true}
		a.nativeSessionOwners[key] = owner
		return func() {
			a.agentMu.Lock()
			defer a.agentMu.Unlock()
			if a.nativeSessionOwners[key] == owner {
				delete(a.nativeSessionOwners, key)
			}
		}, nil
	}
	if chat.Backend != chatmodel.BackendAntigravity || chat.NativeSessionID == "" || chat.NativeSessionPath == "" {
		return func() {}, nil
	}
	key := antigravitySourceKey(chat.NativeSessionID, chat.NativeSessionPath)
	a.agentMu.Lock()
	defer a.agentMu.Unlock()
	if a.nativeSessionOwners == nil {
		a.nativeSessionOwners = map[string]*nativeSessionOwner{}
	}
	if a.nativeSessionByChat == nil {
		a.nativeSessionByChat = map[string]string{}
	}
	if a.antigravitySourceConflictLocked(chat, key) {
		return nil, errAntigravityNativeBusy
	}
	owner := &nativeSessionOwner{chat: chat.ID, busy: true}
	a.nativeSessionOwners[key] = owner
	a.nativeSessionByChat[chat.ID] = key
	return func() {
		a.agentMu.Lock()
		defer a.agentMu.Unlock()
		if a.nativeSessionOwners[key] != owner {
			return
		}
		owner.busy = false
		current, exists := a.store.getSession(owner.chat)
		if !exists || current.AgentState == nil || !current.AgentState.Connected {
			delete(a.nativeSessionOwners, key)
			if a.nativeSessionByChat[owner.chat] == key {
				delete(a.nativeSessionByChat, owner.chat)
			}
		}
	}, nil
}

// 新准备的会话可能要等 provider 创建文件后才能定位路径；来源出现时
// 显式保留其已建立连接的所有权，不绕道 acquire+release。
func (a *App) rememberAntigravityNativeConnection(chatID string) error {
	chat, ok := a.store.getSession(chatID)
	if !ok || chat.Backend != chatmodel.BackendAntigravity || chat.NativeSessionID == "" || chat.NativeSessionPath == "" || chat.AgentState == nil || !chat.AgentState.Connected {
		return nil
	}
	key := antigravitySourceKey(chat.NativeSessionID, chat.NativeSessionPath)
	a.agentMu.Lock()
	defer a.agentMu.Unlock()
	if a.nativeSessionOwners == nil {
		a.nativeSessionOwners = map[string]*nativeSessionOwner{}
	}
	if a.nativeSessionByChat == nil {
		a.nativeSessionByChat = map[string]string{}
	}
	if a.antigravitySourceConflictLocked(chat, key) {
		return errAntigravityNativeBusy
	}
	a.nativeSessionOwners[key] = &nativeSessionOwner{chat: chat.ID, busy: false}
	a.nativeSessionByChat[chat.ID] = key
	return nil
}
