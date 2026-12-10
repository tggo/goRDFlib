// Regression test for RDFLIB-1: the default (chunked) read must not hold the
// read lock while it yields. A regression makes the nested read hang; the
// test turns that into a failure after a timeout instead of a stuck binary.
// A store made WithAtomicReads holds the lock on purpose and is not tested
// here, because it would hang.

package store

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/tggo/goRDFlib/term"
)

// Store.Triples holds the read lock while it yields. A read made inside the
// loop takes the lock again, and sync.RWMutex parks a new reader behind a
// waiting writer: the writer waits for the outer read, the outer read for the
// nested one. RDFLIB-1.
//
// The test builds that interleaving deterministically: the outer iterator is
// inside its loop, a writer is started and given time to queue, then the
// nested read is made. It runs the readers in goroutines so that a hang is a
// failure after a timeout and not a stuck test binary.
func nestedReadWithQueuedWriter(t *testing.T, s Store, add func(term.Triple), nested func(yield func(term.Triple, error) bool)) {
	t.Helper()
	ctx := t.Context()
	u := func(i int) term.URIRef { return term.NewURIRefUnsafe(fmt.Sprintf("http://example.org/n%d", i)) }
	p := term.NewURIRefUnsafe("http://example.org/p")
	for i := range 4 {
		add(term.Triple{Subject: u(i), Predicate: p, Object: u(i + 1)})
	}

	inside := make(chan struct{})
	release := make(chan struct{})
	done := make(chan int, 1)
	go func() {
		n := 0
		for _, err := range s.Triples(ctx, term.TriplePattern{}, nil) {
			if err != nil {
				t.Error(err)
				break
			}
			if n == 0 {
				close(inside)
				<-release // the writer queues now
			}
			// A nested read, as a join, a path step or a Graph.Intersection makes.
			nested(func(term.Triple, error) bool { n++; return true })
		}
		done <- n
	}()
	<-inside

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		add(term.Triple{Subject: u(100), Predicate: p, Object: u(101)}) // queues behind the outer read
	}()
	time.Sleep(100 * time.Millisecond)
	close(release)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("nested read hung behind a waiting writer (deadlock)")
	}
	wg.Wait()
}

func TestMemoryStoreNestedReadWithWaitingWriter(t *testing.T) {
	s := NewMemoryStore()
	nestedReadWithQueuedWriter(t, s,
		func(tr term.Triple) { s.Add(t.Context(), tr, nil) },
		func(yield func(term.Triple, error) bool) { s.Triples(t.Context(), term.TriplePattern{}, nil)(yield) })
}

func TestQuadStoreNestedReadWithWaitingWriter(t *testing.T) {
	s := NewQuadStore()
	nestedReadWithQueuedWriter(t, s,
		func(tr term.Triple) { s.Add(t.Context(), tr, nil) },
		func(yield func(term.Triple, error) bool) { s.Triples(t.Context(), term.TriplePattern{}, nil)(yield) })
}
