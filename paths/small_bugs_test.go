package paths_test

import (
	"context"
	"errors"
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/paths"
	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/term"
)

// cancelingStore cancels the caller's context inside Reachable and returns
// the context's error, like a backend whose request was cut short.
type cancelingStore struct {
	*store.MemoryStore
	cancel  context.CancelFunc
	triples int // Triples calls: the local walk's reads
}

func (c *cancelingStore) Triples(ctx context.Context, pattern term.TriplePattern, graph term.Term) store.TripleIterator {
	c.triples++
	return c.MemoryStore.Triples(ctx, pattern, graph)
}

func (c *cancelingStore) Reachable(ctx context.Context, _ store.ReachabilityQuery) ([]term.Term, error) {
	c.cancel()
	return nil, ctx.Err()
}

// A Reachable that failed because the context ended must end the traversal.
// It used to fall back to the local walk, which read the store once more with
// a done context and could return pairs on a cancelled evaluation.
func TestPushdownContextErrorEndsTheTraversal(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cs := &cancelingStore{MemoryStore: store.NewMemoryStore(), cancel: cancel}
	g := reachGraph(cs)

	n := 0
	var gotErr error
	for _, err := range paths.OneOrMore(paths.AsPath(uri("p"))).Eval(ctx, g, uri("a"), nil) {
		if err != nil {
			gotErr = err
			break
		}
		n++
	}
	if cs.triples != 0 {
		t.Errorf("%d store reads after the context ended: the local walk ran", cs.triples)
	}
	if !errors.Is(gotErr, context.Canceled) || n != 0 {
		t.Errorf("got %d pairs and error %v; want 0 pairs and context.Canceled", n, gotErr)
	}
}

// A pushed-down Reachable is one step: it must show in WithStepsUsed even
// when it yields no pair, or a probe over such a store is free.
func TestPushdownChargesOneStep(t *testing.T) {
	g := reachGraph(store.NewMemoryStore())
	used := 0
	ctx := paths.WithStepsUsed(t.Context(), &used)
	// e has no outgoing p edge: nothing is emitted, so only the Reachable
	// call itself can be charged.
	for _, err := range paths.OneOrMore(paths.AsPath(uri("p"))).Eval(ctx, g, uri("e"), nil) {
		if err != nil {
			t.Fatal(err)
		}
	}
	if used != 1 {
		t.Errorf("steps used = %d, want 1 for the Reachable call", used)
	}
}

// Blank node labels may contain the separator the pair keys used.
func TestMulPathPairKeysDoNotCollide(t *testing.T) {
	ctx := t.Context()
	// Hide the store's Reachable so the walk is local and unbound.
	g := graph.NewGraph(graph.WithStore(struct{ store.Store }{store.NewMemoryStore()}))
	p := uri("p")
	// "B:x" + "|" + "B:y|B:z" == "B:x|B:y" + "|" + "B:z" under a "|" join.
	g.Add(ctx, term.NewBNode("x"), p, term.NewBNode("y|B:z"))
	g.Add(ctx, term.NewBNode("x|B:y"), p, term.NewBNode("z"))

	n := 0
	for _, err := range paths.OneOrMore(paths.AsPath(p)).Eval(ctx, g, nil, nil) {
		if err != nil {
			t.Fatal(err)
		}
		n++
	}
	if n != 2 {
		t.Errorf("%d pairs, want 2", n)
	}
}
