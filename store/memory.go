package store

import (
	"context"
	"sync"

	"github.com/tggo/goRDFlib/term"
)

// MemoryStore is a thread-safe, context-aware in-memory triple store. Each
// graph — the default graph and every named graph — has its own three indices
// (SPO, POS, OSP), so reads, counts and removals never cross graph boundaries.
// It follows the context conventions documented on Store.
//
// All methods are safe for concurrent use. MemoryStore never fails on its
// own: the only error it returns is that of a context that is already done
// when a call starts. One lock covers every graph.
//
// A loop over Triples does not hold that lock while its body runs, so the
// body may read from or write to the store; the price is that the loop is not
// a snapshot (see Store.Triples). NewMemoryStore(WithAtomicReads()) gives the
// snapshot back and with it the old restriction: a read or a write inside
// the loop can deadlock.
// Ported from: rdflib.plugins.stores.memory.Memory
type MemoryStore struct {
	mu sync.RWMutex

	// atomic: Triples holds the read lock across the whole loop (WithAtomicReads).
	atomic bool

	// def is the default graph. It always exists, so the common case of a
	// store used as a single graph pays for one pointer and no map lookup.
	def *tripleIndex
	// named maps the TermKey of a graph name to its graph. A named graph is
	// created on first write and dropped when its last triple is removed, so
	// Contexts reports exactly the graphs that hold data.
	named map[string]*namedGraph

	// Namespace bindings
	nsPrefix map[string]term.URIRef // prefix → namespace
	nsURI    map[string][]string    // namespace → prefixes, in binding order
}

// namedGraph is a named graph's name together with its triples.
type namedGraph struct {
	name term.Term
	idx  *tripleIndex
}

// NewMemoryStore creates a new empty in-memory store. See WithAtomicReads for
// the one option.
// Ported from: rdflib.plugins.stores.memory.Memory.__init__
func NewMemoryStore(opts ...Option) *MemoryStore {
	return &MemoryStore{
		atomic:   newOptions(opts).atomicReads,
		def:      newTripleIndex(),
		named:    make(map[string]*namedGraph),
		nsPrefix: make(map[string]term.URIRef),
		nsURI:    make(map[string][]string),
	}
}

// ContextAware reports whether this store supports named graphs.
func (m *MemoryStore) ContextAware() bool { return true }

// TransactionAware reports whether this store supports transactions.
func (m *MemoryStore) TransactionAware() bool { return false }

// isDefaultContext reports whether ctx addresses the default graph under the
// Store context conventions: nil or DefaultGraph. A blank node names a graph.
func isDefaultContext(ctx term.Term) bool {
	return IsDefaultGraph(ctx)
}

// index returns the graph addressed by ctx for reading, or nil if a named
// graph does not exist. Caller must hold at least m.mu.RLock().
func (m *MemoryStore) index(ctx term.Term) *tripleIndex {
	if isDefaultContext(ctx) {
		return m.def
	}
	if g := m.named[term.TermKey(ctx)]; g != nil {
		return g.idx
	}
	return nil
}

// writeIndex returns the graph addressed by ctx, creating a named graph if
// needed. Caller must hold m.mu.Lock().
func (m *MemoryStore) writeIndex(ctx term.Term) *tripleIndex {
	if isDefaultContext(ctx) {
		return m.def
	}
	k := term.TermKey(ctx)
	g := m.named[k]
	if g == nil {
		g = &namedGraph{name: ctx, idx: newTripleIndex()}
		m.named[k] = g
	}
	return g.idx
}

// dropIfEmpty forgets a named graph that no longer holds triples. Caller must
// hold m.mu.Lock().
func (m *MemoryStore) dropIfEmpty(ctx term.Term) {
	if isDefaultContext(ctx) {
		return
	}
	k := term.TermKey(ctx)
	if g := m.named[k]; g != nil && g.idx.count == 0 {
		delete(m.named, k)
	}
}

// Add inserts a triple into the graph addressed by graph.
// Ported from: rdflib.plugins.stores.memory.Memory.add
func (m *MemoryStore) Add(ctx context.Context, t term.Triple, graph term.Term) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.writeIndex(graph).add(t)
	return nil
}

// Set atomically removes all triples matching (s, p, *) from the graph
// addressed by graph and adds the new triple, under a single write lock.
func (m *MemoryStore) Set(ctx context.Context, t term.Triple, graph term.Term) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	idx := m.writeIndex(graph)
	idx.removeMatching(term.TriplePattern{Subject: t.Subject, Predicate: &t.Predicate})
	idx.add(t)
	return nil
}

// AddN atomically batch-adds quads, each to the graph named by its Graph field.
// Ported from: rdflib.store.Store.addN
func (m *MemoryStore) AddN(ctx context.Context, quads []term.Quad) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, q := range quads {
		m.writeIndex(q.Graph).add(q.Triple)
	}
	return nil
}

// Remove deletes triples matching the pattern from the graph addressed by
// graph. The match and delete happen under a single write lock.
// Ported from: rdflib.plugins.stores.memory.Memory.remove
func (m *MemoryStore) Remove(ctx context.Context, pattern term.TriplePattern, graph term.Term) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	idx := m.index(graph)
	if idx == nil {
		return nil
	}
	idx.removeMatching(pattern)
	m.dropIfEmpty(graph)
	return nil
}

// Triples returns the triples matching the pattern in the graph addressed by
// graph. By default the read lock is not held while yield runs (see scan);
// with WithAtomicReads it is held for the whole loop (see scanAtomic).
// Ported from: rdflib.plugins.stores.memory.Memory.triples
func (m *MemoryStore) Triples(ctx context.Context, pattern term.TriplePattern, graph term.Term) TripleIterator {
	if err := ctx.Err(); err != nil {
		return ErrorIterator[term.Triple](err)
	}
	if isDefaultContext(graph) {
		// Not capturing the graph keeps the closure in a smaller allocation
		// size class: this is the hot path.
		return func(yield func(term.Triple, error) bool) {
			if m.atomic {
				m.scanAtomic(true, pattern, nil, 0, 0, yield)
				return
			}
			m.scan(true, pattern, nil, 0, 0, yield)
		}
	}
	return func(yield func(term.Triple, error) bool) {
		if m.atomic {
			m.scanAtomic(false, pattern, graph, 0, 0, yield)
			return
		}
		m.scan(false, pattern, graph, 0, 0, yield)
	}
}

// scan yields the matches of pattern in the default graph or in graph,
// skipping offset and stopping after limit (limit <= 0: no limit), without
// holding the read lock while yield runs. A nested read made by yield
// therefore never waits behind a queued writer that waits for this read
// (RDFLIB-1), and a writer waits for one batch, not for the consumer. The
// pointers are the index's own copies of the triples, which no write ever
// changes: a removal only unlinks them.
//
// The price is that an iteration is no longer a snapshot. A triple that no
// write touched is yielded exactly once, like sync.Map.Range; a triple added
// or removed meanwhile may or may not be seen. That is why smallMap never
// edits a slice in place, and why the walks read each slice and map header
// once.
func (m *MemoryStore) scan(dflt bool, pattern term.TriplePattern, graph term.Term, limit, offset int, yield func(term.Triple, error) bool) {
	var c chunker
	c.init(&m.mu, limit, offset, yield)
	m.mu.RLock()
	idx := m.def
	if !dflt {
		if idx = m.index(graph); idx == nil {
			m.mu.RUnlock()
			return
		}
	}
	idx.fill(pattern, &c)
	c.finish()
}

// scanAtomic is scan for a store made WithAtomicReads: the read lock is held
// across every yield, so the loop sees one snapshot, and a read or write made
// from inside the loop can deadlock (RDFLIB-1).
func (m *MemoryStore) scanAtomic(dflt bool, pattern term.TriplePattern, graph term.Term, limit, offset int, yield func(term.Triple, error) bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	idx := m.def
	if !dflt {
		if idx = m.index(graph); idx == nil {
			return
		}
	}
	if limit <= 0 && offset <= 0 {
		idx.each(pattern, yield)
		return
	}
	skipped, yielded := 0, 0
	idx.each(pattern, func(t term.Triple, _ error) bool {
		if skipped < offset {
			skipped++
			return true
		}
		if limit > 0 && yielded >= limit {
			return false
		}
		yielded++
		return yield(t, nil)
	})
}

// Len returns the number of triples in the graph addressed by graph.
// Ported from: rdflib.plugins.stores.memory.Memory.__len__
func (m *MemoryStore) Len(ctx context.Context, graph term.Term) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if idx := m.index(graph); idx != nil {
		return idx.count, nil
	}
	return 0, nil
}

// Contexts returns the named graphs, or with a non-nil triple the named graphs
// that contain it. The default graph is never reported.
func (m *MemoryStore) Contexts(ctx context.Context, triple *term.Triple) TermIterator {
	if err := ctx.Err(); err != nil {
		return ErrorIterator[term.Term](err)
	}
	return func(yield func(term.Term, error) bool) {
		m.mu.RLock()
		names := make([]term.Term, 0, len(m.named))
		for _, g := range m.named {
			if triple != nil && !g.idx.has(*triple) {
				continue
			}
			names = append(names, g.name)
		}
		m.mu.RUnlock()
		for _, n := range names {
			if !yield(n, nil) {
				return
			}
		}
	}
}

// Bind associates a prefix with a namespace.
// Ported from: rdflib.plugins.stores.memory.Memory.bind
func (m *MemoryStore) Bind(ctx context.Context, prefix string, namespace term.URIRef) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	bindNamespace(m.nsPrefix, m.nsURI, prefix, namespace)
	return nil
}

// bindNamespace binds prefix to namespace. Several prefixes may name one
// namespace; byURI lists them in binding order and the last is the one Prefix
// reports. Rebinding a prefix first drops it from its old namespace's list,
// so no reverse entry outlives the binding it described (rdflib
// Memory.bind), and the old namespace falls back to the prefix bound to it
// most recently among those still bound.
func bindNamespace(byPrefix map[string]term.URIRef, byURI map[string][]string, prefix string, namespace term.URIRef) {
	if old, ok := byPrefix[prefix]; ok {
		unlistPrefix(byURI, old.Value(), prefix)
	}
	ns := namespace.Value()
	unlistPrefix(byURI, ns, prefix) // moves it to the end
	byURI[ns] = append(byURI[ns], prefix)
	byPrefix[prefix] = namespace
}

func unlistPrefix(byURI map[string][]string, ns, prefix string) {
	list := byURI[ns]
	for i, p := range list {
		if p == prefix {
			list = append(list[:i:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(byURI, ns)
	} else {
		byURI[ns] = list
	}
}

// currentPrefix is the prefix Prefix reports for ns.
func currentPrefix(byURI map[string][]string, ns string) (string, bool) {
	list := byURI[ns]
	if len(list) == 0 {
		return "", false
	}
	return list[len(list)-1], true
}

// Namespace returns the namespace URI for a prefix.
// Ported from: rdflib.plugins.stores.memory.Memory.namespace
func (m *MemoryStore) Namespace(ctx context.Context, prefix string) (term.URIRef, bool, error) {
	if err := ctx.Err(); err != nil {
		return term.URIRef{}, false, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	ns, ok := m.nsPrefix[prefix]
	return ns, ok, nil
}

// Prefix returns the prefix for a namespace URI.
// Ported from: rdflib.plugins.stores.memory.Memory.prefix
func (m *MemoryStore) Prefix(ctx context.Context, namespace term.URIRef) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := currentPrefix(m.nsURI, namespace.Value())
	return p, ok, nil
}

// Namespaces returns an iterator over all namespace bindings.
// Ported from: rdflib.plugins.stores.memory.Memory.namespaces
func (m *MemoryStore) Namespaces(ctx context.Context) NamespaceIterator {
	if err := ctx.Err(); err != nil {
		return ErrorIterator[NamespaceBinding](err)
	}
	return func(yield func(NamespaceBinding, error) bool) {
		m.mu.RLock()
		all := make([]NamespaceBinding, 0, len(m.nsPrefix))
		for prefix, ns := range m.nsPrefix {
			all = append(all, NamespaceBinding{Prefix: prefix, Namespace: ns})
		}
		m.mu.RUnlock()
		for _, b := range all {
			if !yield(b, nil) {
				return
			}
		}
	}
}

// TriplesWithLimit returns matching triples in the graph addressed by graph,
// skipping the first offset items then yielding up to limit items. If
// limit <= 0, all remaining items after offset are yielded.
// Safe for concurrent use.
func (m *MemoryStore) TriplesWithLimit(ctx context.Context, pattern term.TriplePattern, graph term.Term, limit, offset int) TripleIterator {
	if err := ctx.Err(); err != nil {
		return ErrorIterator[term.Triple](err)
	}
	return func(yield func(term.Triple, error) bool) {
		if m.atomic {
			m.scanAtomic(isDefaultContext(graph), pattern, graph, limit, offset, yield)
			return
		}
		m.scan(isDefaultContext(graph), pattern, graph, limit, offset, yield)
	}
}

// Count returns the number of triples matching the pattern in the graph
// addressed by graph, from index sizes. Safe for concurrent use.
func (m *MemoryStore) Count(ctx context.Context, pattern term.TriplePattern, graph term.Term) (int, error) {
	return m.Cardinality(ctx, pattern, graph)
}

// Cardinality returns the number of triples matching the pattern in the graph
// addressed by graph without visiting them. A pattern bound in two or three
// positions, only in the predicate, or not at all is answered in constant time;
// subject-only walks the subject's predicates and object-only the object's
// subjects, never the triples. Safe for concurrent use.
func (m *MemoryStore) Cardinality(ctx context.Context, pattern term.TriplePattern, graph term.Term) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if idx := m.index(graph); idx != nil {
		return idx.cardinality(pattern), nil
	}
	return 0, nil
}

// Exists reports whether at least one triple matching the pattern exists in
// the graph addressed by graph. Safe for concurrent use.
func (m *MemoryStore) Exists(ctx context.Context, pattern term.TriplePattern, graph term.Term) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	idx := m.index(graph)
	if idx == nil {
		return false, nil
	}
	found := false
	idx.each(pattern, func(term.Triple, error) bool {
		found = true
		return false
	})
	return found, nil
}

// Compile-time checks: MemoryStore implements the optional interfaces.
var (
	_ QueryableStore   = (*MemoryStore)(nil)
	_ CardinalityStore = (*MemoryStore)(nil)
)
