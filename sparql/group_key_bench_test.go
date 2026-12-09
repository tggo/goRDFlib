package sparql

import (
	"testing"

	"github.com/tggo/goRDFlib/graph"
)

// Counting the triples of each of 500 graphs: a row per triple, grouped by
// graph.
func BenchmarkGroupByGraph(b *testing.B) {
	_, named, _ := existsGraphData(b, 500, 500)
	pq, err := Parse(exPrefix + `SELECT ?g (COUNT(*) AS ?n) WHERE { GRAPH ?g { ?s ?p ?o } } GROUP BY ?g`)
	if err != nil {
		b.Fatal(err)
	}
	pq.NamedGraphs = named
	def := graph.NewGraph()
	b.ReportAllocs()
	for range b.N {
		res, err := EvalQuery(def, pq, nil)
		if err != nil {
			b.Fatal(err)
		}
		if len(res.Bindings) != 500 {
			b.Fatalf("%d groups, want 500", len(res.Bindings))
		}
	}
}
