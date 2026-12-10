package store

import (
	"context"
	"sync"

	"github.com/tggo/goRDFlib/term"
)

// UnionGraphIRI names the union of every graph of a QuadStore.
const UnionGraphIRI = "urn:x-rdflib:union"

// UnionGraph is the context that reads a QuadStore as the union of its
// default graph and all its named graphs, each triple once (issue #97). Use
// it as a graph identifier, for instance as the default graph of a SPARQL
// query over named graphs:
//
//	union := graph.NewGraph(graph.WithStore(qs), graph.WithIdentifier(store.UnionGraph))
//
// Only QuadStore gives it that meaning; to any other store it is an ordinary
// graph name. Writes to it fail with ErrReadOnly.
var UnionGraph = term.NewURIRefUnsafe(UnionGraphIRI)

// IsUnionGraph reports whether ctx is UnionGraph.
func IsUnionGraph(ctx term.Term) bool {
	u, ok := ctx.(term.URIRef)
	return ok && u.Value() == UnionGraphIRI
}

// QuadStore is an in-memory store for many named graphs that are also read
// as their union (UnionGraph). It keeps one SPO/POS/OSP index over every
// triple of every graph, each triple once, and per graph only the set of
// triples it holds. A MemoryStore keeps an index per graph, so reading the
// union means a lookup per graph, or a second copy of every triple.
//
// A lookup in a graph takes the cheaper of two routes: the graph's own
// triples, filtered by the pattern, or the index's matches for the pattern,
// filtered by membership. Its cost is therefore at most the size of the
// graph, which is what makes it fit many small graphs and fit a few large
// ones worse than a MemoryStore. For the same reason Cardinality answers
// only for UnionGraph, from index sizes, and returns ErrCardinalityUnknown
// for any other graph (a count in a graph is not free); Count answers for
// every graph.
//
// Otherwise it follows the Store conventions exactly like MemoryStore: nil
// and DefaultGraph address the default graph, a blank node names a graph,
// Contexts reports named graphs only, and a named graph exists while it
// holds triples. Safe for concurrent use.
//
// Every graph shares one lock, but a loop over Triples does not hold it while
// its body runs, so the body may read from or write to any graph of the
// store; the price is that the loop is not a snapshot (see Store.Triples).
// NewQuadStore(WithAtomicReads()) gives the snapshot back and with it the old
// restriction: a read or a write inside the loop can deadlock.
type QuadStore struct {
	mu sync.RWMutex

	// atomic: Triples holds the read lock across the whole loop (WithAtomicReads).
	atomic bool

	// all holds every triple of every graph once. Its pointers are the
	// identity of a triple: membership sets and held are keyed by them.
	all *tripleIndex
	// held lists, for each triple in all, the graphs that hold it.
	held map[*term.Triple][]*quadGraph

	def   *quadGraph
	named map[string]*quadGraph

	nsPrefix map[string]term.URIRef
	nsURI    map[string][]string
}

// quadGraph is one graph of a QuadStore: the triples of all it holds.
type quadGraph struct {
	name    term.Term // nil for the default graph
	members map[*term.Triple]struct{}
}

// NewQuadStore returns an empty QuadStore. See WithAtomicReads for the one
// option.
func NewQuadStore(opts ...Option) *QuadStore {
	return &QuadStore{
		atomic:   newOptions(opts).atomicReads,
		all:      newTripleIndex(),
		held:     make(map[*term.Triple][]*quadGraph),
		def:      &quadGraph{members: make(map[*term.Triple]struct{})},
		named:    make(map[string]*quadGraph),
		nsPrefix: make(map[string]term.URIRef),
		nsURI:    make(map[string][]string),
	}
}

// ContextAware reports true: QuadStore holds named graphs.
func (q *QuadStore) ContextAware() bool { return true }

// TransactionAware reports false.
func (q *QuadStore) TransactionAware() bool { return false }

// graph returns the graph addressed by ctx for reading, or nil if a named
// graph does not exist. ctx must not be UnionGraph. Caller holds q.mu.
func (q *QuadStore) graph(ctx term.Term) *quadGraph {
	if IsDefaultGraph(ctx) {
		return q.def
	}
	return q.named[term.TermKey(ctx)]
}

// writeGraph returns the graph addressed by ctx, creating a named graph if
// needed. Caller holds q.mu for writing.
func (q *QuadStore) writeGraph(ctx term.Term) *quadGraph {
	if IsDefaultGraph(ctx) {
		return q.def
	}
	k := term.TermKey(ctx)
	g := q.named[k]
	if g == nil {
		g = &quadGraph{name: ctx, members: make(map[*term.Triple]struct{})}
		q.named[k] = g
	}
	return g
}

// add puts t into g. Caller holds q.mu for writing.
func (q *QuadStore) add(g *quadGraph, t term.Triple) {
	tp := q.all.addRef(t)
	if _, ok := g.members[tp]; ok {
		return
	}
	g.members[tp] = struct{}{}
	q.held[tp] = append(q.held[tp], g)
}

// remove takes tp, a triple of all, out of g, and out of all when no graph
// holds it any more; a named graph left empty is dropped. Caller holds q.mu
// for writing.
func (q *QuadStore) remove(g *quadGraph, tp *term.Triple) {
	if _, ok := g.members[tp]; !ok {
		return
	}
	delete(g.members, tp)
	hs := q.held[tp]
	for i, h := range hs {
		if h == g {
			hs = append(hs[:i], hs[i+1:]...)
			break
		}
	}
	if len(hs) == 0 {
		delete(q.held, tp)
		q.all.remove(*tp)
	} else {
		q.held[tp] = hs
	}
	if g != q.def && len(g.members) == 0 {
		delete(q.named, term.TermKey(g.name))
	}
}

// each yields the triples of g matching pattern, as pointers into all, by
// the cheaper of the two routes. Caller holds q.mu.
func (q *QuadStore) each(g *quadGraph, pattern term.TriplePattern, yield func(*term.Triple) bool) bool {
	if len(g.members) <= q.all.cardinality(pattern) {
		m := newPatternKeys(pattern)
		for tp := range g.members {
			if m.matches(tp) && !yield(tp) {
				return false
			}
		}
		return true
	}
	return q.all.eachRef(pattern, func(tp *term.Triple) bool {
		if _, ok := g.members[tp]; ok {
			return yield(tp)
		}
		return true
	})
}

// patternKeys are the TermKeys of a pattern's bound positions ("" = any).
type patternKeys struct{ s, p, o string }

func newPatternKeys(pattern term.TriplePattern) patternKeys {
	return patternKeys{term.OptTermKey(pattern.Subject), term.OptPredKey(pattern.Predicate), term.OptTermKey(pattern.Object)}
}

func (k patternKeys) matches(t *term.Triple) bool {
	return (k.s == "" || keyAt(t, posS) == k.s) &&
		(k.p == "" || keyAt(t, posP) == k.p) &&
		(k.o == "" || keyAt(t, posO) == k.o)
}

// scan yields the triples matching pattern in the graph addressed by ctx
// (UnionGraph included). Caller holds q.mu.
func (q *QuadStore) scan(ctx term.Term, pattern term.TriplePattern, yield func(*term.Triple) bool) {
	if IsUnionGraph(ctx) {
		q.all.eachRef(pattern, yield)
		return
	}
	if g := q.graph(ctx); g != nil {
		q.each(g, pattern, yield)
	}
}

// Add inserts a triple into the graph addressed by graph.
func (q *QuadStore) Add(ctx context.Context, t term.Triple, graph term.Term) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if IsUnionGraph(graph) {
		return ErrReadOnly
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.add(q.writeGraph(graph), t)
	return nil
}

// AddN adds quads, each to the graph named by its Graph field, under one
// lock. A quad for UnionGraph fails the whole call with ErrReadOnly before
// anything is added.
func (q *QuadStore) AddN(ctx context.Context, quads []term.Quad) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, qd := range quads {
		if IsUnionGraph(qd.Graph) {
			return ErrReadOnly
		}
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, qd := range quads {
		q.add(q.writeGraph(qd.Graph), qd.Triple)
	}
	return nil
}

// Remove deletes the triples matching pattern from the graph addressed by
// graph.
func (q *QuadStore) Remove(ctx context.Context, pattern term.TriplePattern, graph term.Term) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if IsUnionGraph(graph) {
		return ErrReadOnly
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.removeMatching(q.graph(graph), pattern)
	return nil
}

// removeMatching removes the triples of g (nil: none) matching pattern.
// Caller holds q.mu for writing.
func (q *QuadStore) removeMatching(g *quadGraph, pattern term.TriplePattern) {
	if g == nil {
		return
	}
	var gone []*term.Triple
	q.each(g, pattern, func(tp *term.Triple) bool {
		gone = append(gone, tp)
		return true
	})
	for _, tp := range gone {
		q.remove(g, tp)
	}
}

// Set removes every (s, p, *) from the graph addressed by graph and adds t,
// under one lock.
func (q *QuadStore) Set(ctx context.Context, t term.Triple, graph term.Term) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if IsUnionGraph(graph) {
		return ErrReadOnly
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.removeMatching(q.graph(graph), term.TriplePattern{Subject: t.Subject, Predicate: &t.Predicate})
	q.add(q.writeGraph(graph), t)
	return nil
}

// Triples returns the triples matching pattern in the graph addressed by
// graph; UnionGraph reads every graph, each triple once.
func (q *QuadStore) Triples(ctx context.Context, pattern term.TriplePattern, graph term.Term) TripleIterator {
	return q.TriplesWithLimit(ctx, pattern, graph, 0, 0)
}

// TriplesWithLimit is Triples skipping offset triples and yielding at most
// limit (limit <= 0: no limit).
func (q *QuadStore) TriplesWithLimit(ctx context.Context, pattern term.TriplePattern, graph term.Term, limit, offset int) TripleIterator {
	if err := ctx.Err(); err != nil {
		return ErrorIterator[term.Triple](err)
	}
	return func(yield func(term.Triple, error) bool) {
		if q.atomic {
			q.scanAtomic(pattern, graph, limit, offset, yield)
			return
		}
		q.scanChunks(pattern, graph, limit, offset, yield)
	}
}

// scanAtomic is scanChunks for a store made WithAtomicReads: the read lock is
// held across every yield, so a read or write made from the loop can deadlock
// (RDFLIB-1).
func (q *QuadStore) scanAtomic(pattern term.TriplePattern, graph term.Term, limit, offset int, yield func(term.Triple, error) bool) {
	q.mu.RLock()
	defer q.mu.RUnlock()
	skipped, yielded := 0, 0
	q.scan(graph, pattern, func(tp *term.Triple) bool {
		if skipped < offset {
			skipped++
			return true
		}
		if limit > 0 && yielded >= limit {
			return false
		}
		yielded++
		return yield(*tp, nil)
	})
}

// scanChunks is MemoryStore.scan for a QuadStore: it never holds the read
// lock while yield runs.
func (q *QuadStore) scanChunks(pattern term.TriplePattern, graph term.Term, limit, offset int, yield func(term.Triple, error) bool) {
	var c chunker
	c.init(&q.mu, limit, offset, yield)
	q.mu.RLock()
	q.scan(graph, pattern, c.push)
	c.finish()
}

// Count returns the number of triples matching pattern in the graph
// addressed by graph. In UnionGraph it comes from index sizes; in a graph it
// costs a walk over at most the graph's triples.
func (q *QuadStore) Count(ctx context.Context, pattern term.TriplePattern, graph term.Term) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	q.mu.RLock()
	defer q.mu.RUnlock()
	if IsUnionGraph(graph) {
		return q.all.cardinality(pattern), nil
	}
	g := q.graph(graph)
	if g == nil {
		return 0, nil
	}
	if (pattern == term.TriplePattern{}) {
		return len(g.members), nil
	}
	n := 0
	q.each(g, pattern, func(*term.Triple) bool { n++; return true })
	return n, nil
}

var _ CardinalityStore = (*QuadStore)(nil)

// Cardinality implements CardinalityStore for UnionGraph, whose counts are
// index sizes. Any other graph is ErrCardinalityUnknown: the SPARQL planner
// then probes it (issue #97: with every pattern of the union over the probe
// limit, a planner without counts kept a badly written order).
func (q *QuadStore) Cardinality(ctx context.Context, pattern term.TriplePattern, graph term.Term) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if !IsUnionGraph(graph) {
		return 0, ErrCardinalityUnknown
	}
	q.mu.RLock()
	defer q.mu.RUnlock()
	return q.all.cardinality(pattern), nil
}

// Exists reports whether a triple matching pattern is in the graph addressed
// by graph.
func (q *QuadStore) Exists(ctx context.Context, pattern term.TriplePattern, graph term.Term) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	q.mu.RLock()
	defer q.mu.RUnlock()
	found := false
	q.scan(graph, pattern, func(*term.Triple) bool { found = true; return false })
	return found, nil
}

// Len returns the number of triples in the graph addressed by graph.
func (q *QuadStore) Len(ctx context.Context, graph term.Term) (int, error) {
	return q.Count(ctx, term.TriplePattern{}, graph)
}

// Contexts returns the named graphs, or with a non-nil triple the named
// graphs that hold it. Neither the default graph nor UnionGraph is reported.
func (q *QuadStore) Contexts(ctx context.Context, triple *term.Triple) TermIterator {
	if err := ctx.Err(); err != nil {
		return ErrorIterator[term.Term](err)
	}
	return func(yield func(term.Term, error) bool) {
		q.mu.RLock()
		var names []term.Term
		if triple == nil {
			names = make([]term.Term, 0, len(q.named))
			for _, g := range q.named {
				names = append(names, g.name)
			}
		} else if tp := q.all.ref(*triple); tp != nil {
			for _, g := range q.held[tp] {
				if g != q.def {
					names = append(names, g.name)
				}
			}
		}
		q.mu.RUnlock()
		for _, n := range names {
			if !yield(n, nil) {
				return
			}
		}
	}
}

// Bind associates a prefix with a namespace.
func (q *QuadStore) Bind(ctx context.Context, prefix string, namespace term.URIRef) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	bindNamespace(q.nsPrefix, q.nsURI, prefix, namespace)
	return nil
}

// Namespace returns the namespace bound to prefix.
func (q *QuadStore) Namespace(ctx context.Context, prefix string) (term.URIRef, bool, error) {
	if err := ctx.Err(); err != nil {
		return term.URIRef{}, false, err
	}
	q.mu.RLock()
	defer q.mu.RUnlock()
	ns, ok := q.nsPrefix[prefix]
	return ns, ok, nil
}

// Prefix returns the prefix bound to namespace.
func (q *QuadStore) Prefix(ctx context.Context, namespace term.URIRef) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	q.mu.RLock()
	defer q.mu.RUnlock()
	p, ok := currentPrefix(q.nsURI, namespace.Value())
	return p, ok, nil
}

// Namespaces returns every namespace binding.
func (q *QuadStore) Namespaces(ctx context.Context) NamespaceIterator {
	if err := ctx.Err(); err != nil {
		return ErrorIterator[NamespaceBinding](err)
	}
	return func(yield func(NamespaceBinding, error) bool) {
		q.mu.RLock()
		all := make([]NamespaceBinding, 0, len(q.nsPrefix))
		for prefix, ns := range q.nsPrefix {
			all = append(all, NamespaceBinding{Prefix: prefix, Namespace: ns})
		}
		q.mu.RUnlock()
		for _, b := range all {
			if !yield(b, nil) {
				return
			}
		}
	}
}

// GraphsWith returns the TermKeys of the named graphs holding a triple that
// matches pattern, from the index over all graphs, or ok false when more
// than limit triples match (GraphIndexStore).
func (q *QuadStore) GraphsWith(ctx context.Context, pattern term.TriplePattern, limit int) (map[string]struct{}, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	q.mu.RLock()
	defer q.mu.RUnlock()
	if q.all.cardinality(pattern) > limit {
		return nil, false, nil
	}
	graphs := make(map[string]struct{})
	q.all.eachRef(pattern, func(tp *term.Triple) bool {
		for _, g := range q.held[tp] {
			if g != q.def {
				graphs[term.TermKey(g.name)] = struct{}{}
			}
		}
		return true
	})
	return graphs, true, nil
}

var (
	_ QueryableStore  = (*QuadStore)(nil)
	_ GraphIndexStore = (*QuadStore)(nil)
)
