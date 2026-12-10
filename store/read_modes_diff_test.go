package store

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"testing"

	"github.com/tggo/goRDFlib/term"
)

// The default (chunked) read and WithAtomicReads must answer the same when no
// writer runs concurrently: same multiset for Triples, same size and a subset
// for TriplesWithLimit (the order of a match is unspecified), whatever the
// batch boundaries of the chunked read fall on. A seeded random mix of adds,
// removes and patterns, over a universe small enough that many patterns match
// more triples than one batch holds.
func TestChunkedAndAtomicReadsAgree(t *testing.T) {
	u := func(f string, i int) term.URIRef { return term.NewURIRefUnsafe(fmt.Sprintf("http://e/%s%d", f, i)) }
	graphs := []term.Term{nil, u("g", 0), u("g", 1), term.NewBNode()}
	for seed := range uint64(6) {
		r := rand.New(rand.NewPCG(seed, 99))
		type pair struct {
			name          string
			chunked, atom Store
			supportsUnion bool
		}
		pairs := []pair{
			{"memory", NewMemoryStore(), NewMemoryStore(WithAtomicReads()), false},
			{"quad", NewQuadStore(), NewQuadStore(WithAtomicReads()), true},
		}
		randTriple := func() term.Triple {
			return term.Triple{Subject: u("s", r.IntN(30)), Predicate: u("p", r.IntN(6)), Object: u("o", r.IntN(40))}
		}
		randPattern := func() term.TriplePattern {
			var p term.TriplePattern
			if r.IntN(10) < 4 {
				p.Subject = u("s", r.IntN(30))
			}
			if r.IntN(10) < 4 {
				pr := u("p", r.IntN(6))
				p.Predicate = &pr
			}
			if r.IntN(10) < 4 {
				p.Object = u("o", r.IntN(40))
			}
			return p
		}
		key := func(tr term.Triple) string {
			return term.TermKey(tr.Subject) + "|" + term.TermKey(tr.Predicate) + "|" + term.TermKey(tr.Object)
		}
		collect := func(it TripleIterator) map[string]int {
			m := map[string]int{}
			for tr, err := range it {
				if err != nil {
					t.Fatal(err)
				}
				m[key(tr)]++
			}
			return m
		}
		for step := range 4000 {
			g := graphs[r.IntN(len(graphs))]
			for _, p := range pairs {
				switch r.IntN(10) {
				case 0, 1, 2, 3, 4, 5:
					tr := randTriple()
					p.chunked.Add(t.Context(), tr, g)
					p.atom.Add(t.Context(), tr, g)
				case 6:
					pat := randPattern()
					p.chunked.Remove(t.Context(), pat, g)
					p.atom.Remove(t.Context(), pat, g)
				}
			}
			// The same random draws feed both stores, so draw once per step.
			if step%8 != 0 {
				continue
			}
			pat, limit, offset := randPattern(), r.IntN(300)-20, r.IntN(60)-5
			for _, p := range pairs {
				ctxs := append([]term.Term{}, graphs...)
				if p.supportsUnion {
					ctxs = append(ctxs, UnionGraph)
				}
				for _, g := range ctxs {
					want := collect(p.atom.Triples(t.Context(), pat, g))
					got := collect(p.chunked.Triples(t.Context(), pat, g))
					if !maps.Equal(want, got) {
						t.Fatalf("seed %d step %d %s graph %v pattern %v: chunked read differs from atomic (%d vs %d triples)", seed, step, p.name, g, pat, len(got), len(want))
					}
					lw, lg := p.atom.(interface {
						TriplesWithLimit(ctx2 context.Context, pattern term.TriplePattern, graph term.Term, limit, offset int) TripleIterator
					}), p.chunked.(interface {
						TriplesWithLimit(ctx2 context.Context, pattern term.TriplePattern, graph term.Term, limit, offset int) TripleIterator
					})
					a := collect(lw.TriplesWithLimit(t.Context(), pat, g, limit, offset))
					c := collect(lg.TriplesWithLimit(t.Context(), pat, g, limit, offset))
					na, nc := 0, 0
					for _, v := range a {
						na += v
					}
					for k, v := range c {
						nc += v
						if want[k] != 1 || v != 1 {
							t.Fatalf("seed %d step %d %s: limited chunked read yielded %s x%d, full answer has %d", seed, step, p.name, k, v, want[k])
						}
					}
					if na != nc {
						t.Fatalf("seed %d step %d %s graph %v limit %d offset %d: chunked yielded %d, atomic %d", seed, step, p.name, g, limit, offset, nc, na)
					}
				}
			}
		}
	}
}

// WithAtomicReads is a snapshot: a write from another goroutine waits for the
// loop to end, so the loop never sees it. (The default read lets it in, which
// is what the churn test covers.)
func TestAtomicReadsAreASnapshot(t *testing.T) {
	for name, s := range map[string]Store{"memory": NewMemoryStore(WithAtomicReads()), "quad": NewQuadStore(WithAtomicReads())} {
		u := func(i int) term.URIRef { return term.NewURIRefUnsafe(fmt.Sprintf("http://e/n%d", i)) }
		p := u(1000)
		for i := range 500 {
			s.Add(t.Context(), term.Triple{Subject: u(i), Predicate: p, Object: u(i)}, nil)
		}
		written := make(chan struct{})
		n := 0
		for range s.Triples(t.Context(), term.TriplePattern{}, nil) {
			if n == 0 {
				go func() {
					s.Add(t.Context(), term.Triple{Subject: u(9999), Predicate: p, Object: u(9999)}, nil)
					close(written)
				}()
			}
			n++
			select {
			case <-written:
				t.Fatalf("%s: a write finished while the loop held the read lock", name)
			default:
			}
		}
		<-written
		if n != 500 {
			t.Errorf("%s: loop saw %d triples, want the 500 there when it began", name, n)
		}
	}
}
