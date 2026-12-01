package paths

import (
	"context"
	"reflect"
	"strconv"
	"strings"
	"sync"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/term"
)

// reachCache remembers the answers of store.ReachabilityStore for one
// evaluation. `rdf:type/rdfs:subClassOf*` asks the store once per typed node,
// but the second step starts from the classes, and there are far fewer of
// those: without the cache 340 items in 20 classes cost 340 round trips
// (tggo/rdflibgo-mongostore#3), with it 20.
//
// The answers are only valid while the data does not change, so a cache lives
// for one read-only evaluation: one Eval call (it is on the stopper), or one
// SPARQL query (WithReachabilityCache). Errors are never cached; a failed
// query falls back to the local traversal and is asked again next time.
//
// One evaluation can read several stores (GRAPH, or a caller's own use of
// WithReachabilityCache), so an answer belongs to the data it was read from
// (reachSource) as well as to the query.
//
// Safe for concurrent use. Cached slices are shared and must not be modified.
type reachCache struct {
	mu sync.Mutex
	m  map[reachCacheEntryKey]*reachEntry
}

// reachCacheEntryKey identifies a cached answer. query names the graph within
// its store, but not the store: graphs in separate stores often have the same
// identifier, since it is store.DefaultGraph unless the caller sets one.
type reachCacheEntryKey struct {
	source any    // reachSource
	query  string // reachKey
}

// reachSource returns a comparable value that identifies the data g reads: its
// store, so that graphs over one store share answers. A store that cannot be
// a map key (a struct value holding a slice, even in a field of an interface
// type, say) would panic as one; g stands in for it, and only evaluations over
// that same *graph.Graph share answers. Comparable is asked of the value, not
// of its type: the type does not tell what an interface field holds.
func reachSource(g *graph.Graph) any {
	if s := g.Store(); reflect.ValueOf(s).Comparable() {
		return s
	}
	return g
}

// reachEntry is one cached answer: the nodes in the store's order, and, built
// on the first membership test, the set of their term keys.
type reachEntry struct {
	nodes []term.Term
	once  sync.Once
	keys  map[string]struct{}
}

// reachScanMax is the size up to which has scans the nodes instead of
// building the key set: for a few nodes the scan is cheaper than the map.
const reachScanMax = 16

// has reports whether target is among the entry's nodes.
func (e *reachEntry) has(target term.Term) bool {
	if len(e.nodes) <= reachScanMax {
		k := term.TermKey(target)
		for _, n := range e.nodes {
			if term.TermKey(n) == k {
				return true
			}
		}
		return false
	}
	e.once.Do(func() {
		e.keys = make(map[string]struct{}, len(e.nodes))
		for _, n := range e.nodes {
			e.keys[term.TermKey(n)] = struct{}{}
		}
	})
	_, ok := e.keys[term.TermKey(target)]
	return ok
}

type reachCacheKey struct{}

// WithReachabilityCache returns a context under which every property path
// evaluation shares one cache of store.ReachabilityStore answers. Use it for
// one read-only evaluation, such as a query: a cached answer does not see a
// write made after it. sparql's query entry points install it; updates do
// not, because an operation of an update reads what the previous one wrote.
func WithReachabilityCache(ctx context.Context) context.Context {
	if _, ok := ctx.Value(reachCacheKey{}).(*reachCache); ok {
		return ctx
	}
	return context.WithValue(ctx, reachCacheKey{}, &reachCache{})
}

// reachCacheIn returns the context's cache, or nil; a nil stopper cache is
// created on first use, so a traversal that never pushes down allocates none.
func reachCacheIn(ctx context.Context) *reachCache {
	c, _ := ctx.Value(reachCacheKey{}).(*reachCache)
	return c
}

// reachable answers q over g from the cache or from rs, the store of g.
func (c *reachCache) reachable(ctx context.Context, g *graph.Graph, rs store.ReachabilityStore, q store.ReachabilityQuery) ([]term.Term, error) {
	e, err := c.entry(ctx, g, rs, q)
	if err != nil {
		return nil, err
	}
	return e.nodes, nil
}

// reaches reports whether target is among the nodes q reaches. A path with
// both endpoints bound asks this once per pair it tests, so the answer comes
// from a set of term keys built once per cached answer (reachEntry.has), not
// from a scan of every reached node.
func (c *reachCache) reaches(ctx context.Context, g *graph.Graph, rs store.ReachabilityStore, q store.ReachabilityQuery, target term.Term) (bool, error) {
	e, err := c.entry(ctx, g, rs, q)
	if err != nil {
		return false, err
	}
	return e.has(target), nil
}

// entry returns the cached answer to q over g, asking rs on a miss.
func (c *reachCache) entry(ctx context.Context, g *graph.Graph, rs store.ReachabilityStore, q store.ReachabilityQuery) (*reachEntry, error) {
	k := reachCacheEntryKey{source: reachSource(g), query: reachKey(q)}
	c.mu.Lock()
	e, ok := c.m[k]
	c.mu.Unlock()
	if ok {
		return e, nil
	}
	r, err := rs.Reachable(ctx, q)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.m == nil {
		c.m = make(map[reachCacheEntryKey]*reachEntry)
	}
	if prev, ok := c.m[k]; ok {
		e = prev // another goroutine stored it first
	} else {
		e = &reachEntry{nodes: r}
		c.m[k] = e
	}
	c.mu.Unlock()
	return e, nil
}

// reachKey identifies q within one store. The separator is NUL, as in provenance: a literal's
// lexical form goes into TermKey verbatim, so a printable separator would let
// a crafted literal forge another query's key.
func reachKey(q store.ReachabilityQuery) string {
	var b strings.Builder
	b.WriteString(term.TermKey(q.Start))
	b.WriteByte(0)
	if q.Context != nil {
		b.WriteString(term.TermKey(q.Context))
	}
	b.WriteByte(0)
	if q.Inverse {
		b.WriteByte('i')
	}
	if q.Negated {
		b.WriteByte('n')
	}
	b.WriteByte(0)
	b.WriteString(strconv.Itoa(q.MaxDepth))
	for _, p := range q.Predicates {
		b.WriteByte(0)
		b.WriteString(p.Value())
	}
	return b.String()
}
