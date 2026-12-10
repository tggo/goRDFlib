package shacl

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"

	"github.com/tggo/goRDFlib/term"
)

// ErrMalformedTarget is reported when a SPARQL-based target cannot be run: a
// sh:targetNode carrying a broken sh:select (SHACL 1.2), or a sh:SPARQLTarget
// carrying one (SHACL-AF). Such a target selects no focus nodes, which reads
// exactly like a target that legitimately matches nothing — and for a sh:rule
// it becomes an inference that silently does not happen. Target resolution has
// no error return, so this reaches the caller through WithErrorHandler.
var ErrMalformedTarget = errors.New("shacl: malformed target")

// ErrMalformedConstraint is reported when the query of a SPARQL-based
// constraint (sh:sparql, or the validator of a SPARQL-based constraint
// component) does not parse. The constraint still produces a violation for
// each focus node, because a constraint that cannot be evaluated must not
// look satisfied; this error is what tells such a violation apart from one
// the data caused. It is reported through WithErrorHandler once per
// constraint per run.
var ErrMalformedConstraint = errors.New("shacl: malformed SPARQL constraint")

// Validate validates dataGraph against shapesGraph and returns a validation report.
//
// With no options this is SHACL Core plus SHACL-SPARQL and SHACL 1.2, which is
// what it has always been. Pass WithAdvancedFeatures to additionally interpret
// SHACL-AF: rules run first and validation sees the triples they infer, custom
// targets are resolved, and SHACL functions become callable. The caller's data
// graph is never modified — rules are applied to a copy.
//
// Validate has no error return, so problems that are not validation results —
// a malformed rule, a rule set that does not terminate — are only visible
// through WithErrorHandler. Use ApplyRules when the inference itself is what
// matters.
//
// Results are sorted by focus node, then path, constraint component and value,
// so the same input gives the same report order on every run; see
// orderResults for how blank nodes are handled.
//
// Validate has no error result. If a graph cannot be read from its store the
// error goes to WithErrorHandler and the report has Err set, Conforms false and
// no Results (see ValidationReport.Err); use ValidateContext to get the error.
func Validate(dataGraph, shapesGraph *Graph, opts ...Option) ValidationReport {
	return Prepare(dataGraph, shapesGraph, opts...).Validate()
}

// ValidateContext is Validate with a context. The context reaches the stores
// the validation reads (SPARQL constraints and targets, rules, SHACL functions,
// and a graph wrapped with NewGraphFromRDF), and stops the run once it is done.
// A stopped run returns an empty report and an error matching ErrCancelled and
// ctx.Err() under errors.Is, never a partial report.
func ValidateContext(ctx context.Context, dataGraph, shapesGraph *Graph, opts ...Option) (ValidationReport, error) {
	p, err := PrepareContext(ctx, dataGraph, shapesGraph, opts...)
	if err != nil {
		return ValidationReport{}, err
	}
	return p.ValidateContext(ctx)
}

// Validate checks the prepared graph without rerunning rules or reparsing shapes.
// Each call uses its own recursion state and preserves ordinary report behavior.
//
// If the run fails (a graph or query could not be read from its store) it
// returns a report with Err set and Conforms false, and reports the error to
// WithErrorHandler; see ValidationReport.Err. Use ValidateContext for the error.
func (p *Prepared) Validate() ValidationReport {
	report, err := p.ValidateContext(context.Background())
	if err != nil {
		if p.err == nil { // Prepare already reported its own
			p.ctx.cfg.report(err)
		}
		return failedReport(err)
	}
	return report
}

// ValidateContext is Prepared.Validate with a context; see ValidateContext.
// The context is checked before each focus node, and once more at the end,
// because a store that gave up on a read reports it as no match.
func (p *Prepared) ValidateContext(goctx context.Context) (ValidationReport, error) {
	if p.err != nil {
		return ValidationReport{}, p.err
	}
	if err := stopped(goctx); err != nil {
		return ValidationReport{}, err
	}
	ctx := p.evaluation(goctx)
	var allResults []ValidationResult

	// Shapes are visited in the order of their keys rather than map order, so
	// that anything reported to the error handler along the way arrives in the
	// same sequence on every run.
	ordered := p.ordered
	if ordered == nil {
		ordered = shapesInOrder(ctx.shapesMap)
	}
	for _, s := range ordered {
		if s.Deactivated {
			continue
		}

		targets := p.targetNodes(ctx, s)
		if len(targets) == 0 {
			continue
		}

		for _, focusNode := range targets {
			if err := stopped(goctx); err != nil {
				return ValidationReport{}, err
			}
			results := validateShapeOnNode(ctx, s, focusNode)
			allResults = append(allResults, results...)
		}
	}
	if err := finished(goctx, ctx); err != nil {
		return ValidationReport{}, err
	}
	// A run that spent its work budget never conforms, wherever it ran out.
	allResults = withWorkViolation(allResults, ctx.guard)

	orderResults(allResults)

	// Source lines are filled in once over the finished report rather than at
	// each place a result is built, so a constraint never has to know that
	// provenance exists. Costs nothing when WithSourceLines was not passed.
	annotateSourceLines(allResults, ctx.cfg.provenance)
	annotateDefaultMessages(allResults, ctx)

	// SHACL 1.2: sh:Debug and sh:Trace severities don't affect sh:conforms
	conforms := true
	for _, r := range allResults {
		sev := r.ResultSeverity.Value()
		if sev != SH+"Debug" && sev != SH+"Trace" {
			conforms = false
			break
		}
	}

	return ValidationReport{
		Conforms: conforms,
		Results:  allResults,
	}, nil
}

// shapesInOrder returns the parsed shapes sorted by their map key.
func shapesInOrder(shapes map[string]*Shape) []*Shape {
	keys := make([]string, 0, len(shapes))
	for k := range shapes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]*Shape, len(keys))
	for i, k := range keys {
		out[i] = shapes[k]
	}
	return out
}

func validateShapeOnNode(ctx *evalContext, s *Shape, focusNode Term) []ValidationResult {
	// A property shape enters the guard in validatePropertyShape; both check
	// sh:deactivated only after entering, see isDeactivated.
	if s.IsProperty && s.Path != nil {
		return validatePropertyShape(ctx, s, focusNode)
	}
	if !ctx.sharedGuard().spend(1) {
		return ctx.workViolation(s, focusNode)
	}
	if stop, results := ctx.tooDeep(s, focusNode); stop {
		return results
	}
	if !ctx.enter(s, focusNode) {
		return nil // see recursionGuard
	}
	defer ctx.leave(s, focusNode)
	// SHACL §2.1.5: every node conforms to a deactivated shape. Top-level
	// validation skips constant ones before getting here; sh:node, sh:and and
	// the other shape-valued constraints did not.
	if ctx.isDeactivated(s, focusNode) {
		return nil
	}
	var results []ValidationResult
	valueNodes := ctx.guard.pushSingle(focusNode)
	defer ctx.guard.popSingle()
	quick := ctx.guard.quick
	for _, c := range s.Constraints {
		results = append(results, c.Evaluate(ctx, s, focusNode, valueNodes)...)
		if quick && len(results) > 0 {
			return results
		}
	}
	for _, ps := range s.Properties {
		results = append(results, validatePropertyShape(ctx, ps, focusNode)...)
		if quick && len(results) > 0 {
			return results
		}
	}

	return results
}

func validatePropertyShape(ctx *evalContext, s *Shape, focusNode Term) []ValidationResult {
	if !ctx.sharedGuard().spend(1) {
		return ctx.workViolation(s, focusNode)
	}
	if stop, results := ctx.tooDeep(s, focusNode); stop {
		return results
	}
	if !ctx.enter(s, focusNode) {
		return nil // see recursionGuard
	}
	defer ctx.leave(s, focusNode)
	if ctx.isDeactivated(s, focusNode) {
		return nil
	}

	var results []ValidationResult
	valueNodes := propertyValueNodes(ctx, s, focusNode)
	if len(valueNodes) > 1 && !ctx.guard.spend(len(valueNodes)-1) {
		return ctx.workViolation(s, focusNode)
	}

	quick := ctx.guard.quick
	for _, c := range s.Constraints {
		results = append(results, c.Evaluate(ctx, s, focusNode, valueNodes)...)
		if quick && len(results) > 0 {
			return results
		}
	}

	for _, ps := range s.Properties {
		for _, vn := range valueNodes {
			results = append(results, validatePropertyShape(ctx, ps, vn)...)
			if quick && len(results) > 0 {
				return results
			}
		}
	}

	return results
}

// propertyValueNodes computes the value nodes of a property shape (SHACL 1.2
// Core, "Value Nodes of Property Shapes"): the nodes the path reaches, plus the
// output of sh:values, and when that set is still empty the output of
// sh:defaultValue. Without sh:values and sh:defaultValue this is the path alone.
func propertyValueNodes(ctx *evalContext, s *Shape, focusNode Term) []Term {
	values := evalPathIn(ctx.sharedGuard(), ctx.dataGraph, s.Path, focusNode)
	if !s.valuesNode.IsNone() {
		values = addDistinct(values, evalValueExpr(ctx, s.Values, s.valuesNode, focusNode))
	}
	if len(values) == 0 && !s.defaultNode.IsNone() {
		values = addDistinct(values, evalValueExpr(ctx, s.DefaultValue, s.defaultNode, focusNode))
	}
	return values
}

// evalValueExpr evaluates the node expression of sh:values or sh:defaultValue
// for focusNode: SPARQL when it is a sh:select / sh:sparqlExpr, otherwise the
// SHACL 1.2 node expression that node describes (a constant, a list, shnex:).
func evalValueExpr(ctx *evalContext, sp *SPARQLValues, node, focusNode Term) []Term {
	if sp != nil {
		return evalSPARQLValues(ctx, sp, focusNode)
	}
	nCtx := &nodeExprContext{
		dataGraph:   ctx.dataGraph,
		shapesGraph: ctx.shapesGraph,
		shapesMap:   ctx.shapesMap,
		focusNode:   focusNode,
		af:          ctx.af,
		guard:       ctx.sharedGuard(),
	}
	return evalLenient(nCtx, parseExpressionFor(ctx, node))
}

// addDistinct appends the terms of add that dst does not hold yet. The value
// nodes of a property shape are a set. dst is never modified in place: it may
// be a slice the path evaluation shares.
func addDistinct(dst, add []Term) []Term {
	if len(add) == 0 {
		return dst
	}
	seen := make(map[ikey]struct{}, len(dst)+len(add))
	out := make([]Term, 0, len(dst)+len(add))
	for _, t := range dst {
		if _, dup := seen[indexKey(t)]; !dup {
			seen[indexKey(t)] = struct{}{}
			out = append(out, t)
		}
	}
	for _, t := range add {
		if _, dup := seen[indexKey(t)]; !dup {
			seen[indexKey(t)] = struct{}{}
			out = append(out, t)
		}
	}
	return out
}

// evalSPARQLValues computes value nodes using a SPARQL query or expression.
func evalSPARQLValues(ctx *evalContext, v *SPARQLValues, focusNode Term) []Term {
	var query string
	if v.Select != "" {
		query = v.Prefixes + v.Select
	} else if v.Expr != "" {
		query = v.Prefixes + "SELECT (" + v.Expr + " AS ?value) WHERE { }"
	} else {
		return nil
	}
	// $this is an initial binding for every kind of focus node (see
	// preBindTerm), never spliced into the text.
	query = replaceVar(query, "$this", "?this")
	initBindings := map[string]term.Term{"this": toTerm(focusNode)}
	if err := checkPreBound(query, nil, initBindings); err != nil {
		ctx.guard.fail(err)
		ctx.reportMalformed(v, IRI(SH+"values"), err)
		return nil
	}
	if !ctx.sharedGuard().spend(queryCost) {
		return nil
	}
	rows, vars, err := executeSPARQLVars(ctx.goContext(), ctx.dataGraph, query, initBindings, nil, ctx.sparqlFuncs())
	if err != nil {
		ctx.guard.fail(err)
		// No value nodes reads like a property with no values; without the
		// report a broken sh:values would pass every constraint quietly.
		ctx.reportMalformed(v, IRI(SH+"values"), err)
		return nil
	}
	// The values are the one projected variable. A row is a map, so with
	// several columns "the first" would be a different one on every run.
	if len(vars) != 1 {
		ctx.reportMalformed(v, IRI(SH+"values"), fmt.Errorf("the query projects %d variables (%v); sh:values needs exactly one", len(vars), vars))
		return nil
	}
	var values []Term
	for _, row := range rows {
		if val, ok := row[vars[0]]; ok {
			values = append(values, val)
		}
	}
	return values
}

// validateNodeAgainstShape validates a single node against a shape (used by logical constraints).
// quickFailure is what a constraint returns in quick mode instead of building a
// result nobody will read. It is shared, carries no data, and must never be
// modified or reach a report.
var quickFailure = []ValidationResult{{}}

// nodeConforms reports whether node conforms to s. It is
// len(validateNodeAgainstShape(ctx, s, node)) == 0 without the cost of the
// violations: in quick mode (recursionGuard.quick, inherited by everything
// evaluated below, since every derived context shares the guard) validation
// returns at the first violation and a constraint may return quickFailure
// instead of a built result. Only sh:or, sh:and and sh:not, which read nothing
// but emptiness, call it; any caller that needs the results, sh:node for its
// Details for one, must use validateNodeAgainstShape.
func nodeConforms(ctx *evalContext, s *Shape, node Term) bool {
	g := ctx.sharedGuard()
	prev := g.quick
	g.quick = true
	ok := len(validateShapeOnNode(ctx, s, node)) == 0
	g.quick = prev
	return ok
}

func validateNodeAgainstShape(ctx *evalContext, s *Shape, node Term) []ValidationResult {
	return validateShapeOnNode(ctx, s, node)
}

// instancesOf returns the subjects with rdf:type class, straight from the data
// graph's POS index. Validation used to build a class -> instances map of the
// whole graph on every run, to read a few entries of it.
func (ctx *evalContext) instancesOf(class Term) []Term {
	return ctx.dataGraph.Subjects(IRI(RDFType), class)
}

// subClasses returns all classes that are rdfs:subClassOf the given class (transitive).
func subClasses(g *Graph, class Term) []Term {
	subClassPred := IRI(RDFSSubClassOf)
	// Find all classes where ?sub rdfs:subClassOf class (reverse lookup), then recurse.
	visited := map[string]bool{class.TermKey(): true}
	queue := []Term{class}
	var result []Term
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		// Find all ?sub where ?sub rdfs:subClassOf cur
		for _, sub := range g.Subjects(subClassPred, cur) {
			k := sub.TermKey()
			if !visited[k] {
				visited[k] = true
				result = append(result, sub)
				queue = append(queue, sub)
			}
		}
	}
	return result
}

// allNodes returns all unique subjects and objects in the data graph.
func allNodes(g *Graph) []Term {
	seen := make(map[string]bool)
	var nodes []Term
	for _, t := range g.Triples() {
		if k := t.Subject.TermKey(); !seen[k] {
			seen[k] = true
			nodes = append(nodes, t.Subject)
		}
		if k := t.Object.TermKey(); !seen[k] {
			seen[k] = true
			nodes = append(nodes, t.Object)
		}
	}
	return nodes
}

func resolveTargets(ctx *evalContext, s *Shape) []Term {
	// seen is allocated by the first target: most shapes of a large shapes
	// graph, property shapes among them, select nothing, and a map per shape
	// per document is the cost. It is keyed like the graph indexes (ikey).
	var seen map[ikey]struct{}
	var targets []Term

	addTarget := func(t Term) {
		key := indexKey(t)
		if _, dup := seen[key]; !dup {
			if seen == nil {
				seen = make(map[ikey]struct{}, 8)
			}
			seen[key] = struct{}{}
			targets = append(targets, t)
		}
	}

	for _, tgt := range s.Targets {
		switch tgt.Kind {
		case TargetNode:
			addTarget(tgt.Value)
		case TargetClass, TargetImplicitClass:
			// Direct instances from pre-built index
			for _, inst := range ctx.instancesOf(tgt.Value) {
				addTarget(inst)
			}
			// Instances of subclasses
			for _, sub := range subClasses(ctx.dataGraph, tgt.Value) {
				for _, inst := range ctx.instancesOf(sub) {
					addTarget(inst)
				}
			}
		case TargetSubjectsOf:
			pred := tgt.Value
			for _, t := range ctx.dataGraph.All(nil, &pred, nil) {
				addTarget(t.Subject)
			}
		case TargetObjectsOf:
			pred := tgt.Value
			for _, t := range ctx.dataGraph.All(nil, &pred, nil) {
				addTarget(t.Object)
			}
		case TargetSPARQL:
			query := tgt.Select
			results, vars, err := executeSPARQLVars(ctx.goContext(), ctx.dataGraph, query, tgt.Bindings, nil, ctx.sparqlFuncs())
			if err != nil {
				ctx.guard.fail(err)
				// A target that selects nothing is indistinguishable from one
				// that is broken, and for a rule it turns into an inference
				// that silently does not happen.
				ctx.report(fmt.Errorf("%w: the SPARQL target of %s: %w", ErrMalformedTarget, s.ID, err))
				continue
			}
			// The target node is ?this. A row is a map, so picking "the first
			// variable" chose a different column on every run. A query that
			// projects one other variable is still unambiguous; anything else
			// is reported rather than guessed.
			col := "this"
			if !slices.Contains(vars, col) {
				if len(vars) != 1 {
					ctx.report(fmt.Errorf("%w: the SPARQL target of %s does not project ?this (it projects %v)", ErrMalformedTarget, s.ID, vars))
					continue
				}
				col = vars[0]
			}
			for _, row := range results {
				if v, ok := row[col]; ok {
					addTarget(v)
				}
			}
		case TargetWhere:
			// sh:targetWhere: target nodes are all nodes in the data graph that
			// conform to the shape described by the targetWhere value.
			twShape := ctx.shapesMap[tgt.Value.String()]
			if twShape != nil {
				candidates := allNodes(ctx.dataGraph)
				for _, node := range candidates {
					results := validateShapeOnNode(ctx, twShape, node)
					if len(results) == 0 {
						addTarget(node)
					}
				}
			}
		}
	}

	// SHACL 1.2: sh:shape — nodes in the data graph that declare sh:shape targeting this shape
	shapePred := IRI(SH + "shape")
	shapeID := s.ID
	for _, sub := range ctx.dataGraph.Subjects(shapePred, shapeID) {
		addTarget(sub)
	}

	return targets
}

// isDeactivated reports whether s is deactivated for focusNode. A constant
// sh:deactivated true deactivates the shape for every node; since SHACL 1.2 the
// value may be a node expression, evaluated with the focus node, and the shape
// is deactivated when its only output node is true.
//
// The caller must have entered (s, focusNode) in the guard. The expression may
// ask whether that very pair conforms (shnex:conformsToShape); it then meets
// the pair in progress and, by the rule of recursionGuard (SHACL 1.0 §3.4.3,
// left to the processor, taken coinductively), gets "conforms". Evaluating it
// before entering made that question start the evaluation again, without end.
// Reading the in-progress pair as conforming is also the reading under which a
// deactivated shape ("every node conforms to it", §2.1.5) and the answer to
// the question agree.
func (ctx *evalContext) isDeactivated(s *Shape, focusNode Term) bool {
	if s.Deactivated {
		return true
	}
	if s.deactivatedNode.IsNone() {
		return false
	}
	out := evalValueExpr(ctx, s.deactivatedSPARQL, s.deactivatedNode, focusNode)
	return len(out) == 1 && out[0].IsLiteral() &&
		out[0].Datatype() == XSD+"boolean" && out[0].Value() == "true"
}

// isDeactivatedAt is isDeactivated for a caller that has not entered the pair:
// it enters it for the duration of the evaluation.
func (ctx *evalContext) isDeactivatedAt(s *Shape, focusNode Term) bool {
	if s.Deactivated {
		return true
	}
	if s.deactivatedNode.IsNone() {
		return false
	}
	if !ctx.enter(s, focusNode) {
		return false // being validated: it was not deactivated when it started
	}
	defer ctx.leave(s, focusNode)
	return ctx.isDeactivated(s, focusNode)
}
