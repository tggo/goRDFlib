package nq

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/term"
)

// A blank node label holding invalid UTF-8 must be refused: ranging over the
// string decoded each bad byte to U+FFFD, which the label grammar accepts, so
// the raw byte used to reach the output (RDFLIB-12).
func TestSerializeRefusesInvalidUTF8BNodeLabel(t *testing.T) {
	for _, label := range []string{"a\xffb", "\xff", "a\xc3"} {
		g := graph.NewGraph()
		if err := g.Add(context.Background(), term.NewBNode(label), term.NewURIRefUnsafe("http://example.org/p"),
			term.NewURIRefUnsafe("http://example.org/o")); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		err := Serialize(context.Background(), g, &buf)
		if !errors.Is(err, ErrInvalidBNodeLabel) {
			t.Errorf("%q: err = %v, want ErrInvalidBNodeLabel", label, err)
		}
		if buf.Len() != 0 {
			t.Errorf("%q: wrote %q", label, buf.String())
		}
	}
}
