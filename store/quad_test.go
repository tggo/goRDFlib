package store_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sort"
	"testing"

	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/store/storetest"
	"github.com/tggo/goRDFlib/term"
)

func TestQuadStoreConformance(t *testing.T) {
	storetest.Run(t, storetest.Config{
		New: func(t *testing.T) store.Store { return store.NewQuadStore() },
	})
}

// TestQuadStoreAgreesWithMemoryStore runs random adds, removes and sets on a
// QuadStore and on a MemoryStore, and compares every pattern shape in every
// graph, and UnionGraph against the union of the MemoryStore's graphs, as it
// goes. A few graphs are large and most small, so both lookup routes of a
// graph (its members, or the union index filtered) are taken.
func TestQuadStoreAgreesWithMemoryStore(t *testing.T) {
	ctx := context.Background()
	r := rand.New(rand.NewPCG(9, 97))
	subj := make([]term.Subject, 10)
	pred := make([]term.URIRef, 3)
	obj := make([]term.Term, 10)
	for i := range pred {
		pred[i] = term.NewURIRefUnsafe(fmt.Sprintf("urn:p%d", i))
	}
	for i := range subj {
		subj[i] = term.NewURIRefUnsafe(fmt.Sprintf("urn:s%d", i))
		obj[i] = term.NewLiteral(fmt.Sprintf("o%d", i))
	}
	subj[9] = term.NewBNode("b")
	obj[0], obj[1], obj[2] = subj[0], subj[9], term.NewTripleTerm(subj[1], pred[0], subj[2])
	graphs := []term.Term{nil, store.DefaultGraph, term.NewBNode("g"), store.UnionGraph}
	for i := range 6 {
		graphs = append(graphs, term.NewURIRefUnsafe(fmt.Sprintf("urn:g%d", i)))
	}
	pickGraph := func() term.Term {
		// Graphs 4 and 5 (urn:g0, urn:g1) take most writes and get large.
		if r.IntN(3) == 0 {
			return graphs[4+r.IntN(2)]
		}
		return graphs[r.IntN(len(graphs))]
	}

	q, m := store.NewQuadStore(), store.NewMemoryStore()
	for step := range 3000 {
		g := pickGraph()
		tr := term.Triple{Subject: subj[r.IntN(len(subj))], Predicate: pred[r.IntN(len(pred))], Object: obj[r.IntN(len(obj))]}
		if store.IsUnionGraph(g) {
			if err := q.Add(ctx, tr, g); !errors.Is(err, store.ErrReadOnly) {
				t.Fatalf("step %d: Add to UnionGraph returned %v", step, err)
			}
			if err := q.Remove(ctx, term.TriplePattern{}, g); !errors.Is(err, store.ErrReadOnly) {
				t.Fatalf("step %d: Remove from UnionGraph returned %v", step, err)
			}
			if err := q.Set(ctx, tr, g); !errors.Is(err, store.ErrReadOnly) {
				t.Fatalf("step %d: Set in UnionGraph returned %v", step, err)
			}
			continue
		}
		var qe, me error
		switch op := r.IntN(10); {
		case op < 6 || step < 300:
			qe, me = q.Add(ctx, tr, g), m.Add(ctx, tr, g)
		case op < 9:
			p := randomPattern(r, tr)
			qe, me = q.Remove(ctx, p, g), m.Remove(ctx, p, g)
		default:
			qe, me = q.Set(ctx, tr, g), m.Set(ctx, tr, g)
		}
		if qe != nil || me != nil {
			t.Fatal(qe, me)
		}
		if step%23 != 0 {
			continue
		}
		for _, g := range graphs {
			for range 6 {
				p := randomPattern(r, term.Triple{Subject: subj[r.IntN(len(subj))], Predicate: pred[r.IntN(len(pred))], Object: obj[r.IntN(len(obj))]})
				want := memoryAnswer(t, m, p, g)
				got := quadKeys(t, q.Triples(ctx, p, g))
				if fmt.Sprint(got) != fmt.Sprint(want) {
					t.Fatalf("step %d, graph %v, pattern %v:\n got %v\nwant %v", step, g, p, got, want)
				}
				if n, _ := q.Count(ctx, p, g); n != len(want) {
					t.Fatalf("step %d, graph %v, pattern %v: Count %d, want %d", step, g, p, n, len(want))
				}
				n, err := q.Cardinality(ctx, p, g)
				switch {
				case !store.IsUnionGraph(g):
					if !errors.Is(err, store.ErrCardinalityUnknown) {
						t.Fatalf("step %d, graph %v: Cardinality answered (%d, %v), want ErrCardinalityUnknown", step, g, n, err)
					}
				case err != nil || n != len(want):
					t.Fatalf("step %d, pattern %v: union Cardinality (%d, %v), want %d", step, p, n, err, len(want))
				}
				if ok, _ := q.Exists(ctx, p, g); ok != (len(want) > 0) {
					t.Fatalf("step %d: Exists %v with %d matches", step, ok, len(want))
				}
			}
		}
		p := randomPattern(r, term.Triple{Subject: subj[r.IntN(len(subj))], Predicate: pred[r.IntN(len(pred))], Object: obj[r.IntN(len(obj))]})
		got, ok, err := q.GraphsWith(ctx, p, 1<<20)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		if g, w := sortedKeys(got), graphsWithMatch(t, m, p); fmt.Sprint(g) != fmt.Sprint(w) {
			t.Fatalf("step %d: GraphsWith(%v) %v, want %v", step, p, g, w)
		}
		if n, _ := q.Count(ctx, p, store.UnionGraph); n > 0 {
			if _, ok, _ := q.GraphsWith(ctx, p, n-1); ok {
				t.Fatalf("step %d: GraphsWith answered over %d matches with limit %d", step, n, n-1)
			}
		}
		if got, want := contextsOf(t, q.Contexts(ctx, nil)), contextsOf(t, m.Contexts(ctx, nil)); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("step %d: Contexts %v, want %v", step, got, want)
		}
		tr2 := term.Triple{Subject: subj[r.IntN(len(subj))], Predicate: pred[r.IntN(len(pred))], Object: obj[r.IntN(len(obj))]}
		if got, want := contextsOf(t, q.Contexts(ctx, &tr2)), contextsOf(t, m.Contexts(ctx, &tr2)); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("step %d: Contexts(%v) %v, want %v", step, tr2, got, want)
		}
	}
}

// memoryAnswer is what QuadStore must answer: the MemoryStore's graph, or
// for UnionGraph the set union of the MemoryStore's default and named graphs.
func memoryAnswer(t *testing.T, m *store.MemoryStore, p term.TriplePattern, g term.Term) []string {
	ctx := context.Background()
	if !store.IsUnionGraph(g) {
		return quadKeys(t, m.Triples(ctx, p, g))
	}
	set := map[string]bool{}
	for _, k := range quadKeys(t, m.Triples(ctx, p, nil)) {
		set[k] = true
	}
	for c, err := range m.Contexts(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range quadKeys(t, m.Triples(ctx, p, c)) {
			set[k] = true
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func randomPattern(r *rand.Rand, tr term.Triple) term.TriplePattern {
	var p term.TriplePattern
	if r.IntN(2) == 0 {
		p.Subject = tr.Subject
	}
	if r.IntN(2) == 0 {
		p.Predicate = &tr.Predicate
	}
	if r.IntN(2) == 0 {
		p.Object = tr.Object
	}
	return p
}

func quadKeys(t *testing.T, it store.TripleIterator) []string {
	out := []string{}
	for tr, err := range it {
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, term.TermKey(tr.Subject)+" "+term.TermKey(tr.Predicate)+" "+term.TermKey(tr.Object))
	}
	sort.Strings(out)
	return out
}

func contextsOf(t *testing.T, it store.TermIterator) []string {
	out := []string{}
	for c, err := range it {
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, term.TermKey(c))
	}
	sort.Strings(out)
	return out
}

// graphsWithMatch is the TermKeys of the MemoryStore's named graphs with a
// triple matching p.
func graphsWithMatch(t *testing.T, m *store.MemoryStore, p term.TriplePattern) []string {
	ctx := context.Background()
	out := []string{}
	for c, err := range m.Contexts(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		if ok, _ := m.Exists(ctx, p, c); ok {
			out = append(out, term.TermKey(c))
		}
	}
	sort.Strings(out)
	return out
}

func sortedKeys(set map[string]struct{}) []string {
	out := []string{}
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
