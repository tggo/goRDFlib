package sparql

import (
	"errors"
	"strings"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/term"
)

// graphProbe tells which named graphs a GRAPH pattern cannot match in,
// without evaluating the pattern there. Every solution of the pattern holds a
// match of each triple pattern it requires (requiredTriples), so a graph with
// no triple matching one of them, its constants and bound values filled in,
// has no solution. Looking that up costs a count or the first match per
// required triple pattern, against planning and evaluating the pattern: for
// GRAPH ?g over thousands of graphs, of which a few hold the predicate or the
// value asked for, it decides most of them.
type graphProbe struct {
	patterns []rdflibgo.TriplePattern
	// never is set when a required triple pattern matches no triple in any
	// graph, such as one whose subject is bound to a literal.
	never bool
	// limit is what a store index may visit per pattern (graphIndex).
	limit int
	// index is the graphIndex for the store of the graphs probed last.
	index *graphIndex
}

// graphIndex is what a store.GraphIndexStore answered for a probe: the
// graphs holding a match of every pattern it answered (held), and the
// patterns it declined (rest), which are still looked up per graph.
type graphIndex struct {
	store store.Store
	held  map[string]struct{} // nil: the store answered no pattern
	rest  []rdflibgo.TriplePattern
}

// graphIndexPerGraph is how many matches per named graph a store index may
// visit to answer a probe pattern; past that a lookup per graph is cheaper.
const graphIndexPerGraph = 8

// newGraphProbe returns the probe for the pattern inside a GRAPH, with the
// values of bindings filled in, or nil when it has no required triple pattern
// with a constant or bound term to look up.
func newGraphProbe(ec *evalCtx, p Pattern, bindings map[string]rdflibgo.Term, prefixes map[string]string, graphs int) *graphProbe {
	if offGraphProbe {
		return nil
	}
	gp := graphProbe{limit: graphIndexPerGraph * graphs}
	for _, tp := range requiredTriples(ec, p, nil) {
		// A path may match without a triple (p* from a node to itself), and
		// a triple term with variables is matched by matchTripleTermPattern,
		// not by lookup: neither is required to have a match. "<<(" without
		// the space the evaluator tests for is deliberately broader: it only
		// leaves more patterns unprobed.
		if tp.PredicatePath != nil || strings.HasPrefix(tp.Subject, "<<(") || strings.HasPrefix(tp.Object, "<<(") {
			continue
		}
		var pat rdflibgo.TriplePattern
		if v := resolvePatternTerm(tp.Subject, bindings, prefixes); v != nil {
			s, ok := v.(rdflibgo.Subject)
			if !ok {
				return &graphProbe{never: true}
			}
			pat.Subject = s
		}
		if v := resolvePatternTerm(tp.Predicate, bindings, prefixes); v != nil {
			u, ok := v.(rdflibgo.URIRef)
			if !ok {
				return &graphProbe{never: true}
			}
			pat.Predicate = &u
		}
		pat.Object = resolvePatternTerm(tp.Object, bindings, prefixes)
		if pat.Subject != nil || pat.Predicate != nil || pat.Object != nil {
			gp.patterns = append(gp.patterns, pat)
		}
	}
	if len(gp.patterns) == 0 {
		return nil
	}
	return &gp
}

// requiredTriples appends to out the triple patterns of p that every solution
// of p matches: those of a BGP, of both sides of a join, of what a FILTER or
// BIND applies to, and of the left side of an OPTIONAL or MINUS. A UNION, a
// nested GRAPH, a subquery or a SERVICE requires none.
func requiredTriples(ec *evalCtx, p Pattern, out []Triple) []Triple {
	switch p := ec.mergeJoined(p).(type) {
	case *BGP:
		return append(out, p.Triples...)
	case *JoinPattern:
		return requiredTriples(ec, p.Right, requiredTriples(ec, p.Left, out))
	case *FilterPattern:
		return requiredTriples(ec, p.Pattern, out)
	case *BindPattern:
		return requiredTriples(ec, p.Pattern, out)
	case *OptionalPattern:
		return requiredTriples(ec, p.Main, out)
	case *MinusPattern:
		return requiredTriples(ec, p.Left, out)
	}
	return out
}

// excludes reports whether g holds no match for one of the probe's triple
// patterns. A nil probe excludes no graph.
func (gp *graphProbe) excludes(ec *evalCtx, g *rdflibgo.Graph) bool {
	if gp == nil {
		return false
	}
	if gp.never {
		return skipGraph()
	}
	patterns := gp.patterns
	if idx := gp.indexFor(ec, g.Store()); idx != nil {
		if ec != nil && ec.err != nil {
			return true // the store failed: the query fails with it
		}
		if idx.held != nil {
			if _, ok := idx.held[term.TermKey(g.Identifier())]; !ok {
				return skipGraph()
			}
		}
		patterns = idx.rest
	}
	cs, counts := g.Store().(store.CardinalityStore)
	for _, pat := range patterns {
		var found bool
		n, err := 0, store.ErrCardinalityUnknown
		if counts {
			n, err = cs.Cardinality(ec.context(), pat, g.Identifier())
		}
		if err != nil && !errors.Is(err, store.ErrCardinalityUnknown) {
			ec.fail(err)
			return true
		}
		if err == nil {
			found = n > 0
		} else {
			// A store that cannot count answers with a lookup, a round trip
			// for some backends, paid per named graph and again per row
			// when a GRAPH is re-evaluated. Those lookups share the path
			// probes' allowance; once it is spent the graph is evaluated
			// instead, which gives the same answers (the probe only skips).
			if ec != nil {
				if ec.probeSteps > probeAllowance(ec) {
					return false
				}
				ec.probeSteps += graphLookupSteps
			}
			for _, err := range g.Triples(ec.context(), pat.Subject, pat.Predicate, pat.Object) {
				if err != nil {
					ec.fail(err)
					return true
				}
				found = true
				break
			}
		}
		if !found {
			return skipGraph()
		}
	}
	return false
}

// indexFor returns the probe's graphIndex for st, asking st once, or nil
// when st is no GraphIndexStore (or offGraphIndex is set). A store error
// fails the query (ec.fail) and returns an empty index.
func (gp *graphProbe) indexFor(ec *evalCtx, st store.Store) *graphIndex {
	gi, ok := st.(store.GraphIndexStore)
	if !ok || offGraphIndex {
		return nil
	}
	if gp.index != nil && gp.index.store == st {
		return gp.index
	}
	idx := &graphIndex{store: st}
	for _, pat := range gp.patterns {
		held, answered, err := gi.GraphsWith(ec.context(), pat, gp.limit)
		if err != nil {
			ec.fail(err)
			// Never skip on a partial answer: look every pattern up.
			idx.held, idx.rest = nil, gp.patterns
			break
		}
		if !answered {
			if graphIndexDeclinedHook != nil {
				graphIndexDeclinedHook()
			}
			idx.rest = append(idx.rest, pat)
			continue
		}
		if graphIndexHook != nil {
			graphIndexHook()
		}
		if idx.held == nil {
			idx.held = held
			continue
		}
		for k := range idx.held {
			if _, ok := held[k]; !ok {
				delete(idx.held, k)
			}
		}
	}
	gp.index = idx
	return idx
}

// graphLookupSteps is what one graph probe lookup on a store without
// cardinalities costs against probeAllowance, in path traversal steps: a
// lookup is a store query where a step is an index read.
const graphLookupSteps = 64

// skipGraph tells graphProbeHook about a graph the probe excludes.
func skipGraph() bool {
	if graphProbeHook != nil {
		graphProbeHook()
	}
	return true
}
