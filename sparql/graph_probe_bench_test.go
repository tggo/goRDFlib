package sparql

import (
	"fmt"
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/term"
)

// benchmarkGraphProbe runs q over 2,000 named graphs of 20 labels each, one
// in a hundred also holding a thing of kind ex:special, with the graphProbe
// on and off; it returns rows rows.
func benchmarkGraphProbe(b *testing.B, q string, rows int) {
	ctx := b.Context()
	ex := func(f string, a ...any) term.URIRef {
		return term.NewURIRefUnsafe("http://example.org/" + fmt.Sprintf(f, a...))
	}
	named := map[string]*graph.Graph{}
	for k := range 2000 {
		g := graph.NewGraph()
		for j := range 20 {
			_ = g.Add(ctx, ex("thing%d_%d", k, j), ex("label"), term.NewLiteral("thing"))
		}
		if k%100 == 0 {
			_ = g.Add(ctx, ex("thing%d_0", k), ex("kind"), ex("special"))
		}
		named[ex("g%d", k).Value()] = g
	}
	pq, err := Parse("PREFIX ex: <http://example.org/>\n" + q)
	if err != nil {
		b.Fatal(err)
	}
	pq.NamedGraphs = named
	def := graph.NewGraph()
	defer func() { offGraphProbe = false }()
	for _, off := range []bool{false, true} {
		name := "on"
		if off {
			name = "off"
		}
		b.Run(name, func(b *testing.B) {
			offGraphProbe = off
			for range b.N {
				res, err := EvalQuery(def, pq, nil)
				if err != nil {
					b.Fatal(err)
				}
				if len(res.Bindings) != rows {
					b.Fatalf("%d rows, want %d", len(res.Bindings), rows)
				}
			}
		})
	}
}

// Twenty of the graphs hold a match.
func BenchmarkGraphProbe(b *testing.B) {
	benchmarkGraphProbe(b, `SELECT ?g ?x WHERE { GRAPH ?g { ?x ex:kind ex:special } }`, 20)
}

// Each left row is substituted into the GRAPH pattern, which then visits every
// graph once per row.
func BenchmarkGraphProbePerRow(b *testing.B) {
	benchmarkGraphProbe(b, `SELECT ?k ?g ?x WHERE {
  VALUES ?k { ex:special ex:ordinary ex:rare ex:common }
  OPTIONAL { GRAPH ?g { ?x ex:kind ?k } }
}`, 23)
}
