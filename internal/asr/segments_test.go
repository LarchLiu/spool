package asr

import (
	"reflect"
	"strings"
	"testing"
)

func TestTimestampedVADOutput(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		want      []Segment
	}{
		{
			name: "timestamped speech and flush padding",
			raw: "0.125 -- 1.320: <|en|>First.\n1.500 -- 2.000: <|silence|>\n" +
				"2.100 -- 2.832: 第二段\n2.832 -- 2.850: padding\n",
			want: []Segment{{StartMs: 125, EndMs: 1320, Text: "First."}, {StartMs: 2100, EndMs: 2800, Text: "第二段"}},
		},
		{name: "blank stdout", raw: " \r\n\n"},
		{name: "empty speech", raw: "1.500 -- 2.000: <|silence|>\n" + `{"text":"", "lang":"<|en|>"}`},
		{
			name: "legacy voice JSON lines in order",
			raw: `{"text":"<|en|>First.","lang":"<|en|>"}` + "\n" +
				`{"text":"第二段", "timestamps":[]}`,
			want: []Segment{{Text: "First. 第二段", Untimed: true}},
		},
		{
			name: "explicit segment JSON timestamps",
			raw:  `{"text":"<|en|>First.","start_ms":0,"end_ms":200}`,
			want: []Segment{{StartMs: 0, EndMs: 200, Text: "First."}},
		},
		{
			name: "mixed formats preserve text order",
			raw:  "0.125 -- 1.320: First.\n" + `{"text":"Second."}`,
			want: []Segment{{Text: "First. Second.", Untimed: true}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseTimestampedVAD(tc.raw, 2800)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("segments = %+v, err = %v; want %+v", got, err, tc.want)
			}
		})
	}
}

func TestMalformedVADOutputIsNotSilence(t *testing.T) {
	for _, raw := range []string{
		"unrecognized diagnostic", "-1.500 -- 2.000: secret", "2.000 -- 1.500: secret",
		"3.000 -- 3.500: secret", "1.500 -- 1.500: <|silence|>", "0.125 -- 1.320: First.\nbroken line",
		`{"text":"secret"`, `{"status":"ok"}`, `{"text":99}`, `{"text":null}`, `{"text":"secret","start_ms":0}`,
		`{"text":"secret","start_ms":300,"end_ms":100}`, `{"text":"secret","start_ms":0,"end_ms":1e400}`,
	} {
		if got, err := parseTimestampedVAD(raw, 2800); got != nil || err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("malformed output %q yielded %+v, %v", raw, got, err)
		}
	}
}
