package model

import (
	"strings"
	"testing"
)

func TestAppendPartPreservesCompleteContent(t *testing.T) {
	transcript := Transcript{Parts: []Part{}}
	long := " \n" + strings.Repeat("\u4e2d", 300_000) + "\n "
	for range 3 {
		AppendPart(&transcript, Part{Role: "assistant", Kind: "text", Text: long})
	}
	if len(transcript.Parts) != 3 || transcript.Cut {
		t.Fatal("complete parts were dropped or marked as truncated")
	}
	for _, part := range transcript.Parts {
		if part.Text != long || part.Cut != 0 {
			t.Fatal("part content or whitespace was truncated")
		}
	}
}

func TestAppendStreamTextPreservesAllDeltas(t *testing.T) {
	stream := Transcript{Parts: []Part{}}
	delta := strings.Repeat("x", 10_000) + " \n"
	for range 100 {
		AppendStreamText(&stream, Part{Role: "assistant", Kind: "text", Text: delta})
	}
	if len(stream.Parts) != 1 || stream.Parts[0].Text != strings.Repeat(delta, 100) || stream.Parts[0].Cut != 0 || stream.Cut {
		t.Fatal("streamed content was dropped or truncated")
	}
}

func TestAppendPartRetainsImagesAndSkipsOnlyEmptyParts(t *testing.T) {
	transcript := Transcript{}
	AppendPart(&transcript, Part{})
	AppendPart(&transcript, Part{Role: "user", Kind: "image", ImageURL: "data:image/png;base64,eA=="})
	AppendPart(&transcript, Part{Role: "assistant", Kind: "text", Text: " \n"})
	if len(transcript.Parts) != 2 || transcript.Parts[0].ImageURL == "" || transcript.Parts[1].Text != " \n" {
		t.Fatal("image or whitespace-only content was dropped")
	}
}

func TestAppendStreamTextPreservesMessageBoundaries(t *testing.T) {
	var transcript Transcript
	for _, part := range []Part{
		{ID: "progress", Phase: "commentary", Role: "assistant", Kind: "text", Text: "Checking"},
		{ID: "progress", Phase: "commentary", Role: "assistant", Kind: "text", Text: "."},
		{ID: "answer", Phase: "final_answer", Role: "assistant", Kind: "text", Text: "Done"},
		{ID: "answer", Phase: "final_answer", Role: "assistant", Kind: "text", Text: "."},
		{ID: "answer", Phase: "commentary", Role: "assistant", Kind: "text", Text: "Follow-up"},
	} {
		AppendStreamText(&transcript, part)
	}
	if len(transcript.Parts) != 3 || transcript.Parts[0].Text != "Checking." || transcript.Parts[1].Text != "Done." || transcript.Parts[2].Text != "Follow-up" {
		t.Fatalf("messages or phases were merged: %#v", transcript.Parts)
	}
}

func TestAppendStreamTextPreservesTextOriginBoundaries(t *testing.T) {
	var transcript Transcript
	for _, part := range []Part{
		{ID: "m1", Phase: "final_answer", Role: "assistant", Kind: "text", TextOrigin: TextOriginModel, Text: "Hello "},
		{ID: "m1", Phase: "final_answer", Role: "assistant", Kind: "text", TextOrigin: TextOriginModel, Text: "world"},
		{ID: "m1", Phase: "final_answer", Role: "assistant", Kind: "text", TextOrigin: TextOriginLocalCommand, Text: "cmd"},
	} {
		AppendStreamText(&transcript, part)
	}
	if len(transcript.Parts) != 2 || transcript.Parts[0].Text != "Hello world" || transcript.Parts[0].TextOrigin != TextOriginModel || transcript.Parts[1].Text != "cmd" || transcript.Parts[1].TextOrigin != TextOriginLocalCommand {
		t.Fatalf("text origins were merged or lost: %#v", transcript.Parts)
	}
}
