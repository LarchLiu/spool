package workspace

import (
	"fmt"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestMeetingDetailIncrementalRevisions(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	owner := testUser(t, s, "delta-owner")
	project := testProject(t, s, owner)
	a := NewApp(s, nil, "", "")
	t.Cleanup(func() { a.Close() })
	cookie, csrf := loginRequest(t, a, owner.Username)
	meeting, _, err := s.createMeeting(t.Context(), owner.ID, project.ID, meetingCreate{Title: "Long meeting", Device: "Android", ClientID: "delta-job"}, true)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/project-plugins/" + project.ID + "/meetings/" + meeting.ID
	do := func(method, suffix, body string) *httptest.ResponseRecorder {
		return apiRequest(a, method, path+suffix, body, cookie, csrf)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	chunk := func(seq int) {
		exec(`INSERT INTO project_meeting_chunks(meeting_id,seq,offset_ms,duration_ms,digest,state) VALUES(?,?,?,?,X'','done')`, meeting.ID, seq, seq-1, 1)
	}
	segment := func(seq, i int) {
		exec(`INSERT INTO project_meeting_segments(meeting_id,id,seq,start_ms,end_ms,text) VALUES(?,?,?,?,?,'original')`, meeting.ID, fmt.Sprintf("segment-%04d", i), seq, i, i+1)
	}
	since := func(revision meetingDetailRevisions) string {
		return fmt.Sprintf("?chunk_since=%d&segment_since=%d", revision.ChunkRevision, revision.SegmentRevision)
	}
	chunk(2)
	segment(2, 2)
	head := decodeMeetingHTTP[meetingDetail](t, do("GET", "", ""), 200)
	noChange := decodeMeetingHTTP[meetingDetail](t, do("GET", since(head.meetingDetailRevisions), ""), 200)
	if len(noChange.Chunks) != 0 || len(noChange.Segments) != 0 || noChange.meetingDetailRevisions != head.meetingDetailRevisions {
		t.Fatalf("unchanged detail transferred rows: %+v", noChange)
	}
	chunk(1)
	segment(1, 1)
	decodeMeetingHTTP[meetingDetail](t, do("PATCH", "", `{"title":"Renamed","segment_id":"segment-0002","speaker_id":"speaker-1","speaker_name":"Alex","segment_speaker":"speaker-1"}`), 200)
	for i := 3; i <= meetingSegmentPageSize+3; i++ {
		segment(2, i)
	}
	meta := decodeMeetingHTTP[meetingDetail](t, do("GET", "?metadata=1", ""), 200)
	if meta.Title != "Renamed" || meta.Speakers["speaker-1"] != "Alex" || len(meta.Chunks)+len(meta.Segments) != 0 {
		t.Fatalf("metadata response included rows or missed edit: %+v", meta)
	}
	partial := decodeMeetingHTTP[meetingDetail](t, do("GET", fmt.Sprintf("?metadata=1&chunk_since=%d", head.ChunkRevision), ""), 200)
	if len(partial.Chunks) != 1 || partial.Chunks[0].Seq != 1 || len(partial.Segments) != 0 {
		t.Fatalf("a single stream should advance even with a sibling page pending: %+v", partial)
	}
	delta := decodeMeetingHTTP[meetingDetail](t, do("GET", since(head.meetingDetailRevisions), ""), 200)
	if len(delta.Chunks) != 1 || delta.Chunks[0].Seq != 1 || len(delta.Segments) != meetingSegmentPageSize ||
		delta.Segments[0].ID != "segment-0001" || delta.Segments[1].Speaker != "speaker-1" || delta.NextSegmentRevision == 0 {
		t.Fatalf("delta missed earlier inserts or edit: chunks %+v, segments %d, cursor %d", delta.Chunks, len(delta.Segments), delta.NextSegmentRevision)
	}
	// An update made after the Delta head is outside its upper bound and is
	// picked up on the next poll, even if it was about to appear in this tail.
	updated := fmt.Sprintf("segment-%04d", meetingSegmentPageSize+1)
	exec(`UPDATE project_meeting_segments SET text='corrected' WHERE meeting_id=? AND id=?`, meeting.ID, updated)
	tailPath := fmt.Sprintf("/segments?since=%d&through=%d", delta.NextSegmentRevision, delta.SegmentRevision)
	tail := decodeMeetingHTTP[meetingSegmentPage](t, do("GET", tailPath, ""), 200)
	if len(tail.Segments) != 2 || tail.NextSegmentRevision != 0 {
		t.Fatalf("bad bounded tail: %+v", tail)
	}
	follow := decodeMeetingHTTP[meetingDetail](t, do("GET", since(delta.meetingDetailRevisions), ""), 200)
	if len(follow.Chunks) != 0 || len(follow.Segments) != 1 || follow.Segments[0].ID != updated || follow.Segments[0].Text != "corrected" {
		t.Fatalf("incorrect next delta: %+v", follow)
	}
	expectMeetingHTTP(t, do("GET", "?chunk_since=9999&segment_since=0", ""), 409)
	expectMeetingHTTP(t, do("GET", "/segments?since=3&through=1", ""), 400)
}

func TestMeetingDetailPagesAndSmallFinishAcknowledgment(t *testing.T) {
	t.Parallel()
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
