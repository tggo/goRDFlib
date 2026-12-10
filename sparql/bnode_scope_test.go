package sparql

import (
	"fmt"
	"math/rand/v2"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/graph"
)

// BNODE(label) names one blank node within a solution and a different one in
// every other solution (SPARQL 1.1 §17.4.2.9). It was one node per label for
// the whole query. Seeded random data; the query forms are the two places a
// solution's expressions are evaluated together (SELECT expressions) and one
// by one (BIND); offBNodeScope shows the old behaviour for comparison.
func TestBNodeLabelIsScopedToTheSolution(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 11))
	for round := range 10 {
		g := graph.NewGraph()
		for i := range 4 + rng.IntN(20) {
			s := rdflibgo.NewURIRefUnsafe(fmt.Sprintf("urn:s%d", i))
			o := rdflibgo.NewLiteral(fmt.Sprintf("v%d", rng.IntN(4))) // few values: many solutions share a label
			if err := g.Add(t.Context(), s, rdflibgo.NewURIRefUnsafe("urn:p"), o); err != nil {
				t.Fatal(err)
			}
		}
		for name, q := range map[string]string{
			"select": `SELECT ?s (BNODE(?o) AS ?a) (BNODE(?o) AS ?b) WHERE { ?s <urn:p> ?o }`,
			"bind":   `SELECT ?s ?a ?b WHERE { ?s <urn:p> ?o BIND(BNODE(?o) AS ?a) BIND(BNODE(?o) AS ?b) }`,
		} {
			for _, off := range []bool{false, true} {
				offBNodeScope = off
				res, err := Query(g, q)
				offBNodeScope = false
				if err != nil {
					t.Fatal(err)
				}
				seen := map[string]bool{}
				for _, row := range res.Bindings {
					a, b := row["a"], row["b"]
					if a == nil || b == nil {
						t.Fatalf("round %d %s: unbound BNODE in %v", round, name, row)
					}
					if name == "select" && a.N3() != b.N3() {
						t.Errorf("round %d %s off=%v: one solution, one label, two nodes: %s %s", round, name, off, a.N3(), b.N3())
					}
					if !off && name == "select" {
						if seen[a.N3()] {
							t.Errorf("round %d %s: node %s is in two solutions", round, name, a.N3())
						}
						seen[a.N3()] = true
					}
				}
				if off && len(res.Bindings) > 4 && name == "select" {
					distinct := map[string]bool{}
					for _, row := range res.Bindings {
						distinct[row["a"].N3()] = true
					}
					if len(distinct) > 4 {
						t.Errorf("round %d: the unscoped label made %d nodes for 4 values", round, len(distinct))
					}
				}
			}
		}
	}
}
