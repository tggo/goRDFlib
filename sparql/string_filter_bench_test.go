package sparql

import (
	"fmt"
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/term"
)

// BenchmarkStringFilter is the string FILTER of issue #98 over 100k
// literals: intermediate string results are transient literals.
func BenchmarkStringFilter(b *testing.B) {
	g := graph.NewGraph()
	for i := range 100000 {
		g.Add(b.Context(), term.NewURIRefUnsafe(fmt.Sprintf("http://example.org/s%d", i%5000)), term.NewURIRefUnsafe(fmt.Sprintf("http://example.org/p%d", i%20)), term.NewLiteral(fmt.Sprintf("Value number %d of the Set", i)))
	}
	pq, _ := Parse(`SELECT ?s WHERE { ?s ?p ?o FILTER(isLiteral(?o) && CONTAINS(LCASE(STR(?o)), "x")) }`)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := EvalQuery(g, pq, nil); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkKeptRows is the other side of borrowed rows (issue #98
// follow-up): a BGP whose every row is kept. own: each row built in its own
// map; borrowed: built in the working map and copied.
func BenchmarkKeptRows(b *testing.B) {
	g := graph.NewGraph()
	rdfType := term.NewURIRefUnsafe("http://www.w3.org/1999/02/22-rdf-syntax-ns#type")
	for i := range 20000 {
		g.Add(b.Context(), term.NewURIRefUnsafe(fmt.Sprintf("http://example.org/c%d", i)), rdfType, term.NewURIRefUnsafe(fmt.Sprintf("http://example.org/Class%d", i%10)))
	}
	pq, _ := Parse(`SELECT ?c WHERE { ?c a <http://example.org/Class3> }`)
	for _, mode := range []struct {
		name string
		off  bool
	}{{"own", false}, {"borrowed", true}} {
		b.Run(mode.name, func(b *testing.B) {
			offOwnedRows = mode.off
			defer func() { offOwnedRows = false }()
			b.ReportAllocs()
			for b.Loop() {
				if _, err := EvalQuery(g, pq, nil); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
