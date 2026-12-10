package graph_test

import (
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/term"
)

// A graph written with Add is never registered; RemoveGraph must still empty
// it (it returned nil and left the triples).
func TestRemoveGraphEmptiesAnUnregisteredGraph(t *testing.T) {
	ctx := t.Context()
	ds := graph.NewDataset()
	g1 := term.NewURIRefUnsafe("http://example.org/g1")
	s := term.NewURIRefUnsafe("http://example.org/s")
	p := term.NewURIRefUnsafe("http://example.org/p")
	if err := ds.Add(ctx, s, p, term.NewLiteral("v"), g1); err != nil {
		t.Fatal(err)
	}
	if n := mustV(ds.Len(ctx)); n != 1 {
		t.Fatalf("precondition: Len = %d, want 1", n)
	}
	if err := ds.RemoveGraph(ctx, g1); err != nil {
		t.Fatal(err)
	}
	if n := mustV(ds.Len(ctx)); n != 0 {
		t.Errorf("Len = %d after RemoveGraph, want 0", n)
	}
}

// A graph registered with AddGraph that lives in another store is emptied in
// that store too, so the dataset and the graph do not diverge.
func TestRemoveGraphEmptiesARegisteredGraphOfAnotherStore(t *testing.T) {
	ctx := t.Context()
	ds := graph.NewDataset()
	id := term.NewURIRefUnsafe("http://example.org/g1")
	other := graph.NewGraph(graph.WithStore(store.NewMemoryStore()), graph.WithIdentifier(id))
	s := term.NewURIRefUnsafe("http://example.org/s")
	p := term.NewURIRefUnsafe("http://example.org/p")
	other.Add(ctx, s, p, term.NewLiteral("v"))
	ds.AddGraph(other)

	if err := ds.RemoveGraph(ctx, id); err != nil {
		t.Fatal(err)
	}
	if n := mustV(other.Len(ctx)); n != 0 {
		t.Errorf("the graph still holds %d triples after RemoveGraph", n)
	}
}

// Distinct pairs stay distinct when a blank node label contains the "|" the
// dedup keys used to be joined with.
func TestPairIteratorsKeepLookalikePairsApart(t *testing.T) {
	ctx := t.Context()
	g := graph.NewGraph()
	p := term.NewURIRefUnsafe("http://example.org/p")
	g.Add(ctx, term.NewBNode("x"), p, term.NewBNode("y|B:z"))
	g.Add(ctx, term.NewBNode("x|B:y"), p, term.NewBNode("z"))
	n := 0
	for _, err := range g.SubjectObjects(ctx, &p) {
		if err != nil {
			t.Fatal(err)
		}
		n++
	}
	if n != 2 {
		t.Errorf("SubjectObjects = %d pairs, want 2", n)
	}
}
