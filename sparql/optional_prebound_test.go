package sparql

import (
	"slices"
	"strings"
	"testing"

	"github.com/tggo/goRDFlib/term"
)

// An OPTIONAL whose right side holds a nested OPTIONAL over a pre-bound
// variable keeps its left rows: with $this pre-bound, the right side must be
// evaluated with $this as a constant. It was evaluated without it and then
// filtered by it, so a row whose nested OPTIONAL matched $this-less triples
// was dropped instead of left unextended. Found by the differential test;
// checked with the optimisations on and off (the plain engine took the same
// shortcut through evalPatternWithBindings).
func TestOptionalKeepsRowsUnderPreBoundNestedOptional(t *testing.T) {
	g := optGraph(t)
	defer setOpts(false)
	for _, q := range []string{
		`SELECT * WHERE { OPTIONAL { ?c ex:ann ?x . OPTIONAL { ?c ex:part ?this . } } }`,
		`SELECT * WHERE { OPTIONAL { ?c ex:ann ?x . OPTIONAL { ?c ex:a ?a . ?c ex:part ?this . } } }`,
		`SELECT * WHERE { OPTIONAL { ?c ex:ann ?x . MINUS { ?c ex:part ?this . } } }`,
	} {
		for _, off := range []bool{false, true} {
			setOpts(off)
			pq, err := Parse(exPrefix + q)
			if err != nil {
				t.Fatal(err)
			}
			pre, _, err := optRows(g, pq, map[string]term.Term{"this": term.NewURIRefUnsafe("http://example.org/root")})
			if err != nil {
				t.Fatal(err)
			}
			pqT, _ := Parse(exPrefix + strings.ReplaceAll(q, "?this", "ex:root"))
			text, _, _ := optRows(g, pqT, nil)
			if !slices.Equal(pre, text) {
				t.Errorf("optimisations off=%v: %s\npre-bound (%d): %v\ntextual   (%d): %v", off, q, len(pre), pre, len(text), text)
			}
		}
	}
}
