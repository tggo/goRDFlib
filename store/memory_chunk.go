package store

import (
	"sync"

	"github.com/tggo/goRDFlib/term"
)

// Chunk sizes of a read: the first batch is small, so a LIMIT 1 over a huge
// match copies two pointers, and batches double up to maxChunk, so a long scan
// pays one unlock/lock pair per maxChunk matches.
const (
	firstChunk = 2
	smallChunk = 8   // the batch buffer on the stack
	maxChunk   = 128 // the pooled buffer a longer read moves to
)

var chunkPool = sync.Pool{New: func() any { return new([maxChunk]*term.Triple) }}

// chunker collects the matches of one read and hands them to the consumer
// with the read lock released (RDFLIB-1). A walk calls push per match; push
// is small enough to inline, so a match costs a store into buf and not a
// call through a func value.
//
// The pointers are the index's own copies of the triples, which no write
// ever changes: a removal only unlinks them.
type chunker struct {
	mu     *sync.RWMutex // held for reading whenever a walk runs, released whenever yield does
	yield  func(term.Triple, error) bool
	plain  bool // no offset and no limit
	fast   int  // push stores inline while n < fast: chunk for a plain read, else 0
	limit  int
	offset int

	n, chunk        int
	skipped, passed int
	stopped         bool
	pooled          *[maxChunk]*term.Triple
	small           [smallChunk]*term.Triple
}

func (c *chunker) init(mu *sync.RWMutex, limit, offset int, yield func(term.Triple, error) bool) {
	c.mu, c.yield, c.limit, c.offset = mu, yield, limit, offset
	c.plain = limit <= 0 && offset <= 0
	c.chunk = firstChunk
	if c.plain {
		c.fast = firstChunk
	}
}

// push takes one match. It reports false when the walk must stop: the limit
// is reached or the consumer is done.
func (c *chunker) push(tp *term.Triple) bool {
	if c.n < c.fast {
		if c.pooled == nil {
			c.small[c.n] = tp
		} else {
			c.pooled[c.n] = tp
		}
		c.n++
		return true
	}
	return c.pushSlow(tp)
}

func (c *chunker) pushSlow(tp *term.Triple) bool {
	if c.skipped < c.offset {
		c.skipped++
		return true
	}
	if c.limit > 0 && c.passed >= c.limit {
		return false
	}
	if c.n == c.chunk { // one more match: hand over what is collected
		c.mu.RUnlock()
		ok := yieldAll(c.batch(), c.yield)
		c.n = 0
		if c.pooled == nil && c.chunk == smallChunk {
			c.pooled = chunkPool.Get().(*[maxChunk]*term.Triple)
		}
		if c.chunk < smallChunk || (c.pooled != nil && c.chunk < maxChunk) {
			c.chunk *= 2
		}
		if c.plain {
			c.fast = c.chunk
		}
		if !ok {
			c.stopped = true // the lock stays released
			return false
		}
		c.mu.RLock()
	}
	c.passed++
	if c.pooled == nil {
		c.small[c.n] = tp
	} else {
		c.pooled[c.n] = tp
	}
	c.n++
	return true
}

// batch is what has been collected since the last hand-over.
func (c *chunker) batch() []*term.Triple {
	if c.pooled != nil {
		return c.pooled[:c.n]
	}
	return c.small[:c.n]
}

// finish releases the lock and yields the rest, unless the consumer has
// already stopped.
func (c *chunker) finish() {
	if !c.stopped {
		c.mu.RUnlock()
		yieldAll(c.batch(), c.yield)
	}
	if c.pooled != nil {
		clear(c.pooled[:]) // do not keep triples alive from the pool
		chunkPool.Put(c.pooled)
	}
}

// yieldAll yields what a read has collected and reports whether the consumer
// wants more.
func yieldAll(buf []*term.Triple, yield func(term.Triple, error) bool) bool {
	for _, tp := range buf {
		if !yield(*tp, nil) {
			return false
		}
	}
	return true
}

// fill is each for a chunker. It is a copy of eachRef with push in place of a
// func value; keep the three switches alike.
func (x *tripleIndex) fill(pattern term.TriplePattern, c *chunker) bool {
	sk := term.OptTermKey(pattern.Subject)
	pk := term.OptPredKey(pattern.Predicate)
	ok := term.OptTermKey(pattern.Object)
	switch {
	case sk != "" && pk != "" && ok != "":
		if t, exists := x.spo.lookup(sk, pk, ok); exists {
			return c.push(t)
		}
		return true
	case sk != "" && pk != "":
		return fillNode(x.spo.pair(sk, pk), c)
	case pk != "" && ok != "":
		return fillNode(x.pos.pair(pk, ok), c)
	case sk != "" && ok != "":
		return fillNode(x.osp.pair(ok, sk), c)
	case sk != "":
		return fillTop(x.spo.m[sk], c)
	case pk != "":
		return fillTop(x.pos.m[pk], c)
	case ok != "":
		return fillTop(x.osp.m[ok], c)
	default:
		for _, e := range x.spo.m {
			if !fillTop(e, c) {
				return false
			}
		}
		return true
	}
}

func fillNode(n node, c *chunker) bool {
	if n.one != nil {
		return c.push(n.one)
	}
	l := n.many
	if l == nil {
		return true
	}
	if l.m != nil {
		for _, t := range l.m {
			if !c.push(t) {
				return false
			}
		}
		return true
	}
	sl := l.s // one read: the lock may be released between pushes
	for i := range sl {
		if !c.push(sl[i].v) {
			return false
		}
	}
	return true
}

func fillTop(e top, c *chunker) bool {
	if e.one != nil {
		return c.push(e.one)
	}
	if e.many == nil {
		return true
	}
	for n := range e.many.values() {
		if !fillNode(n, c) {
			return false
		}
	}
	return true
}
