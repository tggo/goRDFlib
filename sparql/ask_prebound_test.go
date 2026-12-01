package sparql

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/term"
)

// plainStore hides the optional interfaces of the store it embeds, so nothing
// is pushed down to it: the plain evaluation the ASK shortcut must agree with.
type plainStore struct{ store.Store }

// existsSpy counts the calls to Exists of a MemoryStore.
type existsSpy struct {
	*store.MemoryStore
	calls int
}

func (s *existsSpy) Exists(ctx context.Context, p term.TriplePattern, g term.Term) (bool, error) {
	s.calls++
	return s.MemoryStore.Exists(ctx, p, g)
}

func evalAsk(t *testing.T, g *graph.Graph, q string, pre map[string]term.Term) bool {
	t.Helper()
	pq, err := Parse("PREFIX ex: <http://example.org/>\n" + q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	res, err := EvalQuery(g, pq, pre)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return res.AskResult
}

// An ASK over a single triple pattern is answered from the store, which knows
// nothing of the initial bindings: with ?s bound to a node that has no match,
// it answered true as soon as any other node had one. The COUNT and LIMIT
// shortcuts had the same bug (TestCountPushdownRespectsBindingsAndUnboundVars,
// TestLimitOverSinglePatternHonoursInitialBindings).
func TestAskHonoursInitialBindings(t *testing.T) {
	ex := func(s string) term.URIRef { return term.NewURIRefUnsafe("http://example.org/" + s) }
	known, unknown := term.NewBNode("known"), term.NewBNode("unknown")
	one, two := term.NewLiteral(1), term.NewLiteral(2)
	triples := []term.Triple{
		{Subject: ex("a"), Predicate: ex("size"), Object: one},
		{Subject: ex("b"), Predicate: ex("size"), Object: two},
		{Subject: ex("a"), Predicate: ex("knows"), Object: ex("a")},
		{Subject: ex("a"), Predicate: ex("knows"), Object: ex("b")},
		{Subject: known, Predicate: ex("size"), Object: one},
	}
	fill := func(s store.Store, ts []term.Triple) store.Store {
		g := graph.NewGraph(graph.WithStore(s))
		for _, tr := range ts {
			if err := g.Add(t.Context(), tr.Subject, tr.Predicate, tr.Object); err != nil {
				t.Fatal(err)
			}
		}
		return s
	}
	stores := map[string]store.Store{
		"memory": fill(store.NewMemoryStore(), triples),
		// The base and the overlay each hold some of the triples.
		"overlay": store.NewUnion(fill(store.NewMemoryStore(), triples[:2]), fill(store.NewMemoryStore(), triples[2:])),
	}
	bind := func(v string, val term.Term) map[string]term.Term { return map[string]term.Term{v: val} }

	for _, tc := range []struct {
		name, q string
		pre     map[string]term.Term
		want    bool
	}{
		{"bound subject, match", `ASK { ?s ex:size 1 }`, bind("s", ex("a")), true},
		{"bound subject, no match", `ASK { ?s ex:size 1 }`, bind("s", ex("b")), false},
		{"bound object, match", `ASK { ex:a ex:size ?o }`, bind("o", one), true},
		{"bound object, no match", `ASK { ex:a ex:size ?o }`, bind("o", two), false},
		{"bound predicate, match", `ASK { ex:a ?p ex:b }`, bind("p", ex("knows")), true},
		{"bound predicate, no match", `ASK { ex:a ?p ex:b }`, bind("p", ex("size")), false},
		{"bound subject and object, match", `ASK { ?s ex:size ?o }`, map[string]term.Term{"s": ex("b"), "o": two}, true},
		{"bound subject and object, no match", `ASK { ?s ex:size ?o }`, map[string]term.Term{"s": ex("b"), "o": one}, false},
		{"bound blank node, match", `ASK { ?s ex:size 1 }`, bind("s", known), true},
		{"bound blank node, no match", `ASK { ?s ex:size 1 }`, bind("s", unknown), false},
		{"literal bound to the subject", `ASK { ?s ex:size 1 }`, bind("s", one), false},
		{"literal bound to the predicate", `ASK { ex:a ?p ex:b }`, bind("p", one), false},
		{"variable used twice and bound, match", `ASK { ?x ex:knows ?x }`, bind("x", ex("a")), true},
		{"variable used twice and bound, no match", `ASK { ?x ex:knows ?x }`, bind("x", ex("b")), false},
		{"bound variable not in the pattern, match", `ASK { ?s ex:size 1 }`, bind("other", ex("b")), true},
		{"bound variable not in the pattern, no match", `ASK { ?s ex:size 3 }`, bind("other", ex("b")), false},
		{"no bindings, match", `ASK { ?s ex:size 1 }`, nil, true},
		{"no bindings, no match", `ASK { ?s ex:size 3 }`, nil, false},
		{"empty bindings, match", `ASK { ?s ex:size 1 }`, map[string]term.Term{}, true},
		{"variable used twice, match", `ASK { ?x ex:knows ?x }`, nil, true},
		{"variable used twice, no match", `ASK { ?x ex:size ?x }`, nil, false},
	} {
		for name, st := range stores {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				if got := evalAsk(t, graph.NewGraph(graph.WithStore(st)), tc.q, tc.pre); got != tc.want {
					t.Errorf("%s with %v = %v, want %v", tc.q, tc.pre, got, tc.want)
				}
			})
		}
	}
}

// Without initial bindings the store still answers; with them it is not asked,
// since the pattern has been evaluated with them by then.
func TestAskShortcutIsForNoBindingsOnly(t *testing.T) {
	a := term.NewURIRefUnsafe("http://example.org/a")
	for name, tc := range map[string]struct {
		pre  map[string]term.Term
		want int
	}{
		"no bindings": {nil, 1},
		"bindings":    {map[string]term.Term{"s": a}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			spy := &existsSpy{MemoryStore: store.NewMemoryStore()}
			g := graph.NewGraph(graph.WithStore(spy))
			if err := g.Add(t.Context(), a, term.NewURIRefUnsafe("http://example.org/size"), term.NewLiteral(1)); err != nil {
				t.Fatal(err)
			}
			if !evalAsk(t, g, `ASK { ?s ex:size 1 }`, tc.pre) {
				t.Error("ASK = false, want true")
			}
			if spy.calls != tc.want {
				t.Errorf("Exists was called %d times, want %d", spy.calls, tc.want)
			}
		})
	}
}

// ASK is true exactly when the same pattern has a solution. Random patterns,
// data and initial bindings, from fixed seeds: ASK must agree with whether
// SELECT * returns a row, over a store that takes the shortcut, over an
// overlay, and over a store that has none (the shortcut off).
func TestAskAgreesWithSelect(t *testing.T) {
	n := uint64(3000)
	if testing.Short() {
		n = 500
	}
	ctx := t.Context()
	// How many queries are a single triple pattern, the kind the shortcut is
	// for. With a bound variable and no match, it could answer true.
	boundTrue, boundFalse, unbound := 0, 0, 0
	for seed := range n {
		r := rand.New(rand.NewPCG(20261201, seed))
		pick := func(xs ...string) string { return xs[r.IntN(len(xs))] }
		iri := func() term.URIRef { return term.NewURIRefUnsafe(fmt.Sprintf("http://example.org/n%d", r.IntN(3))) }
		bnodes := []term.BNode{term.NewBNode("x0"), term.NewBNode("x1")}
		value := func() term.Term {
			switch r.IntN(5) {
			case 0:
				return term.NewLiteral(r.IntN(2))
			case 1:
				return bnodes[r.IntN(2)]
			}
			return iri()
		}

		memory, base, over := store.NewMemoryStore(), store.NewMemoryStore(), store.NewMemoryStore()
		all := graph.NewGraph(graph.WithStore(memory))
		layers := []*graph.Graph{graph.NewGraph(graph.WithStore(base)), graph.NewGraph(graph.WithStore(over))}
		for range 4 + r.IntN(16) { // dense enough for a bound value to match often
			var s term.Subject = iri()
			if r.IntN(4) == 0 {
				s = bnodes[r.IntN(2)]
			}
			p, o := iri(), value()
			for _, g := range []*graph.Graph{all, layers[r.IntN(2)]} {
				if err := g.Add(ctx, s, p, o); err != nil {
					t.Fatal(err)
				}
			}
		}
		graphs := map[string]*graph.Graph{
			"memory":  all,
			"overlay": graph.NewGraph(graph.WithStore(store.NewUnion(base, over))),
			"plain":   graph.NewGraph(graph.WithStore(plainStore{memory})),
		}

		node := func() string { return pick("?x", "?y", "?z", "?x", "?y", "ex:n0", "ex:n1") }
		pattern := func() string {
			return node() + " " + node() + " " + pick(node(), node(), "0", "1") + " . "
		}
		body, single := pattern(), false
		switch r.IntN(10) {
		case 0:
			body += pattern()
		case 1:
			body += "FILTER (" + pick("?x = ex:n0", "!BOUND(?y)", "isLiteral(?z)") + ") "
		case 2:
			body += "OPTIONAL { " + pattern() + "} "
		case 3:
			body = "{ " + body + "} UNION { " + pattern() + "} "
		case 4:
			body += "VALUES ?x { ex:n0 ex:n1 } "
		case 5:
			body = node() + " " + pick("ex:n0+", "^ex:n1", "ex:n0/ex:n1") + " " + node() + " . "
		default:
			single = true
		}
		pre := map[string]term.Term{}
		uses := false
		for _, v := range []string{"x", "y", "z"} {
			if r.IntN(3) == 0 {
				pre[v] = value()
				uses = uses || strings.Contains(body, "?"+v)
			}
		}

		sel, err := Parse("PREFIX ex: <http://example.org/>\nSELECT * { " + body + "}")
		if err != nil {
			t.Fatalf("seed %d: %s: %v", seed, body, err)
		}
		res, err := EvalQuery(graphs["plain"], sel, pre)
		if err != nil {
			t.Fatalf("seed %d: %s: %v", seed, body, err)
		}
		want := len(res.Bindings) > 0
		switch {
		case single && uses && want:
			boundTrue++
		case single && uses:
			boundFalse++
		case single:
			unbound++
		}
		for name, g := range graphs {
			if got := evalAsk(t, g, "ASK { "+body+"}", pre); got != want {
				t.Errorf("seed %d, %s: ASK { %s} with %v = %v, but SELECT returns %d rows", seed, name, body, pre, got, len(res.Bindings))
			}
		}
	}
	t.Logf("single patterns: %d with a bound variable and a match, %d with one and no match, %d without one", boundTrue, boundFalse, unbound)
	if least := int(n / 50); boundTrue < least || boundFalse < least || unbound < least {
		t.Error("the generator no longer exercises the shortcut")
	}
}
