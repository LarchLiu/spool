package relay

import (
	"bytes"
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/jwt"
)

// AndroidPushConfig contains only the public Firebase options required by Android.
type AndroidPushConfig struct {
	ApplicationID string `json:"application_id"`
	APIKey        string `json:"api_key"`
	ProjectID     string `json:"project_id"`
	SenderID      string `json:"sender_id"`
}

var (
	fcmProjectPattern     = regexp.MustCompile(`^[a-z][a-z0-9-]{4,62}$`)
	androidPackagePattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*(\.[a-zA-Z][a-zA-Z0-9_]*)+$`)
	fcmSenderPattern      = regexp.MustCompile(`^[0-9]{1,20}$`)
	fcmAppSuffixPattern   = regexp.MustCompile(`^[a-fA-F0-9]{1,128}$`)
	fcmAPIKeyPattern      = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,256}$`)
)

func ValidFirebaseProject(project string) bool { return fcmProjectPattern.MatchString(project) }

func ValidAndroidPackage(name string) bool {
	return len(name) <= 255 && androidPackagePattern.MatchString(name)
}

func (c AndroidPushConfig) valid() bool {
	suffix, android := strings.CutPrefix(c.ApplicationID, "1:"+c.SenderID+":android:")
	return android && fcmAppSuffixPattern.MatchString(suffix) && fcmSenderPattern.MatchString(c.SenderID) &&
		ValidFirebaseProject(c.ProjectID) && fcmAPIKeyPattern.MatchString(c.APIKey)
}

func parseFCMClientConfigs(data []byte, project string) (map[string]AndroidPushConfig, error) {
	var file struct {
		Project struct {
			ID     string `json:"project_id"`
			Number string `json:"project_number"`
		} `json:"project_info"`
		Clients []struct {
			Info struct {
				AppID   string `json:"mobilesdk_app_id"`
				Android struct {
					Package string `json:"package_name"`
				} `json:"android_client_info"`
			} `json:"client_info"`
			Keys []struct {
				Current string `json:"current_key"`
			} `json:"api_key"`
		} `json:"client"`
	}
	if json.Unmarshal(data, &file) != nil || !ValidFirebaseProject(file.Project.ID) || !fcmSenderPattern.MatchString(file.Project.Number) {
		return nil, errors.New("invalid Firebase Android client configuration")
	}
	if file.Project.ID != project {
		return nil, errors.New("Firebase Android client project does not match service-account project")
	}
	clients := make(map[string]AndroidPushConfig)
	for _, client := range file.Clients {
		name := client.Info.Android.Package
		if name == "" {
			continue
		}
		config := AndroidPushConfig{ApplicationID: client.Info.AppID, ProjectID: project, SenderID: file.Project.Number}
		for _, key := range client.Keys {
			if key.Current != "" {
				config.APIKey = key.Current
				break
			}
		}
		if _, duplicate := clients[name]; duplicate || !ValidAndroidPackage(name) || !config.valid() {
			return nil, errors.New("invalid or duplicate Firebase Android client entry")
		}
		clients[name] = config
	}
	if len(clients) == 0 {
		return nil, errors.New("Firebase client configuration contains no Android clients")
	}
	return clients, nil
}

type fcmSender struct {
	project  string
	configs  map[string]AndroidPushConfig // immutable after construction
	client   *http.Client
	identity *jwt.Config
	lifetime context.Context

	mu         sync.Mutex
	token      *oauth2.Token
	refreshing chan struct{}
}

// NewFCMSender accepts a service-account credential file. OAuth access tokens
// are cached; private credentials never enter app builds.
func NewFCMSender(ctx context.Context, credentials []byte) (PushSender, error) {
	return newFCMSender(ctx, credentials, nil)
}

// NewFCMSenderWithClientConfig pairs the service account with the public options
// from a google-services.json file for the same Firebase project.
func NewFCMSenderWithClientConfig(ctx context.Context, credentials, clientConfig []byte) (PushSender, error) {
	if len(credentials) == 0 {
		return nil, errors.New("Firebase Android client configuration requires service-account credentials")
	}
	if len(clientConfig) == 0 {
		return nil, errors.New("empty Firebase Android client configuration")
	}
	return newFCMSender(ctx, credentials, clientConfig)
}

func newFCMSender(ctx context.Context, credentials, clientConfig []byte) (PushSender, error) {
	var config struct {
		Project string `json:"project_id"`
		Email   string `json:"client_email"`
		Key     string `json:"private_key"`
		Type    string `json:"type"`
	}
	if json.Unmarshal(credentials, &config) != nil || !ValidFirebaseProject(config.Project) {
		return nil, errors.New("invalid Firebase project")
	}
	block, _ := pem.Decode([]byte(config.Key))
	if block == nil || config.Email == "" || config.Type != "service_account" {
		return nil, errors.New("invalid Firebase credentials")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("invalid Firebase credentials")
	}
	if _, ok := key.(*rsa.PrivateKey); !ok {
		return nil, errors.New("invalid Firebase credentials")
	}
	var configs map[string]AndroidPushConfig
	if clientConfig != nil {
		configs, err = parseFCMClientConfigs(clientConfig, config.Project)
		if err != nil {
			return nil, err
		}
	}
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	identity := &jwt.Config{Email: config.Email, PrivateKey: block.Bytes, Scopes: []string{"https://www.googleapis.com/auth/firebase.messaging"}, TokenURL: "https://oauth2.googleapis.com/token"}
	return &fcmSender{project: config.Project, configs: configs, client: client, identity: identity, lifetime: ctx}, nil
}

// 每个 Relay 维护自己的刷新队列和缓存；调用者仍可单独使用发送器。
func (f *fcmSender) forServer() *fcmSender {
	f.mu.Lock()
	defer f.mu.Unlock()
	// 已取得的令牌不会原地修改，可以作为新实例的初始缓存。
	return &fcmSender{project: f.project, configs: f.configs, client: f.client, identity: f.identity, lifetime: f.lifetime, token: f.token}
}

func (f *fcmSender) pushProject() string { return f.project }

func (f *fcmSender) androidPushConfig(pkg string) (AndroidPushConfig, int) {
	if len(f.configs) == 0 {
		return AndroidPushConfig{}, http.StatusServiceUnavailable
	}
	if config, ok := f.configs[pkg]; ok {
		return config, http.StatusOK
	}
	return AndroidPushConfig{}, http.StatusNotFound
}

// jwt.TokenSource selects the HTTP client from its context, but creates the
// token request with PostForm, which does not use that context for I/O.
// Bind its transport request to the current push so retirable work can stop.
type fcmOAuthTransport struct {
	ctx  context.Context
	base http.RoundTripper
}

func (t fcmOAuthTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	// Client.Do 已设置客户端超时。保留其期限和取消信号，同时绑定操作。
	ctx, cancel := bindEgressContext(r.Context(), t.ctx)
	response, err := t.base.RoundTrip(r.WithContext(ctx))
	if err != nil {
		cancel()
		return nil, err
	}
	response.Body = &fcmOAuthBody{ReadCloser: response.Body, cancel: cancel}
	return response, nil
}

type fcmOAuthBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (body *fcmOAuthBody) Close() error {
	defer body.cancel()
	return body.ReadCloser.Close()
}

func (f *fcmSender) accessToken(ctx context.Context, client *http.Client) (*oauth2.Token, error) {
	for ctx.Err() == nil {
		f.mu.Lock()
		if token := f.token; token.Valid() {
			f.mu.Unlock()
			return token, nil
		}
		if refreshing := f.refreshing; refreshing != nil {
			f.mu.Unlock()
			select {
			case <-refreshing:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		f.refreshing = make(chan struct{})
		f.mu.Unlock()

		oauthClient := *client
		base := client.Transport
		if base == nil {
			base = http.DefaultTransport
		}
		oauthClient.Transport = fcmOAuthTransport{ctx: ctx, base: base}
		token, err := f.identity.TokenSource(context.WithValue(ctx, oauth2.HTTPClient, &oauthClient)).Token()
		f.mu.Lock()
		if err == nil && token.Valid() {
			f.token = token
		} else {
			err = errors.New("FCM authentication failed")
		}
		close(f.refreshing)
		f.refreshing = nil
		f.mu.Unlock()
		return token, err
	}
	return nil, ctx.Err()
}

func (f *fcmSender) Send(ctx context.Context, message PushMessage) error {
	return f.request(ctx, message, false, nil)
}

func (f *fcmSender) Probe(ctx context.Context, token string) error {
	return f.request(ctx, PushMessage{Token: token, Route: "spool-readiness-check", Payload: "validate-only"}, true, nil)
}

func (f *fcmSender) request(ctx context.Context, message PushMessage, validateOnly bool, server *Server) error {
	timeout := pushDeliveryTime
	if validateOnly {
		timeout = pushProbeTime
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if f.lifetime.Err() != nil {
		return f.lifetime.Err()
	}
	stop := context.AfterFunc(f.lifetime, cancel)
	defer stop()
	ctx, client, closeOAuthConnections, closeClient, err := server.fcmRequestClient(ctx, f.client)
	if err != nil {
		return err
	}
	defer closeClient()
	token, err := f.accessToken(ctx, client)
	// 同一操作随后需要单独的 FCM 隧道，先同步归还 OAuth 占用的名额。
	closeOAuthConnections()
	if err != nil {
		return err
	}
	body, _ := json.Marshal(struct {
		ValidateOnly bool           `json:"validate_only,omitempty"`
		Message      map[string]any `json:"message"`
	}{validateOnly, map[string]any{
		"token":   message.Token,
		"data":    map[string]string{"route": message.Route, "payload": message.Payload},
		"android": map[string]string{"priority": "HIGH", "ttl": "300s"},
	}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://fcm.googleapis.com/v1/projects/"+f.project+"/messages:send", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	token.SetAuthHeader(req)
	response, err := client.Do(req)
	if err != nil {
		return errors.New("FCM transport failed")
	}
	defer response.Body.Close()
	receivedAt := time.Now()
	data, _ := io.ReadAll(io.LimitReader(response.Body, 16<<10))
	if response.StatusCode == http.StatusOK {
		return nil
	}
	if response.StatusCode == http.StatusTooManyRequests {
		wait := parsePushRetryAfter(response.Header.Get("Retry-After"), receivedAt)
		if wait == 0 {
			wait = time.Minute // FCM recommends an initial one-minute quota backoff.
		}
		return &pushUpstreamThrottle{retryAfter: wait}
	}
	if response.StatusCode == http.StatusUnauthorized {
		f.mu.Lock()
		if f.token == token {
			f.token = nil
		}
		f.mu.Unlock()
	}
	var result struct {
		Error struct {
			Details []struct {
				Code string `json:"errorCode"`
			} `json:"details"`
		} `json:"error"`
	}
	json.Unmarshal(data, &result)
	for _, detail := range result.Error.Details {
		switch detail.Code {
		case "UNREGISTERED":
			return ErrPushTokenExpired
		case "SENDER_ID_MISMATCH":
			return errPushProjectMismatch
		}
	}
	return errors.New("FCM rejected delivery")
}
