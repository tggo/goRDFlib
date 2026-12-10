package nq

import (
	"strings"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
)

func TestTrailingGarbageAfterDotIsRejected(t *testing.T) {
	for _, src := range []string{
		"<http://example.org/s> <http://example.org/p> <http://example.org/o> . GARBAGE\n",
		"<http://example.org/s> <http://example.org/p> <http://example.org/o> <http://example.org/g> . <http://example.org/x>\n",
	} {
		if _, err := parseNQ(t, src); err == nil {
			t.Errorf("accepted %q", src)
		}
	}
	n, err := parseNQ(t, "<http://example.org/s> <http://example.org/p> <http://example.org/o> . # c\n")
	if err != nil || n != 1 {
		t.Errorf("comment after dot: len=%d err=%v", n, err)
	}
}

func parseNQ(t *testing.T, src string) (int, error) {
	g := rdflibgo.NewGraph()
	err := Parse(t.Context(), g, strings.NewReader(src))
	n, _ := g.Len(t.Context())
	return n, err
}

// TestLangTagEndsBeforeGraphLabel: "hi"@en<http://example.org/g> is a
// language-tagged literal followed by a graph label.
func TestLangTagEndsBeforeGraphLabel(t *testing.T) {
	n, err := parseNQ(t, `<http://example.org/s> <http://example.org/p> "hi"@en<http://example.org/g> .`+"\n")
	if err != nil || n != 1 {
		t.Fatalf("len=%d err=%v", n, err)
	}
}

func TestUnicodeEscapeAboveMaxIsRejected(t *testing.T) {
	if _, err := parseNQ(t, `<http://example.org/s> <http://example.org/p> "a\U00110000b" .`+"\n"); err == nil {
		t.Error("accepted \\U00110000")
	}
}
