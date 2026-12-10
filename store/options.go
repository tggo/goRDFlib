package store

// Option configures an in-memory store (NewMemoryStore, NewQuadStore).
type Option func(*options)

type options struct {
	atomicReads bool
}

// WithAtomicReads makes every Triples and TriplesWithLimit call a snapshot:
// the read lock is held from the first yield to the last, so no write can
// land in the middle of an iteration.
//
// The default is the opposite. A read there copies a batch of matches out
// under the lock, releases it, yields the batch, and takes the lock again
// to carry on, so a consumer never holds up a writer and a nested read never
// waits behind a queued writer. That costs the snapshot: a triple no write
// touched is still yielded exactly once, but one added or removed while the
// loop runs may or may not be seen.
//
// With this option the loop body must neither read from the store (Triples,
// Count, Len, a SPARQL join over the same store...) while a writer might be
// queued, nor write to it: a write waits for the loop to end, and Go's
// RWMutex parks a new reader behind a waiting writer, so either one can
// deadlock (RDFLIB-1). Choose it only when every consumer collects what it
// needs inside the loop and acts after it, and a per-call snapshot matters.
func WithAtomicReads() Option { return func(o *options) { o.atomicReads = true } }

func newOptions(opts []Option) options {
	var o options
	for _, f := range opts {
		f(&o)
	}
	return o
}
