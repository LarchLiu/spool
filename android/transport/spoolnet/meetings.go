package spoolnet

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// 与服务端会议分片的 HTTP 请求体上限一致，给 WAV 元数据留出空间。
	maxMeetingWAV = 2 << 20
	// Allow for the server's 75-second WAV read budget plus connection and response time.
	meetingUploadTimeout = 90 * time.Second
)

// MeetingSession uses the selected transport without sharing its mutable login
// jar. Even a login switch between a queue check and a send cannot redirect the
// audio to the new account. Closing it cancels outstanding operations.
type MeetingSession struct {
	client                  *Client
	http                    *http.Client
	ctx                     context.Context
	close                   context.CancelFunc
	account, csrf, language string
}

type meetingCookieJar struct{ cookies []*http.Cookie }

func (j meetingCookieJar) Cookies(*url.URL) []*http.Cookie     { return j.cookies }
func (j meetingCookieJar) SetCookies(*url.URL, []*http.Cookie) {}

func (c *Client) OpenMeetingSession(account, csrf, language string) (*MeetingSession, error) {
	if account == "" || csrf == "" || c.ctx.Err() != nil || c.http.Jar == nil {
		return nil, errors.New("meeting session is unavailable")
	}
	var cookies []*http.Cookie
	for _, cookie := range c.http.Jar.Cookies(c.origin) {
		if cookie.Name == "spool_session" && cookie.Value != "" {
			copy := *cookie
			cookies = append(cookies, &copy)
		}
	}
	if len(cookies) != 1 {
		return nil, errors.New("meeting session is unavailable")
	}
	ctx, cancel := context.WithCancel(c.ctx)
	httpClient := *c.http
	httpClient.Jar = meetingCookieJar{cookies}
	return &MeetingSession{client: c, http: &httpClient, ctx: ctx, close: cancel, account: account, csrf: csrf, language: language}, nil
}

func (s *MeetingSession) Close() { s.close() }

// Profile and Projects preserve HTTP status and use the same frozen login as
// the meeting request, even if the client's shared login changes.
func (s *MeetingSession) Profile() (string, error) { return s.probe("/api/me") }

func (s *MeetingSession) Projects() (string, error) { return s.probe("/api/projects") }

func (s *MeetingSession) probe(path string) (string, error) {
	ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
	defer cancel()
	resp, err := s.client.requestWithHTTP(ctx, s.http, http.MethodGet, path, nil, "", "", s.language)
	if err != nil {
		return "", err
	}
	return s.client.encodeResponse(resp)
}

func meetingRoute(project, id string) (string, error) {
	if !chatIDPattern.MatchString(project) || id != "" && !chatIDPattern.MatchString(id) {
		return "", errors.New("invalid meeting route")
	}
	path := "/api/project-plugins/" + project + "/meetings"
	if id != "" {
		path += "/" + id
	}
	return path, nil
}

func validMeetingRevision(n *int64) bool { return n != nil && *n >= 0 && *n < 1<<53 }

// The native action carries a local JSON envelope, never a GET request body.
func meetingConfigQuery(body string, query url.Values) error {
	var selection struct {
		Workflow string         `json:"workflow"`
		Options  map[string]any `json:"config_options"`
	}
	invalid := errors.New("invalid meeting configuration query")
	if len(body) > 64<<10 || strings.TrimSpace(body) == "null" {
		return invalid
	}
	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&selection) != nil || decoder.Decode(new(any)) != io.EOF {
		return invalid
	}
	if selection.Workflow != "" && selection.Workflow != "notes" && selection.Workflow != "dialogue" {
		return invalid
	}
	if selection.Workflow == "dialogue" {
		query.Set("workflow", selection.Workflow)
	}
	if len(selection.Options) > 128 {
		return invalid
	}
	for id, value := range selection.Options {
		if id == "" {
			return invalid
		}
		switch value.(type) {
		case string, bool:
		default:
			return invalid
		}
	}
	if len(selection.Options) > 0 {
		encoded, err := json.Marshal(selection.Options)
		if err != nil {
			return invalid
		}
		query.Set("config_options", string(encoded))
	}
	return nil
}

// Request accepts only the collection/detail routes and their known JSON actions.
func (s *MeetingSession) Request(project, id, action, body string) (string, error) {
	path, err := meetingRoute(project, id)
	if err != nil {
		return "", err
	}
	method, contentType := http.MethodGet, ""
	query := url.Values{"account": {s.account}}
	switch {
	case action == "read" && body == "":
	case action == "read" && id != "":
		var cursor struct {
			Chunks   *int64 `json:"chunk_since"`
			Segments *int64 `json:"segment_since"`
			Metadata bool   `json:"metadata"`
		}
		if json.Unmarshal([]byte(body), &cursor) != nil || !cursor.Metadata && cursor.Chunks == nil && cursor.Segments == nil {
			return "", errors.New("invalid meeting detail cursor")
		}
		if cursor.Metadata {
			query.Set("metadata", "1")
		}
		for key, revision := range map[string]*int64{"chunk_since": cursor.Chunks, "segment_since": cursor.Segments} {
			if revision != nil {
				if !validMeetingRevision(revision) {
					return "", errors.New("invalid meeting detail cursor")
				}
				query.Set(key, strconv.FormatInt(*revision, 10))
			}
		}
		body = ""
	case (action == "chunks" || action == "segments") && id != "":
		var page struct {
			After   string `json:"after"`
			Since   *int64 `json:"since"`
			Through *int64 `json:"through"`
		}
		if err := json.Unmarshal([]byte(body), &page); err != nil {
			return "", errors.New("invalid meeting page cursor")
		}
		if page.After == "" {
			if !validMeetingRevision(page.Since) || !validMeetingRevision(page.Through) || *page.Since > *page.Through {
				return "", errors.New("invalid meeting page revision")
			}
			query.Set("since", strconv.FormatInt(*page.Since, 10))
			query.Set("through", strconv.FormatInt(*page.Through, 10))
		} else {
			if page.Since != nil || page.Through != nil {
				return "", errors.New("invalid meeting page cursor")
			}
			if action == "chunks" {
				seq, err := strconv.ParseInt(page.After, 10, 64)
				if err != nil || seq <= 0 {
					return "", errors.New("invalid meeting chunk cursor")
				}
			}
			query.Set("after", page.After)
		}
		path += "/" + action
		body = ""
	case action == "dialogue" && id != "":
		path += "/dialogue"
		if body != "" {
			var page struct {
				After *int64 `json:"after"`
			}
			if json.Unmarshal([]byte(body), &page) != nil || !validMeetingRevision(page.After) {
				return "", errors.New("invalid meeting dialogue cursor")
			}
			query.Set("after", strconv.FormatInt(*page.After, 10))
			body = ""
		}
	case action == "generate-dialogue" && id != "" && body != "":
		method, path = http.MethodPost, path+"/dialogue"
	case action == "edit-dialogue-speakers" && id != "" && body != "":
		method, path = http.MethodPatch, path+"/dialogue"
	case action == "dialogue-review" && id != "" && body == "":
		path += "/dialogue-review"
	case action == "review" && id != "" && body == "":
		path += "/notes"
	case action == "notes-agents" && id != "":
		path += "/notes/agents"
		if body != "" {
			if err := meetingConfigQuery(body, query); err != nil {
				return "", err
			}
		}
		body = ""
	case action == "create" && id == "":
		method = http.MethodPost
	case action == "edit" && id != "":
		method = http.MethodPatch
	case (action == "finish" || action == "notes") && id != "":
		method, path = http.MethodPost, path+"/"+action
	case action == "draft" && id != "":
		method, path = http.MethodPost, path+"/notes/drafts"
	default:
		return "", errors.New("invalid meeting action")
	}
	if method != http.MethodGet {
		contentType = "application/json"
	}
	ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
	defer cancel()
	path += "?" + query.Encode()
	resp, err := s.client.requestWithHTTP(ctx, s.http, method, path, strings.NewReader(body), contentType, s.csrf, s.language)
	if err != nil {
		return "", err
	}
	return s.client.encodeResponse(resp)
}

func (s *MeetingSession) Upload(project, id string, seq, offset int64, source DesktopFileSource) (string, error) {
	path, err := meetingRoute(project, id)
	if err != nil || id == "" || seq <= 0 || offset < 0 || source == nil {
		return "", errors.New("invalid meeting chunk")
	}
	path += "/chunks?" + url.Values{"account": {s.account}, "seq": {strconv.FormatInt(seq, 10)}, "offset_ms": {strconv.FormatInt(offset, 10)}}.Encode()
	ctx, cancel := context.WithTimeout(s.ctx, meetingUploadTimeout)
	defer cancel()
	body := io.LimitReader(desktopFileReader{ctx, source}, maxMeetingWAV+1)
	resp, err := s.client.requestWithHTTP(ctx, s.http, http.MethodPost, path, body, "audio/wav", s.csrf, s.language)
	if err != nil {
		return "", err
	}
	return s.client.encodeResponse(resp)
}

func (s *MeetingSession) Download(project, id string, seq int64, sink DesktopFileSink) (string, error) {
	path, err := meetingRoute(project, id)
	if err != nil || id == "" || seq <= 0 || sink == nil {
		return "", errors.New("invalid meeting audio")
	}
	ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
	defer cancel()
	path += "/audio/" + strconv.FormatInt(seq, 10) + "?" + url.Values{"account": {s.account}}.Encode()
	resp, err := s.client.requestWithHTTP(ctx, s.http, http.MethodGet, path, nil, "", "", s.language)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return s.client.encodeResponse(resp)
	}
	defer resp.Body.Close()
	s.client.receivedResponse()
	body := &io.LimitedReader{R: resp.Body, N: maxMeetingWAV + 1}
	if err := streamFileDownload(ctx, body, sink); err != nil {
		return "", err
	}
	if body.N == 0 {
		return "", errors.New("meeting audio is too large")
	}
	return `{"status":200,"body":"{}"}`, nil
}
