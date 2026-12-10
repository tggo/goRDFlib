package sparql

import (
	"errors"
	"slices"
	"strings"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/paths"
	"github.com/tggo/goRDFlib/store"
)

// BGP join ordering.
//
// A basic graph pattern is a conjunction, so its triple patterns can be
// evaluated in any order without changing the solution multiset (the SPARQL
// algebra's Join is commutative and associative). evalBGP evaluates them as nested
// loops, which makes the order decide the cost: a query whose first pattern
// matches every label in the graph runs the rest of the BGP once per label,
// even when a later pattern would have narrowed the result to a handful of
// rows. orderBGP picks the order instead of trusting the order the author
// typed.
//
// The planner is greedy and statistics-free. A store that implements
// store.CardinalityStore gives exact match counts from its indexes and is not
// probed, except for a pattern it declines (store.ErrCardinalityUnknown, as a
// QuadStore does outside its UnionGraph). Any other store has each pattern probed with its constants and
// pre-bound variables filled in, and the probe stops early. Probing is the planner's whole cost, and on MemoryStore a
// counted match costs about as much as an evaluated one, so the probes have to
// stay far smaller than a selective query:
//
//   - The first round stops each probe at bgpProbeStart matches, and at the
//     smallest exact count seen so far once one is known: a pattern that
//     reaches that count can no longer be cheaper. Patterns are probed
//     most-constrained first so that bound comes early.
//   - Only if every probe hit its limit, which says nothing about which
//     pattern is smaller, does a second round re-probe with bgpProbeLimit.
//
// A pattern whose probe hit the limit is "capped": its true count is unknown
// beyond being at least the limit it was probed with. Exact counts rank before
// capped ones, since a capped pattern is at least as large as the limit that
// stopped it and possibly far larger. After probing every capped count is set
// to the same final limit, so capped patterns compare by structure and written
// order rather than by the accident of which was probed first.
//
// A property path is probed only when one of its endpoints is known before
// evaluation (a constant or a pre-bound variable), by evaluating it up to a
// limit, after the triple patterns: the limit is the smallest exact count
// found so far, since a path that reaches it is no smaller than that pattern.
// Below the limit its count is exact and it ranks like any exact pattern;
// otherwise it is capped. A path with no known endpoint is never probed,
// since counting it costs as much as evaluating it, and ranks below every
// probed pattern, as does a capped path. Nor is any path probed once a triple
// pattern is known to match fewer than bgpProbeStart triples: that pattern
// already makes a cheap first step, and a path probe would cost about as much
// as the plan it could improve. This matters when a BGP is planned once per
// row (OPTIONAL, EXISTS, SHACL focus nodes), where the probes are paid on
// every row. For the same reason each probe is bounded in work, not only in
// pairs, by bgpPathProbeSteps traversal steps (paths.WithStepLimit): a walk
// that finds few of the pairs it looks for would otherwise run to the end of
// what it can reach. A probe that runs out of steps ranks as capped.
//
// The probes of one evaluation are bounded in total work too (probeAllowance):
// bgpProbeFloor steps, plus half the work the evaluation has done.
// A count of probes would not do: a probe that reaches three nodes costs
// nothing, and once a count ran out every later row planned without it and
// started from the large pattern, so a per-row EXISTS over n rows went from
// linear to quadratic. Work funds the probes instead: a plan that is
// wrong makes the evaluation do work, which pays for the probe that
// fixes the next plan, and a plan that is right does little work and so
// spends little on probes. A
// closure pushed down to a ReachabilityStore is one step; its answer is
// cached for the query (paths.WithReachabilityCache), so evaluation reuses it.
//
// Variables that an earlier pattern will bind are not known values at planning
// time; they are credited with a fixed selectivity divisor instead. Patterns
// that share no variable with what is already bound are postponed, because
// running them early produces a cross product.
//
// Result order changes with evaluation order. SPARQL leaves the order of
// solutions unspecified without ORDER BY, so this is not an observable
// difference in the standard's terms, but callers that relied on the old
// incidental order will see a different one.

const (
	// bgpProbeStart is the first-round probe limit.
	bgpProbeStart = 64
	// bgpProbeLimit is the second-round probe limit, used only when every
	// first-round probe was capped.
	bgpProbeLimit = 1000
	// bgpPathProbeSteps bounds the work of one path probe in traversal
	// steps (paths.WithStepLimit). The pair limit alone does not: a walk
	// that reaches few of the pairs it is asked for, or none, runs to the
	// end of what it can reach. A probe that runs out ranks as capped.
	bgpPathProbeSteps = 8 * bgpProbeLimit
	// bgpProbeFloor is the traversal steps of path probes one evaluation may
	// spend before it has done any work of its own: 64 probes of
	// bgpProbeLimit steps. A BGP is planned again for every row of an
	// enclosing OPTIONAL or EXISTS and every SHACL focus node, so the probes
	// are paid per row; probeAllowance bounds what they may cost.
	bgpProbeFloor = 64 * bgpProbeLimit
	// bgpProbeShare is the share of the evaluation's own work (calls to
	// evalCtx.stop) that probes may add to the floor: one step in two.
	bgpProbeShare = 2
)

// Selectivity credited to a position whose variable is bound by a pattern
// chosen earlier. A bound subject narrows a pattern the most (a subject has
// few values per predicate), a bound predicate the least.
const (
	boundSubjectDivisor   = 100
	boundObjectDivisor    = 10
	boundPredicateDivisor = 4
)

var bgpPositionDivisor = [3]float64{boundSubjectDivisor, boundPredicateDivisor, boundObjectDivisor}

type bgpCandidate struct {
	tp Triple
	// vars holds the variable name in subject, predicate and object position,
	// or "" when that position is not a variable left unbound by the caller.
	vars [3]string
	// fixed counts the positions known before evaluation (constants and
	// pre-bound variables); it decides probe order.
	fixed int
	// s, p, o are the probe pattern; nil is a wildcard.
	s rdflibgo.Subject
	p *rdflibgo.URIRef
	o rdflibgo.Term

	// probed is false until count holds a result.
	probed bool
	// count is the number of matches, exact unless capped.
	count int
	// capped means the probe stopped at its limit, so count is a lower bound.
	capped bool
	// path marks a property-path pattern. A path ranks below every probed
	// pattern unless pathExact is set.
	path bool
	// pathProbe marks a path with a known endpoint, which probePaths
	// evaluates up to a limit; start and o hold its endpoints.
	pathProbe bool
	// start is the known start of a path, nil if there is none. Unlike s, it
	// can be a literal (paths.EvalFrom).
	start rdflibgo.Term
	// pathExact means the path's probe stopped below its limit, so count is
	// its exact number of pairs.
	pathExact bool
}

// orderBGP returns the triple patterns in the order evalBGP should run them.
// It returns triples unchanged when there is nothing to choose, and when a
// pattern contains a triple term with variables: those bind variables through
// matchTripleTermPattern rather than by position, which the cost model does
// not track.
func orderBGP(ec *evalCtx, g *rdflibgo.Graph, triples []Triple, bindings map[string]rdflibgo.Term, prefixes map[string]string) []Triple {
	if len(triples) < 2 {
		return triples
	}

	cands := make([]bgpCandidate, len(triples))
	for i, tp := range triples {
		if isVarTripleTerm(tp.Subject) || isVarTripleTerm(tp.Object) {
			return triples
		}
		cands[i] = newBGPCandidate(tp, bindings, prefixes)
	}
	probeCandidates(ec, g, cands)

	ordered := make([]Triple, 0, len(triples))
	bound := make(map[string]struct{}, 2*len(triples))
	used := make([]bool, len(cands))
	for range cands {
		best := -1
		var bestKey bgpCostKey
		for i := range cands {
			if used[i] {
				continue
			}
			key := cands[i].cost(bound, len(ordered) > 0)
			if best < 0 || key.less(bestKey) {
				best, bestKey = i, key
			}
		}
		used[best] = true
		ordered = append(ordered, cands[best].tp)
		for _, v := range cands[best].vars {
			if v != "" {
				bound[v] = struct{}{}
			}
		}
	}
	return ordered
}

func newBGPCandidate(tp Triple, bindings map[string]rdflibgo.Term, prefixes map[string]string) bgpCandidate {
	c := bgpCandidate{tp: tp}
	for pos, s := range [3]string{tp.Subject, tp.Predicate, tp.Object} {
		if pos == 1 && tp.PredicatePath != nil {
			continue
		}
		if v, ok := strings.CutPrefix(s, "?"); ok {
			if _, pre := bindings[v]; !pre {
				c.vars[pos] = v
			}
		}
	}

	if tp.PredicatePath != nil {
		c.path, c.probed = true, true
		// Bound endpoints still make a path cheaper than an unbound one.
		if v := resolvePatternTerm(tp.Subject, bindings, prefixes); v != nil {
			c.fixed++
			c.start = v
		}
		if v := resolvePatternTerm(tp.Object, bindings, prefixes); v != nil {
			c.fixed++
			c.o = v
		}
		c.pathProbe = c.fixed > 0
		return c
	}

	if v := resolvePatternTerm(tp.Subject, bindings, prefixes); v != nil {
		s, ok := v.(rdflibgo.Subject)
		if !ok {
			c.probed = true // unmatchable, see evalBGP: count 0
			return c
		}
		c.s = s
		c.fixed++
	}
	if v := resolvePatternTerm(tp.Predicate, bindings, prefixes); v != nil {
		u, ok := v.(rdflibgo.URIRef)
		if !ok {
			c.probed = true
			return c
		}
		c.p = &u
		c.fixed++
	}
	if v := resolvePatternTerm(tp.Object, bindings, prefixes); v != nil {
		c.o = v
		c.fixed++
	}
	return c
}

// probeCandidates fills in count and capped for every candidate that needs
// one: exactly from a CardinalityStore that answers, otherwise by probing in the rounds
// described at the top of the file. Paths with a known endpoint are probed
// last (probePaths).
//
// A store error is recorded on ec and leaves the counts it could not get at
// zero: the plan no longer matters, because evaluation stops on the error.
func probeCandidates(ec *evalCtx, g *rdflibgo.Graph, cands []bgpCandidate) {
	probePatterns(ec, g, cands)
	probePaths(ec, g, cands)
}

// probePatterns counts the triple patterns, as described at probeCandidates.
func probePatterns(ec *evalCtx, g *rdflibgo.Graph, cands []bgpCandidate) {
	if cs, ok := g.Store().(store.CardinalityStore); ok {
		declined := false
		for i := range cands {
			if c := &cands[i]; !c.probed {
				n, err := cs.Cardinality(ec.context(), rdflibgo.TriplePattern{Subject: c.s, Predicate: c.p, Object: c.o}, g.Identifier())
				if errors.Is(err, store.ErrCardinalityUnknown) {
					declined = true // probed below
					continue
				}
				if err != nil {
					ec.fail(err)
					return
				}
				c.count = n
				c.probed = true
			}
		}
		if !declined {
			return
		}
	}

	order := make([]int, 0, len(cands))
	for i := range cands {
		if !cands[i].probed {
			order = append(order, i)
		}
	}
	if len(order) == 0 {
		return
	}
	slices.SortStableFunc(order, func(a, b int) int {
		return cands[b].fixed - cands[a].fixed
	})

	limit := bgpProbeStart
	for {
		exact := false
		for _, i := range order {
			c := &cands[i]
			if c.probed && !c.capped {
				continue // exact from the first round
			}
			c.count = probeCount(ec, g, c.s, c.p, c.o, limit)
			c.probed = true
			c.capped = c.count >= limit
			if !c.capped {
				exact = true
				limit = max(1, min(limit, c.count))
			}
		}
		if exact || limit >= bgpProbeLimit {
			break
		}
		limit = bgpProbeLimit
	}

	// A pattern capped early was stopped by a looser limit than one capped
	// late; neither says more than "large", so give them the same count.
	for _, i := range order {
		if c := &cands[i]; c.capped {
			c.count = limit
		}
	}
}

// probePaths counts the pairs of each path with a known endpoint by
// evaluating it, up to the smallest exact count of the patterns probed so far
// (bgpProbeLimit when none is exact): a path that reaches that count is no
// smaller than the pattern, and keeps the rank of an unprobed path. Each exact
// path lowers the limit for the next. When a pattern matches fewer than
// bgpProbeStart triples, none at all included, no path is evaluated (see the
// top of the file).
func probePaths(ec *evalCtx, g *rdflibgo.Graph, cands []bgpCandidate) {
	if offPathProbes {
		return
	}
	limit := bgpProbeLimit
	for i := range cands {
		if c := &cands[i]; !c.path && !c.capped {
			limit = min(limit, c.count)
		}
	}
	if limit < bgpProbeStart {
		return
	}
	for i := range cands {
		c := &cands[i]
		if !c.pathProbe {
			continue
		}
		if ec.poll() {
			return // a store error or a done context: the plan no longer matters
		}
		if ec != nil && ec.probeSteps > probeAllowance(ec) {
			return
		}
		if pathProbeHook != nil {
			pathProbeHook()
		}
		n := probePath(ec, g, c.tp.PredicatePath, c.start, c.o, limit)
		if n < limit {
			c.count, c.pathExact = n, true
			limit = n
		}
	}
}

// probeAllowance is how many traversal steps the path probes of this
// evaluation may have taken before the planner stops probing: the floor plus
// a share of the evaluation's work so far. Past it paths rank unprobed.
func probeAllowance(ec *evalCtx) int {
	return probeFloor + ec.n/bgpProbeShare
}

// bgpCostKey orders candidates: connected before disconnected, exact before
// capped, then by estimated cost. Ties keep the written order, because
// orderBGP only replaces its pick on a strictly smaller key.
type bgpCostKey struct {
	disconnected bool
	capped       bool
	cost         float64
}

func (k bgpCostKey) less(o bgpCostKey) bool {
	if k.disconnected != o.disconnected {
		return !k.disconnected
	}
	if k.capped != o.capped {
		return !k.capped
	}
	return k.cost < o.cost
}

// cost scores the candidate given the variables bound by patterns already
// chosen. A disconnected candidate shares no variable with them and still has
// variables of its own to bind.
func (c *bgpCandidate) cost(bound map[string]struct{}, anyChosen bool) bgpCostKey {
	exact := !c.path || c.pathExact
	if exact && c.count == 0 {
		return bgpCostKey{} // an empty pattern empties the BGP; run it first
	}
	cost := float64(c.count)
	if !exact {
		// Paths are unprobed; bgpProbeLimit is above every probed count.
		cost = float64(bgpProbeLimit) * float64(1+c.pathPenalty())
	}
	connected, free := false, false
	for pos, v := range c.vars {
		if v == "" {
			continue
		}
		if _, ok := bound[v]; ok {
			connected = true
			cost /= bgpPositionDivisor[pos]
		} else {
			free = true
		}
	}
	return bgpCostKey{
		disconnected: anyChosen && !connected && free,
		capped:       c.capped || !exact,
		cost:         cost,
	}
}

// pathPenalty is 2 for a path with no endpoint known before evaluation, 1 for
// one known endpoint and 0 for both.
func (c *bgpCandidate) pathPenalty() int { return 2 - c.fixed }

// probeCount counts matches up to limit. A QueryableStore gets the limit
// pushed down, which matters for SQL and remote backends where an abandoned
// iteration may still have fetched the whole result.
func probeCount(ec *evalCtx, g *rdflibgo.Graph, s rdflibgo.Subject, p *rdflibgo.URIRef, o rdflibgo.Term, limit int) int {
	ctx := ec.context()
	seq := g.Triples(ctx, s, p, o)
	if qs, ok := g.Store().(store.QueryableStore); ok {
		seq = qs.TriplesWithLimit(ctx, rdflibgo.TriplePattern{Subject: s, Predicate: p, Object: o}, g.Identifier(), limit, 0)
	}
	n := 0
	for _, err := range seq {
		if err != nil {
			ec.fail(err)
			return n
		}
		n++
		if n >= limit {
			break
		}
	}
	return n
}

// probePath counts the pairs of a property path, with at least one endpoint
// known, up to limit, by evaluating it and stopping there. A probe that runs
// out of steps (bgpPathProbeSteps) returns limit: its count is unknown, and
// the path keeps the rank of an unprobed one.
func probePath(ec *evalCtx, g *rdflibgo.Graph, p paths.Path, s, o rdflibgo.Term, limit int) int {
	n := 0
	ctx := paths.WithStepLimit(ec.context(), bgpPathProbeSteps)
	if ec != nil {
		ctx = paths.WithStepsUsed(ctx, &ec.probeSteps)
	}
	for _, err := range paths.EvalFrom(ctx, p, g, s, o) {
		if errors.Is(err, paths.ErrStepLimit) {
			return limit
		}
		if err != nil {
			ec.fail(err)
			return n
		}
		n++
		if n >= limit {
			break
		}
	}
	return n
}

func isVarTripleTerm(s string) bool {
	return strings.HasPrefix(s, "<<( ") && tripleTermHasVariables(s)
}
