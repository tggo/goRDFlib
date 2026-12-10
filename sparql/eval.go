package sparql

import (
	"context"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strconv"
	"strings"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/internal/bnodes"
	"github.com/tggo/goRDFlib/internal/iri"
	"github.com/tggo/goRDFlib/paths"
	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/term"
)

// baseURIKey is used to pass the query base URI through the prefixes map.
const baseURIKey = "__base__"

// EvalQuery evaluates a parsed SPARQL query against a graph.
// The caller's ParsedQuery is never mutated — prefixes are deep-copied,
// making cached/reused ParsedQuery values safe.
//
// It cannot be cancelled; EvalQueryContext can.
func EvalQuery(g *rdflibgo.Graph, q *ParsedQuery, initBindings map[string]rdflibgo.Term) (*Result, error) {
	return EvalQueryContext(context.Background(), g, q, initBindings)
}

// evalQuery is EvalQueryContext without the final cancellation check, so that a
// sub-SELECT shares its parent's evalCtx.
func evalQuery(ec *evalCtx, g *rdflibgo.Graph, q *ParsedQuery, initBindings map[string]rdflibgo.Term) (*Result, error) {
	// Deep-copy prefixes to avoid mutating the caller's ParsedQuery,
	// making cached/reused ParsedQuery values safe.
	qCopy := *q
	origPrefixes := qCopy.Prefixes
	q = &qCopy
	q.Prefixes = make(map[string]string, len(origPrefixes)+2)
	for k, v := range origPrefixes {
		q.Prefixes[k] = v
	}
	if q.BaseURI != "" {
		q.Prefixes[baseURIKey] = q.BaseURI
	}
	// Set query start time so NOW() returns a stable value per SPARQL spec
	// (§17.4.5.1: the same value in every call of one query execution). A
	// sub-SELECT has a prologue of its own, so the time lives on the
	// evaluation, not on the query: outer and inner NOW() agree.
	if ts, ok := q.Prefixes[queryStartTimeKey]; ok {
		ec.adoptStartTime(ts)
	} else {
		q.Prefixes[queryStartTimeKey] = ec.startTime()
	}
	var solutions []map[string]rdflibgo.Term
	if initBindings != nil && len(initBindings) > 0 {
		solutions = evalPatternPreBound(ec, g, q.Where, initBindings, q.Prefixes, q.NamedGraphs)
		// Ensure initBindings are present in all solution rows
		for i, s := range solutions {
			if ec.stop() {
				return nil, nil
			}
			ns := copyBindings(s)
			for k, v := range initBindings {
				if _, ok := ns[k]; !ok {
					ns[k] = v
				}
			}
			solutions[i] = ns
		}
	} else {
		solutions = evalPatternUpTo(ec, g, q.Where, q.Prefixes, q.NamedGraphs, pushdownLimit(q))
	}
	if ec.poll() {
		return nil, nil
	}

	switch q.Type {
	case "SELECT":
		return evalSelect(ec, g, q, solutions)
	case "ASK":
		// GROUP BY and HAVING apply to ASK as to every query form (§18.2.4.1):
		// ASK { ... } GROUP BY ?s HAVING (COUNT(*) > 1) is false when no
		// group passes, though the pattern matches.
		if isGrouped(q) {
			solutions = evalAggregation(ec, g, q, solutions)
			if ec.poll() {
				return nil, nil
			}
			return &Result{Type: "ASK", AskResult: len(solutions) > 0}, nil
		}
		// Pushdown: single BGP triple pattern → store.Exists. Not under initial
		// bindings: the store would be asked for the bare pattern, and solutions
		// already holds what matches with them.
		if tp := extractSimpleBGP(q.Where); tp != nil && len(ec.pre) == 0 {
			if qs, ok := g.Store().(store.QueryableStore); ok {
				pat := buildStorePattern(tp, q.Prefixes)
				found, err := qs.Exists(ec.context(), pat, g.Identifier())
				if err != nil {
					ec.fail(err)
					return nil, nil
				}
				return &Result{Type: "ASK", AskResult: found}, nil
			}
		}
		return &Result{Type: "ASK", AskResult: len(solutions) > 0}, nil
	case "CONSTRUCT":
		// CONSTRUCT WHERE shorthand: derive template from WHERE BGP
		if len(q.Construct) == 0 && q.Where != nil {
			q.Construct = extractTemplateFromPattern(q.Where)
		}
		solutions = applyModifiers(ec, g, q, solutions)
		return evalConstruct(ec, g, q, solutions)
	case "DESCRIBE":
		solutions = applyModifiers(ec, g, q, solutions)
		if ec.poll() {
			return nil, nil
		}
		return evalDescribe(ec, g, q, solutions)
	default:
		return nil, fmt.Errorf("unsupported query type: %s", q.Type)
	}
}

// applyModifiers applies ORDER BY, OFFSET and LIMIT to the solutions of a
// CONSTRUCT or DESCRIBE query (same as SELECT).
// isGrouped reports whether q groups its solutions: GROUP BY, or an aggregate in
// SELECT, HAVING or ORDER BY (one implicit group, §11.2).
func isGrouped(q *ParsedQuery) bool {
	return len(q.GroupBy) > 0 || hasAggregates(q)
}

// applyModifiers applies the solution modifiers of a CONSTRUCT or DESCRIBE:
// GROUP BY/HAVING, ORDER BY, OFFSET, LIMIT. The grammar gives every query
// form the same SolutionModifier (§18.2.4.1); a template or DESCRIBE ?v then
// sees the grouped rows, where only group keys are bound.
func applyModifiers(ec *evalCtx, g *rdflibgo.Graph, q *ParsedQuery, solutions []map[string]rdflibgo.Term) []map[string]rdflibgo.Term {
	if isGrouped(q) {
		solutions = evalAggregation(ec, g, q, solutions)
	}
	if len(q.OrderBy) > 0 {
		orderBy, _ := orderAggregates(q)
		sortSolutions(ec, solutions, func(a, b map[string]rdflibgo.Term) int {
			for _, ob := range orderBy {
				va := evalExprWithGraph(ec, ob.Expr, a, q.Prefixes, g, q.NamedGraphs)
				vb := evalExprWithGraph(ec, ob.Expr, b, q.Prefixes, g, q.NamedGraphs)
				c := compareTermValues(va, vb)
				if ob.Desc {
					c = -c
				}
				if c != 0 {
					return c
				}
			}
			return 0
		})
	}
	if q.Offset > 0 {
		if q.Offset >= len(solutions) {
			solutions = nil
		} else {
			solutions = solutions[q.Offset:]
		}
	}
	if q.Limit >= 0 && q.Limit < len(solutions) {
		solutions = solutions[:q.Limit]
	}
	return solutions
}

func evalSelect(ec *evalCtx, g *rdflibgo.Graph, q *ParsedQuery, solutions []map[string]rdflibgo.Term) (*Result, error) {
	// Aggregation
	if isGrouped(q) {
		solutions = evalAggregation(ec, g, q, solutions)
	}

	// A trailing VALUES clause is joined with the grouped solutions, before
	// the SELECT expressions see them (SPARQL 1.2 §18.2.4.1).
	if q.TrailingValues != nil {
		rows := evalPattern(ec, g, q.TrailingValues, q.Prefixes, q.NamedGraphs)
		var joined []map[string]rdflibgo.Term
		for _, s := range solutions {
			for _, r := range rows {
				if ec.stop() {
					return nil, nil
				}
				if isCompatible(s, r) {
					if ec.produced(1) {
						return nil, nil // over the WithMaxSolutions budget
					}
					joined = append(joined, mergeBindings(s, r))
				}
			}
		}
		solutions = joined
	}

	// Project expressions
	if len(q.ProjectExprs) > 0 {
		kept := solutions[:0]
		for _, s := range solutions {
			if ec.stop() {
				return nil, nil
			}
			ns := copyBindings(s)
			ec.nextSolution()
			fits := true
			for _, pe := range q.ProjectExprs {
				val := evalExprWithGraph(ec, pe.Expr, ns, q.Prefixes, g, q.NamedGraphs)
				if !fitsInitialBinding(ec.pre, pe.Var, val) {
					fits = false // incompatible with the initial binding: no solution
					break
				}
				if val != nil {
					ns[pe.Var] = val
				}
			}
			if fits {
				kept = append(kept, ns)
			}
		}
		solutions = kept
	}

	// ORDER BY
	if len(q.OrderBy) > 0 {
		orderBy, _ := orderAggregates(q)
		sortSolutions(ec, solutions, func(a, b map[string]rdflibgo.Term) int {
			for _, ob := range orderBy {
				va := evalExprWithGraph(ec, ob.Expr, a, q.Prefixes, g, q.NamedGraphs)
				vb := evalExprWithGraph(ec, ob.Expr, b, q.Prefixes, g, q.NamedGraphs)
				c := compareTermValues(va, vb)
				if ob.Desc {
					c = -c
				}
				if c != 0 {
					return c
				}
			}
			return 0
		})
	}

	// DISTINCT
	if q.Distinct {
		seen := make(map[string]bool)
		var unique []map[string]rdflibgo.Term
		for _, s := range solutions {
			if ec.stop() {
				return nil, nil
			}
			k := solutionKey(s, q.Variables)
			if !seen[k] {
				seen[k] = true
				unique = append(unique, s)
			}
		}
		solutions = unique
	}

	// Pushdown: LIMIT/OFFSET over a single BGP triple pattern with no
	// ORDER BY, DISTINCT, GROUP BY, aggregates, or project expressions →
	// use store.TriplesWithLimit to avoid materializing all results.
	// Not for LIMIT 0, which asks for no rows: TriplesWithLimit takes 0 as
	// "no limit".
	if (q.Limit > 0 || q.Limit < 0 && q.Offset > 0) &&
		len(q.OrderBy) == 0 && !q.Distinct &&
		len(q.GroupBy) == 0 && !hasAggregates(q) &&
		len(q.ProjectExprs) == 0 && len(ec.pre) == 0 {
		// Not under initial bindings: the store would be asked for the bare
		// pattern, and the rows it returns replace the pre-bound ones, so a
		// sub-SELECT { ?this p ?o } LIMIT 1 with ?this pre-bound answered
		// from the first triple of p of any subject.
		if tp := extractSimpleBGP(q.Where); tp != nil {
			if qs, ok := g.Store().(store.QueryableStore); ok {
				pat := buildStorePattern(tp, q.Prefixes)
				limit := q.Limit
				if limit < 0 {
					limit = 0 // 0 means no limit in TriplesWithLimit
				}
				solutions = nil
				qs.TriplesWithLimit(ec.context(), pat, g.Identifier(), limit, q.Offset)(func(t rdflibgo.Triple, err error) bool {
					ec.fail(err)
					if ec.stop() {
						return false
					}
					row := make(map[string]rdflibgo.Term)
					if strings.HasPrefix(tp.Subject, "?") {
						row[tp.Subject[1:]] = t.Subject
					}
					if strings.HasPrefix(tp.Predicate, "?") {
						row[tp.Predicate[1:]] = t.Predicate
					}
					if strings.HasPrefix(tp.Object, "?") {
						row[tp.Object[1:]] = t.Object
					}
					solutions = append(solutions, row)
					return true
				})
				goto projectVars
			}
		}
	}

	// OFFSET
	if q.Offset > 0 {
		if q.Offset >= len(solutions) {
			solutions = nil
		} else {
			solutions = solutions[q.Offset:]
		}
	}

	// LIMIT
	if q.Limit >= 0 && q.Limit < len(solutions) {
		solutions = solutions[:q.Limit]
	}

projectVars:
	// Determine variables
	vars := q.Variables
	if vars == nil {
		vars = selectStarVars(q.Where, solutions)
	}

	// Project
	if vars != nil {
		projected := make([]map[string]rdflibgo.Term, len(solutions))
		for i, s := range solutions {
			if ec.stop() {
				return nil, nil
			}
			row := make(map[string]rdflibgo.Term)
			for _, v := range vars {
				if val, ok := s[v]; ok {
					row[v] = val
				}
			}
			projected[i] = row
		}
		solutions = projected
	}

	return &Result{Type: "SELECT", Vars: vars, Bindings: solutions}, nil
}

// --- Aggregation ---

// hasAggregates reports whether q uses an aggregate in SELECT, HAVING or ORDER
// BY. Without GROUP BY, all its solutions are then one group (§11.2).
func hasAggregates(q *ParsedQuery) bool {
	if projectsAggregate(q) || containsAggregate(q.Having) {
		return true
	}
	for _, ob := range q.OrderBy {
		if containsAggregate(ob.Expr) {
			return true
		}
	}
	return false
}

func projectsAggregate(q *ParsedQuery) bool {
	for _, pe := range q.ProjectExprs {
		if containsAggregate(pe.Expr) {
			return true
		}
	}
	return false
}

func containsAggregate(expr Expr) bool {
	switch e := expr.(type) {
	case *FuncExpr:
		if isAggregateFuncName(e.Name) {
			return true
		}
		for _, a := range e.Args {
			if containsAggregate(a) {
				return true
			}
		}
	case *BinaryExpr:
		return containsAggregate(e.Left) || containsAggregate(e.Right)
	case *UnaryExpr:
		return containsAggregate(e.Arg)
	}
	return false
}

func isAggregateFuncName(name string) bool {
	switch name {
	case "COUNT", "SUM", "AVG", "MIN", "MAX", "GROUP_CONCAT", "SAMPLE":
		return true
	}
	return false
}

func evalAggregation(ec *evalCtx, g *rdflibgo.Graph, q *ParsedQuery, solutions []map[string]rdflibgo.Term) []map[string]rdflibgo.Term {
	// Pushdown: simple COUNT(*) or COUNT(?var) over a single unfiltered BGP
	// with no GROUP BY or HAVING → use store.Count to avoid materializing all
	// results. HAVING filters the one group, so it can remove the row.
	// The store counts the bare pattern, so not with initial bindings (they
	// restrict it), and COUNT(?var) only for a variable of the pattern (any
	// other is unbound in every row and counts 0).
	if len(q.GroupBy) == 0 && q.Having == nil && len(q.ProjectExprs) == 1 && len(ec.pre) == 0 {
		pe := q.ProjectExprs[0]
		if fe, ok := pe.Expr.(*FuncExpr); ok && fe.Name == "COUNT" && !fe.Distinct {
			if tp := extractSimpleBGP(q.Where); tp != nil && countsPatternRows(fe, tp) {
				if qs, okQ := g.Store().(store.QueryableStore); okQ {
					pat := buildStorePattern(tp, q.Prefixes)
					cnt, err := qs.Count(ec.context(), pat, g.Identifier())
					if err != nil {
						ec.fail(err)
						return nil
					}
					row := map[string]rdflibgo.Term{
						pe.Var: rdflibgo.NewLiteral(cnt, rdflibgo.WithDatatype(rdflibgo.XSDInteger)),
					}
					return []map[string]rdflibgo.Term{row}
				}
			}
		}
	}

	type group struct {
		keyBinds map[string]rdflibgo.Term
		members  []map[string]rdflibgo.Term
	}

	groups := make(map[string]*group)
	var order []string

	// A group's key is the TermKey of each GROUP BY value, prefixed with its
	// length, built in one buffer: the map lookup with string(key) does not
	// allocate, so only a new group pays for its key and its bindings.
	vals := make([]rdflibgo.Term, len(q.GroupBy))
	var key []byte
	hasAlias := false
	for _, alias := range q.GroupByAliases {
		hasAlias = hasAlias || alias != ""
	}
	for _, s := range solutions {
		if ec.stop() {
			return nil
		}
		key = key[:0]
		fits := true
		for i, gExpr := range q.GroupBy {
			vals[i] = evalExprWithGraph(ec, gExpr, s, q.Prefixes, g, q.NamedGraphs)
			if i < len(q.GroupByAliases) && q.GroupByAliases[i] != "" &&
				!fitsInitialBinding(ec.pre, q.GroupByAliases[i], vals[i]) {
				fits = false // the group's ?v meets the initial binding as a join
			}
			k := ""
			if vals[i] != nil {
				k = term.TermKey(vals[i])
			}
			key = strconv.AppendInt(key, int64(len(k)), 10)
			key = append(key, ':')
			key = append(key, k...)
		}
		if !fits {
			continue
		}
		if hasAlias {
			// GROUP BY (expr AS ?v) binds ?v in every solution of the
			// group (§18.2.4.1), so HAVING, the projection and aggregates
			// see it. The row is copied: s may be shared.
			s = copyBindings(s)
			for i, alias := range q.GroupByAliases {
				if alias != "" && vals[i] != nil {
					s[alias] = vals[i]
				}
			}
		}
		grp, exists := groups[string(key)]
		if !exists {
			keyBinds := make(map[string]rdflibgo.Term, len(q.GroupBy))
			for i, gExpr := range q.GroupBy {
				val := vals[i]
				if ve, ok := gExpr.(*VarExpr); ok && val != nil {
					keyBinds[ve.Name] = val
				}
				// Check if this GROUP BY expr has an AS alias
				if i < len(q.GroupByAliases) && q.GroupByAliases[i] != "" {
					if val != nil {
						keyBinds[q.GroupByAliases[i]] = val
					} else if pv, ok := ec.pre[q.GroupByAliases[i]]; ok && !offPreBoundAssignJoin {
						keyBinds[q.GroupByAliases[i]] = pv // an error leaves the initial binding in place
					}
				}
			}
			grp = &group{keyBinds: keyBinds}
			k := string(key)
			groups[k] = grp
			order = append(order, k)
		}
		grp.members = append(grp.members, s)
	}

	// Empty input with aggregates but no explicit GROUP BY → one empty group
	if len(groups) == 0 && hasAggregates(q) && len(q.GroupBy) == 0 {
		groups[""] = &group{keyBinds: map[string]rdflibgo.Term{}}
		order = append(order, "")
	}

	_, orderAggs := orderAggregates(q)
	var result []map[string]rdflibgo.Term
	for _, k := range order {
		if ec.stop() {
			return nil
		}
		grp := groups[k]
		row := copyBindings(grp.keyBinds)
		ec.nextSolution()

		fits := true
		for _, pe := range q.ProjectExprs {
			val := evalAggExprWithGraph(ec, pe.Expr, grp.members, q.Prefixes, g, q.NamedGraphs)
			if !fitsInitialBinding(ec.pre, pe.Var, val) {
				fits = false
				break
			}
			if val != nil {
				row[pe.Var] = val
			} else if pv, ok := ec.pre[pe.Var]; ok && !offPreBoundAssignJoin {
				row[pe.Var] = pv // an error leaves the initial binding in place
			}
		}
		if !fits {
			continue
		}

		if q.Having != nil {
			hval := evalAggExprWithGraph(ec, q.Having, grp.members, q.Prefixes, g, q.NamedGraphs)
			if !effectiveBooleanValue(hval) {
				continue
			}
		}

		for i, agg := range orderAggs {
			if val := evalAggregateWithGraph(ec, agg, grp.members, q.Prefixes, g, q.NamedGraphs); val != nil {
				row[orderAggregateVar(i)] = val
			}
		}

		result = append(result, row)
	}
	return result
}

func evalAggExpr(expr Expr, group []map[string]rdflibgo.Term, prefixes map[string]string) rdflibgo.Term {
	return evalAggExprWithGraph(nil, expr, group, prefixes, nil, nil)
}

// evalAggExprWithGraph evaluates a projection or HAVING expression over one
// group. Non-aggregate parts see the group's first solution, and EXISTS is
// evaluated against g (SPARQL 1.1 §17.4.1.4: EXISTS is a built-in usable in
// any expression, not only in FILTER).
func evalAggExprWithGraph(ec *evalCtx, expr Expr, group []map[string]rdflibgo.Term, prefixes map[string]string, g *rdflibgo.Graph, namedGraphs map[string]*rdflibgo.Graph) rdflibgo.Term {
	if expr == nil {
		return nil
	}
	switch e := expr.(type) {
	case *FuncExpr:
		if isAggregateFuncName(e.Name) {
			return evalAggregateWithGraph(ec, e, group, prefixes, g, namedGraphs)
		}
		if len(group) > 0 {
			return evalExprWithGraph(ec, e, group[0], prefixes, g, namedGraphs)
		}
		return nil
	case *ExistsExpr:
		row := map[string]rdflibgo.Term{}
		if len(group) > 0 {
			row = group[0]
		}
		return evalExprWithGraph(ec, e, row, prefixes, g, namedGraphs)
	case *BinaryExpr:
		left := evalAggExprWithGraph(ec, e.Left, group, prefixes, g, namedGraphs)
		right := evalAggExprWithGraph(ec, e.Right, group, prefixes, g, namedGraphs)
		return evalBinaryOp(e.Op, left, right)
	case *UnaryExpr:
		arg := evalAggExprWithGraph(ec, e.Arg, group, prefixes, g, namedGraphs)
		return evalUnaryOp(e.Op, arg)
	case *VarExpr:
		if len(group) > 0 {
			return group[0][e.Name]
		}
		return nil
	case *LiteralExpr:
		return e.Value
	case *IRIExpr:
		return rdflibgo.NewURIRefUnsafe(resolveIRI(e.Value, prefixes))
	}
	return nil
}

func evalAggregate(fe *FuncExpr, group []map[string]rdflibgo.Term, prefixes map[string]string) rdflibgo.Term {
	return evalAggregateWithGraph(nil, fe, group, prefixes, nil, nil)
}

func evalAggregateWithGraph(ec *evalCtx, fe *FuncExpr, group []map[string]rdflibgo.Term, prefixes map[string]string, g *rdflibgo.Graph, namedGraphs map[string]*rdflibgo.Graph) rdflibgo.Term {
	var vals []rdflibgo.Term
	hasError := false
	for _, s := range group {
		if ec.stop() {
			return nil
		}
		if fe.Star {
			vals = append(vals, rdflibgo.NewLiteral(1))
		} else if len(fe.Args) > 0 {
			v := evalExprWithGraph(ec, fe.Args[0], s, prefixes, g, namedGraphs)
			if v != nil {
				vals = append(vals, v)
				// For numeric aggregates, non-numeric values are errors
				if fe.Name == "SUM" || fe.Name == "AVG" {
					if !isNumericTerm(v) {
						hasError = true
					}
				}
			}
		}
	}

	if fe.Distinct {
		if fe.Star {
			// For COUNT(DISTINCT *), deduplicate based on full solution rows
			seen := make(map[string]bool)
			count := 0
			for _, s := range group {
				k := solutionKey(s, nil)
				if !seen[k] {
					seen[k] = true
					count++
				}
			}
			if fe.Name == "COUNT" {
				return rdflibgo.NewLiteral(count, rdflibgo.WithDatatype(rdflibgo.XSDInteger))
			}
		}
		seen := make(map[string]bool)
		var unique []rdflibgo.Term
		for _, v := range vals {
			k := v.N3()
			if !seen[k] {
				seen[k] = true
				unique = append(unique, v)
			}
		}
		vals = unique
	}

	switch fe.Name {
	case "COUNT":
		return rdflibgo.NewLiteral(len(vals), rdflibgo.WithDatatype(rdflibgo.XSDInteger))
	case "SUM", "AVG":
		// §18.5.1: Sum folds op:numeric-add over the values, starting from
		// integer 0, so the result has the promoted type of its inputs; Avg is
		// Sum / Count, and 0 for an empty group.
		if hasError {
			return nil
		}
		var sum rdflibgo.Term = rdflibgo.NewLiteral("0", rdflibgo.WithDatatype(rdflibgo.XSDInteger))
		for _, v := range vals {
			if sum = arithmetic("+", sum, v); sum == nil {
				return nil
			}
		}
		if fe.Name == "SUM" || len(vals) == 0 {
			return sum
		}
		return arithmetic("/", sum, rdflibgo.NewLiteral(strconv.Itoa(len(vals)), rdflibgo.WithDatatype(rdflibgo.XSDInteger)))
	case "MIN":
		if len(vals) == 0 {
			return nil
		}
		m := vals[0]
		for _, v := range vals[1:] {
			if compareTermValues(v, m) < 0 {
				m = v
			}
		}
		return m
	case "MAX":
		if len(vals) == 0 {
			return nil
		}
		m := vals[0]
		for _, v := range vals[1:] {
			if compareTermValues(v, m) > 0 {
				m = v
			}
		}
		return m
	case "GROUP_CONCAT":
		var parts []string
		for _, v := range vals {
			parts = append(parts, termString(v))
		}
		return rdflibgo.NewLiteral(strings.Join(parts, fe.Separator))
	case "SAMPLE":
		if len(vals) > 0 {
			return vals[0]
		}
		return nil
	}
	return nil
}

// --- CONSTRUCT ---

func evalConstruct(ec *evalCtx, g *rdflibgo.Graph, q *ParsedQuery, solutions []map[string]rdflibgo.Term) (*Result, error) {
	result := rdflibgo.NewGraph()
	for _, sol := range solutions {
		if ec.stop() {
			return nil, nil
		}
		// SPARQL 1.1 §16.2.1: the blank nodes of the template are fresh for
		// each solution, and shared by all template triples of that solution.
		scope := bnodes.New(false)
		for _, tmpl := range q.Construct {
			s := resolveTemplateValue(tmpl.Subject, sol, q.Prefixes, scope)
			p := resolveTemplateValue(tmpl.Predicate, sol, q.Prefixes, scope)
			o := resolveTemplateValue(tmpl.Object, sol, q.Prefixes, scope)
			if s == nil || p == nil || o == nil {
				continue
			}
			subj, okS := templateSubject(s)
			pred, okP := p.(rdflibgo.URIRef)
			if !okS || !okP {
				continue
			}
			// An in-memory graph fails only on a done context, which must
			// end the query rather than truncate its graph.
			if err := result.Add(ec.context(), subj, pred, o); err != nil {
				ec.fail(err)
				return nil, nil
			}
		}
	}
	return &Result{Type: "CONSTRUCT", Graph: result}, nil
}

func extractTemplateFromPattern(p Pattern) []TripleTemplate {
	switch pat := p.(type) {
	case *BGP:
		var tmpl []TripleTemplate
		for _, t := range pat.Triples {
			tmpl = append(tmpl, TripleTemplate{Subject: t.Subject, Predicate: t.Predicate, Object: t.Object})
		}
		return tmpl
	case *JoinPattern:
		return append(extractTemplateFromPattern(pat.Left), extractTemplateFromPattern(pat.Right)...)
	}
	return nil
}

// resolveTemplateValue instantiates one position of a CONSTRUCT or update
// template. Blank node labels, and the variables the parser generates for [],
// collections and reifiers, map to fresh blank nodes through scope, which the
// caller creates once per instantiation (per solution, or per INSERT DATA
// operation).
func resolveTemplateValue(s string, bindings map[string]rdflibgo.Term, prefixes map[string]string, scope bnodes.Scope) rdflibgo.Term {
	if strings.HasPrefix(s, "?") {
		v := s[1:]
		if val, ok := bindings[v]; ok {
			return val
		}
		if strings.HasPrefix(v, ".reifier") || strings.HasPrefix(v, ".bnode") || strings.HasPrefix(v, ".coll") {
			// "?" cannot start a blank node label, so these keys never
			// collide with a written _:label.
			return scope.Label(s)
		}
		return nil
	}
	if strings.HasPrefix(s, "_:") {
		return scope.Label(s[2:])
	}
	// Triple term in CONSTRUCT template
	if strings.HasPrefix(s, "<<( ") && strings.HasSuffix(s, " )>>") {
		return resolveTripleTermTemplate(s, bindings, prefixes, scope)
	}
	return resolveTermRef(s, prefixes)
}

// templateSubject reports whether t may be the subject of an instantiated
// template triple. A triple term is an object-only term (RDF 1.2 Concepts
// §3.1: the subject is an IRI or a blank node), so a template that puts one
// there, or a variable bound to one, produces no triple.
func templateSubject(t rdflibgo.Term) (rdflibgo.Subject, bool) {
	if _, isTT := t.(rdflibgo.TripleTerm); isTT {
		return nil, false
	}
	subj, ok := t.(rdflibgo.Subject)
	return subj, ok
}

// resolveTripleTermTemplate instantiates "<<( s p o )>>" in a template. Unlike
// resolveTripleTermPattern its components may be blank node labels, which map
// to fresh blank nodes through scope exactly as they do outside the triple
// term, so "_:b e:q 1" and "<<( _:b e:p ?o )>>" name one node.
func resolveTripleTermTemplate(s string, bindings map[string]rdflibgo.Term, prefixes map[string]string, scope bnodes.Scope) rdflibgo.Term {
	parts := splitTripleTermParts(s[4 : len(s)-4])
	if len(parts) != 3 {
		return nil
	}
	st := resolveTemplateValue(parts[0], bindings, prefixes, scope)
	pt := resolveTemplateValue(parts[1], bindings, prefixes, scope)
	ot := resolveTemplateValue(parts[2], bindings, prefixes, scope)
	if st == nil || pt == nil || ot == nil {
		return nil
	}
	subj, ok := templateSubject(st)
	if !ok {
		return nil
	}
	pred, ok := pt.(rdflibgo.URIRef)
	if !ok {
		return nil
	}
	return rdflibgo.NewTripleTerm(subj, pred, ot)
}

func resolveTermRef(s string, prefixes map[string]string) rdflibgo.Term {
	if s == "" {
		return nil
	}
	// Triple term
	if strings.HasPrefix(s, "<<( ") && strings.HasSuffix(s, " )>>") {
		return resolveTripleTermPattern(s, nil, prefixes)
	}
	if strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">") {
		return rdflibgo.NewURIRefUnsafe(resolveIRI(s[1:len(s)-1], prefixes))
	}
	if strings.HasPrefix(s, "\"") || strings.HasPrefix(s, "'") {
		return parseLiteralWithPrefixes(s, prefixes)
	}
	if s == "true" {
		return boolTerm(true)
	}
	if s == "false" {
		return boolTerm(false)
	}
	// Numeric
	if len(s) > 0 && (s[0] >= '0' && s[0] <= '9' || s[0] == '+' || s[0] == '-') {
		if strings.ContainsAny(s, "eE") {
			return rdflibgo.NewLiteral(s, rdflibgo.WithDatatype(rdflibgo.XSDDouble))
		}
		if strings.Contains(s, ".") {
			return rdflibgo.NewLiteral(s, rdflibgo.WithDatatype(rdflibgo.XSDDecimal))
		}
		return rdflibgo.NewLiteral(s, rdflibgo.WithDatatype(rdflibgo.XSDInteger))
	}
	if idx := strings.Index(s, ":"); idx >= 0 {
		prefix := s[:idx]
		local := s[idx+1:]
		local = unescapePNLocal(local)
		if ns, ok := prefixes[prefix]; ok {
			return rdflibgo.NewURIRefUnsafe(ns + local)
		}
	}
	return nil
}

// --- Pattern evaluation ---

func evalPattern(ec *evalCtx, g *rdflibgo.Graph, pattern Pattern, prefixes map[string]string, namedGraphs map[string]*rdflibgo.Graph) []map[string]rdflibgo.Term {
	if pattern == nil {
		return []map[string]rdflibgo.Term{{}}
	}
	pattern = ec.mergeJoined(pattern) // a join of BGPs is one BGP (bgp_merge.go)

	switch p := pattern.(type) {
	case *BGP:
		return evalBGP(ec, g, p.Triples, map[string]rdflibgo.Term{}, prefixes)

	case *JoinPattern:
		left := evalPattern(ec, g, p.Left, prefixes, namedGraphs)
		if len(left) == 0 {
			return nil
		}
		right := newJoinSide(ec, g, p.Right, prefixes, namedGraphs)
		var result []map[string]rdflibgo.Term
		for _, lb := range left {
			if ec.stop() {
				return nil
			}
			rows, filter := right.rows(lb)
			for _, rb := range rows {
				if filter && !isCompatible(lb, rb) {
					continue
				}
				result = append(result, mergeBindings(lb, rb))
				if ec.produced(1) {
					return nil
				}
			}
		}
		return result

	case *OptionalPattern:
		main := evalPattern(ec, g, p.Main, prefixes, namedGraphs)
		if len(main) == 0 {
			return nil
		}
		side := newOptionalSide(ec, g, p.Optional, false, prefixes, namedGraphs)
		var result []map[string]rdflibgo.Term
		for _, mb := range main {
			if ec.stop() {
				return nil
			}
			opt := optionalMatches(ec, g, side, mb, mb, prefixes, namedGraphs)
			if len(opt) > 0 {
				for _, ob := range opt {
					result = append(result, mergeBindings(mb, ob))
					if ec.produced(1) {
						return nil
					}
				}
			} else {
				result = append(result, mb)
				if ec.produced(1) {
					return nil
				}
			}
		}
		return result

	case *UnionPattern:
		left := evalPattern(ec, g, p.Left, prefixes, namedGraphs)
		if ec.poll() {
			return nil
		}
		right := evalPattern(ec, g, p.Right, prefixes, namedGraphs)
		return append(left, right...)

	case *FilterPattern:
		if !offBorrowedRows {
			if _, ok := ec.mergeJoined(p.Pattern).(*BGP); ok {
				// Streamed: a row the filter rejects is never copied out of
				// the BGP's working row (borrowedRow).
				return evalPatternUpTo(ec, g, p, prefixes, namedGraphs, -1)
			}
		}
		inner := evalPattern(ec, g, p.Pattern, prefixes, namedGraphs)
		var result []map[string]rdflibgo.Term
		for _, b := range inner {
			if ec.stop() {
				return nil
			}
			val := evalExprWithGraph(ec, p.Expr, b, prefixes, g, namedGraphs)
			if effectiveBooleanValue(val) {
				result = append(result, b)
			}
		}
		return result

	case *BindPattern:
		inner := evalPattern(ec, g, p.Pattern, prefixes, namedGraphs)
		var result []map[string]rdflibgo.Term
		for _, b := range inner {
			if ec.stop() {
				return nil
			}
			ec.nextSolution()
			val := evalExprWithGraph(ec, p.Expr, b, prefixes, g, namedGraphs)
			nb := copyBindings(b)
			if val != nil {
				nb[p.Var] = val
			}
			result = append(result, nb)
		}
		return result

	case *ValuesPattern:
		var result []map[string]rdflibgo.Term
		for _, row := range p.Values {
			if ec.stop() {
				return nil
			}
			b := make(map[string]rdflibgo.Term)
			for i, v := range p.Vars {
				if i < len(row) && row[i] != nil {
					val := row[i]
					if u, ok := val.(rdflibgo.URIRef); ok {
						if r := resolveIRI(u.Value(), prefixes); r != u.Value() {
							val = rdflibgo.NewURIRefUnsafe(r)
						}
					}
					b[v] = val
				}
			}
			result = append(result, b)
		}
		return result

	case *MinusPattern:
		left := evalPattern(ec, g, p.Left, prefixes, namedGraphs)
		if ec.poll() {
			return nil
		}
		// A pre-bound value is a constant substituted into the whole query,
		// the right side included, and a constant is not a variable the two
		// sides can share: { MINUS { ?this ex:p ?o } } removes nothing from
		// the empty solution, exactly as { MINUS { ex:root ex:p ?o } } does.
		right := newRowIndex(minusRight(ec, g, p.Right, ec.pre, prefixes, namedGraphs))
		var result []map[string]rdflibgo.Term
		for _, lb := range left {
			excluded := false
			for _, rb := range right.candidates(lb, ec.pre) {
				if ec.stop() {
					return nil
				}
				if minusCompatibleExcept(lb, rb, ec.pre) {
					excluded = true
					break
				}
			}
			if !excluded {
				result = append(result, lb)
			}
		}
		return result

	case *GraphPattern:
		return evalGraphPattern(ec, g, p, prefixes, namedGraphs)

	case *ServicePattern:
		return evalService(ec, p, nil, prefixes)

	case *SubqueryPattern:
		subQ := *p.Query // shallow copy; deep-copy mutable fields below
		// Deep-copy NamedGraphs to avoid mutating the original AST
		if namedGraphs != nil {
			ng := make(map[string]*rdflibgo.Graph, len(namedGraphs))
			for k, v := range namedGraphs {
				ng[k] = v
			}
			subQ.NamedGraphs = ng
		}
		// The subquery's own variables are not the outer query's: it sees no
		// initial binding unless they are substituted into every scope.
		inner := ec.subqueryPre(p.Query)
		saved := ec.pre
		ec.pre = inner
		subResult, err := evalQuery(ec, g, &subQ, inner)
		ec.pre = saved
		if err != nil || subResult == nil {
			return nil
		}
		if subResult.Type == "SELECT" {
			return subResult.Bindings
		}
		return nil
	}

	return []map[string]rdflibgo.Term{{}}
}

// compatibleWith keeps the rows that agree with bindings on every variable
// both bind.
func compatibleWith(ec *evalCtx, rows []map[string]rdflibgo.Term, bindings map[string]rdflibgo.Term) []map[string]rdflibgo.Term {
	if len(bindings) == 0 {
		return rows
	}
	kept := make([]map[string]rdflibgo.Term, 0, len(rows))
	for _, r := range rows {
		if ec.stop() {
			return nil
		}
		if isCompatible(bindings, r) {
			kept = append(kept, r)
		}
	}
	return kept
}

func evalGraphPattern(ec *evalCtx, g *rdflibgo.Graph, gp *GraphPattern, prefixes map[string]string, namedGraphs map[string]*rdflibgo.Graph) []map[string]rdflibgo.Term {
	// With no NamedGraphs the dataset has no named graphs, and GRAPH ranges
	// over named graphs only (SPARQL 1.1 §13.3): it matches nothing. It used
	// to fall back to the default graph, which answered GRAPH <any> from it and
	// returned rows with ?g unbound (issue #50). A nil map ranges over nothing
	// and has no entries, so the code below already does that.
	graphName := gp.Name // e.g., "?g" or "<http://...>"
	isVar := strings.HasPrefix(graphName, "?")

	if isVar {
		// GRAPH ?g { ... } — iterate over all named graphs
		varName := graphName[1:]
		probe := newGraphProbe(ec, gp.Pattern, nil, prefixes, len(namedGraphs))
		var results []map[string]rdflibgo.Term
		for name, namedG := range namedGraphs {
			if ec.poll() {
				return nil
			}
			if probe.excludes(ec, namedG) {
				continue
			}
			graphURI := rdflibgo.NewURIRefUnsafe(name)
			// Push graph binding into inner pattern evaluation
			initBindings := map[string]rdflibgo.Term{varName: graphURI}
			inner := evalPatternWithBindings(ec, namedG, gp.Pattern, initBindings, prefixes, namedGraphs)
			for _, b := range inner {
				// A row the inner pattern evaluated with the graph name
				// substituted already binds it to this graph.
				nb := b
				if _, ok := b[varName]; !ok {
					nb = copyBindings(b)
					nb[varName] = graphURI
				}
				results = append(results, nb)
				if ec.produced(1) {
					return nil
				}
			}
		}
		return results
	}

	// GRAPH <specific-uri> { ... }
	resolved := resolvePatternTerm(graphName, nil, prefixes)
	if resolved == nil {
		return nil
	}
	graphIRI := ""
	if u, ok := resolved.(rdflibgo.URIRef); ok {
		graphIRI = u.Value()
	} else {
		graphIRI = resolved.String()
	}

	if namedG, ok := ec.graphNamed(namedGraphs, graphIRI); ok {
		return evalPattern(ec, namedG, gp.Pattern, prefixes, namedGraphs)
	}
	return nil
}

// minusRight evaluates the right side of a MINUS with the initial bindings as
// constants, as it would be with the values written into the query.
func minusRight(ec *evalCtx, g *rdflibgo.Graph, p Pattern, pre map[string]rdflibgo.Term, prefixes map[string]string, namedGraphs map[string]*rdflibgo.Graph) []map[string]rdflibgo.Term {
	if len(pre) == 0 {
		return evalPattern(ec, g, p, prefixes, namedGraphs)
	}
	return evalPatternPreBound(ec, g, p, pre, prefixes, namedGraphs)
}

// minusCompatibleExcept is minusCompatible with the variables of pre left
// out of the shared domain: they are constants, and both sides agree on them
// by construction.
func minusCompatibleExcept(a, b, pre map[string]rdflibgo.Term) bool {
	shared := false
	for k, va := range a {
		vb, ok := b[k]
		if !ok {
			continue
		}
		if term.TermKey(va) != term.TermKey(vb) {
			return false
		}
		if _, constant := pre[k]; !constant {
			shared = true
		}
	}
	return shared
}

func minusCompatible(a, b map[string]rdflibgo.Term) bool {
	shared := false
	for k, va := range a {
		if vb, ok := b[k]; ok {
			shared = true
			if term.TermKey(va) != term.TermKey(vb) {
				return false
			}
		}
	}
	return shared
}

// evalPatternWithBindings evaluates a pattern with the variables of an
// enclosing group already bound — the left side of a join, the main side of an
// OPTIONAL.
//
// Those bindings restrict which solutions match, but they are deliberately not
// visible to expressions inside the pattern: SPARQL 1.1 §18.2.1 puts a variable
// bound in one group out of scope in a sibling group, which is what the bind10
// test checks. Only pre-bound values, which behave as constants substituted
// into the query, cross that boundary — see evalPatternPreBound.
func evalPatternWithBindings(ec *evalCtx, g *rdflibgo.Graph, pattern Pattern, bindings map[string]rdflibgo.Term, prefixes map[string]string, namedGraphs map[string]*rdflibgo.Graph) []map[string]rdflibgo.Term {
	pattern = ec.mergeJoined(pattern) // a join of BGPs is one BGP (bgp_merge.go)
	switch p := pattern.(type) {
	case *BGP:
		return evalBGP(ec, g, p.Triples, bindings, prefixes)
	case *ServicePattern:
		// The row's value of a variable endpoint is what selects the service.
		return compatibleWith(ec, evalService(ec, p, bindings, prefixes), bindings)
	default:
		results := evalPattern(ec, g, pattern, prefixes, namedGraphs)
		var compatible []map[string]rdflibgo.Term
		for _, r := range results {
			if ec.stop() {
				return nil
			}
			if isCompatible(bindings, r) {
				compatible = append(compatible, r)
			}
		}
		return compatible
	}
}

// evalPatternPreBound evaluates a pattern with caller-supplied initial
// bindings, as the SPARQL Protocol's substitution of values into a query.
//
// Pre-bound values are constants, not variables bound by some enclosing group,
// so they are in scope everywhere — including in a BIND or FILTER expression.
// Filtering the results afterwards, which is enough for a BGP, does not achieve
// that: BIND(CONCAT($arg1, $arg2) AS ?result) over pre-bound arguments has to
// see them when the expression runs, or ?result is never bound at all. That is
// exactly how a SHACL function body is written, and how a sh:sparql constraint
// refers to a pre-bound $this.
//
// Variables bound by a join inside the pattern keep the ordinary scoping rules:
// they reach nested patterns through evalPatternWithBindings, which does not
// expose them to expressions.
func evalPatternPreBound(ec *evalCtx, g *rdflibgo.Graph, pattern Pattern, pre map[string]rdflibgo.Term, prefixes map[string]string, namedGraphs map[string]*rdflibgo.Graph) []map[string]rdflibgo.Term {
	if pattern == nil {
		return []map[string]rdflibgo.Term{{}}
	}

	pattern = ec.mergeJoined(pattern) // a join of BGPs is one BGP (bgp_merge.go)

	// evalExpr is given the row plus the pre-bound constants, so an expression
	// sees them without them becoming part of the solution.
	evalWith := func(expr Expr, row map[string]rdflibgo.Term) rdflibgo.Term {
		return evalExprWithGraph(ec, expr, mergeBindings(pre, row), prefixes, g, namedGraphs)
	}

	switch p := pattern.(type) {
	case *BGP:
		return evalBGP(ec, g, p.Triples, pre, prefixes)

	case *ServicePattern:
		return compatibleWith(ec, evalService(ec, p, pre, prefixes), pre)

	case *JoinPattern:
		left := evalPatternPreBound(ec, g, p.Left, pre, prefixes, namedGraphs)
		var result []map[string]rdflibgo.Term
		if sp, ok := p.Right.(*ServicePattern); ok {
			// A SERVICE clause is asked once per left row: its endpoint may be
			// a variable the row binds, and the handler may use the row.
			for _, lb := range left {
				if ec.stop() {
					return nil
				}
				in := mergeBindings(pre, lb)
				for _, rb := range compatibleWith(ec, evalService(ec, sp, in, prefixes), in) {
					result = append(result, mergeBindings(lb, rb))
					if ec.produced(1) {
						return nil
					}
				}
			}
			return result
		}
		if rs := ec.rightSideOf(p.Right); !offPreBoundJoinSubst && rs.free && rs.bindsAVariableOf(left, pre) {
			// A basic graph pattern holds no expression, nor does a UNION or a
			// group of them, so evaluating it with the left row's values
			// substituted (an index nested-loop join) is the same as joining
			// its own solutions with the row, and only touches the triples
			// that can match. This is the common case of a group split by a
			// FILTER, { A FILTER (…) B }, a FILTER over Join(A, B), and of
			// { A { B } UNION { C } }, Join(A, Union(B, C)); EXISTS bodies
			// take this path too, with the outer row pre-bound. When no left
			// row binds a variable of the right side, the right side is the
			// same for every row and is evaluated once, below.
			for _, lb := range left {
				if ec.stop() {
					return nil
				}
				for _, rb := range evalPatternPreBound(ec, g, p.Right, mergeBindings(pre, lb), prefixes, namedGraphs) {
					result = append(result, mergeBindings(lb, rb))
					if ec.produced(1) {
						return nil
					}
				}
			}
			return result
		}
		// The right side sees the pre-bound constants, and the left row only
		// through the ordinary, expression-opaque path. It does not depend on
		// the left row, so it is evaluated once (and not at all for no row),
		// unless it calls a function that may give each row its own value.
		if len(left) == 0 {
			return nil
		}
		var right *rowIndex
		once := !offPreBoundJoinSubst && (len(left) == 1 || !callsVolatileFunction(p.Right))
		if once {
			right = newRowIndex(evalPatternPreBound(ec, g, p.Right, pre, prefixes, namedGraphs))
		}
		for _, lb := range left {
			if ec.stop() {
				return nil
			}
			rows := right
			if !once {
				rows = &rowIndex{rows: evalPatternPreBound(ec, g, p.Right, pre, prefixes, namedGraphs)}
			}
			for _, rb := range rows.candidates(lb, pre) {
				if isCompatible(lb, rb) {
					result = append(result, mergeBindings(lb, rb))
					if ec.produced(1) {
						return nil
					}
				}
			}
		}
		return result

	case *OptionalPattern:
		main := evalPatternPreBound(ec, g, p.Main, pre, prefixes, namedGraphs)
		if len(main) == 0 {
			return nil
		}
		side := newOptionalSide(ec, g, p.Optional, true, prefixes, namedGraphs)
		side.side.pre = pre
		var result []map[string]rdflibgo.Term
		for _, mb := range main {
			if ec.stop() {
				return nil
			}
			opt := optionalMatches(ec, g, side, mb, mergeBindings(pre, mb), prefixes, namedGraphs)
			if len(opt) > 0 {
				for _, ob := range opt {
					result = append(result, mergeBindings(mb, ob))
					if ec.produced(1) {
						return nil
					}
				}
			} else {
				result = append(result, mb)
				if ec.produced(1) {
					return nil
				}
			}
		}
		return result

	case *UnionPattern:
		left := evalPatternPreBound(ec, g, p.Left, pre, prefixes, namedGraphs)
		if ec.poll() {
			return nil
		}
		right := evalPatternPreBound(ec, g, p.Right, pre, prefixes, namedGraphs)
		return append(left, right...)

	case *FilterPattern:
		inner := evalPatternPreBound(ec, g, p.Pattern, pre, prefixes, namedGraphs)
		var result []map[string]rdflibgo.Term
		for _, b := range inner {
			if ec.stop() {
				return nil
			}
			if effectiveBooleanValue(evalWith(p.Expr, b)) {
				result = append(result, b)
			}
		}
		return result

	case *BindPattern:
		inner := evalPatternPreBound(ec, g, p.Pattern, pre, prefixes, namedGraphs)
		result := make([]map[string]rdflibgo.Term, 0, len(inner))
		for _, b := range inner {
			if ec.stop() {
				return nil
			}
			nb := copyBindings(b)
			ec.nextSolution()
			val := evalWith(p.Expr, b)
			if !fitsInitialBinding(pre, p.Var, val) {
				continue
			}
			if val != nil {
				nb[p.Var] = val
			}
			result = append(result, nb)
		}
		return result

	case *MinusPattern:
		left := evalPatternPreBound(ec, g, p.Left, pre, prefixes, namedGraphs)
		if ec.poll() {
			return nil
		}
		right := newRowIndex(minusRight(ec, g, p.Right, pre, prefixes, namedGraphs))
		var result []map[string]rdflibgo.Term
		for _, lb := range left {
			excluded := false
			for _, rb := range right.candidates(lb, pre) {
				if ec.stop() {
					return nil
				}
				if minusCompatibleExcept(lb, rb, pre) {
					excluded = true
					break
				}
			}
			if !excluded {
				result = append(result, lb)
			}
		}
		return result

	case *SubqueryPattern:
		// A FILTER or BIND inside a sub-SELECT observes a pre-bound value
		// like one in the outer query does, so the value is passed into the
		// subquery — for the variables it projects (see subqueryPre).
		inner := ec.subqueryPre(p.Query)
		if len(inner) == 0 {
			return evalPatternWithBindings(ec, g, pattern, pre, prefixes, namedGraphs)
		}
		subQ := *p.Query
		if namedGraphs != nil {
			subQ.NamedGraphs = maps.Clone(namedGraphs)
		}
		saved := ec.pre
		ec.pre = inner
		res, err := evalQuery(ec, g, &subQ, inner)
		ec.pre = saved
		if err != nil || res == nil || res.Type != "SELECT" {
			return nil
		}
		var compatible []map[string]rdflibgo.Term
		for _, r := range res.Bindings {
			if isCompatible(pre, r) {
				compatible = append(compatible, r)
			}
		}
		return compatible

	case *GraphPattern:
		return evalGraphPatternPreBound(ec, p, pre, prefixes, namedGraphs)

	default:
		// VALUES carries no expression that could observe a pre-bound value,
		// so restricting its results is equivalent.
		return evalPatternWithBindings(ec, g, pattern, pre, prefixes, namedGraphs)
	}
}

// fitsInitialBinding reports whether a value computed for v by BIND, a
// projection expression or GROUP BY (expr AS ?v) may stand beside the initial
// binding of v.
//
// An initial binding is not part of the query, so the in-scope rule that makes
// assigning an in-scope variable a syntax error (§18.2.1) cannot see it. The
// assignment is evaluated as it is written, and the initial binding meets the
// result as a Join (§18.5), as a sub-SELECT's projection does and as
// `{ ... } VALUES ?v { ... }` would: an error (§18.2.4.1 Extend: v stays
// unbound) is compatible with anything and the binding stays; an equal term is
// compatible; any other value is not, and the solution is dropped.
// A nil val is an error.
func fitsInitialBinding(pre map[string]rdflibgo.Term, v string, val rdflibgo.Term) bool {
	if offPreBoundAssignJoin || val == nil {
		return true
	}
	pv, ok := pre[v]
	return !ok || term.TermKey(pv) == term.TermKey(val)
}

// subqueryPre returns the initial bindings a subquery q sees. A variable it
// does not project is a different variable that merely shares the name
// (SPARQL 1.1 §18.2.1), so by default it sees only the ones it projects. With
// ParsedQuery.PreBindSubqueries every initial binding is substituted into it,
// projected or not, which is how SHACL defines pre-binding (§5.3.1).
func (ec *evalCtx) subqueryPre(q *ParsedQuery) map[string]rdflibgo.Term {
	if ec.substitute {
		return ec.pre
	}
	inner := projectedBindings(q, ec.pre)
	if len(inner) == 0 {
		return nil
	}
	return inner
}

// projectedBindings returns the pre-bound values of the variables q projects
// as plain variables; all of them for SELECT *. A variable computed by a
// projection expression is not pre-bound inside q: q assigns it.
func projectedBindings(q *ParsedQuery, pre map[string]rdflibgo.Term) map[string]rdflibgo.Term {
	if q.Variables == nil && len(q.ProjectExprs) == 0 {
		// SELECT * projects the variables in scope in its pattern, not
		// every name the caller bound.
		scope := orderedVars{seen: map[string]bool{}}
		addInScopeVars(q.Where, &scope)
		inner := make(map[string]rdflibgo.Term, len(pre))
		for _, v := range scope.order {
			if t, ok := pre[v]; ok {
				inner[v] = t
			}
		}
		return inner
	}
	inner := make(map[string]rdflibgo.Term, len(q.Variables))
	for _, v := range q.Variables {
		if computed(q, v) {
			continue
		}
		if t, ok := pre[v]; ok {
			inner[v] = t
		}
	}
	return inner
}

// computed reports whether q assigns v with (expr AS ?v). Such a variable
// meets the initial binding outside the sub-SELECT, as a Join (§18.5); inside
// it would be written into every row, and DISTINCT would then merge the
// solution whose expression errored with the one that computed the same value.
func computed(q *ParsedQuery, v string) bool {
	for _, pe := range q.ProjectExprs {
		if pe.Var == v {
			return true
		}
	}
	return false
}

// optionalSide is the right side of an OPTIONAL, prepared once per
// evaluation of the OptionalPattern: the top-level FILTERs of its group
// (conds) and the rest of it as a joinSide, so that a group that is not a BGP
// is not matched in full once per left row, exactly as for a join's right
// side. Without initial bindings, the right side's solutions do not depend
// on the left row (SPARQL 1.1 §18.2.1); only the LeftJoin condition does,
// and conds is evaluated per row. On the pre-bound path that holds too, but
// the side evaluated once must be evaluated with the initial bindings
// (joinSide.pre): they are constants in every scope, triple patterns
// included. Evaluated without them, a pre-bound variable inside a nested
// OPTIONAL matched anything, and filtering those rows by the binding
// afterwards dropped the left row instead of leaving it unextended.
//
// An optionalSide is not safe for concurrent use.
type optionalSide struct {
	conds []Expr
	side  *joinSide
}

func newOptionalSide(ec *evalCtx, g *rdflibgo.Graph, opt Pattern, preBound bool, prefixes map[string]string, namedGraphs map[string]*rdflibgo.Graph) *optionalSide {
	var conds []Expr
	for {
		f, ok := opt.(*FilterPattern)
		if !ok {
			break
		}
		conds = append(conds, f.Expr)
		opt = f.Pattern
	}
	side := newJoinSide(ec, g, opt, prefixes, namedGraphs)
	if !side.perRow && optionalRightSideHook != nil {
		optionalRightSideHook(preBound)
	}
	return &optionalSide{conds: conds, side: side}
}

// optionalMatches returns the right-side rows of the OPTIONAL os that join
// with the left row mb. inner is what the right side is evaluated with (mb,
// plus the initial bindings on the pre-bound path).
//
// A FILTER at the top level of the OPTIONAL's group is the condition of the
// LeftJoin (SPARQL 1.1 §18.2.2), evaluated over the merged solution, so it
// sees the left side's variables: OPTIONAL { ?z ex:p ?y FILTER (?y = ?o) }
// with ?o bound on the left (#58). Evaluating it inside the right side, as
// any other group, hides the left row from it — the rule for a join's right
// side (§18.2.1, W3C bind10), not for this.
func optionalMatches(ec *evalCtx, g *rdflibgo.Graph, os *optionalSide, mb, inner map[string]rdflibgo.Term, prefixes map[string]string, namedGraphs map[string]*rdflibgo.Graph) []map[string]rdflibgo.Term {
	rows, filter := os.side.rows(inner)
	if !filter && len(os.conds) == 0 {
		return rows
	}
	// A new slice, never rows[:0]: a right side evaluated once hands every
	// left row the same rows, and filtering them in place would corrupt them.
	var kept []map[string]rdflibgo.Term
	for _, r := range rows {
		if ec.stop() {
			return nil
		}
		if filter && !isCompatible(inner, r) {
			continue
		}
		if len(os.conds) == 0 {
			kept = append(kept, r)
			continue
		}
		merged := mergeBindings(mb, r)
		ok := true
		for _, c := range os.conds {
			if !effectiveBooleanValue(evalExprWithGraph(ec, c, merged, prefixes, g, namedGraphs)) {
				ok = false
				break
			}
		}
		if ok {
			kept = append(kept, r)
		}
	}
	return kept
}

// --- BGP evaluation ---

// evalBGP evaluates a basic graph pattern, choosing the join order first (see
// orderBGP).
func evalBGP(ec *evalCtx, g *rdflibgo.Graph, triples []Triple, bindings map[string]rdflibgo.Term, prefixes map[string]string) []map[string]rdflibgo.Term {
	return evalBGPUpTo(ec, g, triples, bindings, prefixes, 0)
}

// evalBGPUpTo is evalBGP returning at most limit solutions; limit <= 0 means
// all of them.
func evalBGPUpTo(ec *evalCtx, g *rdflibgo.Graph, triples []Triple, bindings map[string]rdflibgo.Term, prefixes map[string]string, limit int) []map[string]rdflibgo.Term {
	return evalBGPInOrder(ec, g, orderBGP(ec, g, triples, bindings, prefixes), bindings, prefixes, limit)
}

// evalBGPInOrder evaluates the triple patterns in the order given and collects
// at most limit solutions (limit <= 0: all of them). Groups of patterns that
// share no variable are evaluated once each and combined (bgp_components.go);
// the patterns of one group are joined as nested loops.
func evalBGPInOrder(ec *evalCtx, g *rdflibgo.Graph, triples []Triple, bindings map[string]rdflibgo.Term, prefixes map[string]string, limit int) []map[string]rdflibgo.Term {
	if comps := bgpComponents(triples, bindings); comps != nil {
		return evalBGPComponents(ec, g, comps, bindings, prefixes, limit)
	}
	return collectBGPSolutions(ec, g, triples, bindings, prefixes, limit)
}

// collectBGPSolutions evaluates the triple patterns as nested loops in the
// order given and collects at most limit solutions (limit <= 0: all of them).
func collectBGPSolutions(ec *evalCtx, g *rdflibgo.Graph, triples []Triple, bindings map[string]rdflibgo.Term, prefixes map[string]string, limit int) []map[string]rdflibgo.Term {
	var results []map[string]rdflibgo.Term
	// With patterns, every row reaching yield was built by the last one, in
	// a map of its own (levelRow) or by matchTripleTermPattern, also fresh.
	// Without, it is the caller's bindings and must be copied.
	owned := len(triples) > 0 && ec != nil && !offOwnedRows
	if owned {
		saved := ec.ownRows
		ec.ownRows = true
		defer func() { ec.ownRows = saved }()
	}
	eachBGPSolution(ec, g, triples, bindings, prefixes, func(b map[string]rdflibgo.Term) bool {
		if !owned {
			b = keepRow(b)
		}
		results = append(results, b)
		return limit <= 0 || len(results) < limit
	})
	return results
}

// eachBGPSolution passes the solutions of the triple patterns, joined as
// nested loops in the order given, to yield, and reports false once yield or
// ec has stopped it. The recursion stays in here so a BGP is planned once, not
// once per partial solution, and so that a caller that has enough solutions
// stops the loops at every depth.
func eachBGPSolution(ec *evalCtx, g *rdflibgo.Graph, triples []Triple, bindings map[string]rdflibgo.Term, prefixes map[string]string, yield func(map[string]rdflibgo.Term) bool) bool {
	if len(triples) == 0 {
		if ec.produced(1) {
			return false
		}
		return yield(bindings)
	}

	tp := triples[0]
	rest := triples[1:]

	if tp.PredicatePath != nil {
		return eachPathSolution(ec, g, tp, rest, bindings, prefixes, yield)
	}

	// Such a triple term resolves to no term below, which would make it a
	// wildcard.
	if unmatchableTripleTerm(tp.Subject) || unmatchableTripleTerm(tp.Object) {
		return true
	}

	// Check for triple term patterns with variables in subject/object
	subjIsVarTT := strings.HasPrefix(tp.Subject, "<<( ") && tripleTermHasVariables(tp.Subject)
	objIsVarTT := strings.HasPrefix(tp.Object, "<<( ") && tripleTermHasVariables(tp.Object)

	var subj rdflibgo.Subject
	var pred *rdflibgo.URIRef
	var obj rdflibgo.Term

	sVal := resolvePatternTerm(tp.Subject, bindings, prefixes)
	if sVal != nil {
		s, ok := sVal.(rdflibgo.Subject)
		if !ok {
			// The term is already bound (e.g. by an enclosing FILTER EXISTS or a
			// preceding pattern) to something that cannot occupy the subject
			// position, such as a literal. No triple can ever match, so the
			// pattern has no solutions. Leaving subj nil here would turn the
			// bound term into a wildcard and produce bogus matches.
			return true
		}
		subj = s
	}

	pVal := resolvePatternTerm(tp.Predicate, bindings, prefixes)
	if pVal != nil {
		u, ok := pVal.(rdflibgo.URIRef)
		if !ok {
			// Bound to a non-IRI: unmatchable in the predicate position.
			return true
		}
		pred = &u
	}

	oVal := resolvePatternTerm(tp.Object, bindings, prefixes)
	obj = oVal

	cont := true
	var scratch map[string]rdflibgo.Term // this level's row, reused per triple (borrowedRow)
	g.Triples(ec.context(), subj, pred, obj)(func(t rdflibgo.Triple, err error) bool {
		ec.fail(err)
		// Checked per matched triple, not per solution: a pattern whose
		// matches all fail a later pattern produces no rows but still works.
		if ec.stop() {
			cont = false
			return false
		}
		nb := levelRow(ec, &scratch, bindings, len(rest) == 0)

		if strings.HasPrefix(tp.Subject, "?") {
			if !bindVar(nb, bindings, tp.Subject[1:], t.Subject) {
				return true // ?x p ?x: the subject differs from the object
			}
		} else if subjIsVarTT {
			// Subject is a triple term pattern with variables — match against graph subject
			if tt, ok := t.Subject.(rdflibgo.TripleTerm); ok {
				matched := matchTripleTermPattern(tt, tp.Subject, nb, prefixes)
				if matched == nil {
					return true // no match, skip
				}
				nb = matched
			} else {
				return true // not a triple term, skip
			}
		}
		if strings.HasPrefix(tp.Predicate, "?") {
			if !bindVar(nb, bindings, tp.Predicate[1:], t.Predicate) {
				return true
			}
		}
		if strings.HasPrefix(tp.Object, "?") {
			if !bindVar(nb, bindings, tp.Object[1:], t.Object) {
				return true
			}
		} else if objIsVarTT {
			// Object is a triple term pattern with variables — match against graph object
			if tt, ok := t.Object.(rdflibgo.TripleTerm); ok {
				matched := matchTripleTermPattern(tt, tp.Object, nb, prefixes)
				if matched == nil {
					return true // no match, skip
				}
				nb = matched
			} else {
				return true // not a triple term, skip
			}
		}

		cont = eachBGPSolution(ec, g, rest, nb, prefixes, yield)
		return cont
	})

	return cont
}

// bindVar binds v to val in nb, the solution being built for one matched
// triple, and reports whether the triple is consistent with it. A variable
// that bindings already held is a constant here: the lookup was restricted to
// it. One that an earlier position of the same pattern just bound (?x ex:p ?x,
// ?s ?s ?o) must match the same term again (SPARQL 1.1 §18.2.2.1: a variable
// in two positions names one value).
func bindVar(nb, bindings map[string]rdflibgo.Term, v string, val rdflibgo.Term) bool {
	cur, ok := nb[v]
	if !ok {
		nb[v] = val
		return true
	}
	if _, was := bindings[v]; was {
		return true
	}
	return term.TermKey(cur) == term.TermKey(val)
}

func eachPathSolution(ec *evalCtx, g *rdflibgo.Graph, tp Triple, rest []Triple, bindings map[string]rdflibgo.Term, prefixes map[string]string, yield func(map[string]rdflibgo.Term) bool) bool {
	gg := (*graph.Graph)(g)

	// Unlike a triple, a path can start at a literal (paths.EvalFrom).
	sVal := resolvePatternTerm(tp.Subject, bindings, prefixes)
	oVal := resolvePatternTerm(tp.Object, bindings, prefixes)
	subj, obj := sVal, oVal

	// A triple term pattern that resolve could not turn into a term (a
	// variable in it is still unbound) is not a wildcard: the path runs open
	// at that end and its pairs are matched against the pattern.
	// The endpoint checks are rarely needed, so they live behind one pointer
	// that stays nil, and out of the callback's captured variables, when no
	// endpoint calls for them (see pathEndChecks).
	chk := newPathEndChecks(ec, tp, bindings, sVal, oVal, subj == nil, obj == nil)

	cont := true
	var scratch map[string]rdflibgo.Term // see eachBGPSolution
	paths.EvalFrom(ec.context(), tp.PredicatePath, gg, subj, obj)(func(pair store.TermPair, err error) bool {
		ec.fail(err)
		if ec.stop() {
			cont = false
			return false
		}
		s, o := pair.First, pair.Second
		// An endpoint written as a triple term with variables that no earlier
		// pattern bound was left open above; the pair's end must match it, and
		// binds its variables.
		var matched map[string]rdflibgo.Term
		if chk != nil && (chk.subjTT || chk.objTT) {
			matched = copyBindings(bindings)
			if chk.subjTT {
				tt, ok := s.(rdflibgo.TripleTerm)
				if !ok {
					return true
				}
				if matched = matchTripleTermPattern(tt, tp.Subject, matched, prefixes); matched == nil {
					return true
				}
			}
			if chk.objTT {
				tt, ok := o.(rdflibgo.TripleTerm)
				if !ok {
					return true
				}
				if matched = matchTripleTermPattern(tt, tp.Object, matched, prefixes); matched == nil {
					return true
				}
			}
		}
		if chk != nil && chk.checkZero && term.TermKey(s) == term.TermKey(o) && !ec.zeroLengthMatches(g, tp, bindings, s, chk.constKeys, prefixes) {
			return true
		}
		nb := matched
		if nb == nil {
			nb = levelRow(ec, &scratch, bindings, len(rest) == 0)
		}

		if strings.HasPrefix(tp.Subject, "?") {
			if !bindVar(nb, bindings, tp.Subject[1:], s) {
				return true
			}
		}
		if strings.HasPrefix(tp.Object, "?") {
			if !bindVar(nb, bindings, tp.Object[1:], o) {
				return true // ?x path ?x: only a path from a node back to itself
			}
		}

		cont = eachBGPSolution(ec, g, rest, nb, prefixes, yield)
		return cont
	})
	return cont
}

func resolvePatternTerm(s string, bindings map[string]rdflibgo.Term, prefixes map[string]string) rdflibgo.Term {
	if strings.HasPrefix(s, "?") {
		v := s[1:]
		if val, ok := bindings[v]; ok {
			return val
		}
		return nil
	}
	// Triple term: <<( s p o )>>
	if strings.HasPrefix(s, "<<( ") && strings.HasSuffix(s, " )>>") {
		return resolveTripleTermPattern(s, bindings, prefixes)
	}
	if strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">") {
		return rdflibgo.NewURIRefUnsafe(resolveIRI(s[1:len(s)-1], prefixes))
	}
	if s == "true" {
		return boolTerm(true)
	}
	if s == "false" {
		return boolTerm(false)
	}
	if strings.HasPrefix(s, "\"") || strings.HasPrefix(s, "'") {
		return parseLiteralWithPrefixes(s, prefixes)
	}
	if len(s) > 0 && (s[0] >= '0' && s[0] <= '9' || s[0] == '+' || s[0] == '-') {
		if strings.ContainsAny(s, "eE") {
			return rdflibgo.NewLiteral(s, rdflibgo.WithDatatype(rdflibgo.XSDDouble))
		}
		if strings.Contains(s, ".") {
			return rdflibgo.NewLiteral(s, rdflibgo.WithDatatype(rdflibgo.XSDDecimal))
		}
		return rdflibgo.NewLiteral(s, rdflibgo.WithDatatype(rdflibgo.XSDInteger))
	}
	if idx := strings.Index(s, ":"); idx >= 0 {
		prefix := s[:idx]
		// PN_LOCAL_ESC: ex:a\/b names <...a/b>, the backslash is not part of
		// the IRI (SPARQL 1.1 grammar [173]).
		local := unescapePNLocal(s[idx+1:])
		if ns, ok := prefixes[prefix]; ok {
			return rdflibgo.NewURIRefUnsafe(ns + local)
		}
	}
	return nil
}

// resolveIRI resolves ref against the query's BASE by RFC 3986 §5.2 when the
// query declares one and ref is relative. An absolute IRI is returned as
// written: resolving it would remove its dot segments, which changes the IRI.
func resolveIRI(ref string, prefixes map[string]string) string {
	base, ok := prefixes[baseURIKey]
	if !ok || iri.IsAbsolute(ref) {
		return ref
	}
	return iri.Resolve(base, ref)
}

// resolveTripleTermPattern resolves a triple term pattern string to a TripleTerm.
// The input format is "<<( s p o )>>" where s, p, o may be variables or concrete terms.
func resolveTripleTermPattern(s string, bindings map[string]rdflibgo.Term, prefixes map[string]string) rdflibgo.Term {
	inner := s[4 : len(s)-4] // strip "<<( " and " )>>"
	parts := splitTripleTermParts(inner)
	if len(parts) != 3 {
		return nil
	}
	st := resolvePatternTerm(parts[0], bindings, prefixes)
	pt := resolvePatternTerm(parts[1], bindings, prefixes)
	ot := resolvePatternTerm(parts[2], bindings, prefixes)
	if st == nil || pt == nil || ot == nil {
		return nil
	}
	subj, ok := st.(rdflibgo.Subject)
	if !ok {
		return nil
	}
	pred, ok := pt.(rdflibgo.URIRef)
	if !ok {
		return nil
	}
	return rdflibgo.NewTripleTerm(subj, pred, ot)
}

// splitTripleTermParts splits the inner part of a triple term into its 3 components.
// Handles nested triple terms like "<<( ... )>>".
func splitTripleTermParts(s string) []string {
	var parts []string
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '<' && i+1 < len(s) && s[i+1] == '<' {
			depth++
			i++ // skip second <
		} else if s[i] == '>' && i+1 < len(s) && s[i+1] == '>' {
			depth--
			i++ // skip second >
		} else if s[i] == '<' {
			// An IRI: a quote in it (<http://example.org/it's>) starts no string.
			for i < len(s) && s[i] != '>' {
				i++
			}
		} else if s[i] == '\\' {
			i++ // an escape in a prefixed name (ex:it\'s)
		} else if s[i] == '"' || s[i] == '\'' {
			// Skip a string, short or long ("""a "quoted" word""").
			rest := s[i:]
			long := len(rest) >= 6 && rest[1] == rest[0] && rest[2] == rest[0]
			end := closingQuoteIndex(rest, rest[0], long)
			switch {
			case end < 0:
				i = len(s)
			case long:
				i += end + 2
			default:
				i += end
			}
		} else if s[i] == ' ' && depth == 0 {
			part := strings.TrimSpace(s[start:i])
			if part != "" {
				parts = append(parts, part)
			}
			start = i + 1
		}
	}
	if start < len(s) {
		part := strings.TrimSpace(s[start:])
		if part != "" {
			parts = append(parts, part)
		}
	}
	return parts
}

// tripleTermHasVariables checks if a triple term pattern string contains variables.
func tripleTermHasVariables(s string) bool {
	if len(s) < 8 {
		return false
	}
	inner := s[4 : len(s)-4]
	parts := splitTripleTermParts(inner)
	for _, p := range parts {
		if strings.HasPrefix(p, "?") {
			return true
		}
		// Recursively check nested triple terms
		if strings.HasPrefix(p, "<<( ") && tripleTermHasVariables(p) {
			return true
		}
	}
	return false
}

// unmatchableTripleTerm reports whether s is a triple term pattern that no
// term can match, whatever its variables are bound to: one with a literal as
// its subject, or a literal or triple term as its predicate, at any depth. It
// is not an RDF term, like a triple with a literal subject (SPARQL 1.1
// §18.1.5), and resolves to none. One that does not have three parts resolves
// to none either. Whether a term is a literal does not depend on the prefixes.
func unmatchableTripleTerm(s string) bool {
	if !strings.HasPrefix(s, "<<( ") || !strings.HasSuffix(s, " )>>") {
		return false
	}
	parts := splitTripleTermParts(s[4 : len(s)-4])
	if len(parts) != 3 {
		return true
	}
	for _, p := range parts[:2] {
		if _, ok := resolvePatternTerm(p, nil, nil).(rdflibgo.Literal); ok {
			return true
		}
	}
	return strings.HasPrefix(parts[1], "<<( ") || unmatchableTripleTerm(parts[0]) || unmatchableTripleTerm(parts[2])
}

// matchTripleTermPattern attempts to match a TripleTerm against a pattern string with variables.
// Returns the variable bindings if successful, or nil if no match.
func matchTripleTermPattern(tt rdflibgo.TripleTerm, pattern string, bindings map[string]rdflibgo.Term, prefixes map[string]string) map[string]rdflibgo.Term {
	inner := pattern[4 : len(pattern)-4]
	parts := splitTripleTermParts(inner)
	if len(parts) != 3 {
		return nil
	}

	nb := copyBindings(bindings)

	// Match each component
	components := []struct {
		pattern string
		actual  rdflibgo.Term
	}{
		{parts[0], tt.Subject()},
		{parts[1], tt.Predicate()},
		{parts[2], tt.Object()},
	}

	for _, c := range components {
		if strings.HasPrefix(c.pattern, "?") {
			varName := c.pattern[1:]
			if existing, ok := nb[varName]; ok {
				if existing.N3() != c.actual.N3() {
					return nil // variable already bound to different value
				}
			} else {
				nb[varName] = c.actual
			}
		} else if strings.HasPrefix(c.pattern, "<<( ") {
			// Nested triple term pattern
			actualTT, ok := c.actual.(rdflibgo.TripleTerm)
			if !ok {
				return nil
			}
			result := matchTripleTermPattern(actualTT, c.pattern, nb, prefixes)
			if result == nil {
				return nil
			}
			nb = result
		} else {
			// Concrete term: resolve and compare
			expected := resolvePatternTerm(c.pattern, nil, prefixes)
			// RDF term identity, as the ground form <<( s p o )>> uses: a
			// triple term holds terms, not values (RDF 1.2 Concepts §3.1), so
			// 1 does not match "1.0"^^xsd:decimal.
			if expected == nil || term.TermKey(expected) != term.TermKey(c.actual) {
				return nil
			}
		}
	}
	return nb
}

// --- Binding helpers ---

func mergeBindings(a, b map[string]rdflibgo.Term) map[string]rdflibgo.Term {
	result := make(map[string]rdflibgo.Term, len(a)+len(b))
	for k, v := range a {
		result[k] = v
	}
	for k, v := range b {
		result[k] = v
	}
	return result
}

func copyBindings(b map[string]rdflibgo.Term) map[string]rdflibgo.Term {
	result := make(map[string]rdflibgo.Term, len(b))
	for k, v := range b {
		result[k] = v
	}
	return result
}

// isCompatible reports whether a and b agree on every variable both bind.
func isCompatible(a, b map[string]rdflibgo.Term) bool {
	if len(b) < len(a) {
		a, b = b, a
	}
	for k, va := range a {
		if vb, ok := b[k]; ok && term.TermKey(va) != term.TermKey(vb) {
			return false
		}
	}
	return true
}

func solutionKey(s map[string]rdflibgo.Term, vars []string) string {
	// Every name and value is length-prefixed, so no variable name or term
	// can run into its neighbour: a blank node label "x|b=1" must not forge a
	// second binding. (Same scheme as the GROUP BY key.)
	var sb strings.Builder
	add := func(name string, v rdflibgo.Term) {
		n3 := v.N3()
		sb.WriteString(strconv.Itoa(len(name)))
		sb.WriteByte(':')
		sb.WriteString(name)
		sb.WriteString(strconv.Itoa(len(n3)))
		sb.WriteByte(':')
		sb.WriteString(n3)
	}
	if vars == nil {
		// SELECT * projects in-scope variables only: a blank-node label or
		// [] is a variable of the pattern, never of the solution (§18.2.1).
		names := make([]string, 0, len(s))
		for k := range s {
			if !isInternalVar(k) {
				names = append(names, k)
			}
		}
		slices.Sort(names)
		for _, k := range names {
			add(k, s[k])
		}
	} else {
		for _, v := range vars {
			if val, ok := s[v]; ok {
				add(v, val)
			}
		}
	}
	return sb.String()
}

// isNumericTerm reports whether t is a well-formed numeric literal.
func isNumericTerm(t rdflibgo.Term) bool {
	_, ok := numericOf(t)
	return ok
}

func isDecimal(t rdflibgo.Term) bool {
	if l, ok := t.(rdflibgo.Literal); ok {
		return l.Datatype() == rdflibgo.XSDDecimal
	}
	return false
}

// formatDecimal writes a float64 (a double or float cast to xsd:decimal) in
// canonical decimal form, through its shortest decimal representation: 0.1
// is "0.1", not the binary expansion 0.1000000000000000055….
func formatDecimal(f float64) string {
	r, ok := new(big.Rat).SetString(strconv.FormatFloat(f, 'f', -1, 64))
	if !ok {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return formatRat(r)
}

// --- QueryableStore pushdown helpers ---

// extractSimpleBGP returns the single triple pattern if the WHERE clause is
// a single BGP with one non-path triple whose terms can be fully resolved
// (no variable-containing triple term patterns). Returns nil otherwise.
// countsPatternRows reports whether COUNT(fe) over the one-pattern BGP tp
// equals the number of triples tp matches: COUNT(*), or COUNT(?v) with ?v a
// variable of tp.
func countsPatternRows(fe *FuncExpr, tp *Triple) bool {
	if fe.Star {
		return true
	}
	if len(fe.Args) != 1 {
		return false
	}
	v, ok := fe.Args[0].(*VarExpr)
	if !ok {
		return false
	}
	n := "?" + v.Name
	return tp.Subject == n || tp.Predicate == n || tp.Object == n
}

func extractSimpleBGP(p Pattern) *Triple {
	bgp, ok := p.(*BGP)
	if !ok || len(bgp.Triples) != 1 {
		return nil
	}
	tp := &bgp.Triples[0]
	if tp.PredicatePath != nil {
		return nil
	}
	// Reject triple term patterns with variables — the store cannot
	// match them; they require the in-memory triple-term matcher.
	if strings.HasPrefix(tp.Subject, "<<( ") && tripleTermHasVariables(tp.Subject) {
		return nil
	}
	if strings.HasPrefix(tp.Object, "<<( ") && tripleTermHasVariables(tp.Object) {
		return nil
	}
	// Nor can it hold a triple term that is no RDF term.
	if unmatchableTripleTerm(tp.Subject) || unmatchableTripleTerm(tp.Object) {
		return nil
	}
	// A variable repeated within the pattern (?x ex:p ?x) constrains the
	// match, and a store pattern has only wildcards: it would count or find
	// every triple of ex:p.
	if isVar(tp.Subject) && (tp.Subject == tp.Predicate || tp.Subject == tp.Object) ||
		isVar(tp.Predicate) && tp.Predicate == tp.Object {
		return nil
	}
	// A literal is allowed as the subject of a pattern but matches no triple
	// (§18.1.5). A store pattern cannot hold one there, and leaving it out
	// would match any subject. Whether a term is a literal does not depend on
	// the prefixes.
	if _, ok := resolvePatternTerm(tp.Subject, nil, nil).(rdflibgo.Literal); ok {
		return nil
	}
	return tp
}

// buildStorePattern converts a parsed triple pattern to a store.TriplePattern
// by resolving concrete terms. Variables become nil (wildcard).
func buildStorePattern(tp *Triple, prefixes map[string]string) term.TriplePattern {
	var pat term.TriplePattern
	s := resolvePatternTerm(tp.Subject, nil, prefixes)
	if s != nil {
		if subj, ok := s.(rdflibgo.Subject); ok {
			pat.Subject = subj
		}
	}
	p := resolvePatternTerm(tp.Predicate, nil, prefixes)
	if p != nil {
		if pred, ok := p.(rdflibgo.URIRef); ok {
			pat.Predicate = &pred
		}
	}
	o := resolvePatternTerm(tp.Object, nil, prefixes)
	pat.Object = o
	return pat
}
