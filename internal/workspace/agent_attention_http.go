package workspace

import (
	"database/sql"
	"net/http"
)

func (a *App) agentAttentionResponse(w http.ResponseWriter, r *http.Request, identity authIdentity) {
	var in agentAttentionRespond
	if !decodeJSONLimit(w, r, &in, remoteAgentMaxBody) {
		return
	}
	if !in.agentAttentionTarget.valid() {
		apiError(w, http.StatusBadRequest, "Invalid Agent question target")
		return
	}
	if in.Server == "" {
		in.Server = localAgentServer
	}
	var parent string
	if err := a.store.db.QueryRowContext(r.Context(), `SELECT origin_chat FROM agent_attentions WHERE user_id=? AND server=? AND task_id=? AND turn_id=? AND id=?`,
		identity.User.ID, in.Server, in.TaskID, in.TurnID, in.ID).Scan(&parent); err != nil {
		if err == sql.ErrNoRows {
			apiError(w, http.StatusNotFound, "Agent question not found")
		} else {
			apiError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	value, err := a.respondAgentAttention(r.Context(), identity, parent, nil, in)
	if err != nil {
		apiError(w, http.StatusConflict, err.Error())
		return
	}
	apiJSON(w, http.StatusOK, value)
}
