package nt

import (
	"strings"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
)

func parseNT(t *testing.T, src string) (int, error) {
	g := rdflibgo.NewGraph()
	err := Parse(t.Context(), g, strings.NewReader(src))
	n, _ := g.Len(t.Context())
	return n, err
}

// TestTrailingGarbageAfterDotIsRejected: after the closing '.' only white
// space and a comment may follow (N-Triples §8).
func TestTrailingGarbageAfterDotIsRejected(t *testing.T) {
	for _, src := range []string{
		"<http://example.org/s> <http://example.org/p> <http://example.org/o> . GARBAGE\n",
		"<http://example.org/s> <http://example.org/p> <http://example.org/o> . <http://example.org/x>\n",
		"<http://example.org/s> <http://example.org/p> <http://example.org/o> .. \n",
	} {
		if _, err := parseNT(t, src); err == nil {
			t.Errorf("accepted %q", src)
		}
	}
	for _, src := range []string{
		"<http://example.org/s> <http://example.org/p> <http://example.org/o> .\n",
		"<http://example.org/s> <http://example.org/p> <http://example.org/o> .   \t\n",
		"<http://example.org/s> <http://example.org/p> <http://example.org/o> . # comment\n",
		"<http://example.org/s> <http://example.org/p> <http://example.org/o> .#c\n",
	} {
		n, err := parseNT(t, src)
		if err != nil || n != 1 {
			t.Errorf("%q: len=%d err=%v", src, n, err)
		}
	}
}

// TestLangTagEndsAtItsGrammar: a language tag is [a-zA-Z]+ ('-' [a-zA-Z0-9]+)*,
// so it ends at ')' or '<' instead of swallowing them.
func TestLangTagEndsAtItsGrammar(t *testing.T) {
	src := `<http://example.org/s> <http://example.org/p> <<( <http://example.org/a> <http://example.org/b> "hi"@en)>> .` + "\n"
	n, err := parseNT(t, src)
	if err != nil || n != 1 {
		t.Fatalf("triple term with lang tag: len=%d err=%v", n, err)
	}
}

// TestUnicodeEscapeAboveMaxIsRejected: \U00110000 is not a code point.
func TestUnicodeEscapeAboveMaxIsRejected(t *testing.T) {
	for _, src := range []string{
		`<http://example.org/s> <http://example.org/p> "a\U00110000b" .` + "\n",
		`<http://example.org/s\U00110000> <http://example.org/p> "x" .` + "\n",
		`<http://example.org/s> <http://example.org/p> "a\UFFFFFFFFb" .` + "\n",
	} {
		if _, err := parseNT(t, src); err == nil {
			t.Errorf("accepted %q", src)
		}
	}
	if n, err := parseNT(t, `<http://example.org/s> <http://example.org/p> "a\U0010FFFFb" .`+"\n"); err != nil || n != 1 {
		t.Errorf("U+10FFFF rejected: %v", err)
	}
}
