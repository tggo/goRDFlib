package nq_test

import (
	"bytes"
	"errors"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/internal/ntsyntax"
	"github.com/tggo/goRDFlib/nq"
)

// A graph whose identifier is a literal or a triple term has no N-Quads
// graph label (graphLabel ::= IRIREF | BLANK_NODE_LABEL); Serialize must
// refuse it, as Writer.WriteGraph does, and write nothing.
func TestSerializeRefusesNonLabelGraphName(t *testing.T) {
	s, _ := rdflibgo.NewURIRef("http://e/s")
	p, _ := rdflibgo.NewURIRef("http://e/p")
	ids := map[string]rdflibgo.Term{
		"literal":     rdflibgo.NewLiteral("g"),
		"triple term": rdflibgo.NewTripleTerm(s, p, s),
	}
	for name, id := range ids {
		t.Run(name, func(t *testing.T) {
			g := graph.NewGraph(graph.WithIdentifier(id))
			if err := g.Add(t.Context(), s, p, s); err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			err := nq.Serialize(t.Context(), g, &buf)
			if !errors.Is(err, ntsyntax.ErrInvalidPosition) {
				t.Fatalf("err = %v, want ErrInvalidPosition", err)
			}
			if buf.Len() != 0 {
				t.Fatalf("wrote %q", buf.String())
			}
		})
	}
}
