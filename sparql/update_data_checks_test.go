package sparql

import (
	"strings"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/graph"
)

// A blank node property list is data in INSERT DATA, inside GRAPH as outside
// it (the grammar's TriplesTemplate allows it); it was rejected as a variable.
func TestInsertDataBlankNodeListInsideGraph(t *testing.T) {
	g := graph.NewGraph()
	named := graph.NewGraph(graph.WithIdentifier(rdflibgo.NewURIRefUnsafe("urn:g")))
	ds := &Dataset{Default: g, NamedGraphs: map[string]*graph.Graph{"urn:g": named}}
	if err := Update(ds, `INSERT DATA { GRAPH <urn:g> { <urn:s> <urn:p> [ <urn:q> 1 ] } }`); err != nil {
		t.Fatal(err)
	}
	if n, _ := named.Len(t.Context()); n != 2 {
		t.Errorf("graph <urn:g> has %d triples, want 2", n)
	}
}

// DATA blocks take no variable and DELETE takes no blank node, wherever in
// the request they are, and WITH makes no exception.
func TestUpdateDataChecksApplyInsideGraphAndWith(t *testing.T) {
	for _, u := range []string{
		`INSERT DATA { GRAPH <urn:g> { <urn:s> <urn:p> <<( _:b <urn:p> 1 )>> } }`,
		`INSERT DATA { GRAPH <urn:g> { <urn:s> <urn:p> <<( <urn:a> <urn:p> ?x )>> } }`,
		`INSERT DATA { GRAPH <urn:g> { <urn:s> <urn:p> <<( ?x <urn:p> 1 )>> } }`,
		`INSERT DATA { <urn:s> <urn:p> <<( <urn:a> <urn:p> ?x )>> }`,
		`DELETE DATA { GRAPH <urn:g> { <urn:s> <urn:p> <<( <urn:a> <urn:p> _:b )>> } }`,
		`DELETE DATA { GRAPH <urn:g> { <urn:s> <urn:p> [ <urn:q> 1 ] } }`,
		`WITH <urn:g> DELETE WHERE { _:b <urn:p> ?o }`,
		`WITH <urn:g> DELETE WHERE { ?s <urn:p> [ <urn:q> 1 ] }`,
	} {
		_, err := ParseUpdate(u)
		if err == nil {
			t.Errorf("accepted %s", u)
			continue
		}
		if !strings.Contains(err.Error(), "pos ") && !strings.Contains(err.Error(), "triple term") {
			t.Errorf("%s: error without a position: %v", u, err)
		}
	}
}
