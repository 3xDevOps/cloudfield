package coord

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// A notice and a message are cut at a whole character, within the time one
// pass over them takes: the text is whatever was written.
func TestLongTextIsCutInOnePass(t *testing.T) {
	for name, clean := range map[string]func(string, int) string{"cleanNoticeText": cleanNoticeText, "cleanCoordText": cleanCoordText} {
		for _, tc := range []struct {
			text string
			max  int
			want string
		}{
			{"", 4, ""}, {"abcd", 4, "abcd"}, {"abcde", 4, "abcd"}, {"abcé", 4, "abc"}, {"éé", 4, "éé"}, {"日本", 5, "日"}, {"日", 2, ""}, {"a\x00b", 4, "a b"},
		} {
			if got := clean(tc.text, tc.max); got != tc.want {
				t.Errorf("%s(%q, %d) = %q, want %q", name, tc.text, tc.max, got, tc.want)
			}
		}
		done := make(chan string, 1)
		go func() { done <- clean(strings.Repeat("日本é", 1<<20), 4096) }()
		select {
		case got := <-done:
			if len(got) > 4096 || len(got) < 4090 || !utf8.ValidString(got) {
				t.Errorf("%s of 8 MiB is %d bytes, valid %v", name, len(got), utf8.ValidString(got))
			}
		case <-time.After(20 * time.Second):
			t.Errorf("%s of 8 MiB takes more than 20 seconds", name)
		}
	}
}
