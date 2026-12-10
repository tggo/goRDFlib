package storetest

import (
	"context"
	"testing"

	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/term"
)

// partialCounter counts only the default graph and declines every named one,
// as QuadStore declines every graph but its union.
type partialCounter struct{ *store.MemoryStore }

func (p partialCounter) Cardinality(ctx context.Context, pat term.TriplePattern, graph term.Term) (int, error) {
	if !store.IsDefaultGraph(graph) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		return 0, store.ErrCardinalityUnknown
	}
	return p.MemoryStore.Cardinality(ctx, pat, graph)
}

// A store may decline a count with ErrCardinalityUnknown; the Cardinality
// section holds it only to the numbers it does give.
func TestCardinalityMayDecline(t *testing.T) {
	Run(t, Config{New: func(*testing.T) store.Store { return partialCounter{store.NewMemoryStore()} }})
}
