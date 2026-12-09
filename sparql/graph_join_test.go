package sparql

import (
	"fmt"
	"slices"
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/term"
)

// graphJoinData: 200 named graphs, each typing two entities; the default
// graph lists 300 entities, a few of them typed in some graph.
func graphJoinData(t testing.TB) (*graph.Graph, map[string]*graph.Graph) {
	named := map[string]*graph.Graph{}
	typ := term.NewURIRefUnsafe("http://www.w3.org/1999/02/22-rdf-syntax-ns#type")
	for k := range 200 {
		g := graph.NewGraph()
		for j := range 2 {
			g.Add(t.Context(), term.NewURIRefUnsafe(fmt.Sprintf("http://example.org/e%d", k*2+j)), typ, term.NewURIRefUnsafe("http://example.org/C"))
		}
		named[fmt.Sprintf("http://example.org/g%d", k)] = g
	}
	def := graph.NewGraph()
	for i := range 300 {
		def.Add(t.Context(), term.NewURIRefUnsafe("http://example.org/list"), term.NewURIRefUnsafe("http://example.org/has"), term.NewURIRefUnsafe(fmt.Sprintf("http://example.org/e%d", i*7)))
	}
	return def, named
}

// Many left rows over many graphs: substituting costs rows x graphs, more
// than the side's estimated solutions, so it is evaluated once. One left row
// with a large unbound pattern stays substituted. The answers do not change.
func TestGraphJoinSwitchesWhenSubstitutionCostsMore(t *testing.T) {
	def, named := graphJoinData(t)
	switched := 0
	graphJoinOnceHook = func() { switched++ }
	defer func() { graphJoinOnceHook, offGraphJoinOnce = nil, false }()
	for _, c := range []struct {
		name, query string
		switches    bool
	}{
		{"many rows", `SELECT ?e ?g WHERE { ex:list ex:has ?e OPTIONAL { GRAPH ?g { ?e a ex:C } } }`, true},
		{"one row", `SELECT ?e ?g ?p WHERE { VALUES ?e { ex:e4 } OPTIONAL { GRAPH ?g { ?e ?p ?o } } }`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			rows := func(off bool) []string {
				offGraphJoinOnce = off
				pq, err := Parse(exPrefix + c.query)
				if err != nil {
					t.Fatal(err)
				}
				pq.NamedGraphs = named
				res, err := EvalQuery(def, pq, nil)
				if err != nil {
					t.Fatal(err)
				}
				out := renderRows(res.Bindings)
				slices.Sort(out)
				return out
			}
			switched = 0
			on := rows(false)
			if got := switched > 0; got != c.switches {
				t.Errorf("switched %d times, want switching %v", switched, c.switches)
			}
			if off := rows(true); !slices.Equal(on, off) {
				t.Errorf("answers differ with graphJoin on (%d) and off (%d)", len(on), len(off))
			}
		})
	}
}

func BenchmarkGraphJoin(b *testing.B) {
	def, named := graphJoinData(b)
	for _, off := range []bool{true, false} {
		b.Run(fmt.Sprintf("substitute-only=%v", off), func(b *testing.B) {
			offGraphJoinOnce = off
			defer func() { offGraphJoinOnce = false }()
			pq, _ := Parse(exPrefix + `SELECT ?e ?g WHERE { ex:list ex:has ?e OPTIONAL { GRAPH ?g { ?e a ex:C } } }`)
			pq.NamedGraphs = named
			for b.Loop() {
				if _, err := EvalQuery(def, pq, nil); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
