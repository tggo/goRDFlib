package store_test

import (
	"testing"

	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/store/storetest"
)

// MemoryStore is the reference against which every other backend is measured,
// so it runs the shared conformance suite first.
func TestConformance(t *testing.T) {
	storetest.Run(t, storetest.Config{
		New: func(t *testing.T) store.Store { return store.NewMemoryStore() },
	})
}

// A store that holds the read lock across the loop answers the same suite.
func TestConformanceAtomicReads(t *testing.T) {
	storetest.Run(t, storetest.Config{
		New: func(t *testing.T) store.Store { return store.NewMemoryStore(store.WithAtomicReads()) },
	})
}

func TestConformanceQuadStore(t *testing.T) {
	storetest.Run(t, storetest.Config{
		New: func(t *testing.T) store.Store { return store.NewQuadStore() },
	})
}

func TestConformanceQuadStoreAtomicReads(t *testing.T) {
	storetest.Run(t, storetest.Config{
		New: func(t *testing.T) store.Store { return store.NewQuadStore(store.WithAtomicReads()) },
	})
}
