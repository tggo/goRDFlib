package paths_test

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/paths"
	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/term"
)

// uncomparableStore is a store that cannot be a map key: it is used as a
// value, and it holds a slice.
type uncomparableStore struct {
	*countingStore
	_ []string
}

// uncomparableFieldStore is one too, but only its value tells: its type is
// comparable, and the field holds a slice.
type uncomparableFieldStore struct {
	*countingStore
	field any
}

// localStore hides the optional interfaces of the store it embeds, so paths
// are traversed locally and no answer is cached.
type localStore struct{ store.Store }

// pairsOf returns the pairs of a path evaluation, sorted.
func pairsOf(t *testing.T, ctx context.Context, p paths.Path, g *graph.Graph, s term.Subject, o term.Term) []string {
	t.Helper()
	var out []string
	for pair, err := range p.Eval(ctx, g, s, o) {
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, pair.First.N3()+" "+pair.Second.N3())
	}
	slices.Sort(out)
	return out
}

func addAll(t *testing.T, g *graph.Graph, triples ...term.Triple) *graph.Graph {
	t.Helper()
	for _, tr := range triples {
		if err := g.Add(t.Context(), tr.Subject, tr.Predicate, tr.Object); err != nil {
			t.Fatal(err)
		}
	}
	return g
}

// Graphs in separate stores usually have the same identifier
// (store.DefaultGraph). Under one cache, the second graph was answered from
// the data of the first.
func TestReachabilityCacheKeepsStoresApart(t *testing.T) {
	edge := func(o string) term.Triple {
		return term.Triple{Subject: uri("a"), Predicate: uri("p"), Object: uri(o)}
	}
	back := func(s string) term.Triple {
		return term.Triple{Subject: uri(s), Predicate: uri("p"), Object: uri("z")}
	}
	for name, newGraph := range map[string]func(*testing.T, ...term.Triple) *graph.Graph{
		"default identifier": func(t *testing.T, ts ...term.Triple) *graph.Graph {
			return addAll(t, graph.NewGraph(), ts...)
		},
		"same identifier": func(t *testing.T, ts ...term.Triple) *graph.Graph {
			return addAll(t, graph.NewGraph(graph.WithIdentifier(uri("g"))), ts...)
		},
		"union stores": func(t *testing.T, ts ...term.Triple) *graph.Graph {
			base := addAll(t, graph.NewGraph(), ts...)
			return graph.NewGraph(graph.WithStore(store.NewUnion(base.Store(), store.NewMemoryStore())))
		},
		"uncomparable stores": func(t *testing.T, ts ...term.Triple) *graph.Graph {
			cs := &countingStore{MemoryStore: store.NewMemoryStore()}
			return addAll(t, graph.NewGraph(graph.WithStore(uncomparableStore{countingStore: cs})), ts...)
		},
		"uncomparable stores of a comparable type": func(t *testing.T, ts ...term.Triple) *graph.Graph {
			cs := &countingStore{MemoryStore: store.NewMemoryStore()}
			return addAll(t, graph.NewGraph(graph.WithStore(uncomparableFieldStore{cs, []string{}})), ts...)
		},
	} {
		t.Run(name, func(t *testing.T) {
			g1 := newGraph(t, edge("b"), back("y1"))
			g2 := newGraph(t, edge("c"), back("y2"))
			for _, tc := range []struct {
				name string
				s    term.Subject
				o    term.Term
			}{
				{"subject bound", uri("a"), nil},
				{"object bound", nil, uri("z")},
				{"both bound, in the first graph", uri("a"), uri("b")},
				{"both bound, in the second graph", uri("a"), uri("c")},
			} {
				for _, p := range []paths.Path{paths.OneOrMore(paths.AsPath(uri("p"))), paths.ZeroOrMore(paths.AsPath(uri("p")))} {
					ctx := paths.WithReachabilityCache(t.Context())
					for i, g := range []*graph.Graph{g1, g2, g1} {
						got := pairsOf(t, ctx, p, g, tc.s, tc.o)
						// Without a shared cache, each Eval asks its own store.
						if want := pairsOf(t, t.Context(), p, g, tc.s, tc.o); !slices.Equal(got, want) {
							t.Errorf("%s, evaluation %d: got %v, want %v", tc.name, i+1, got, want)
						}
					}
				}
			}
		})
	}
}

// What the cache is for must survive: graphs over one store share an answer,
// one store's graphs stay apart, and a store that cannot be a map key is
// still asked once per graph.
func TestReachabilityCacheSharesWithinAStore(t *testing.T) {
	p := paths.OneOrMore(paths.AsPath(uri("p")))
	edge := term.Triple{Subject: uri("a"), Predicate: uri("p"), Object: uri("b")}
	counting := func() *countingStore { return &countingStore{MemoryStore: store.NewMemoryStore()} }

	t.Run("two graphs over one store and identifier", func(t *testing.T) {
		cs := counting()
		g1 := addAll(t, graph.NewGraph(graph.WithStore(cs)), edge)
		g2 := graph.NewGraph(graph.WithStore(cs))
		ctx := paths.WithReachabilityCache(t.Context())
		for _, g := range []*graph.Graph{g1, g2, g1} {
			if got := pairsOf(t, ctx, p, g, uri("a"), nil); len(got) != 1 {
				t.Errorf("got %v, want one pair", got)
			}
		}
		if cs.calls != 1 {
			t.Errorf("Reachable called %d times, want 1", cs.calls)
		}
	})

	t.Run("two graphs with their own identifiers in one store", func(t *testing.T) {
		cs := counting()
		g1 := addAll(t, graph.NewGraph(graph.WithStore(cs), graph.WithIdentifier(uri("g1"))), edge)
		g2 := graph.NewGraph(graph.WithStore(cs), graph.WithIdentifier(uri("g2")))
		ctx := paths.WithReachabilityCache(t.Context())
		if got := pairsOf(t, ctx, p, g1, uri("a"), nil); len(got) != 1 {
			t.Errorf("first graph: got %v, want one pair", got)
		}
		if got := pairsOf(t, ctx, p, g2, uri("a"), nil); len(got) != 0 {
			t.Errorf("second graph: got %v, want none", got)
		}
		if cs.calls != 2 {
			t.Errorf("Reachable called %d times, want 2", cs.calls)
		}
	})

	t.Run("a store that cannot be a map key", func(t *testing.T) {
		cs := counting()
		g := addAll(t, graph.NewGraph(graph.WithStore(uncomparableStore{countingStore: cs})), edge)
		ctx := paths.WithReachabilityCache(t.Context())
		for range 3 {
			if got := pairsOf(t, ctx, p, g, uri("a"), nil); len(got) != 1 {
				t.Errorf("got %v, want one pair", got)
			}
		}
		if cs.calls != 1 {
			t.Errorf("Reachable called %d times, want 1", cs.calls)
		}
	})
}

// Random paths over random graphs, from fixed seeds: one cache shared by every
// evaluation must give the pairs that a cache per evaluation gives, and those
// of a local traversal, which uses none. The graphs share stores and
// identifiers at random.
func TestReachabilityCacheDoesNotChangeAnswers(t *testing.T) {
	n := uint64(400)
	if testing.Short() {
		n = 100
	}
	nonEmpty, collisions := 0, 0
	for seed := range n {
		r := rand.New(rand.NewPCG(20261202, seed))
		node := func() term.URIRef { return uri(fmt.Sprintf("n%d", r.IntN(5))) }
		pred := func() term.URIRef { return uri(fmt.Sprintf("p%d", r.IntN(2))) }

		type pair struct{ pushed, local *graph.Graph }
		var graphs []pair
		// A union is read-only: its triples go into base.
		type source struct{ store, base store.Store }
		var sources []source
		seen := map[string]store.Store{} // identifier -> the last base it was used with
		for range 2 + r.IntN(3) {
			if len(sources) == 0 || r.IntN(3) > 0 {
				ms := store.NewMemoryStore()
				src := source{ms, ms}
				switch r.IntN(4) {
				case 0:
					src.store = store.NewUnion(ms, store.NewMemoryStore())
				case 1:
					src.store = uncomparableStore{countingStore: &countingStore{MemoryStore: ms}}
				}
				sources = append(sources, src)
			}
			k := r.IntN(len(sources))
			if r.IntN(2) == 0 {
				k = len(sources) - 1
			}
			src := sources[k]
			opts := []graph.GraphOption{}
			id := ""
			if r.IntN(2) == 0 {
				id = fmt.Sprintf("g%d", r.IntN(2))
				opts = append(opts, graph.WithIdentifier(uri(id)))
			}
			over := func(s store.Store) *graph.Graph {
				return graph.NewGraph(append(slices.Clone(opts), graph.WithStore(s))...)
			}
			base := over(src.base)
			for range r.IntN(8) {
				var o term.Term = node()
				if r.IntN(6) == 0 {
					o = term.NewLiteral(r.IntN(2))
				}
				addAll(t, base, term.Triple{Subject: node(), Predicate: pred(), Object: o})
			}
			if prev, ok := seen[id]; ok && prev != src.base {
				collisions++
			}
			seen[id] = src.base
			graphs = append(graphs, pair{over(src.store), over(localStore{src.store})})
		}

		step := func() paths.Path {
			switch r.IntN(5) {
			case 0:
				return paths.Inv(paths.AsPath(pred()))
			case 1:
				return paths.Alternative(paths.AsPath(uri("p0")), paths.AsPath(uri("p1")))
			case 2:
				return paths.Negated(pred())
			}
			return paths.AsPath(pred())
		}
		shared := paths.WithReachabilityCache(t.Context())
		for range 25 {
			var p paths.Path = paths.OneOrMore(step())
			if r.IntN(2) == 0 {
				p = paths.ZeroOrMore(step())
			}
			if r.IntN(4) == 0 {
				p = paths.Sequence(step(), p)
			}
			var s term.Subject
			var o term.Term
			switch r.IntN(4) {
			case 0:
				s, o = node(), node()
			case 1:
				o = node()
			case 2, 3:
				s = node()
			}
			i := r.IntN(len(graphs))
			got := pairsOf(t, shared, p, graphs[i].pushed, s, o)
			if want := pairsOf(t, t.Context(), p, graphs[i].pushed, s, o); !slices.Equal(got, want) {
				t.Fatalf("seed %d, graph %d, %v %v: shared cache %v, own cache %v", seed, i, s, o, got, want)
			}
			if want := pairsOf(t, t.Context(), p, graphs[i].local, s, o); !slices.Equal(got, want) {
				t.Fatalf("seed %d, graph %d, %v %v: shared cache %v, local traversal %v", seed, i, s, o, got, want)
			}
			if len(got) > 0 {
				nonEmpty++
			}
		}
	}
	t.Logf("%d evaluations with pairs, %d graphs with the identifier of a graph in another store", nonEmpty, collisions)
	if nonEmpty < int(n) || collisions < int(n)/4 {
		t.Error("the generator no longer exercises the cache")
	}
}
