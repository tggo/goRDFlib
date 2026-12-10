package sparql

import (
	"fmt"
	"runtime"
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/term"
)

// catalog is the shape of issue #97: many small named graphs, one per
// source. Each graph describes a few items with shared predicates and
// classes and literal values.
const catalogGraphs, catalogPerGraph = 15200, 52

func catalogTriple(gi, i int) (term.Subject, term.URIRef, term.Term) {
	n := gi*catalogPerGraph + i
	s := term.NewURIRefUnsafe(fmt.Sprintf("http://example.org/item/%d", n/8))
	if i%8 == 0 {
		return s, term.NewURIRefUnsafe("http://www.w3.org/1999/02/22-rdf-syntax-ns#type"), term.NewURIRefUnsafe(fmt.Sprintf("http://example.org/Class%d", n%40))
	}
	return s, term.NewURIRefUnsafe(fmt.Sprintf("http://example.org/p%d", i%8)), term.NewLiteral(fmt.Sprintf("value %d", n))
}

func catalogName(gi int) string { return fmt.Sprintf("http://example.org/source/%d", gi) }

// catalogCopy is the setup issue #97 describes: a MemoryStore graph per
// source and a copy of their union as the default graph.
func catalogCopy(b *testing.B) (*graph.Graph, map[string]*graph.Graph) {
	named := make(map[string]*graph.Graph, catalogGraphs)
	union := graph.NewGraph()
	for gi := range catalogGraphs {
		g := graph.NewGraph(graph.WithIdentifier(term.NewURIRefUnsafe(catalogName(gi))))
		for i := range catalogPerGraph {
			s, p, o := catalogTriple(gi, i)
			g.Add(b.Context(), s, p, o)
			union.Add(b.Context(), s, p, o)
		}
		named[catalogName(gi)] = g
	}
	return union, named
}

// catalogQuads is the same data in one QuadStore read through UnionGraph.
func catalogQuads(b *testing.B) (*graph.Graph, map[string]*graph.Graph) {
	qs := store.NewQuadStore()
	named := make(map[string]*graph.Graph, catalogGraphs)
	for gi := range catalogGraphs {
		g := graph.NewGraph(graph.WithStore(qs), graph.WithIdentifier(term.NewURIRefUnsafe(catalogName(gi))))
		for i := range catalogPerGraph {
			s, p, o := catalogTriple(gi, i)
			g.Add(b.Context(), s, p, o)
		}
		named[catalogName(gi)] = g
	}
	return graph.NewGraph(graph.WithStore(qs), graph.WithIdentifier(store.UnionGraph)), named
}

// BenchmarkUnionGraph compares the two setups of issue #97: live heap after
// loading (heapMB) and query time.
func BenchmarkUnionGraph(b *testing.B) {
	queries := []struct{ name, q string }{
		{"union-subject", `SELECT * WHERE { <http://example.org/item/5000> ?p ?o }`},
		{"union-class", `SELECT ?s WHERE { ?s a <http://example.org/Class7> ; <http://example.org/p1> ?v }`},
		{"graph-iri", `SELECT * WHERE { GRAPH <http://example.org/source/700> { ?s ?p ?o } }`},
		// Written badly on purpose: every pattern matches over 64 triples
		// of the union, so only an exact count moves ?s ?p ?o later.
		{"union-written-badly", `SELECT ?team (COUNT(DISTINCT ?s) AS ?n) WHERE { ?s ?p ?o . ?s a <http://example.org/Class8> . ?s <http://example.org/p1> ?team } GROUP BY ?team`},
		{"graph-var-bound", `SELECT ?g WHERE { GRAPH ?g { <http://example.org/item/5000> <http://example.org/p3> ?o } }`},
	}
	for _, setup := range []struct {
		name  string
		build func(*testing.B) (*graph.Graph, map[string]*graph.Graph)
	}{{"copy", catalogCopy}, {"quad", catalogQuads}} {
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		def, named := setup.build(b)
		runtime.GC()
		runtime.ReadMemStats(&after)
		heap := float64(after.HeapAlloc-before.HeapAlloc) / (1 << 20)
		for _, q := range queries {
			pq, err := Parse(q.q)
			if err != nil {
				b.Fatal(err)
			}
			pq.NamedGraphs = named
			b.Run(setup.name+"/"+q.name, func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := EvalQuery(def, pq, nil); err != nil {
						b.Fatal(err)
					}
				}
				b.ReportMetric(heap, "heapMB")
			})
		}
		runtime.KeepAlive(def)
		runtime.KeepAlive(named)
	}
}
