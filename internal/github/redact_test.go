package github

import (
	"strings"
	"testing"
)

const madeUpToken = "cf_test_0000notarealtoken0000"

func TestRedactWriterAcrossWrites(t *testing.T) {
	forms := TokenForms(madeUpToken)
	text := "remote: auth " + madeUpToken + " failed; header Basic " + forms[0] + " end"
	for size := 1; size <= len(text); size++ {
		var out strings.Builder
		w := NewRedactWriter(&out, forms...)
		for i := 0; i < len(text); i += size {
			if _, err := w.Write([]byte(text[i:min(i+size, len(text))])); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		got := out.String()
		if strings.Contains(got, madeUpToken) || strings.Contains(got, forms[0]) || got != Redact(text, forms...) {
			t.Fatalf("writes of %d bytes gave %q", size, got)
		}
	}
}

func TestTokenForms(t *testing.T) {
	forms := TokenForms("a/b+c")
	for _, want := range []string{"a/b+c", "a%2Fb%2Bc", "a%2Fb+c"} {
		if !strings.Contains(strings.Join(forms, " "), want) {
			t.Fatalf("TokenForms = %q, want %q among them", forms, want)
		}
	}
	if TokenForms("") != nil {
		t.Fatal("an empty token has forms")
	}
}
