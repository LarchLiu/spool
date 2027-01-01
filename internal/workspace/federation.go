package workspace

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	chatmodel "spool/internal/model"
	"spool/relay"
)

const FederationControlPath = "/api/federation/control"

const (
	federationVersion = 1
	federationWindow  = 90 * time.Second
	federationTimeout = 30 * time.Second
	// Delegation and permission discovery probe the native CLI on the target
	// (up to 20 seconds) after it has redeemed the ticket. The caller must
	// outlast that work, or it loses the task the target went on to start.
	federationAgentSlowTimeout = 30 * time.Second
	// A task query may stay open on the target for this many seconds.
	federationAgentWaitSeconds = 5
	federationMaxBody          = 8 << 10
	federationWireMaxBody      = 768 << 10
)

const (
	federationRedeem = "redeem"
	federationCheck  = "check"
	federationCancel = "revoke"
)

type federationMessage struct {
	Version   int                        `json:"version"`
	From      string                     `json:"from"`
	To        string                     `json:"to"`
	Action    string                     `json:"action"`
	Nonce     string                     `json:"nonce"`
	SentAt    int64                      `json:"sent_at"`
	Value     string                     `json:"value,omitempty"`
	Response  bool                       `json:"response,omitempty"`
	Active    bool                       `json:"active,omitempty"`
	Subject   *federationSubject         `json:"subject,omitempty"`
	Trust     *federationTrustRevocation `json:"trust,omitempty"`
	Access    *federationUserAccess      `json:"access,omitempty"`
	Agent     *federationAgentPayload    `json:"agent,omitempty"`
	Signature string                     `json:"signature"`
}

func federationSecret(s string) bool {
	if len(s) != 43 {
		return false
	}
	secret, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return err == nil && len(secret) == 32
}

func (m federationMessage) signingBytes() []byte {
	m.Signature = ""
	body, _ := json.Marshal(m)
	return append([]byte("Spool federation control v1\x00"), body...)
}

func (m federationMessage) encode(id *relay.Identity) ([]byte, error) {
	m.Signature = base64.RawURLEncoding.EncodeToString(ed25519.Sign(id.PrivateKey(), m.signingBytes()))
	return json.Marshal(m)
}

func (m federationMessage) signedBy(p FederationPeer) bool {
	key, ok := p.key()
	sig, err := base64.RawURLEncoding.DecodeString(m.Signature)
	return ok && m.From == p.ID && m.Version == federationVersion && err == nil && ed25519.Verify(key, m.signingBytes(), sig)
}

func (m federationMessage) fresh() bool {
	now := time.Now()
	stamp := time.UnixMilli(m.SentAt)
	return !stamp.Before(now.Add(-federationWindow)) && !stamp.After(now.Add(federationWindow))
}

func (a *App) federationControl(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	var m federationMessage
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, federationWireMaxBody))
	if err != nil {
		apiError(w, http.StatusForbidden, "Federation request refused")
		return
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil || dec.Decode(new(any)) != io.EOF || m.Response || m.Active || m.Subject != nil || !m.fresh() || !federationSecret(m.Nonce) || !federationSecret(m.Value) {
		apiError(w, http.StatusForbidden, "Federation request refused")
		return
	}
	if (m.Action == federationTrustRevoke) != (m.Trust != nil) || m.Trust != nil && !federationSecret(m.Trust.Grant) {
		apiError(w, http.StatusForbidden, "Federation request refused")
		return
	}
	if (m.Action == federationUserCheck || m.Action == federationUserRevoke) != (m.Access != nil) || m.Access != nil && (!chatmodel.ValidID(m.Access.Subject) || !federationSecret(m.Access.Grant)) {
		apiError(w, http.StatusForbidden, "Federation request refused")
		return
	}
	if (m.Action == federationAgentAction) != (m.Agent != nil) || m.Action != federationAgentAction && len(body) > federationMaxBody {
		apiError(w, http.StatusForbidden, "Federation request refused")
		return
	}
	peer, err := federationPeer(a.store.db, m.From)
	if err != nil && m.Action == federationTrustRevoke {
		peer, err = a.store.pendingFederationTrustPeer(m.From)
	}
	if err != nil || !m.signedBy(peer) {
		apiError(w, http.StatusForbidden, "Federation request refused")
		return
	}
	local, err := a.store.federationKey()
	if err != nil || m.To != local.ID() {
		apiError(w, http.StatusForbidden, "Federation request refused")
		return
	}
	if key, ok := relay.FederationPeerKey(r, local.ID()); ok && relay.ServerID(key) != m.From {
		apiError(w, http.StatusForbidden, "Federation request refused")
		return
	}
	answer := federationMessage{Version: federationVersion, From: local.ID(), To: peer.ID, Action: m.Action, Nonce: m.Nonce, SentAt: time.Now().UnixMilli(), Response: true}
	switch m.Action {
	case federationAgentAction:
		answer.Agent = a.receiveFederationAgent(r.Context(), peer, m.Value, m.Nonce, *m.Agent)
		answer.Active = true
	case federationUserCheck:
		allowed, err := a.store.federationUserAllowed(peer, *m.Access)
		if err != nil {
			apiError(w, http.StatusServiceUnavailable, "Federation source unavailable")
			return
		}
		answer.Active = allowed
	case federationUserRevoke:
		if err := a.store.revokeFederationUser(peer, *m.Access, m.Value); err != nil {
			apiError(w, http.StatusServiceUnavailable, "Federation source unavailable")
			return
		}
		answer.Active = true
	case federationTrustRevoke:
		if err := a.store.receiveFederationTrustRevocation(peer, *m.Trust); err != nil {
			apiError(w, http.StatusServiceUnavailable, "Federation source unavailable")
			return
		}
		answer.Active = true
	case federationRedeem, federationCheck:
		person, err := a.store.federationVerify(peer, m.Value, m.Action == federationRedeem)
		if err == nil {
			answer.Active = true
			answer.Subject = &person
		} else if !errors.Is(err, errFederationDenied) {
			apiError(w, http.StatusServiceUnavailable, "Federation source unavailable")
			return
		}
	case federationCancel:
		if err := a.store.federationRevoke(peer, m.Value); err != nil {
			if !errors.Is(err, errFederationDenied) {
				apiError(w, http.StatusServiceUnavailable, "Federation source unavailable")
				return
			}
		} else {
			answer.Active = true
		}
	default:
		apiError(w, http.StatusForbidden, "Federation request refused")
		return
	}
	encoded, err := answer.encode(local)
	if err != nil {
		apiError(w, http.StatusServiceUnavailable, "Federation source unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(encoded)
}

// timeout bounds one control exchange by the work its receiver does in line.
func (m federationMessage) timeout() time.Duration {
	if m.Agent == nil {
		return federationTimeout
	}
	if m.Agent.Operation == "delegate" || m.Agent.Operation == federationAgentCollaborativeDelegate || m.Agent.Operation == federationAgentWorkspaceDelegate || isDynamicFederationDelegation(m.Agent.Operation) || m.Agent.Operation == "workspaces" || m.Agent.Operation == "permissions" {
		return federationAgentSlowTimeout
	}
	return federationTimeout + time.Duration(min(max(m.Agent.Wait, 0), federationAgentWaitSeconds))*time.Second
}

func (a *App) federationCall(ctx context.Context, peer FederationPeer, action, value string) (federationMessage, error) {
	return a.federationSend(ctx, peer, federationMessage{Action: action, Value: value})
}

func (a *App) federationSend(ctx context.Context, peer FederationPeer, m federationMessage) (federationMessage, error) {
	return a.federationSendAuthorized(ctx, peer, m, nil)
}

func (a *App) federationSendAuthorized(ctx context.Context, peer FederationPeer, m federationMessage, authorize func() error) (federationMessage, error) {
	return a.federationSendTracked(ctx, peer, m, authorize, nil)
}

// uncertain is set once transport may have delivered the message and cleared
// only by a verified reply. A local/pre-dispatch error is not an unknown result.
func (a *App) federationSendTracked(ctx context.Context, peer FederationPeer, m federationMessage, authorize func() error, uncertain *bool) (federationMessage, error) {
	var answer federationMessage
	if source, ok := ctx.Value(workMandateSourceKey{}).(workMandateSource); ok && m.Action == federationAgentAction && m.Agent != nil && m.Agent.Operation != federationWorkMandateCapability {
		identity := authIdentity{User: User{ID: source.authority.UserID}}
		if err := a.probeRemoteWorkMandateSource(ctx, identity, peer, authorize); err != nil {
			return answer, err
		}
		if err := a.authorizeRemoteAgentSource(ctx, identity, source.authority.OriginChat); err != nil {
			return answer, err
		}
		request := *m.Agent
		request.OriginChat, request.OriginTurn, request.WorkMandateSource = source.authority.OriginChat, source.turn, &source.authority
		if request.Operation == "task" || request.Operation == "cancel" {
			condition := ""
			args := []any{source.authority.UserID, source.authority.OriginChat, peer.ID, request.TaskID}
			if request.Operation == "cancel" {
				condition = " AND origin_turn=?"
				args = append(args, source.turn)
			}
			if err := a.store.db.QueryRowContext(ctx, `SELECT turn_id FROM agent_delegation_executions WHERE user_id=? AND origin_chat=? AND peer_id=? AND task_id=?`+condition+` ORDER BY rowid DESC LIMIT 1`, args...).Scan(&request.ExpectedTurnID); err != nil {
				proof, ok := ctx.Value(workMandatePreReceiptTaskKey{}).(workMandatePreReceiptTask)
				if !errors.Is(err, sql.ErrNoRows) || request.Operation != "task" || !ok || proof.peer != peer.ID || proof.task != request.TaskID || !chatmodel.ValidID(proof.turn) {
					return answer, errFederationDenied
				}
				// Only the host's already-validated share may probe its exact target
				// before the delegation receipt. This never permits cancellation.
				request.ExpectedTurnID = proof.turn
			}
		}
		m.Agent = &request
	}
	local, err := a.store.federationKey()
	if err != nil {
		return answer, err
	}
	m.Version, m.From, m.To, m.Nonce, m.SentAt = federationVersion, local.ID(), peer.ID, randomToken(), time.Now().UnixMilli()
	body, err := m.encode(local)
	if err != nil {
		return answer, err
	}
	if a.federationDial == nil {
		return answer, errors.New("federation transport unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, m.timeout())
	defer cancel()
	if authorize != nil {
		if err := authorize(); err != nil {
			return answer, err
		}
	}
	if err := ctx.Err(); err != nil {
		return answer, err
	}
	if uncertain != nil {
		*uncertain = true
	}
	data, err := a.federationDial(ctx, peer, body)
	if err != nil {
		return answer, err
	}
	if len(data) > federationWireMaxBody || m.Action != federationAgentAction && len(data) > federationMaxBody || json.Unmarshal(data, &answer) != nil || !answer.Response || !answer.fresh() || answer.To != local.ID() || answer.Nonce != m.Nonce || answer.Action != m.Action || answer.Value != "" || answer.Trust != nil || answer.Access != nil || (m.Action == federationAgentAction) != (answer.Agent != nil) || answer.Agent != nil && answer.Agent.Operation != m.Agent.Operation || !answer.signedBy(peer) {
		return federationMessage{}, errors.New("invalid federation control response")
	}
	if uncertain != nil {
		*uncertain = false
	}
	if !answer.Active {
		return federationMessage{}, errFederationDenied
	}
	return answer, nil
}

type federationTarget struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	ClientURL  string `json:"client_url,omitempty"`
	ClientMode string `json:"client_mode,omitempty"`
}

func (s *Store) federationTargets(id authIdentity) ([]federationTarget, error) {
	targets := []federationTarget{}
	if id.User.SourceServerID != "" {
		return targets, nil
	}
	peers, err := s.FederationPeers()
	if err != nil {
		return nil, err
	}
	for _, peer := range peers {
		if peer.allows(id.User.ID) {
			target := federationTarget{ID: peer.ID, Name: peer.Name, ClientURL: peer.ClientURL, ClientMode: peer.ClientMode}
			if peer.ClientMode == FederationClientModeRelay || peer.Transport == "relay" {
				if _, err := federationRelayClientRoute(peer); err == nil {
					target.ClientURL, target.ClientMode = relay.Origin(peer.ID)+"/", FederationClientModeRelay
				}
			}
			targets = append(targets, target)
		}
	}
	return targets, nil
}

func (a *App) federationTargets(w http.ResponseWriter, id authIdentity) {
	targets, err := a.store.federationTargets(id)
	if err != nil {
		apiError(w, http.StatusInternalServerError, "Could not load federation targets")
		return
	}
	apiJSON(w, http.StatusOK, targets)
}

func (a *App) federationIssue(w http.ResponseWriter, r *http.Request, id authIdentity) {
	var input struct {
		Target string `json:"target"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	local, err := a.store.federationKey()
	if err != nil {
		apiError(w, http.StatusServiceUnavailable, "Federation source unavailable")
		return
	}
	secret, err := a.store.federationIssue(id, input.Target)
	if errors.Is(err, errFederationDenied) {
		apiError(w, http.StatusForbidden, "Federated login was not permitted")
		return
	}
	if err != nil {
		apiError(w, http.StatusServiceUnavailable, "Federation source unavailable")
		return
	}
	apiJSON(w, http.StatusOK, map[string]string{"ticket": "spool1." + local.ID() + "." + secret})
}

func (a *App) federationExchange(w http.ResponseWriter, r *http.Request) {
	if !a.sameOrigin(r) {
		apiError(w, http.StatusForbidden, "Federated login was not permitted")
		return
	}
	if !a.federationLimiter.allow(a.loginClientIP(r)) {
		apiError(w, http.StatusTooManyRequests, "登录尝试过多，请稍后重试")
		return
	}
	var input struct {
		Ticket string `json:"ticket"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	parts := strings.Split(input.Ticket, ".")
	if len(parts) != 3 || parts[0] != "spool1" || len(parts[1]) != 52 || !federationSecret(parts[2]) {
		apiError(w, http.StatusUnauthorized, "Federated login was not permitted")
		return
	}
	peer, err := federationPeer(a.store.db, parts[1])
	if err != nil || !peer.Accept {
		apiError(w, http.StatusUnauthorized, "Federated login was not permitted")
		return
	}
	if a.federationRejected.rejected(tokenHash(input.Ticket)) {
		apiError(w, http.StatusUnauthorized, "Federated login was not permitted")
		return
	}
	checked := time.Now()
	answer, err := a.federationCall(r.Context(), peer, federationRedeem, parts[2])
	if errors.Is(err, errFederationDenied) {
		a.federationRejected.reject(tokenHash(input.Ticket))
		apiError(w, http.StatusUnauthorized, "Federated login was not permitted")
		return
	}
	if err != nil || answer.Subject == nil {
		apiError(w, http.StatusServiceUnavailable, "Federation source unavailable")
		return
	}
	var clientKey []ed25519.PublicKey
	local, keyErr := a.store.federationKey()
	if keyErr != nil {
		apiError(w, http.StatusServiceUnavailable, "Federation source unavailable")
		return
	}
	if key, ok := relay.FederationClientKey(r, local.ID()); ok {
		clientKey = append(clientKey, key)
	}
	token, expires, err := a.store.federationLogin(peer, *answer.Subject, checked, clientKey...)
	if errors.Is(err, errFederationDenied) {
		apiError(w, http.StatusUnauthorized, "Federated login was not permitted")
		return
	}
	if err != nil {
		apiError(w, http.StatusServiceUnavailable, "Federation source unavailable")
		return
	}
	id, err := a.store.authenticate(token)
	if err != nil {
		apiError(w, http.StatusUnauthorized, "Federated login was not permitted")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: requestAuthCookie(r), Value: token, Path: requestWebPath(r), HttpOnly: true, Secure: a.secureCookie(r), SameSite: http.SameSiteStrictMode, Expires: expires, MaxAge: max(1, int(time.Until(expires)/time.Second))})
	a.signedInResponse(w, id)
}
