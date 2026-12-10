package shacl

import (
	"errors"
	"fmt"
	"sort"
	"strconv"

	"github.com/tggo/goRDFlib/term"
)

// SHACL-AF rules (§7).
//
// A rule is attached to a shape with sh:rule and infers new triples about that
// shape's focus nodes. Two kinds are defined:
//
//	sh:TripleRule   sh:subject/sh:predicate/sh:object, each a node expression
//	sh:SPARQLRule   sh:construct, a CONSTRUCT query with $this pre-bound
//
// Execution order is the spec's, not a fixed point: shapes run in ascending
// sh:order, and within a shape its rules run in ascending sh:order, each once
// per focus node. Chaining is expressed by ordering — the spec's own example
// infers uncles at sh:order 1 so that cousins can be inferred from them at 2.
// WithRuleIteration re-runs the set to a fixed point instead, for shapes that
// rely on it.

// afRule is one sh:rule.
type afRule struct {
	shapeID     Term
	node        Term
	order       float64
	deactivated bool
	conditions  []Term // shape IDs the focus node must conform to

	// Exactly one of these is set.
	triple *tripleRule
	query  string // sh:construct, prefixes already applied
}

type tripleRule struct {
	subject   NodeExpr
	predicate NodeExpr
	object    NodeExpr
}

// ruleGroup is the rules of one shape, in execution order.
type ruleGroup struct {
	shapeID Term
	order   float64
	rules   []afRule
}

// applyRules runs the rules in groups (see loadRules) against the data graph
// and returns how many triples were added.
//
// problems holds, for each shape, one error for each of its rules that failed,
// or the error of the iteration limit, in execution order. They do not stop the
// later shapes. When the context is done, or a query or a write fails, the pass
// stops: err is set and problems is nil.
func (ctx *afContext) applyRules(groups []ruleGroup) (total int, problems []error, err error) {
	seen := make(map[string]bool)
	// A shape one of whose rules failed stops iterating after that round (it
	// is not run again), as it did when each shape iterated on its own.
	failed := make(map[string]bool)
	for round := 0; ; round++ {
		roundAdded := 0
		var productive []ruleGroup
		for _, group := range groups {
			if failed[group.shapeID.String()] {
				continue
			}
			if serr := stopped(ctx.ctx); serr != nil {
				return total, nil, serr
			}
			added, groupProblems := ctx.applyGroup(group)
			total += added
			roundAdded += added
			if added > 0 {
				productive = append(productive, group)
			}
			if ferr := ctx.failure(); ferr != nil && stopped(ctx.ctx) == nil {
				return total, nil, ferr
			}
			if serr := stopped(ctx.ctx); serr != nil {
				// A rule whose query was cut short inferred less than it should
				// have; the run is reported as stopped, not as a malformed rule.
				return total, nil, serr
			}
			if len(groupProblems) > 0 {
				failed[group.shapeID.String()] = true
			}
			// The same malformed rule fails the same way in every round.
			for _, p := range groupProblems {
				if msg := p.Error(); !seen[msg] {
					seen[msg] = true
					problems = append(problems, p)
				}
			}
		}

		if !ctx.cfg.ruleIteration || roundAdded == 0 {
			return total, problems, nil
		}
		if round+1 >= ctx.cfg.ruleIterationLimit {
			for _, group := range productive {
				problems = append(problems, fmt.Errorf("%w: the rules of %s were still producing triples after %d rounds; raise it with WithRuleIterationLimit, or drop WithRuleIteration to make a single ordered pass",
					ErrRuleIterationLimit, group.shapeID, ctx.cfg.ruleIterationLimit))
			}
			return total, problems, nil
		}
	}
}

// applyGroup runs one shape's rules once, in sh:order. It returns how many
// triples were added and one error for each rule that failed. When the context
// is done, or a query or a write fails, it returns early with no error:
// applyRules checks for that.
//
// Repeating the pass until nothing is added (WithRuleIteration) is applyRules'
// job, and it repeats the pass over all shapes together: a rule of one shape
// may feed a rule of another.
func (ctx *afContext) applyGroup(group ruleGroup) (int, []error) {
	// The evaluation context is rebuilt each pass: a rule that inferred an
	// rdf:type changes which nodes the next pass's targets select.
	eval := ctx.evalCtx()
	added := 0
	var problems []error
	for i := range group.rules {
		if stopped(ctx.ctx) != nil {
			return added, nil
		}
		n, err := ctx.applyRule(eval, group.shapeID, &group.rules[i])
		ctx.fail(eval.guard.err) // a query of a condition or target failed
		added += n
		if ctx.failure() != nil && stopped(ctx.ctx) == nil {
			return added, nil
		}
		if err != nil {
			problems = append(problems, err)
		}
	}
	return added, problems
}

func (ctx *afContext) applyRule(eval *evalContext, shapeID Term, rule *afRule) (int, error) {
	if rule.deactivated {
		return 0, nil
	}
	shape := eval.shapesMap[shapeID.String()]
	if shape == nil {
		return 0, nil
	}
	focusNodes := ctx.applicableFocusNodes(eval, shape, rule)
	if len(focusNodes) == 0 {
		return 0, nil
	}
	if rule.triple != nil {
		return ctx.applyTripleRule(eval, rule, focusNodes)
	}
	return ctx.applySPARQLRule(eval, rule, focusNodes)
}

// applicableFocusNodes returns the shape's focus nodes that pass every
// sh:condition of the rule.
func (ctx *afContext) applicableFocusNodes(eval *evalContext, shape *Shape, rule *afRule) []Term {
	focusNodes := resolveTargets(eval, shape)
	// A deactivated shape (sh:deactivated, constant or a node expression per
	// focus node) takes part in nothing, rules included (SHACL 2.1.5).
	if shape.Deactivated || !shape.deactivatedNode.IsNone() {
		kept := focusNodes[:0:0]
		for _, fn := range focusNodes {
			if !eval.isDeactivatedAt(shape, fn) {
				kept = append(kept, fn)
			}
		}
		focusNodes = kept
	}
	if len(rule.conditions) == 0 {
		return focusNodes
	}

	// Conditions are resolved once, not per focus node: an anonymous condition
	// has to be parsed, and doing that inside the loop would re-parse it for
	// every node the shape targets.
	conditions := make([]*Shape, 0, len(rule.conditions))
	for _, cond := range rule.conditions {
		if s := resolveShape(eval, cond); s != nil {
			conditions = append(conditions, s)
			continue
		}
		// A condition that names something which is not a shape can never be
		// satisfied. Treating it as satisfied would silently widen the rule to
		// every focus node, which is the more damaging reading.
		ctx.cfg.report(fmt.Errorf("%w: the sh:condition %s of rule %s is not a shape, so the rule can never fire",
			ErrMalformedRule, cond, rule.node))
		return nil
	}

	var out []Term
	for _, fn := range focusNodes {
		ok := true
		for _, condShape := range conditions {
			if len(validateShapeOnNode(eval, condShape, fn)) > 0 {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, fn)
		}
	}
	return out
}

// resolveShape looks a shape up by node, parsing an anonymous one on demand.
//
// SHACL-AF lets a sh:condition or sh:filterShape be written inline as a blank
// node with constraints on it. Such a shape is not typed sh:NodeShape and so is
// not in the shapes map, but it is still a shape and must be evaluated.
func resolveShape(eval *evalContext, node Term) *Shape {
	if s, ok := eval.shapesMap[node.String()]; ok && s != nil {
		return s
	}
	if s := parseAdHocShape(eval.shapesGraph, node, eval.shapesMap); s != nil {
		return s
	}
	return nil
}

func (ctx *afContext) applyTripleRule(eval *evalContext, rule *afRule, focusNodes []Term) (int, error) {
	added := 0
	for _, fn := range focusNodes {
		exprCtx := &nodeExprContext{
			dataGraph:   ctx.dataGraph,
			shapesGraph: ctx.shapesGraph,
			shapesMap:   eval.shapesMap,
			focusNode:   fn,
			af:          ctx,
			guard:       eval.sharedGuard(),
		}
		subjects := evalLenient(exprCtx, rule.triple.subject)
		predicates := evalLenient(exprCtx, rule.triple.predicate)
		objects := evalLenient(exprCtx, rule.triple.object)

		for _, s := range subjects {
			if s.IsLiteral() {
				// A literal cannot be a subject; RDF has no way to state it.
				continue
			}
			for _, p := range predicates {
				if !p.IsIRI() {
					continue
				}
				for _, o := range objects {
					isNew, err := ctx.addTriple(s, p, o)
					if err != nil {
						ctx.abort(err)
						return added, err
					}
					if isNew {
						added++
					}
				}
			}
		}
	}
	return added, nil
}

func (ctx *afContext) applySPARQLRule(eval *evalContext, rule *afRule, focusNodes []Term) (int, error) {
	added := 0
	var firstErr error
	g := eval.sharedGuard()
	for _, fn := range focusNodes {
		if err := stopped(ctx.ctx); err != nil {
			return added, err
		}
		if !g.spend(queryCost) {
			return added, g.workFailure()
		}
		query, bindings := preBindThis(rule.query, fn)
		triples, err := executeSPARQLConstruct(orBackground(ctx.ctx), ctx.dataGraph, query, bindings, ctx.functionsAtDepth(1, ctx.fail, g))
		if err != nil {
			if errors.Is(err, ErrQueryFailed) {
				// The store failed, which is not a malformed rule: the pass
				// stops, because what the rule would have inferred is unknown.
				ctx.fail(err)
				return added, fmt.Errorf("sh:construct of %s: %w", rule.node, err)
			}
			if firstErr == nil {
				firstErr = fmt.Errorf("%w: sh:construct of %s: %w", ErrMalformedRule, rule.node, err)
			}
			continue
		}
		for _, t := range triples {
			isNew, err := ctx.addTriple(t.Subject, t.Predicate, t.Object)
			if err != nil {
				ctx.abort(err)
				return added, err
			}
			if isNew {
				added++
			}
		}
	}
	return added, firstErr
}

// addTriple adds a triple to the data graph, reporting whether it was new.
// The indexes are rebuilt here, with the run's context, after an earlier Add
// invalidated them, so a store that fails mid-run is an error and not a
// triple wrongly judged new.
func (ctx *afContext) addTriple(s, p, o Term) (bool, error) {
	goctx := orBackground(ctx.ctx)
	if err := buildIndexes(goctx, ctx.dataGraph); err != nil {
		return false, err
	}
	if ctx.dataGraph.Has(&s, &p, &o) {
		return false, nil
	}
	if err := ctx.dataGraph.Add(goctx, s, p, o); err != nil {
		return false, err
	}
	return true, nil
}

// preBindThis binds $this in a rule's query to the focus node.
//
// The focus node is passed as an initial binding, never spliced into the query
// text. A blank-node label written in a query is a fresh query-scoped node
// rather than a reference to the one in the data (SPARQL 1.1 §4.1.4), and an
// IRI written into a sub-SELECT's projection or GROUP BY is not SPARQL (#55);
// a binding is what SHACL means by pre-binding (§5.3.1) in both cases.
func preBindThis(query string, focusNode Term) (string, map[string]term.Term) {
	return normalizeDollarVars(query), map[string]term.Term{"this": toTerm(focusNode)}
}

// loadRules reads every sh:rule in the shapes graph, grouped by the shape it is
// attached to and sorted into execution order. It also returns the first
// problem of each rule it could not load; the others are still loaded.
func (ctx *afContext) loadRules() ([]ruleGroup, []error) {
	g := ctx.shapesGraph
	rulePred := IRI(SHRule)

	byShape := make(map[string]*ruleGroup)
	var errs []error
	for _, t := range g.All(nil, &rulePred, nil) {
		rule, err := ctx.parseRule(t.Subject, t.Object)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		key := t.Subject.String()
		group := byShape[key]
		if group == nil {
			group = &ruleGroup{shapeID: t.Subject, order: numericProperty(g, t.Subject, SHOrder)}
			byShape[key] = group
		}
		group.rules = append(group.rules, *rule)
	}

	groups := make([]ruleGroup, 0, len(byShape))
	for _, group := range byShape {
		sort.SliceStable(group.rules, func(i, j int) bool { return group.rules[i].order < group.rules[j].order })
		groups = append(groups, *group)
	}
	// Shapes are ordered by sh:order, then by identity so that two shapes with
	// the same order still run in a reproducible sequence.
	sort.SliceStable(groups, func(i, j int) bool {
		if groups[i].order != groups[j].order {
			return groups[i].order < groups[j].order
		}
		return groups[i].shapeID.String() < groups[j].shapeID.String()
	})
	return groups, sortErrors(errs)
}

func (ctx *afContext) parseRule(shapeID, node Term) (*afRule, error) {
	g := ctx.shapesGraph
	rule := &afRule{
		shapeID: shapeID,
		node:    node,
		order:   numericProperty(g, node, SHOrder),
	}
	if d := g.Objects(node, IRI(SH+"deactivated")); len(d) > 0 {
		rule.deactivated = d[0].Value() == "true"
	}
	// sh:condition may be given repeatedly or once as an RDF list.
	for _, c := range g.Objects(node, IRI(SHCondition)) {
		firstPred := IRI(RDFFirst)
		if g.Has(&c, &firstPred, nil) {
			rule.conditions = append(rule.conditions, g.RDFList(c)...)
			continue
		}
		rule.conditions = append(rule.conditions, c)
	}

	isTriple := g.HasType(node, IRI(SHTripleRule))
	isSPARQL := g.HasType(node, IRI(SHSPARQLRule))
	switch {
	case isTriple && isSPARQL:
		return nil, fmt.Errorf("%w: %s is declared both a sh:TripleRule and a sh:SPARQLRule", ErrMalformedRule, node)
	case isTriple:
		tr, err := ctx.parseTripleRule(node)
		if err != nil {
			return nil, err
		}
		rule.triple = tr
	case isSPARQL:
		construct := g.Objects(node, IRI(SHConstruct))
		if len(construct) == 0 {
			return nil, fmt.Errorf("%w: the sh:SPARQLRule %s has no sh:construct", ErrMalformedRule, node)
		}
		rule.query = resolvePrefixes(g, node) + construct[0].Value()
	default:
		return nil, fmt.Errorf("%w: %s is neither a sh:TripleRule nor a sh:SPARQLRule; a sh:rule must be typed as one of them", ErrMalformedRule, node)
	}
	return rule, nil
}

func (ctx *afContext) parseTripleRule(node Term) (*tripleRule, error) {
	g := ctx.shapesGraph
	tr := &tripleRule{}
	for _, part := range []struct {
		pred string
		dst  *NodeExpr
	}{
		{SHSubject, &tr.subject},
		{SHPredicate, &tr.predicate},
		{SHObject, &tr.object},
	} {
		vals := g.Objects(node, IRI(part.pred))
		if len(vals) == 0 {
			return nil, fmt.Errorf("%w: the sh:TripleRule %s has no %s", ErrMalformedRule, node, shortName(part.pred))
		}
		if len(vals) > 1 {
			return nil, fmt.Errorf("%w: the sh:TripleRule %s has %d values for %s; it must have exactly one", ErrMalformedRule, node, len(vals), shortName(part.pred))
		}
		expr, err := parseAFNodeExpr(ctx, vals[0], 0)
		if err != nil {
			return nil, fmt.Errorf("%s of %s: %w", shortName(part.pred), node, err)
		}
		*part.dst = expr
	}
	return tr, nil
}

// numericProperty reads a numeric property such as sh:order, defaulting to 0 as
// the spec requires when it is absent or not a number.
func numericProperty(g *Graph, node Term, pred string) float64 {
	vals := g.Objects(node, IRI(pred))
	if len(vals) == 0 {
		return 0
	}
	v, err := strconv.ParseFloat(vals[0].Value(), 64)
	if err != nil {
		return 0
	}
	return v
}

// shortName renders a SHACL IRI as sh:local for error messages.
func shortName(iri string) string {
	if len(iri) > len(SH) && iri[:len(SH)] == SH {
		return "sh:" + iri[len(SH):]
	}
	return iri
}
