package sparql

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/term"
	"github.com/tggo/goRDFlib/turtle"
)

// graphProbeData has ten named graphs, each labelling one item; only g0 also
// holds ex:a ex:p ex:b. With counting, the graphs are MemoryStores, which
// answer the probe with a count; otherwise they are probingStores, which
// answer it with a lookup.
func graphProbeData(t *testing.T, counting bool) map[string]*graph.Graph {
	named := map[string]*graph.Graph{}
	for k := range 10 {
		var s store.Store = store.NewMemoryStore()
		if !counting {
			s = &probingStore{Store: s}
		}
		g := graph.NewGraph(graph.WithStore(s))
		data := fmt.Sprintf("@prefix ex: <http://example.org/> .\nex:item%d ex:label \"item %d\" .\n", k, k)
		if k == 0 {
			data += "ex:a ex:p ex:b .\n"
		}
		if err := turtle.Parse(t.Context(), g, strings.NewReader(data)); err != nil {
			t.Fatal(err)
		}
		named[fmt.Sprintf("http://example.org/g%d", k)] = g
	}
	return named
}

// A graphProbe only skips a graph the pattern has no solution in. A path may
// match without a triple, and the right side of an OPTIONAL or either side of
// a UNION need not match at all, so none of them can exclude a graph; a
// subject bound to a literal excludes every one.
func TestGraphProbeKeepsEveryAnswer(t *testing.T) {
	b := term.NewURIRefUnsafe("http://example.org/b")
	cases := []struct {
		name  string
		query string
		pre   map[string]term.Term
		skips bool
	}{
		{"constant object", `SELECT ?g ?x WHERE { GRAPH ?g { ?x ex:p ex:b } }`, nil, true},
		{"pre-bound object", `SELECT ?g ?x WHERE { GRAPH ?g { ?x ex:p ?o } }`, map[string]term.Term{"o": b}, true},
		{"object substituted from an OPTIONAL's left row", `SELECT ?k ?g ?x WHERE { VALUES ?k { ex:b ex:none } OPTIONAL { GRAPH ?g { ?x ex:p ?k } } }`, nil, true},
		{"zero-length path", `SELECT ?g ?y WHERE { GRAPH ?g { ex:a ex:missing* ?y } }`, nil, false},
		{"path after a required triple", `SELECT ?g ?y WHERE { GRAPH ?g { ?x ex:label ?l . ?x ex:missing* ?y } }`, nil, false},
		{"OPTIONAL inside", `SELECT ?g ?x ?o WHERE { GRAPH ?g { ?x ex:label ?l OPTIONAL { ?x ex:p ?o } } }`, nil, false},
		{"UNION inside", `SELECT ?g ?x WHERE { GRAPH ?g { { ?x ex:p ?o } UNION { ?x ex:label ?l } } }`, nil, false},
		{"FILTER and BIND over a required triple", `SELECT ?g ?x ?e WHERE { GRAPH ?g { ?x ex:p ?o FILTER(?o = ex:b) BIND(1 AS ?e) } }`, nil, true},
		{"literal subject", `SELECT ?g WHERE { GRAPH ?g { "item 0" ex:p ?o } }`, nil, true},
	}
	defer func() { offGraphProbe, graphProbeHook = false, nil }()
	for _, counting := range []bool{true, false} {
		named := graphProbeData(t, counting)
		def := graph.NewGraph()
		for _, c := range cases {
			t.Run(fmt.Sprintf("%s/counting=%v", c.name, counting), func(t *testing.T) {
				rows := func(off bool) ([]string, int) {
					offGraphProbe = off
					skipped := 0
					graphProbeHook = func() { skipped++ }
					pq, err := Parse(exPrefix + c.query)
					if err != nil {
						t.Fatal(err)
					}
					pq.NamedGraphs = named
					res, err := EvalQuery(def, pq, c.pre)
					if err != nil {
						t.Fatal(err)
					}
					return renderRows(res.Bindings), skipped
				}
				on, skipped := rows(false)
				off, _ := rows(true)
				if !slices.Equal(on, off) {
					t.Errorf("rows differ with the probe on\non:  %v\noff: %v", on, off)
				}
				if c.skips != (skipped > 0) {
					t.Errorf("%d graphs skipped, want skipping %v", skipped, c.skips)
				}
			})
		}
	}
}
