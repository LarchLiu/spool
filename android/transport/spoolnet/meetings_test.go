package spoolnet

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type meetingTestSource struct{ bytes.Reader }

func (s *meetingTestSource) Read(max int) ([]byte, error) {
	data := make([]byte, max)
	n, err := s.Reader.Read(data)
	if err == io.EOF {
		return nil, nil
	}
	return data[:n], err
}

type meetingTestSink struct{ bytes.Buffer }

func (s *meetingTestSink) Write(bytes []byte) error { _, err := s.Buffer.Write(bytes); return err }

func TestMeetingTransport(t *testing.T) {
	const base = "/api/project-plugins/p-1/meetings"
	content := []byte{'R', 'I', 'F', 'F', 0, 255, 1}
	client := nativeFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "https://example.com" || r.Header.Get("X-UI-Language") != "zh-CN" {
			t.Error("lost origin or language")
		}
		cookie, err := r.Cookie("spool_session")
		if err != nil || cookie.Value != "old-account" {
			t.Error("wrong meeting identity")
		}
		if r.URL.Path != "/api/me" && r.URL.Path != "/api/projects" && r.URL.Query().Get("account") != "original" {
			t.Error("missing server-side account guard")
		}
		if r.Method == http.MethodPost || r.Method == http.MethodPatch {
			if r.Header.Get("X-CSRF-Token") != "token" {
				t.Error("lost CSRF token")
			}
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/me":
			io.WriteString(w, `{"user":{"id":"original"},"csrf":"token","meetings_api":true}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/projects":
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"error":`)
		case r.URL.Path == base+"/m1/chunks" && r.Method == http.MethodPost:
			if r.Header.Get("Content-Type") != "audio/wav" || r.URL.Query().Get("seq") != "2" || r.URL.Query().Get("offset_ms") != "30000" {
				t.Error("wrong chunk request")
			}
			if body, err := io.ReadAll(r.Body); err != nil || !bytes.Equal(body, content) {
				t.Errorf("wrong WAV body %v (%v)", body, err)
			}
			io.WriteString(w, `{"seq":2}`)
		case r.Method == http.MethodGet && r.URL.Path == base+"/m1":
			q := r.URL.Query()
			if b, err := io.ReadAll(r.Body); err != nil || len(b) != 0 || (q.Get("metadata") != "1" && (q.Get("chunk_since") != "0" || q.Get("segment_since") != "42")) {
				t.Errorf("wrong detail request: %s (body %q, error %v)", r.URL, b, err)
			}
			io.WriteString(w, `{"id":"m1"}`)
		case r.Method == http.MethodGet && r.URL.Path == base+"/m1/segments" && r.URL.Query().Has("since"):
			q := r.URL.Query()
			if b, err := io.ReadAll(r.Body); err != nil || len(b) != 0 || q.Get("since") != "42" || q.Get("through") != "99" || q.Has("after") {
				t.Errorf("wrong delta page: %s (body %q, error %v)", r.URL, b, err)
			}
			io.WriteString(w, `{"segments":[]}`)
		case r.URL.Path == base+"/m1/chunks" || r.URL.Path == base+"/m1/segments":
			want := "256"
			if strings.HasSuffix(r.URL.Path, "/segments") {
				want = "10.20.next+opaque&value"
			}
			if b, err := io.ReadAll(r.Body); r.Method != http.MethodGet || r.URL.Query().Get("after") != want || len(b) != 0 || err != nil {
				t.Errorf("wrong page request: %s %s (body %q, error %v)", r.Method, r.URL, b, err)
			}
			io.WriteString(w, `{"page":true}`)
		case r.URL.Path == base+"/m1/audio/2" && r.Method == http.MethodGet:
			w.Header().Set("Content-Type", "audio/wav")
			w.Write(content)
		case r.URL.Path == base+"/m1" && r.Method == http.MethodPatch:
			var patch map[string]string
			if err := json.NewDecoder(r.Body).Decode(&patch); err != nil || patch["title"] != "Review" {
				t.Error("wrong edit body")
			}
			io.WriteString(w, `{"id":"m1"}`)
		case r.URL.Path == base+"/m1/notes/agents" && r.Method == http.MethodGet:
			if b, err := io.ReadAll(r.Body); err != nil || len(b) > 0 {
				t.Errorf("unexpected eligibility body %q (%v)", b, err)
			}
			io.WriteString(w, `{"agents":[{"backend":"codex"},{"backend":"claude"}]}`)
		case r.URL.Path == base+"/m1/notes" && r.Method == http.MethodPost:
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body) != 1 || body["backend"] != "claude" || r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("wrong explicit notes request: %v (%v)", body, err)
			}
			w.WriteHeader(http.StatusConflict)
			io.WriteString(w, `{"error":"Selected Agent is unavailable"}`)
		case r.URL.Path == base+"/m1/notes" && r.Method == http.MethodGet:
			io.WriteString(w, `{"status":"completed","backend":"claude","notes":"Ready","task_suggestions":[{"title":"Follow up"}]}`)
		case r.URL.Path == base+"/m1/dialogue" && r.Method == http.MethodGet:
			if b, err := io.ReadAll(r.Body); err != nil || len(b) != 0 || r.URL.Query().Get("after") != "100" {
				t.Errorf("wrong dialogue cursor: %s (body %q, error %v)", r.URL, b, err)
			}
			io.WriteString(w, `{"status":"complete","revision":2,"segments":[{"id":101,"speaker":-1,"original_speaker":0}]}`)
		case r.URL.Path == base+"/m1/dialogue" && r.Method == http.MethodPost:
			b, err := io.ReadAll(r.Body)
			if err != nil || string(b) != `{"speaker_count":2,"backend":"codex","model":"example","reasoning_effort":"low","speaker_names":["A",""]}` || r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("wrong dialogue generation input: %s (%v)", b, err)
			}
			w.WriteHeader(http.StatusAccepted)
			io.WriteString(w, `{"status":"pending"}`)
		case r.URL.Path == base+"/m1/dialogue" && r.Method == http.MethodPatch:
			b, err := io.ReadAll(r.Body)
			if err != nil || string(b) != `{"speaker_names":["B",""]}` || r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("wrong dialogue name update input: %s (%v)", b, err)
			}
			io.WriteString(w, `{"speaker_names":["B",""]}`)
		case r.URL.Path == base+"/m1/dialogue-review" && r.Method == http.MethodGet:
			if b, err := io.ReadAll(r.Body); err != nil || len(b) != 0 || r.URL.Query().Has("after") {
				t.Errorf("wrong dialogue review request: %s (body %q, error %v)", r.URL, b, err)
			}
			io.WriteString(w, `{"status":"complete","backend":"codex","model":"example","updated_count":1}`)
		case r.URL.Path == base+"/m1/notes/drafts" && r.Method == http.MethodPost:
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != `{"notes_chat_id":"notes-1","suggestion_index":0,"title":"Review"}` {
				t.Errorf("wrong draft input: %s (%v)", body, err)
			}
			io.WriteString(w, `{"id":"draft-1"}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	})
	client.http.Jar.SetCookies(client.origin, []*http.Cookie{{Name: "spool_session", Value: "old-account", Path: "/", Secure: true}})
	session, err := client.OpenMeetingSession("original", "token", "zh-CN")
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	client.http.Jar.SetCookies(client.origin, []*http.Cookie{{Name: "spool_session", Value: "new-account", Path: "/", Secure: true}})
	if got, err := session.Profile(); err != nil || !strings.Contains(got, `\"meetings_api\":true`) {
		t.Fatalf("profile of frozen account: %s (%v)", got, err)
	}
	var probe apiResponse
	got, err := session.Projects()
	if err != nil || json.Unmarshal([]byte(got), &probe) != nil || probe.Status != http.StatusUnauthorized {
		t.Fatalf("project probe lost HTTP 401: %s (%v)", got, err)
	}
	if _, err := session.Request("p-1", "m1", "edit", `{"title":"Review"}`); err != nil {
		t.Fatal(err)
	}
	for action, body := range map[string]string{"chunks": `{"after":"256"}`, "segments": `{"after":"10.20.next+opaque&value"}`} {
		if got, err := session.Request("p-1", "m1", action, body); err != nil || !strings.Contains(got, `\"page\":true`) {
			t.Fatalf("%s page: %s (%v)", action, got, err)
		}
	}
	for _, body := range []string{`{"chunk_since":0,"segment_since":42}`, `{"metadata":true}`} {
		if got, err := session.Request("p-1", "m1", "read", body); err != nil || !strings.Contains(got, `\"id\":\"m1\"`) {
			t.Fatalf("detail query: %s (%v)", got, err)
		}
	}
	if got, err := session.Request("p-1", "m1", "segments", `{"since":42,"through":99}`); err != nil || !strings.Contains(got, `\"segments\":[]`) {
		t.Fatalf("delta query: %s (%v)", got, err)
	}
	if _, err := session.Request("p-1", "m1", "segments", `{"since":42,"through":1}`); err == nil {
		t.Fatal("accepted reversed revision range")
	}
	if got, err := session.Upload("p-1", "m1", 2, 30000, &meetingTestSource{*bytes.NewReader(content)}); err != nil || !strings.Contains(got, `\"seq\":2`) {
		t.Fatalf("chunk ACK: %s (%v)", got, err)
	}
	sink := &meetingTestSink{}
	if _, err := session.Download("p-1", "m1", 2, sink); err != nil || !bytes.Equal(sink.Bytes(), content) {
		t.Fatalf("download %v: %v", sink.Bytes(), err)
	}
	if got, err := session.Request("p-1", "m1", "notes-agents", ""); err != nil || !strings.Contains(got, `\"backend\":\"claude\"`) {
		t.Fatalf("available Agents: %s (%v)", got, err)
	}
	if got, err := session.Request("p-1", "m1", "notes", `{"backend":"claude"}`); err != nil || !strings.Contains(got, `"status":409`) || !strings.Contains(got, "Selected Agent is unavailable") {
		t.Fatalf("rejected generation: %s (%v)", got, err)
	}
	if got, err := session.Request("p-1", "m1", "review", ""); err != nil || !strings.Contains(got, `\"backend\":\"claude\"`) || !strings.Contains(got, "Follow up") {
		t.Fatalf("notes review: %s (%v)", got, err)
	}
	if got, err := session.Request("p-1", "m1", "draft", `{"notes_chat_id":"notes-1","suggestion_index":0,"title":"Review"}`); err != nil || !strings.Contains(got, `\"id\":\"draft-1\"`) {
		t.Fatalf("meeting draft: %s (%v)", got, err)
	}
	for _, call := range []struct{ action, body, want string }{
		{"dialogue", `{"after":100}`, `\"original_speaker\":0`},
		{"generate-dialogue", `{"speaker_count":2,"backend":"codex","model":"example","reasoning_effort":"low","speaker_names":["A",""]}`, `"status":202`},
		{"edit-dialogue-speakers", `{"speaker_names":["B",""]}`, `\"speaker_names\":[\"B\",\"\"]`},
		{"dialogue-review", "", `\"updated_count\":1`},
	} {
		if got, err := session.Request("p-1", "m1", call.action, call.body); err != nil || !strings.Contains(got, call.want) {
			t.Fatalf("%s: %s (%v)", call.action, got, err)
		}
		if _, err := session.Request("p-1", "", call.action, call.body); err == nil {
			t.Errorf("accepted missing meeting ID for %s", call.action)
		}
	}
	for _, body := range []string{`{}`, `{"after":null}`, `{"after":"100"}`, `{"after":-1}`, `{"after":1.5}`, `{"after":9007199254740992}`} {
		if _, err := session.Request("p-1", "m1", "dialogue", body); err == nil {
			t.Errorf("accepted malformed dialogue cursor %s", body)
		}
	}
	if _, err := session.Request("p-1", "m1", "dialogue-review", `{}`); err == nil {
		t.Error("accepted mutation to dialogue review endpoint")
	}
	for _, project := range []string{"..", "p%2f1", "p1/other", "p1?x=1", "https://example.com"} {
		if _, err := session.Request(project, "m1", "read", ""); err == nil {
			t.Errorf("accepted project %q", project)
		}
	}
	for _, id := range []string{"", "../m1"} {
		if _, err := session.Upload("p-1", id, 1, 0, &meetingTestSource{}); err == nil {
			t.Errorf("accepted upload ID %q", id)
		}
	}
	if _, err := client.Request(http.MethodPatch, base+"/m1", `{}`, "token", "zh-CN"); err == nil {
		t.Error("generic client unexpectedly accepted PATCH")
	}
	session.Close()
	if _, err := session.Request("p-1", "m1", "read", ""); err == nil {
		t.Error("closed meeting session unexpectedly accepted a read")
	}
}

func TestMeetingDynamicCatalogUsesGETQuery(t *testing.T) {
	client := nativeFixture(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || len(body) != 0 || r.Method != http.MethodGet || r.Header.Get("Content-Type") != "" {
			t.Errorf("catalog is not a bodyless GET: %s %q (%v)", r.Method, body, err)
		}
		q := r.URL.Query()
		if q.Get("account") != "account" || r.URL.Path != "/api/project-plugins/project/meetings/meeting/notes/agents" {
			t.Errorf("lost route/account: %s", r.URL)
		}
		if q.Get("workflow") == "dialogue" {
			var values map[string]any
			if json.Unmarshal([]byte(q.Get("config_options")), &values) != nil || values["model"] != `["provider+&","model/route"]` || values["thinking"] != true {
				t.Errorf("lost native model/dependencies: %v", values)
			}
		} else if q.Has("workflow") || q.Has("config_options") {
			t.Errorf("default request sent optional fields: %s", r.URL)
		}
		io.WriteString(w, `{"agents":[]}`)
	})
	client.http.Jar.SetCookies(client.origin, []*http.Cookie{{Name: "spool_session", Value: "fixture", Path: "/", Secure: true}})
	session, err := client.OpenMeetingSession("account", "csrf", "en")
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	for _, body := range []string{"", `{}`, `{"workflow":"notes","config_options":{}}`, `{"workflow":"dialogue","config_options":{"model":"[\"provider+&\",\"model/route\"]","thinking":true}}`} {
		if _, err := session.Request("project", "meeting", "notes-agents", body); err != nil {
			t.Fatal(err)
		}
	}
	for _, body := range []string{`null`, `[]`, `{"workflow":"wiki"}`, `{"unknown":true}`, `{} {}`, `{"config_options":{"model":null}}`, `{"config_options":{"model":42}}`, `{"config_options":{"model":[]}}`} {
		if _, err := session.Request("project", "meeting", "notes-agents", body); err == nil {
			t.Errorf("accepted invalid catalog envelope %s", body)
		}
	}
}

func TestMeetingAgentRequestIsCanceledWithSession(t *testing.T) {
	started := make(chan struct{})
	client := nativeFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/project-plugins/p1/meetings/m1/notes/agents" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		close(started)
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			t.Error("server did not observe request cancellation")
		}
	})
	client.http.Jar.SetCookies(client.origin, []*http.Cookie{{Name: "spool_session", Value: "original", Path: "/", Secure: true}})
	session, err := client.OpenMeetingSession("original", "token", "en")
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	done := make(chan error, 1)
	go func() {
		_, err := session.Request("p1", "m1", "notes-agents", "")
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("agent request did not reach the server")
	}
	session.Close()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("agent request: %v, want cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("closing the meeting session did not cancel the agent request")
	}
}

func TestMeetingDownloadAcceptsWAVMetadata(t *testing.T) {
	const pcmBytes = 16000 * 2 * 60
	wav := make([]byte, 56+pcmBytes)
	copy(wav, `RIFF`)
	binary.LittleEndian.PutUint32(wav[4:], uint32(len(wav)-8))
	copy(wav[8:], `WAVEfmt `)
	binary.LittleEndian.PutUint32(wav[16:], 16)
	binary.LittleEndian.PutUint16(wav[20:], 1)
	binary.LittleEndian.PutUint16(wav[22:], 1)
	binary.LittleEndian.PutUint32(wav[24:], 16000)
	binary.LittleEndian.PutUint32(wav[28:], 32000)
	binary.LittleEndian.PutUint16(wav[32:], 2)
	binary.LittleEndian.PutUint16(wav[34:], 16)
	copy(wav[36:], `JUNK`)
	binary.LittleEndian.PutUint32(wav[40:], 4)
	copy(wav[48:], `data`)
	binary.LittleEndian.PutUint32(wav[52:], pcmBytes)
	client := nativeFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/wav")
		switch r.URL.Path {
		case "/api/project-plugins/p-1/meetings/m1/audio/1":
			w.Write(wav)
		case "/api/project-plugins/p-1/meetings/m1/audio/2":
			w.Write(make([]byte, maxMeetingWAV+1))
		default:
			t.Errorf("unexpected audio path %q", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	client.http.Jar.SetCookies(client.origin, []*http.Cookie{{Name: "spool_session", Value: "account", Path: "/", Secure: true}})
	session, err := client.OpenMeetingSession("account", "token", "zh-CN")
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	sink := &meetingTestSink{}
	if _, err := session.Download("p-1", "m1", 1, sink); err != nil || !bytes.Equal(sink.Bytes(), wav) {
		t.Fatalf("valid WAV received %d of %d bytes: %v", sink.Len(), len(wav), err)
	}
	if _, err := session.Download("p-1", "m1", 2, &meetingTestSink{}); err == nil {
		t.Fatal("oversized meeting audio was accepted")
	}
}
