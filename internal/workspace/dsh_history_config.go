package workspace

import (
	"context"
	"errors"
	"net/http"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

const dshConfigReadTimeout = 5 * time.Second

var (
	errDSHConfigAccessDenied  = errors.New("Conversation access denied")
	errDSHConfigSourceChanged = errors.New("DeepSeek Harness conversation changed")
)

type dshHistoryConfigReader interface {
	DSHHistoryConfig(context.Context, agent.AgentRequest) ([]chatmodel.AgentConfigOption, error)
}

// 配置补读不依赖正文，并在原生 I/O 前后核验登录、权限、绑定和目录。
func (a *App) dshHistoryConfigRequest(chat chatmodel.Session, identity authIdentity, control bool) (agent.AgentRequest, error) {
	directory, err := a.store.sessionDirectory(chat)
	if err != nil {
		return agent.AgentRequest{}, errDSHConfigSourceChanged
	}
	source := a.store.dshSourceEnvironment()
	q := agent.AgentRequest{ChatID: chat.ID, Backend: chat.Backend, NativeSessionID: chat.NativeSessionID, WorkingDirectory: directory}
	q.BeforeTranscript = func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		current, err := a.store.authenticateHash(identity.TokenHash)
		if err != nil || current.User.ID != identity.User.ID || !a.store.CanAccessProject(current.User.ID, chat.ProjectID) {
			return errDSHConfigAccessDenied
		}
		if chat.ID != "" {
			if !a.store.CanAccessChat(current.User.ID, chat.ID) || control && !a.store.CanControlChat(current.User.ID, chat.ID) {
				return errDSHConfigAccessDenied
			}
		} else if !a.store.CanCreateChat(current.User.ID, chat.ProjectID) {
			return errDSHConfigAccessDenied
		}
		latest := chat
		if chat.ID != "" {
			var exists bool
			latest, exists = a.store.getSession(chat.ID)
			if !exists || latest.ProjectID != chat.ProjectID || latest.Backend != chat.Backend || latest.NativeSessionID != chat.NativeSessionID || latest.ProjectPlugin != chat.ProjectPlugin || latest.AutomationChat != chat.AutomationChat || latest.LocalSession != chat.LocalSession {
				return errDSHConfigSourceChanged
			}
		}
		if !a.enabled(chat.Backend) || a.store.dshSourceEnvironment() != source || a.store.checkDSHBinding(latest) != nil {
			return errDSHConfigSourceChanged
		}
		latestDirectory, err := a.store.sessionDirectory(latest)
		if err != nil || !sameCleanPath(directory, latestDirectory) {
			return errDSHConfigSourceChanged
		}
		return nil
	}
	return q, q.BeforeTranscript(context.Background())
}

func (a *App) dshReadHistoryConfig(ctx context.Context, q agent.AgentRequest) ([]chatmodel.AgentConfigOption, error) {
	if q.NativeSessionID == "" {
		return nil, nil
	}
	reader, ok := a.store.dshRunner().(dshHistoryConfigReader)
	if !ok {
		return nil, nil
	}
	return reader.DSHHistoryConfig(ctx, q)
}

func dshConfigReadError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errDSHConfigAccessDenied):
		apiError(w, http.StatusForbidden, errDSHConfigAccessDenied.Error())
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		apiError(w, http.StatusGatewayTimeout, "DeepSeek Harness configuration request did not complete")
	default:
		apiError(w, http.StatusConflict, errDSHConfigSourceChanged.Error())
	}
}
