package store

import (
	"fmt"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tggo/goRDFlib/term"
)

// A write between two chunks of a read must not make the read skip or repeat
// a triple that no write touched. The stable triples are shaped to hit every
// index representation (singleton, small slice, promoted map); the churn
// triples share their subjects, predicates and objects, so writers fold,
// unfold, shrink and promote exactly the levels the readers are walking.
func testStableTriplesSurviveChurn(t *testing.T, s Store) {
	u := func(f string, i int) term.URIRef { return term.NewURIRefUnsafe(fmt.Sprintf("http://e/%s%d", f, i)) }
	ctx := t.Context()
	stable := map[string]term.Triple{}
	for i := range 400 {
		for _, tr := range []term.Triple{
			{Subject: u("s", i%7), Predicate: u("p", i%3), Object: u("o", i)},  // big levels
			{Subject: u("u", i), Predicate: u("p", 0), Object: u("o", i%5)},    // singleton subjects
			{Subject: u("w", i%40), Predicate: u("q", i%2), Object: u("x", i)}, // small slices
		} {
			s.Add(ctx, tr, nil)
			stable[term.TermKey(tr.Subject)+"|"+term.TermKey(tr.Predicate)+"|"+term.TermKey(tr.Object)] = tr
		}
	}
	var stop atomic.Bool
	var wg sync.WaitGroup
	for w := range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := rand.New(rand.NewPCG(uint64(w), 7))
			for !stop.Load() {
				tr := term.Triple{Subject: u("s", r.IntN(9)), Predicate: u("p", r.IntN(4)), Object: u("c", r.IntN(60))}
				if r.IntN(2) == 0 {
					tr = term.Triple{Subject: u("w", r.IntN(45)), Predicate: u("q", r.IntN(3)), Object: u("c", r.IntN(30))}
				}
				if r.IntN(2) == 0 {
					s.Add(ctx, tr, nil)
				} else {
					s.Remove(ctx, term.TriplePattern{Subject: tr.Subject, Predicate: &tr.Predicate, Object: tr.Object}, nil)
				}
			}
		}()
	}
	pats := []term.TriplePattern{{}}
	for i := range 7 {
		sub := u("s", i)
		pats = append(pats, term.TriplePattern{Subject: sub})
	}
	p0 := u("p", 0)
	q1 := u("q", 1)
	pats = append(pats, term.TriplePattern{Predicate: &p0}, term.TriplePattern{Predicate: &q1})
	for i := range 40 {
		w := u("w", i)
		pats = append(pats, term.TriplePattern{Subject: w}, term.TriplePattern{Subject: w, Predicate: &q1})
	}
	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		for _, pat := range pats {
			seen := map[string]int{}
			for tr, err := range s.Triples(ctx, pat, nil) {
				if err != nil {
					t.Fatal(err)
				}
				seen[term.TermKey(tr.Subject)+"|"+term.TermKey(tr.Predicate)+"|"+term.TermKey(tr.Object)]++
			}
			for k, tr := range stable {
				if !pat.Matches(tr) {
					continue
				}
				if seen[k] != 1 {
					stop.Store(true)
					wg.Wait()
					t.Fatalf("pattern %v: stable triple %s seen %d times", pat, k, seen[k])
				}
			}
		}
	}
	stop.Store(true)
	wg.Wait()
}

func TestMemoryStoreStableTriplesSurviveChurn(t *testing.T) {
	testStableTriplesSurviveChurn(t, NewMemoryStore())
}
func TestQuadStoreStableTriplesSurviveChurn(t *testing.T) {
	testStableTriplesSurviveChurn(t, NewQuadStore())
}
