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
