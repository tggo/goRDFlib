package sparql

import (
	"strings"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/store"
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
}

// newGraphProbe returns the probe for the pattern inside a GRAPH, with the
// values of bindings filled in, or nil when it has no required triple pattern
// with a constant or bound term to look up.
func newGraphProbe(ec *evalCtx, p Pattern, bindings map[string]rdflibgo.Term, prefixes map[string]string) *graphProbe {
	if offGraphProbe {
		return nil
	}
	var gp graphProbe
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
	cs, counts := g.Store().(store.CardinalityStore)
	for _, pat := range gp.patterns {
		var found bool
		if counts {
			n, err := cs.Cardinality(ec.context(), pat, g.Identifier())
			if err != nil {
				ec.fail(err)
				return true
			}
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
