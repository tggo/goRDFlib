package sparql

import (
	"errors"
	"strings"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/store"
)

// graphJoin decides, for a join side that is GRAPH ?g { ... } and takes the
// left row's values by substitution, when evaluating it once and joining
// (rowIndex) becomes cheaper than substituting each row (issue #96).
//
// A substituted row is evaluated in every named graph, so n rows cost about
// n x graphs evaluations, while evaluating once costs one pass over the
// graphs plus its solutions. The solutions are estimated before anything is
// evaluated: per graph, the count of its most selective required triple
// pattern (constants only), summed over the graphs. Substitution goes on
// while rows x graphs stays within that estimate; past it, the side is
// evaluated once. Both give the same solutions for a row (joinSide already
// mixes them: a row that binds none of the side's variables always joins
// the evaluated side), so the rule only decides cost.
//
// The estimate needs counts: on a store without cardinalities, or when the
// GRAPH names an IRI, substitution is kept.
//
// A graphJoin is not safe for concurrent use.
type graphJoin struct {
	graphs   int  // the named graphs GRAPH ?g ranges over
	estimate int  // -1 until computed; -2 when it cannot be
	rows     int  // rows substituted so far
	once     bool // the side is joined evaluated once from now on
}

// graphOnceSlack scales the estimate the substituted cost is compared with.
// A variable so the differential test can switch every side at once (0).
var graphOnceSlack = 1

// newGraphJoin returns the graphJoin for pattern, or nil when pattern is not
// a GRAPH over a variable, or when offGraphJoinOnce is set.
func newGraphJoin(pattern Pattern, namedGraphs map[string]*rdflibgo.Graph) *graphJoin {
	gp, ok := pattern.(*GraphPattern)
	if !ok || offGraphJoinOnce || !strings.HasPrefix(gp.Name, "?") || len(namedGraphs) == 0 {
		return nil
	}
	return &graphJoin{graphs: len(namedGraphs), estimate: -1}
}

// joinOnce reports whether the next row of j should join the side evaluated
// once instead of being substituted; once it says yes it always does. A nil
// graphJoin always says no.
func (gj *graphJoin) joinOnce(j *joinSide) bool {
	if gj == nil {
		return false
	}
	if gj.once {
		return true
	}
	if gj.estimate == -1 {
		gj.estimate = estimateGraphSolutions(j.ec, j.pattern.(*GraphPattern), j.prefixes, j.namedGraphs)
	}
	if gj.estimate >= 0 && (gj.rows+1)*gj.graphs > gj.estimate*graphOnceSlack {
		gj.once = true
		if graphJoinOnceHook != nil {
			graphJoinOnceHook()
		}
		return true
	}
	gj.rows++
	return false
}

// estimateGraphSolutions sums, over the named graphs, the count of the most
// selective required triple pattern of gp's inner pattern, or returns -2 when
// a graph cannot count (no CardinalityStore, or ErrCardinalityUnknown: the
// caller keeps substituting). A store failure also fails the query (ec.fail):
// the evaluation does not always meet it again.
func estimateGraphSolutions(ec *evalCtx, gp *GraphPattern, prefixes map[string]string, namedGraphs map[string]*rdflibgo.Graph) int {
	var patterns []rdflibgo.TriplePattern
	if probe := newGraphProbe(ec, gp.Pattern, nil, prefixes, len(namedGraphs)); probe != nil {
		if probe.never {
			return 0
		}
		patterns = probe.patterns
	} else {
		patterns = []rdflibgo.TriplePattern{{}} // the whole graph
	}
	total := 0
	for _, g := range namedGraphs {
		cs, ok := g.Store().(store.CardinalityStore)
		if !ok {
			return -2
		}
		least := -1
		for _, pat := range patterns {
			n, err := cs.Cardinality(ec.context(), pat, g.Identifier())
			if err != nil && !errors.Is(err, store.ErrCardinalityUnknown) {
				ec.fail(err) // a store failure fails the query, never only the estimate
			}
			if err != nil {
				return -2
			}
			if least < 0 || n < least {
				least = n
			}
		}
		total += least
	}
	return total
}
