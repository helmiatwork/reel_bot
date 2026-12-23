package main

import (
	"fmt"
	"strings"
	"testing"
)

func segTexts(segs []Segment) []string {
	out := make([]string, len(segs))
	for i, s := range segs {
		out[i] = s.Text
	}
	return out
}

func TestMergeSegments_OneWordPiecesBecomeSentenceSized(t *testing.T) {
	var in []Segment
	var words []string
	for i := 0; i < 20; i++ {
		w := fmt.Sprintf("w%d", i+1)
		words = append(words, w)
		in = append(in, Segment{float64(i), float64(i) + 0.5, w})
	}

	out := mergeSegments(in)

	if len(out) != 2 {
		t.Fatalf("want 2 segments, got %d: %+v", len(out), out)
	}
	if out[0].Start != 0 || out[1].End != 19.5 {
		t.Fatalf("first Start or last End not kept: %+v", out)
	}
	if got := strings.Join(segTexts(out), " "); got != strings.Join(words, " ") {
		t.Fatalf("words dropped or edited: %q", got)
	}
}

func TestMergeSegments_CueStaysAlone(t *testing.T) {
	in := []Segment{
		{0, 1, "hello there"},
		{1, 2, "[musik]"},
		{2, 3, "world again"},
	}

	out := mergeSegments(in)

	want := []string{"hello there", "[musik]", "world again"}
	got := segTexts(out)
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("want %q, got %q", want, got)
	}
}

func TestMergeSegments_GapOverOneAndHalfSecondsSplits(t *testing.T) {
	in := []Segment{
		{0, 1, "one two"},
		{4, 5, "three four"},
	}

	out := mergeSegments(in)

	if len(out) != 2 {
		t.Fatalf("want 2 segments, got %d: %+v", len(out), out)
	}
	if out[0].End != 1 || out[1].Start != 4 {
		t.Fatalf("Start or End changed: %+v", out)
	}
}

func TestMergeSegments_SentenceEndPunctuationFlushes(t *testing.T) {
	in := []Segment{
		{0, 1, "hi there."},
		{1, 2, "bye"},
	}

	out := mergeSegments(in)

	if got := segTexts(out); len(got) != 2 || got[0] != "hi there." || got[1] != "bye" {
		t.Fatalf("want [hi there. bye], got %q", got)
	}
}

func TestMergeSegments_EmptyInputReturnsEmpty(t *testing.T) {
	if out := mergeSegments(nil); len(out) != 0 {
		t.Fatalf("want empty, got %+v", out)
	}
}
