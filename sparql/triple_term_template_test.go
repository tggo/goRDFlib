package sparql

import (
	"strings"
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/term"
)

// A triple term holds terms, not values (RDF 1.2 Concepts §3.1): the pattern
// <<( ?s ex:p 1 )>> must not match <<( ex:a ex:p "1.0"^^xsd:decimal )>>, as the
// ground form does not.
func TestTripleTermPatternMatchesByTermIdentity(t *testing.T) {
	for name, g := range tripleTermGraphs(t, `ex:t ex:says <<( ex:a ex:p 1.0 )>> .`) {
		for _, tc := range []struct {
			q    string
			rows int
		}{
			{`SELECT ?t WHERE { ?t ex:says <<( ex:a ex:p 1 )>> }`, 0},
			{`SELECT ?s WHERE { ex:t ex:says <<( ?s ex:p 1 )>> }`, 0},
			{`SELECT ?s WHERE { ex:t ex:says <<( ?s ex:p 1.0 )>> }`, 1},
			{`SELECT ?t WHERE { ?t ex:says <<( ex:a ex:p 1.0 )>> }`, 1},
		} {
			if got := len(tripleTermQuery(t, g, tc.q).Bindings); got != tc.rows {
				t.Errorf("%s: %s: %d rows, want %d", name, tc.q, got, tc.rows)
			}
		}
	}
}

// A template blank node inside a triple term is the same node as the one
// outside it, and survives into the output.
func TestConstructBlankNodeInsideTripleTerm(t *testing.T) {
	g := graph.NewGraph()
	if err := ttUpdate(g, `PREFIX ex: <http://example.org/> INSERT DATA { ex:a ex:o 5 }`); err != nil {
		t.Fatal(err)
	}
	res := tripleTermQuery(t, g, `CONSTRUCT { ex:r <http://www.w3.org/1999/02/22-rdf-syntax-ns#reifies> <<( _:b ex:p ?o )>> . _:b ex:q 1 } WHERE { ex:a ex:o ?o }`)
	var reifies, q int
	var reifiedNode, qNode term.Term
	for tr := range res.Graph.Triples(t.Context(), nil, nil, nil) {
		if strings.HasSuffix(tr.Predicate.Value(), "reifies") {
			reifies++
			tt := tr.Object.(term.TripleTerm)
			reifiedNode = tt.Subject()
			if !tt.Object().Equal(term.NewLiteral(5)) {
				t.Errorf("object = %v", tt.Object())
			}
		} else {
			q++
			qNode = tr.Subject
		}
	}
	if reifies != 1 || q != 1 {
		t.Fatalf("reifies=%d q=%d, want 1 and 1", reifies, q)
	}
	if reifiedNode == nil || qNode == nil || term.TermKey(reifiedNode) != term.TermKey(qNode) {
		t.Errorf("blank node differs inside and outside the triple term: %v vs %v", reifiedNode, qNode)
	}
}

// A triple term cannot be a subject in RDF, so a CONSTRUCT template triple
// that has one yields nothing, for a constant and for a bound variable alike.
func TestConstructTripleTermSubjectIsDropped(t *testing.T) {
	g := graph.NewGraph()
	if err := ttUpdate(g, `PREFIX ex: <http://example.org/> INSERT DATA { ex:a ex:says <<( ex:a ex:b ex:c )>> }`); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CONSTRUCT { <<( ex:a ex:b ex:c )>> ex:p ex:o } WHERE { ?s ?p ?o }`,
		`CONSTRUCT { ?o ex:p ex:o } WHERE { ?s ex:says ?o }`,
	} {
		res := tripleTermQuery(t, g, q)
		if n, _ := res.Graph.Len(t.Context()); n != 0 {
			t.Errorf("%s: %d triples, want 0", q, n)
		}
	}
	// An update writes it: stores hold generalized triples, and the
	// conformance suite requires a triple-term subject to round-trip through
	// every backend, sparqlstore's INSERT DATA included.
	if err := ttUpdate(g, `PREFIX ex: <http://example.org/> INSERT { ?o ex:p ex:o } WHERE { ?s ex:says ?o }`); err != nil {
		t.Fatal(err)
	}
	if n, _ := g.Len(t.Context()); n != 2 {
		t.Errorf("graph has %d triples after INSERT, want 2", n)
	}
}

func ttUpdate(g *graph.Graph, u string) error {
	return Update(&Dataset{Default: g, NamedGraphs: map[string]*graph.Graph{}}, u)
}
