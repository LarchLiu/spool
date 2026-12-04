package workspace

import (
	"fmt"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestMeetingDetailPagesAndSmallFinishAcknowledgment(t *testing.T) {
	s := testStore(t)
	owner, member := testUser(t, s, "paging-owner"), testUser(t, s, "paging-member")
	project := testProject(t, s, owner, member)
	a := NewApp(s, nil, "", "")
	t.Cleanup(func() { a.Close() })
	cookie, csrf := loginRequest(t, a, owner.Username)
	memberCookie, memberCSRF := loginRequest(t, a, member.Username)
	meeting, _, err := s.createMeeting(t.Context(), owner.ID, project.ID, meetingCreate{Title: "Long meeting", Device: "Android", ClientID: "paging-job"}, true)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	const count = meetingChunkPageSize + 1
	// 在时间范围相同的相邻段之间分页，确保游标也包含 ID。
	text := strings.Repeat("<", 16<<10)
	for i := 1; i <= count; i++ {
		if _, err := tx.Exec(`INSERT INTO project_meeting_chunks(meeting_id,seq,offset_ms,duration_ms,digest,state) VALUES(?,?,?,?,X'','done')`, meeting.ID, i, i-1, 1); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO project_meeting_segments(meeting_id,id,seq,start_ms,end_ms,text) VALUES(?,?,?,?,?,?)`, meeting.ID, fmt.Sprintf("segment-%04d", i), i, (i-1)/3, (i-1)/3+1, text); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	path := "/api/project-plugins/" + project.ID + "/meetings/" + meeting.ID
	do := func(method, suffix, body string) *httptest.ResponseRecorder {
		return apiRequest(a, method, path+suffix, body, cookie, csrf)
	}
	for range 2 {
		reply := do("POST", "/finish", fmt.Sprintf(`{"last_seq":%d}`, count))
		if ack := decodeMeetingHTTP[meetingSummary](t, reply, 200); ack.Status != meetingComplete || reply.Body.Len() > 1024 {
			t.Fatalf("bad finish acknowledgement: status %s, %d bytes", ack.Status, reply.Body.Len())
		}
	}
	const maxClientResponse = 16 << 20
	root := do("GET", "", "")
	if root.Body.Len() >= maxClientResponse {
		t.Fatalf("detail page: %d bytes", root.Body.Len())
	}
	detail := decodeMeetingHTTP[meetingDetail](t, root, 200)
	if len(detail.Chunks) != meetingChunkPageSize || len(detail.Segments) != meetingSegmentPageSize || detail.NextChunkSeq != meetingChunkPageSize || detail.NextSegmentCursor == "" {
		t.Fatal("root did not provide both first pages and cursors")
	}
	chunkPage := decodeMeetingHTTP[meetingChunkPage](t, do("GET", "/chunks?after="+strconv.Itoa(detail.NextChunkSeq), ""), 200)
	if len(chunkPage.Chunks) != 1 || chunkPage.Chunks[0].Seq != count || chunkPage.NextChunkSeq != 0 {
		t.Fatalf("bad last chunk page: %+v", chunkPage)
	}
	segments := detail.Segments
	totalResponse := root.Body.Len()
	for cursor := detail.NextSegmentCursor; cursor != ""; {
		reply := do("GET", "/segments?after="+url.QueryEscape(cursor), "")
		if reply.Body.Len() >= maxClientResponse {
			t.Fatalf("segment page: %d bytes", reply.Body.Len())
		}
		page := decodeMeetingHTTP[meetingSegmentPage](t, reply, 200)
		if len(page.Segments) == 0 || page.NextSegmentCursor == cursor {
			t.Fatal("segment page did not advance")
		}
		segments = append(segments, page.Segments...)
		cursor = page.NextSegmentCursor
		totalResponse += reply.Body.Len()
	}
	if len(segments) != count || totalResponse <= maxClientResponse {
		t.Fatalf("got %d segments and %d bytes", len(segments), totalResponse)
	}
	for i, segment := range segments {
		if segment.ID != fmt.Sprintf("segment-%04d", i+1) || segment.Text != text {
			t.Fatalf("segment %d lost or reordered", i+1)
		}
	}
	expectMeetingHTTP(t, do("GET", "/chunks?after=-1", ""), 400)
	expectMeetingHTTP(t, do("GET", "/segments?after=invalid", ""), 400)
	nextPage := path + "/segments?after=" + url.QueryEscape(detail.NextSegmentCursor)
	expectMeetingHTTP(t, apiRequest(a, "GET", nextPage, "", memberCookie, memberCSRF), 200)
	project.Members = []string{owner.ID}
	if _, err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	expectMeetingHTTP(t, apiRequest(a, "GET", nextPage, "", memberCookie, memberCSRF), 404)
}
