package badgerstore

import (
	"fmt"
	"sync"
	"testing"

	"github.com/tggo/goRDFlib/term"
)

// Concurrent Set on one (subject, predicate) conflicts under Badger's
// optimistic transactions; every Set must still succeed (it retries).
func TestConcurrentSetSameKeySucceeds(t *testing.T) {
	s := newTestStore(t)
	const workers, each = 8, 200
	var wg sync.WaitGroup
	errs := make(chan error, workers*each)
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				tr := term.Triple{Subject: alice, Predicate: name, Object: term.NewLiteral(fmt.Sprintf("v-%d-%d", w, i))}
				if err := s.Set(t.Context(), tr, nil); err != nil {
					errs <- err
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	n := 0
	for err := range errs {
		if n++; n <= 3 {
			t.Errorf("Set: %v", err)
		}
	}
	if n > 0 {
		t.Fatalf("%d of %d Sets failed", n, workers*each)
	}
	// Set replaces: exactly one object is left.
	if got, _ := s.Len(t.Context(), nil); got != 1 {
		t.Errorf("Len = %d, want 1 (Set replaces)", got)
	}
}

// Removing more triples than one Badger transaction holds used to fail with
// ErrTxnTooBig and delete nothing.
func TestRemoveMoreThanOneTransactionHolds(t *testing.T) {
	s := newTestStore(t)
	const n = 40000
	quads := make([]term.Quad, n)
	for i := range quads {
		quads[i] = term.Quad{Triple: term.Triple{
			Subject:   term.NewURIRefUnsafe(fmt.Sprintf("http://example.org/s%d", i)),
			Predicate: name,
			Object:    term.NewLiteral(fmt.Sprintf("value %d", i)),
		}, Graph: graph1}
	}
	if err := s.AddN(t.Context(), quads); err != nil {
		t.Fatalf("AddN: %v", err)
	}
	if err := s.Remove(t.Context(), term.TriplePattern{}, graph1); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if got, _ := s.Len(t.Context(), graph1); got != 0 {
		t.Errorf("Len after Remove = %d, want 0", got)
	}
	// All three indexes are empty: a lookup by object and by predicate find nothing.
	p := name
	for tr, err := range s.Triples(t.Context(), term.TriplePattern{Predicate: &p}, graph1) {
		t.Fatalf("predicate index still holds %v (err %v)", tr, err)
	}
	for tr, err := range s.Triples(t.Context(), term.TriplePattern{Object: term.NewLiteral("value 7")}, graph1) {
		t.Fatalf("object index still holds %v (err %v)", tr, err)
	}
	for c, err := range s.Contexts(t.Context(), nil) {
		t.Fatalf("Contexts still lists %v (err %v)", c, err)
	}
}
