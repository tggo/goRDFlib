package sparql

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/store/storetest"
	"github.com/tggo/goRDFlib/term"
)

// failingCounter is a counting store whose counts fail while its lookups
// work, so a test sees what the probe does with the error and nothing else.
type failingCounter struct {
	*store.MemoryStore
	err error
}

func (f failingCounter) Cardinality(context.Context, term.TriplePattern, term.Term) (int, error) {
	return 0, f.err
}

// A store error met by the probe fails the query; it must never read as
// "no match here", which would drop the graph and answer without it.
func TestGraphProbePassesStoreErrors(t *testing.T) {
	const q = `SELECT ?g ?x WHERE { GRAPH ?g { ?x ex:p ex:b } }`
	data := graphProbeData(t, true)
	run := func(t *testing.T, ctx context.Context, wrap func(store.Store) store.Store) error {
		t.Helper()
		named := map[string]*graph.Graph{}
		for name, g := range data {
			ms := store.NewMemoryStore()
			for tr, err := range g.Triples(t.Context(), nil, nil, nil) {
				if err != nil {
					t.Fatal(err)
				}
				ms.Add(t.Context(), tr, nil)
			}
			named[name] = graph.NewGraph(graph.WithStore(wrap(ms)))
		}
		pq, err := Parse(exPrefix + q)
		if err != nil {
			t.Fatal(err)
		}
		pq.NamedGraphs = named
		res, err := EvalQueryContext(ctx, graph.NewGraph(), pq, nil)
		if err == nil {
			t.Errorf("no error; %d rows", len(res.Bindings))
		}
		return err
	}
	t.Run("count fails", func(t *testing.T) {
		err := run(t, t.Context(), func(s store.Store) store.Store {
			return failingCounter{s.(*store.MemoryStore), storetest.ErrInjected}
		})
		if !errors.Is(err, storetest.ErrInjected) {
			t.Errorf("err = %v, want the store's", err)
		}
	})
	t.Run("lookup fails", func(t *testing.T) {
		err := run(t, t.Context(), func(s store.Store) store.Store {
			f := storetest.NewFailingStore(s)
			f.FailReadsAfter(0, nil)
			return f
		})
		if !errors.Is(err, storetest.ErrInjected) {
			t.Errorf("err = %v, want the store's", err)
		}
	})
	t.Run("done context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		err := run(t, ctx, func(s store.Store) store.Store { return s })
		if !errors.Is(err, ErrQueryCancelled) {
			t.Errorf("err = %v, want ErrQueryCancelled", err)
		}
	})
}

// On a store that cannot count, a probe is a lookup per named graph; the
// lookups of one evaluation share the path probes' allowance, so their cost
// stays proportional to the evaluation's own work. The answers are the
// same either way.
func TestGraphProbeLookupsAreBounded(t *testing.T) {
	const graphs = 2000
	named := map[string]*graph.Graph{}
	for k := range graphs {
		s := &probingStore{Store: store.NewMemoryStore()}
		g := graph.NewGraph(graph.WithStore(s))
		g.Add(t.Context(), term.NewURIRefUnsafe(fmt.Sprintf("http://example.org/i%d", k)), term.NewURIRefUnsafe("http://example.org/label"), term.NewLiteral(k))
		named[fmt.Sprintf("http://example.org/g%d", k)] = g
	}
	skipped := 0
	graphProbeHook = func() { skipped++ }
	defer func() { graphProbeHook, offGraphProbe = nil, false }()
	rows := func(off bool) []string {
		offGraphProbe = off
		pq, err := Parse(exPrefix + `SELECT ?g ?x WHERE { GRAPH ?g { ?x ex:p ex:b } }`)
		if err != nil {
			t.Fatal(err)
		}
		pq.NamedGraphs = named
		res, err := EvalQuery(graph.NewGraph(), pq, nil)
		if err != nil {
			t.Fatal(err)
		}
		return renderRows(res.Bindings)
	}
	on := rows(false)
	// The allowance is a floor plus half the evaluation's own work, so
	// lookups resume as evaluating the unprobed graphs funds them: about
	// half the graphs are probed. Without it all 2000 would be.
	if skipped == 0 || skipped > graphs/2+graphs/20 {
		t.Errorf("%d of %d graphs skipped by a lookup; the allowance should hold lookups to about half the evaluation's work", skipped, graphs)
	}
	if off := rows(true); !slices.Equal(on, off) {
		t.Errorf("rows differ with the probe on: %v vs %v", on, off)
	}
}

// A count that fails while estimating a GRAPH ?g join side fails the query:
// here the evaluation never counts again (one pattern, no probe), so an
// estimate that swallowed the error answered as if the store were healthy.
func TestGraphJoinEstimatePassesStoreErrors(t *testing.T) {
	ms := store.NewMemoryStore()
	ex := func(s string) term.URIRef { return term.NewURIRefUnsafe("http://example.org/" + s) }
	ms.Add(t.Context(), term.Triple{Subject: ex("s"), Predicate: ex("p"), Object: ex("o")}, nil)
	pq, err := Parse(`SELECT ?g ?s WHERE { VALUES ?g { <http://example.org/g1> } GRAPH ?g { ?s ?p ?o } }`)
	if err != nil {
		t.Fatal(err)
	}
	pq.NamedGraphs = map[string]*graph.Graph{
		"http://example.org/g1": graph.NewGraph(graph.WithStore(failingCounter{ms, storetest.ErrInjected})),
	}
	res, err := EvalQueryContext(t.Context(), graph.NewGraph(), pq, nil)
	if !errors.Is(err, storetest.ErrInjected) {
		t.Fatalf("got %v (%d rows), want the store's error", err, len(res.Bindings))
	}
}
