package paths_test

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/paths"
	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/term"
)

// noReachStore hides the optional interfaces of the store it embeds, so every
// path is traversed locally.
type noReachStore struct{ store.Store }

type termPair struct{ s, o string }

func termPairs(t *testing.T, ctx context.Context, p paths.Path, g *graph.Graph, s, o term.Term) []termPair {
	t.Helper()
	var out []termPair
	for pair, err := range paths.EvalFrom(ctx, p, g, s, o) {
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, termPair{term.TermKey(pair.First), term.TermKey(pair.Second)})
	}
	slices.SortFunc(out, func(a, b termPair) int {
		return slices.Compare([]string{a.s, a.o}, []string{b.s, b.o})
	})
	return out
}

// relation computes the pairs of p from the definitions of SPARQL 1.1 §18.4,
// one operator at a time, over the given nodes. Literals are nodes like any
// other.
func relation(p paths.Path, triples []term.Triple, nodes []string) map[termPair]bool {
	out := map[termPair]bool{}
	compose := func(a, b map[termPair]bool) map[termPair]bool {
		r := map[termPair]bool{}
		for x := range a {
			for y := range b {
				if x.o == y.s {
					r[termPair{x.s, y.o}] = true
				}
			}
		}
		return r
	}
	switch p := p.(type) {
	case paths.URIRefPath:
		for _, tr := range triples {
			if tr.Predicate == p.URI {
				out[termPair{term.TermKey(tr.Subject), term.TermKey(tr.Object)}] = true
			}
		}
	case *paths.NegatedPath:
		for _, tr := range triples {
			if !slices.Contains(p.Excluded, tr.Predicate) {
				out[termPair{term.TermKey(tr.Subject), term.TermKey(tr.Object)}] = true
			}
		}
	case *paths.InvPath:
		for x := range relation(p.Arg, triples, nodes) {
			out[termPair{x.o, x.s}] = true
		}
	case *paths.AlternativePath:
		for _, a := range p.Args {
			maps.Copy(out, relation(a, triples, nodes))
		}
	case *paths.SequencePath:
		out = relation(p.Args[0], triples, nodes)
		for _, a := range p.Args[1:] {
			out = compose(out, relation(a, triples, nodes))
		}
	case *paths.MulPath:
		step := relation(p.Path, triples, nodes)
		maps.Copy(out, step)
		for n := -1; p.More && n != len(out); {
			n = len(out)
			maps.Copy(out, compose(out, step))
		}
		if p.Zero {
			for _, n := range nodes {
				out[termPair{n, n}] = true
			}
		}
	default:
		panic(fmt.Sprintf("unknown path %T", p))
	}
	return out
}

// Random paths and data, from fixed seeds, with few nodes and many literals:
// with each end open, an IRI or a literal, in the graph or not, a path must
// have the pairs its definition gives it. The store must not matter either:
// the pairs, repetitions included, are the same whether it is asked for
// reachability or not.
func TestPathsOverLiteralsMatchTheDefinition(t *testing.T) {
	n := uint64(1500)
	if testing.Short() {
		n = 300
	}
	fromLiteral, through := 0, 0
	for seed := range n {
		r := rand.New(rand.NewPCG(20261205, seed))
		iri := func() term.URIRef { return uri(fmt.Sprintf("n%d", r.IntN(3))) }
		literal := func() term.Term {
			return []term.Term{term.NewLiteral("x"), term.NewLiteral("x", term.WithLang("en")), term.NewLiteral(1)}[r.IntN(3)]
		}
		anyTerm := func() term.Term {
			if r.IntN(2) == 0 {
				return literal()
			}
			return iri()
		}
		pred := func() term.URIRef { return uri(fmt.Sprintf("p%d", r.IntN(2))) }

		g := graph.NewGraph()
		seen := map[string]bool{}
		var triples []term.Triple
		for range 1 + r.IntN(7) {
			tr := term.Triple{Subject: iri(), Predicate: pred(), Object: anyTerm()}
			k := term.TermKey(tr.Subject) + " " + term.TermKey(tr.Predicate) + " " + term.TermKey(tr.Object)
			if !seen[k] {
				seen[k] = true
				triples = append(triples, tr)
			}
			if err := g.Add(t.Context(), tr.Subject, tr.Predicate, tr.Object); err != nil {
				t.Fatal(err)
			}
		}
		local := graph.NewGraph(graph.WithStore(noReachStore{g.Store()}))

		var build func(depth int) paths.Path
		build = func(depth int) paths.Path {
			if depth == 0 {
				if r.IntN(5) == 0 {
					return paths.Negated(pred())
				}
				return paths.AsPath(pred())
			}
			sub := func() paths.Path { return build(r.IntN(depth)) }
			switch r.IntN(7) {
			case 0, 1:
				return paths.Inv(sub())
			case 2, 3:
				return paths.Sequence(sub(), sub())
			case 4:
				return paths.Alternative(sub(), sub())
			case 5:
				return paths.ZeroOrMore(sub())
			}
			if r.IntN(2) == 0 {
				return paths.ZeroOrOne(sub())
			}
			return paths.OneOrMore(sub())
		}

		for range 6 {
			p := build(3)
			var s, o term.Term
			if r.IntN(3) > 0 {
				s = anyTerm()
			}
			if r.IntN(2) == 0 {
				o = anyTerm()
			}

			// A zero-length path relates each node of the graph to itself,
			// and an end that is given to itself, in the graph or not.
			set := map[string]bool{}
			for _, tr := range triples {
				set[term.TermKey(tr.Subject)], set[term.TermKey(tr.Object)] = true, true
			}
			for _, end := range []term.Term{s, o} {
				if end != nil {
					set[term.TermKey(end)] = true
				}
			}
			want := map[termPair]bool{}
			for x := range relation(p, triples, slices.Collect(maps.Keys(set))) {
				if (s == nil || x.s == term.TermKey(s)) && (o == nil || x.o == term.TermKey(o)) {
					want[x] = true
				}
			}

			got := termPairs(t, t.Context(), p, g, s, o)
			gotSet := map[termPair]bool{}
			for _, x := range got {
				gotSet[x] = true
			}
			if !maps.Equal(gotSet, want) {
				t.Fatalf("seed %d: %#v from %v to %v over %v\ngot  %v\nwant %v", seed, p, s, o, triples, gotSet, want)
			}
			if pairs := termPairs(t, t.Context(), p, local, s, o); !slices.Equal(got, pairs) {
				t.Fatalf("seed %d: %#v from %v to %v over %v\npushed down %v\nlocal       %v", seed, p, s, o, triples, got, pairs)
			}
			if _, ok := s.(term.Literal); ok && len(want) > 0 {
				fromLiteral++
			}
			if _, ok := p.(*paths.SequencePath); ok && len(want) > 0 {
				through++
			}
		}
	}
	t.Logf("%d evaluations from a literal with pairs, %d sequences with pairs", fromLiteral, through)
	if fromLiteral < int(n)/4 || through < int(n)/4 {
		t.Error("the generator no longer exercises literals")
	}
}

// A traversal that can only go forward from a literal does not ask the store
// about it.
func TestLiteralStartDoesNotReadTheStoreForward(t *testing.T) {
	cs := &countingStore{MemoryStore: store.NewMemoryStore()}
	g := graph.NewGraph(graph.WithStore(cs))
	if err := g.Add(t.Context(), uri("a"), uri("p"), term.NewLiteral("x")); err != nil {
		t.Fatal(err)
	}
	p := paths.AsPath(uri("p"))
	x := term.NewLiteral("x")
	if got := termPairs(t, t.Context(), paths.OneOrMore(p), g, x, nil); len(got) != 0 || cs.calls != 0 {
		t.Errorf(`"x" p+ ?o: %v and %d Reachable calls, want neither`, got, cs.calls)
	}
	if got := termPairs(t, t.Context(), paths.OneOrMore(paths.Inv(p)), g, x, nil); len(got) != 1 || cs.calls != 1 {
		t.Errorf(`"x" (^p)+ ?o: %v and %d Reachable calls, want one pair and one call`, got, cs.calls)
	}
}

// A forward closure ends at a literal. Walking on from each one took about
// six allocations per pair; the pair itself takes about one.
func TestForwardClosureDoesNotWalkOnFromLiterals(t *testing.T) {
	const n = 500
	g := graph.NewGraph()
	for i := range n {
		if err := g.Add(t.Context(), uri("a"), uri("p"), term.NewLiteral(i)); err != nil {
			t.Fatal(err)
		}
	}
	local := graph.NewGraph(graph.WithStore(noReachStore{g.Store()}))
	allocs := testing.AllocsPerRun(5, func() {
		pairs := 0
		for _, err := range paths.OneOrMore(paths.AsPath(uri("p"))).Eval(t.Context(), local, uri("a"), nil) {
			if err != nil {
				t.Fatal(err)
			}
			pairs++
		}
		if pairs != n {
			t.Fatalf("%d pairs, want %d", pairs, n)
		}
	})
	if allocs > 2*n {
		t.Errorf("%.0f allocations for %d pairs, want at most %d", allocs, n, 2*n)
	}
}
