package sparql

import (
	rdflibgo "github.com/tggo/goRDFlib"
)

// joinSide is the right side of a join evaluated without initial bindings
// (evalPattern and eachSolution), asked for its solutions one left row at a
// time.
//
// A BGP or a SERVICE clause takes each row as bindings, through
// evalPatternWithBindings. Any other right side is a group whose solutions do
// not depend on the left row (SPARQL 1.1 §18.2.1), so matching it in full once
// per row repeats the same work for every row. One without expressions
// (expressionFree) is instead evaluated with the row's values substituted, an
// index nested-loop join that only touches the triples that can match. Any
// other is evaluated once, when the first row asks, and its solutions are
// joined with each row. A right side that calls a function giving each call
// its own value, such as RAND or STRUUID, is still evaluated once per row, as
// is every right side while offJoinRightSide is set.
//
// A joinSide is not safe for concurrent use.
type joinSide struct {
	ec          *evalCtx
	g           *rdflibgo.Graph
	pattern     Pattern
	prefixes    map[string]string
	namedGraphs map[string]*rdflibgo.Graph

	// perRow is whether the right side is evaluated for every row through
	// evalPatternWithBindings.
	perRow bool
	// free describes an expression-free right side, which takes a row's
	// values by substitution; nil otherwise.
	free *rightSide
	// once indexes the right side's solutions once evaluated is set.
	once      *rowIndex
	evaluated bool
	// pre, on the pre-bound path, holds the initial bindings: a side
	// evaluated once is evaluated with them (evalPatternPreBound).
	pre map[string]rdflibgo.Term
	// graph, for a free GRAPH ?g side, decides when substituting each row
	// costs more than evaluating once (graph_join.go); nil otherwise.
	graph *graphJoin
}

func newJoinSide(ec *evalCtx, g *rdflibgo.Graph, pattern Pattern, prefixes map[string]string, namedGraphs map[string]*rdflibgo.Graph) *joinSide {
	pattern = ec.mergeJoined(pattern) // a join of BGPs is one BGP (bgp_merge.go)
	j := &joinSide{ec: ec, g: g, pattern: pattern, prefixes: prefixes, namedGraphs: namedGraphs}
	switch pattern.(type) {
	case *BGP, *ServicePattern:
		j.perRow = true
		return j
	}
	if offJoinRightSide || callsVolatileFunction(pattern) {
		j.perRow = true
		return j
	}
	if joinRightSideHook != nil {
		joinRightSideHook()
	}
	if rs := ec.rightSideOf(pattern); rs.free && len(rs.vars) > 0 {
		j.free = rs
		j.graph = newGraphJoin(pattern, namedGraphs)
	}
	return j
}

// rows returns the right side's solutions for the left row lb. When filter is
// true, only those compatible with lb join it; otherwise all of them do.
func (j *joinSide) rows(lb map[string]rdflibgo.Term) (rows []map[string]rdflibgo.Term, filter bool) {
	if j.perRow {
		switch j.pattern.(type) {
		case *BGP, *ServicePattern:
		default:
			if j.pre != nil {
				// evalPatternWithBindings would evaluate this group without
				// the initial bindings and filter afterwards, which is wrong
				// for a non-monotonic group (an OPTIONAL or MINUS over a
				// pre-bound variable): evaluate it with them, then keep what
				// the row allows.
				return compatibleWith(j.ec, evalPatternPreBound(j.ec, j.g, j.pattern, j.pre, j.prefixes, j.namedGraphs), lb), false
			}
		}
		return evalPatternWithBindings(j.ec, j.g, j.pattern, lb, j.prefixes, j.namedGraphs), false
	}
	if j.free != nil && j.free.bindsAVariableIn(lb, nil) && !j.graph.joinOnce(j) {
		return evalPatternPreBound(j.ec, j.g, j.pattern, lb, j.prefixes, j.namedGraphs), false
	}
	if !j.evaluated {
		if j.pre != nil {
			j.once = newRowIndex(evalPatternPreBound(j.ec, j.g, j.pattern, j.pre, j.prefixes, j.namedGraphs))
		} else {
			j.once = newRowIndex(evalPattern(j.ec, j.g, j.pattern, j.prefixes, j.namedGraphs))
		}
		j.evaluated = true
	}
	return j.once.candidates(lb, nil), true
}
