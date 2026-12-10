package storetest

import (
	"context"
	"testing"

	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/term"
)

// misindexed is a QuadStore whose GraphsWith also reports the default graph.
type misindexed struct{ *store.QuadStore }

func (m misindexed) GraphsWith(ctx context.Context, p term.TriplePattern, limit int) (map[string]struct{}, bool, error) {
	held, ok, err := m.QuadStore.GraphsWith(ctx, p, limit)
	if ok {
		held[term.TermKey(store.DefaultGraph)] = struct{}{}
	}
	return held, ok, err
}

// stubborn is a QuadStore whose GraphsWith always declines.
type stubborn struct{ *store.QuadStore }

func (stubborn) GraphsWith(context.Context, term.TriplePattern, int) (map[string]struct{}, bool, error) {
	return nil, false, nil
}

// The GraphIndex section passes a correct store and catches wrong answers
// and a store that never answers.
func TestGraphIndexSection(t *testing.T) {
	if p := graphIndexProblems(t, store.NewQuadStore()); len(p) > 0 {
		t.Fatalf("QuadStore: %v", p)
	}
	if p := graphIndexProblems(t, misindexed{store.NewQuadStore()}); len(p) == 0 {
		t.Fatal("a store reporting the default graph passed")
	}
	if p := graphIndexProblems(t, stubborn{store.NewQuadStore()}); len(p) == 0 {
		t.Fatal("a store that never answers passed")
	}
}
