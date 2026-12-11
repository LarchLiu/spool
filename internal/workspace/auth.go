package workspace

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	chatmodel "spool/internal/model"
)

const authCookie = "spool_session"

type authIdentity struct {
	User                  User
	CSRF                  string
	TokenHash             string
	adbEpoch              uint64
	privateDesktopIngress bool
}

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
func tokenHash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// 普通请求和本机任务初始化事务共用同一套会话有效性条件。
const authSessionFederationJoins = ` LEFT JOIN federation_users fu ON fu.user_id=u.id LEFT JOIN federation_peers fp ON fp.id=fu.peer_id LEFT JOIN federation_sessions fs ON fs.session_hash=a.token_hash `
const validAuthSessionSQL = `a.token_hash=? AND a.expires_at>? AND u.disabled=0 AND (fu.peer_id IS NULL OR (fs.checked_at>?
	AND EXISTS(SELECT 1 FROM federation_trust_grants g JOIN federation_peers p ON p.id=g.peer_id
		WHERE g.peer_id=fu.peer_id AND g.incoming=1 AND json_extract(p.config,'$.accept')=1)))`

func (s *Store) authenticate(token string) (authIdentity, error) {
	return s.authenticateHash(tokenHash(token))
}

func (s *Store) authenticateHash(hash string) (authIdentity, error) {
	var v authIdentity
	v.TokenHash = hash
	now := time.Now()
	err := s.db.QueryRow(`SELECT u.id,u.username,u.nickname,u.disabled,u.created_at,a.csrf,COALESCE(av.style,?),COALESCE(av.seed,''),COALESCE(rd.enabled,0),COALESCE(ab.enabled,0),COALESCE(ae.epoch,0),COALESCE(fu.peer_id,''),COALESCE(json_extract(fp.config,'$.name'),''),COALESCE(fu.subject,''),COALESCE(admin.enabled,0)
		FROM auth_sessions a JOIN users u ON u.id=a.user_id LEFT JOIN user_avatars av ON av.user_id=u.id LEFT JOIN user_remote_desktop rd ON rd.user_id=u.id LEFT JOIN user_adb_bridge ab ON ab.user_id=u.id LEFT JOIN user_adb_bridge_epochs ae ON ae.user_id=u.id`+
		authSessionFederationJoins+` LEFT JOIN user_administrators admin ON admin.user_id=u.id WHERE `+validAuthSessionSQL, DefaultAvatar().Style, v.TokenHash, now.UnixMilli(), now.Add(-federationOffline).UnixMilli()).Scan(&v.User.ID, &v.User.Username, &v.User.Nickname, &v.User.Disabled, &v.User.CreatedAt, &v.CSRF, &v.User.Avatar.Style, &v.User.Avatar.Seed, &v.User.RemoteDesktop, &v.User.ADBBridge, &v.adbEpoch, &v.User.SourceServerID, &v.User.SourceServerName, &v.User.SourceUserID, &v.User.Admin)
	return v, err
}
func (s *Store) login(username, password string) (string, authIdentity, error) {
	var id string
	var hash string
	var disabled bool
	err := s.db.QueryRow(`SELECT id,password_hash,disabled FROM users WHERE username=? AND NOT EXISTS(SELECT 1 FROM federation_users WHERE user_id=users.id)`, strings.TrimSpace(username)).Scan(&id, &hash, &disabled)
	if err != nil {
		hash = "$2a$12$R9h/cIPz0gi.URNNX3kh2OPST9/PgBkqquzi.Ss7KIUgO2t0jWMUW"
	}
	compare := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
	if err != nil || compare != nil || disabled {
		return "", authIdentity{}, fmt.Errorf("用户名或密码不正确")
	}
	token := randomToken()
	csrf := randomToken()
	tx, err := s.db.Begin()
	if err != nil {
		return "", authIdentity{}, err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`DELETE FROM auth_sessions WHERE expires_at<=?`, time.Now().UnixMilli()); err != nil {
		return "", authIdentity{}, err
	}
	if _, err = tx.Exec(`INSERT INTO auth_sessions VALUES(?,?,?,?)`, tokenHash(token), id, csrf, time.Now().Add(loginSessionTTL).UnixMilli()); err != nil {
		return "", authIdentity{}, err
	}
	if err = tx.Commit(); err != nil {
		return "", authIdentity{}, err
	}
	identity, err := s.authenticate(token)
	return token, identity, err
}

func (s *Store) logout(tokenHash string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Explicit sign-out revokes the device opt-in; natural expiry only pauses it.
	if _, err := tx.Exec(`DELETE FROM web_push_subscriptions WHERE token_hash=?`, tokenHash); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM auth_sessions WHERE token_hash=?`, tokenHash); err != nil {
		return err
	}
	return s.notify(tx.Commit(), changeAuth)
}

func (a *App) identity(r *http.Request) (authIdentity, error) {
	c, err := r.Cookie(requestAuthCookie(r))
	if err != nil || len(c.Value) > 128 {
		return authIdentity{}, fmt.Errorf("请先登录")
	}
	id, err := a.store.authenticate(c.Value)
	if err == nil {
		private, _ := r.Context().Value(privateDesktopIngressKey{}).(bool)
		_, relay := r.Context().Value(webRequestKey{}).(webRequest)
		id.privateDesktopIngress = private && !relay && directLoopbackRequest(r)
	}
	return id, err
}
func (a *App) secureCookie(r *http.Request) bool {
	return !directLoopbackRequest(r) || r.Header.Get("Origin") != "http://"+r.Host
}
func (a *App) sameOrigin(r *http.Request) bool {
	if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return false
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if web, ok := r.Context().Value(webRequestKey{}).(webRequest); ok {
		return origin == web.origin
	}
	if r.TLS == nil && !directLoopbackRequest(r) {
		return a.publicURL() != "" && origin == a.publicURL()
	}
	if origin == scheme+"://"+r.Host {
		return true
	}
	return a.publicURL() != "" && origin == a.publicURL()
}
func (a *App) authorizeMutation(w http.ResponseWriter, r *http.Request, id authIdentity) bool {
	provided := r.Header.Get("X-CSRF-Token")
	if !a.sameOrigin(r) || len(provided) != len(id.CSRF) || subtle.ConstantTimeCompare([]byte(provided), []byte(id.CSRF)) != 1 {
		apiError(w, 403, "请求来源或 CSRF 校验失败")
		return false
	}
	return true
}
func decodeJSON(w http.ResponseWriter, r *http.Request, out any) bool {
	return decodeJSONLimit(w, r, out, chatmodel.MaxMessageBytes+16384)
}

func decodeJSONLimit(w http.ResponseWriter, r *http.Request, out any, limit int64) bool {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		apiError(w, 415, "Content-Type must be application/json")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			apiError(w, http.StatusRequestEntityTooLarge, "Request is too large")
			return false
		}
		apiError(w, 400, "无效的 JSON 请求")
		return false
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		apiError(w, 400, "只允许一个 JSON 对象")
		return false
	}
	return true
}

type loginAttempt struct {
	Count int
	Until time.Time
}
type loginLimiter struct {
	mu      sync.Mutex
	buckets map[string]loginAttempt
}

func (l *loginLimiter) allow(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buckets == nil {
		l.buckets = map[string]loginAttempt{}
	}
	now := time.Now()
	for k, v := range l.buckets {
		if !now.Before(v.Until) {
			delete(l.buckets, k)
		}
	}
	v := l.buckets[host]
	if v.Count == 0 {
		v.Until = now.Add(10 * time.Minute)
	}
	if v.Count >= 20 || len(l.buckets) > 4096 {
		return false
	}
	v.Count++
	l.buckets[host] = v
	return true
}
