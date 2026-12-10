package sparql

import (
	"context"
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/term"
)

// copyInto adds every triple of from to to.
func copyInto(t testing.TB, to, from *graph.Graph) {
	for tr, err := range from.Triples(t.Context(), nil, nil, nil) {
		if err != nil {
			t.Fatal(err)
		}
		if err := to.Add(t.Context(), tr.Subject, tr.Predicate, tr.Object); err != nil {
			t.Fatal(err)
		}
	}
}

// unionDatasets builds the differential tests' data twice (issue #97): as
// MemoryStore graphs whose default graph is a copy of the union of all
// graphs, and as one QuadStore read through store.UnionGraph.
func unionDatasets(t testing.TB) (copied *graph.Graph, union *graph.Graph, named map[string]*graph.Graph) {
	base := optGraph(t)
	copied = graph.NewGraph()
	copyInto(t, copied, base)
	for _, g := range optNamedGraphs {
		copyInto(t, copied, g)
	}

	qs := store.NewQuadStore()
	copyInto(t, graph.NewGraph(graph.WithStore(qs)), base)
	named = make(map[string]*graph.Graph, len(optNamedGraphs))
	for name, g := range optNamedGraphs {
		ng := graph.NewGraph(graph.WithStore(qs), graph.WithIdentifier(term.NewURIRefUnsafe(name)))
		copyInto(t, ng, g)
		named[name] = ng
	}
	union = graph.NewGraph(graph.WithStore(qs), graph.WithIdentifier(store.UnionGraph))
	return copied, union, named
}

// A QuadStore read through UnionGraph answers every query as a copy of the
// union does: random queries of the differential generator (GRAPH, OPTIONAL,
// MINUS, EXISTS, paths, subqueries, triple terms), the default graph being
// the union and the named graphs the same in both.
func TestUnionGraphAnswersAsACopy(t *testing.T) {
	copied, union, named := unionDatasets(t)
	ctx := WithMaxSolutions(context.Background(), 60_000)
	rows := func(g *graph.Graph, names map[string]*graph.Graph, q string) ([]string, bool, error) {
		pq, err := Parse(q)
		if err != nil {
			return nil, false, err
		}
		pq.NamedGraphs = names
		res, err := EvalQueryContext(WithServiceHandler(ctx, func(context.Context, *ServiceCall) ([]map[string]term.Term, error) {
			return nil, nil
		}), g, pq, nil)
		if err != nil {
			return nil, true, err
		}
		return renderRows(res.Bindings), false, nil
	}
	indexed := 0
	graphIndexHook = func() { indexed++ }
	defer func() { graphIndexHook, offGraphIndex = nil, false }()
	o := &optGen{r: rand.New(rand.NewPCG(97, 1))}
	compared, withRows := 0, 0
	for range 400 {
		q := o.query()
		want, skipWant, errWant := rows(copied, optNamedGraphs, q)
		got, skipGot, errGot := rows(union, named, q)
		// The same data, GRAPH ?g probing graph by graph instead of asking
		// the store's index (offGraphIndex).
		offGraphIndex = true
		plain, skipPlain, errPlain := rows(union, named, q)
		offGraphIndex = false
		if fmt.Sprint(plain) != fmt.Sprint(got) || skipPlain != skipGot || fmt.Sprint(errPlain) != fmt.Sprint(errGot) {
			t.Fatalf("%s\nindex: %v %v\nplain: %v %v", q, head(got), errGot, head(plain), errPlain)
		}
		if skipWant || skipGot {
			if fmt.Sprint(errWant) != fmt.Sprint(errGot) {
				t.Fatalf("%s\ncopy: %v\nunion: %v", q, errWant, errGot)
			}
			continue
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("%s\nunion: %v\ncopy:  %v", q, head(got), head(want))
		}
		compared++
		if len(want) > 0 {
			withRows++
		}
	}
	if withRows < 50 {
		t.Fatalf("only %d of %d queries had rows", withRows, compared)
	}
	if indexed < 20 {
		t.Fatalf("the store's graph index answered only %d probe patterns", indexed)
	}
	t.Logf("compared %d queries (%d with rows), %d probe patterns answered by the index", compared, withRows, indexed)
}

// GRAPH ?g over a QuadStore with the graph index on and off, and over
// MemoryStore copies of the same graphs: random two- and three-pattern
// groups over 30 graphs that share many triples, one predicate matching
// more triples than the index may visit (so its pattern is declined and
// looked up per graph) and others matching few.
func TestGraphIndexKeepsEveryAnswer(t *testing.T) {
	r := rand.New(rand.NewPCG(97, 2))
	qs := store.NewQuadStore()
	named, copies := map[string]*graph.Graph{}, map[string]*graph.Graph{}
	ex := func(f string, a ...any) term.URIRef {
		return term.NewURIRefUnsafe("http://example.org/" + fmt.Sprintf(f, a...))
	}
	for gi := range 30 {
		name := ex("g%d", gi).Value()
		named[name] = graph.NewGraph(graph.WithStore(qs), graph.WithIdentifier(term.NewURIRefUnsafe(name)))
		copies[name] = graph.NewGraph(graph.WithIdentifier(term.NewURIRefUnsafe(name)))
	}
	add := func(name string, s, p, o term.URIRef) {
		for _, g := range []*graph.Graph{named[name], copies[name]} {
			if err := g.Add(t.Context(), s, p, o); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i := range 1500 {
		// ex:common is in every graph's share; the rest are rarer and
		// often repeated in several graphs.
		s, o := ex("s%d", r.IntN(40)), ex("o%d", r.IntN(10))
		p := ex("common")
		if i%3 != 0 {
			p = ex("p%d", r.IntN(6))
		} else {
			o = ex("o%d", r.IntN(100)) // ex:common: past the index's limit
		}
		for range 1 + r.IntN(3) {
			add(ex("g%d", r.IntN(30)).Value(), s, p, o)
		}
	}
	union := graph.NewGraph(graph.WithStore(qs), graph.WithIdentifier(store.UnionGraph))
	if n, _ := qs.Count(t.Context(), term.TriplePattern{Predicate: new(ex("common"))}, store.UnionGraph); n <= graphIndexPerGraph*30 {
		t.Fatalf("ex:common has %d triples: the index would not decline it", n)
	}
	indexed, declined := 0, 0
	graphIndexHook = func() { indexed++ }
	graphIndexDeclinedHook = func() { declined++ }
	defer func() { graphIndexHook, graphIndexDeclinedHook, offGraphIndex = nil, nil, false }()
	term3 := func(v string) string {
		switch r.IntN(4) {
		case 0:
			return fmt.Sprintf("ex:s%d", r.IntN(40))
		case 1:
			return fmt.Sprintf("ex:o%d", r.IntN(10))
		}
		return v
	}
	pred := func() string {
		if r.IntN(3) == 0 {
			return "ex:common"
		}
		return fmt.Sprintf("ex:p%d", r.IntN(6))
	}
	for range 300 {
		var group string
		for range 2 + r.IntN(2) {
			group += fmt.Sprintf("%s %s %s . ", term3("?s"), pred(), term3("?o"))
		}
		q := "PREFIX ex: <http://example.org/> SELECT * WHERE { GRAPH ?g { " + group + "} }"
		pq, err := Parse(q)
		if err != nil {
			t.Fatal(err)
		}
		run := func(def *graph.Graph, names map[string]*graph.Graph) string {
			pq.NamedGraphs = names
			res, err := EvalQuery(def, pq, nil)
			if err != nil {
				t.Fatal(err)
			}
			return fmt.Sprint(renderRows(res.Bindings))
		}
		got := run(union, named)
		offGraphIndex = true
		plain := run(union, named)
		offGraphIndex = false
		want := run(graph.NewGraph(), copies)
		if got != want || plain != want {
			t.Fatalf("%s\nindex: %s\nplain: %s\ncopy:  %s", q, got, plain, want)
		}
	}
	if indexed < 100 || declined < 50 {
		t.Fatalf("the graph index answered %d probe patterns and declined %d", indexed, declined)
	}
}

// In UnionGraph a QuadStore counts from its indexes, so a badly written BGP
// is reordered even when every pattern matches more triples than the probes
// limit; in a named graph it declines and the planner probes (issue #97:
// 6 ms -> 449 ms with the written order kept).
func TestUnionGraphPlansFromCounts(t *testing.T) {
	ctx := t.Context()
	qs := store.NewQuadStore()
	ex := func(s string) term.URIRef { return term.NewURIRefUnsafe("http://example.org/" + s) }
	rdfType := term.NewURIRefUnsafe("http://www.w3.org/1999/02/22-rdf-syntax-ns#type")
	for gi := range 200 {
		g := graph.NewGraph(graph.WithStore(qs), graph.WithIdentifier(ex(fmt.Sprintf("g%d", gi))))
		for i := range 10 {
			s := ex(fmt.Sprintf("s%d", gi*10+i))
			if i < 7 {
				g.Add(ctx, s, rdfType, ex("Group")) // 1400 in the union, over bgpProbeLimit
			}
			g.Add(ctx, s, ex("ownedBy"), ex(fmt.Sprintf("team%d", i))) // 2000
			g.Add(ctx, s, ex("label"), term.NewLiteral(fmt.Sprintf("s%d", i)))
		}
	}
	written := []Triple{
		{Subject: "?s", Predicate: "?p", Object: "?o"},
		{Subject: "?s", Predicate: "<http://example.org/ownedBy>", Object: "?t"},
		{Subject: "?s", Predicate: "<http://www.w3.org/1999/02/22-rdf-syntax-ns#type>", Object: "<http://example.org/Group>"},
	}
	union := graph.NewGraph(graph.WithStore(qs), graph.WithIdentifier(store.UnionGraph))
	if got := orderBGP(nil, union, written, map[string]term.Term{}, nil); got[0] != written[2] {
		t.Fatalf("union: first pattern %v, want the class pattern", got[0])
	}
	named := graph.NewGraph(graph.WithStore(qs), graph.WithIdentifier(ex("g3")))
	if got := orderBGP(nil, named, written, map[string]term.Term{}, nil); got[0] != written[2] {
		t.Fatalf("named graph: first pattern %v, want the class pattern", got[0])
	}
}
