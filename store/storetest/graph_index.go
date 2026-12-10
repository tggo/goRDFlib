package storetest

import (
	"fmt"
	"slices"
	"testing"

	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/term"
)

// --- GraphIndexStore -------------------------------------------------------

// testGraphIndex checks store.GraphIndexStore against the store's own
// Triples: whenever GraphsWith answers, its set is exactly the named graphs
// with a match, and the default graph is never in it. A store may decline
// (ok false) whenever it likes; it must answer with an unlimited budget.
func testGraphIndex(t *testing.T, cfg Config) {
	for _, p := range graphIndexProblems(t, cfg.New(t)) {
		t.Error(p)
	}
}

// graphIndexProblems is testGraphIndex's check, returning what it found
// wrong so that a test can feed it a broken store.
func graphIndexProblems(t *testing.T, s store.Store) []string {
	ctx := t.Context()
	var problems []string
	g3 := term.NewBNode("graph3")
	quads := []term.Quad{
		{Triple: triple(Alice, Knows, Bob), Graph: Graph1},
		{Triple: triple(Alice, Knows, Bob), Graph: Graph2}, // in two graphs
		{Triple: triple(Alice, Name, lit("Alice")), Graph: Graph2},
		{Triple: triple(Bob, Knows, Carol), Graph: g3},
		{Triple: triple(Carol, Name, lit("Carol")), Graph: nil}, // default graph only
	}
	if err := s.AddN(ctx, quads); err != nil {
		return []string{err.Error()}
	}
	gi := s.(store.GraphIndexStore)
	pats := []term.TriplePattern{
		pattern(nil, nil, nil),
		pattern(Alice, nil, nil),
		pattern(nil, pred(Knows), nil),
		pattern(nil, nil, Bob),
		pattern(Alice, pred(Knows), Bob),
		pattern(Bob, pred(Knows), nil),
		pattern(Carol, nil, nil),
		pattern(Dave, nil, nil),
	}
	for _, p := range pats {
		var want []string
		for _, g := range []term.Term{Graph1, Graph2, g3} {
			if count(t, s.Triples(ctx, p, g)) > 0 {
				want = append(want, term.TermKey(g))
			}
		}
		for _, limit := range []int{0, 1, 1 << 30} {
			held, ok, err := gi.GraphsWith(ctx, p, limit)
			if err != nil {
				problems = append(problems, fmt.Sprintf("GraphsWith(%v, %d): %v", p, limit, err))
				continue
			}
			if !ok {
				if limit == 1<<30 {
					problems = append(problems, fmt.Sprintf("GraphsWith(%v) declined with an unlimited budget", p))
				}
				continue
			}
			got := make([]string, 0, len(held))
			for k := range held {
				got = append(got, k)
			}
			slices.Sort(got)
			slices.Sort(want)
			if fmt.Sprint(got) != fmt.Sprint(want) {
				problems = append(problems, fmt.Sprintf("GraphsWith(%v, %d) = %v, want %v", p, limit, got, want))
			}
		}
	}
	return problems
}
