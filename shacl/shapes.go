package shacl

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/tggo/goRDFlib/sparql"
	"github.com/tggo/goRDFlib/term"
)

// Shape represents either a NodeShape or a PropertyShape.
type Shape struct {
	ID          Term
	IsProperty  bool
	Path        *PropertyPath
	Targets     []Target
	Constraints []Constraint
	Severity    Term
	Deactivated bool
	Messages    []Term

	Properties []*Shape // nested sh:property shapes

	Closed            bool
	ClosedByTypes     bool
	IgnoredProperties []Term

	// SHACL 1.2: sh:values — SPARQL-computed value nodes, added to the nodes
	// reached by the path (SHACL 1.2 Core, "Value Nodes of Property Shapes").
	Values *SPARQLValues

	// SHACL 1.2: sh:values and sh:defaultValue as written in the shapes graph.
	// A node expression other than sh:select / sh:sparqlExpr (a constant, a
	// list, a shnex: expression) is evaluated from these. DefaultValue is used
	// only when the path and sh:values yield no value node at all.
	valuesNode, defaultNode Term
	DefaultValue            *SPARQLValues

	// SHACL 1.2: sh:deactivated may be a node expression, evaluated per focus
	// node; Deactivated is true only for the constant true. deactivatedNode is
	// the expression (none for a constant), deactivatedSPARQL its SPARQL form.
	deactivatedNode   Term
	deactivatedSPARQL *SPARQLValues
}

// SPARQLValues represents sh:values with sh:select or sh:sparqlExpr.
type SPARQLValues struct {
	Select   string // SPARQL SELECT query (with prefixes prepended)
	Expr     string // SPARQL expression (wrapped into SELECT)
	Prefixes string // resolved PREFIX declarations
}

// Target represents a target declaration on a shape.
type Target struct {
	Kind   TargetKind
	Value  Term
	Select string // SPARQL query for TargetSPARQL
	// Bindings pre-binds the parameters of a SHACL-AF target type to the
	// values its instance gives. Read-only once the shapes are parsed.
	Bindings map[string]term.Term
}

// TargetKind distinguishes the different SHACL target types.
type TargetKind int

const (
	// TargetNode represents sh:targetNode.
	TargetNode TargetKind = iota
	// TargetClass represents sh:targetClass.
	TargetClass
	// TargetSubjectsOf represents sh:targetSubjectsOf.
	TargetSubjectsOf
	// TargetObjectsOf represents sh:targetObjectsOf.
	TargetObjectsOf
	// TargetImplicitClass represents an implicit class target (shape is also an rdfs:Class or sh:ShapeClass).
	TargetImplicitClass
	// TargetWhere represents sh:targetWhere (SHACL 1.2).
	TargetWhere
	// TargetSPARQL represents a SPARQL-based target (sh:targetNode/sh:targetClass with sh:select).
	TargetSPARQL
)

// String returns a human-readable name for the target kind.
func (k TargetKind) String() string {
	switch k {
	case TargetNode:
		return "targetNode"
	case TargetClass:
		return "targetClass"
	case TargetSubjectsOf:
		return "targetSubjectsOf"
	case TargetObjectsOf:
		return "targetObjectsOf"
	case TargetImplicitClass:
		return "implicitClassTarget"
	case TargetWhere:
		return "targetWhere"
	}
	return "unknown"
}

// Constraint is a single constraint component to evaluate.
//
// Evaluate must treat valueNodes as read-only and must not keep it (or a
// sub-slice) after it returns: for a node shape the validator reuses the
// backing array for the next focus node. Copy the terms if they are needed
// later. Evaluate may be called concurrently from different validation runs.
type Constraint interface {
	Evaluate(ctx *evalContext, shape *Shape, focusNode Term, valueNodes []Term) []ValidationResult
	ComponentIRI() string
}

// evalContext provides access to graphs and shape lookup during evaluation.
type evalContext struct {
	dataGraph   *Graph
	shapesGraph *Graph
	shapesMap   map[string]*Shape

	// cfg carries the caller's options, and with them the error handler. It is
	// how evaluation paths that cannot return an error — target resolution —
	// still make a failure visible. Nil in the internal contexts built to
	// evaluate a shape on its own terms, where no target is resolved.
	cfg *config

	// af is set only when SHACL-AF is enabled. It carries the functions the
	// shapes graph declares, which have to reach every SPARQL query run on
	// its behalf. Nil means AF is off and no AF vocabulary is interpreted.
	af *afContext

	// guard tracks the (shape, focus node) pairs being validated on the current
	// path, so a recursive shape over cyclic data terminates. Every context
	// derived from this one — including the node expression contexts in
	// between — must share it, or a cycle that passes through a context
	// boundary starts with an empty set each time round and never ends.
	guard *recursionGuard
}

// recursionGuard records which (shape, focus node) pairs are in progress.
//
// SHACL 1.0 §3.4.3 leaves the validation of recursive shapes undefined and up
// to the processor. This one takes the coinductive reading: a pair that is
// already being validated further up the current path is assumed to conform
// when it is reached again. A cycle therefore contributes no results of its
// own, while anything that fails anywhere along it is still reported by the
// visit that reaches it first. The set is per path, not a memo: a pair is
// removed once its validation returns, so the same pair reached again on a
// different branch is validated in full.
//
// The pair is keyed by shape ID, not *Shape, because SHACL-AF re-parses the
// shapes graph per rule round and parses anonymous shapes on demand, so one
// shape can have several *Shape values.
//
// The in-progress pairs are kept as a stack, because entering and leaving
// happens for every shape on every focus node. At the depths ordinary shapes
// reach, a linear scan of a few entries is much cheaper than hashing the pair
// into a map, which cost about a third of a validation run that never
// recursed. Past guardScanDepth the stack is mirrored into a map so a deep
// recursion does not turn quadratic.
//
// Detection has to stay immediate: deferring it (letting a pair repeat a few
// levels before recording it) changes the answer for shapes under sh:not,
// where each repetition inverts the result
// (TestRecursion_LogicalConstraints/not).
//
// Not safe for concurrent use; a validation run is single-goroutine.
type recursionGuard struct {
	// ctx is the context the validation runs with (see cancel.go). The guard
	// carries it because every context derived during a run shares the guard;
	// nil means context.Background.
	ctx context.Context

	// cfg is the run's configuration, so that a context built inside an
	// expression, which has none of its own, can still reach the error
	// handler (see evalContext.report). Nil in a guard built by hand.
	cfg *config

	// err is the first failure of the run that is not a finding: a query the
	// engine could not evaluate, which for a store-backed graph means the
	// store failed. The run returns it instead of a report (see runFailure).
	err error

	// quick is set while nodeConforms runs: the caller wants only whether a
	// node conforms, so validation may stop at the first violation and report
	// it without detail. The results of a quick run are never reported.
	quick bool

	stack  []guardKey
	active map[guardKey]struct{} // mirrors stack once it grows past guardScanDepth

	// depthReported is set once the run has reported ErrMaxDepth, so the
	// handler hears of it once per run and not once per pair cut off.
	depthReported bool

	// fnDepth is the nesting level of the function body being evaluated: 0
	// outside every function. A function called from a SPARQL query or a node
	// expression runs at fnDepth+1, whichever of the two the caller was, so
	// the bound of maxFunctionDepth holds across the boundary between them.
	fnDepth int

	// fnDepthReported is set once the run has reported that a query was
	// started past maxFunctionDepth.
	fnDepthReported bool

	// The work budget (budget.go). credit is what is left of the current
	// chunk, chunks the chunks charged so far, workChunks the limit (0: the
	// default). stopErr is set once the run must stop, because the budget is
	// spent (workSpent) or the context is done.
	credit     int
	chunks     int
	workChunks int
	workSpent  bool
	stopErr    error

	// values is a stack of the one-element value-node slices that node
	// shapes pass to their constraints (see pushSingle).
	values []Term

	// malformed holds the constraints whose query failed to parse in this
	// run, so ErrMalformedConstraint is reported once per constraint and not
	// once per focus node.
	malformed map[any]struct{}

	// uniqueIndex caches, per sh:uniqueValuesFor constraint, the target nodes
	// of its shape grouped by their values (see UniqueValuesForConstraint).
	// It lives on the guard because a run is the scope in which the data graph
	// is fixed.
	uniqueIndex map[*UniqueValuesForConstraint]map[string][]Term
}

// guardScanDepth is the stack depth up to which the guard scans instead of
// hashing.
const guardScanDepth = 32

// guardKey identifies a (shape, focus node) pair. Term is comparable, so the
// pair is compared and hashed as it is; building a string key from TermKey
// allocated on every shape entered.
type guardKey struct {
	shape, node Term
}

// pushSingle returns a slice holding only t, cut from a per-run stack, so a
// node shape does not allocate one slice per focus node. Each call must be
// paired with popSingle once the constraints have run.
//
// The slice is valid only until popSingle: its slot is then handed to the next
// focus node, which is the point. A Constraint must therefore not keep its
// valueNodes argument past the call (every built-in one copies what it needs;
// it is documented on Constraint). The capacity is 1, so an append by a
// constraint copies instead of writing into the neighbouring slot. Growing the
// stack moves later slots to a new array and leaves the slices already handed
// out on the old one, untouched. A guard belongs to one run on one goroutine,
// so no locking is needed.
func (g *recursionGuard) pushSingle(t Term) []Term {
	n := len(g.values)
	if n == cap(g.values) {
		grown := make([]Term, n, 2*n+8)
		copy(grown, g.values)
		g.values = grown
	}
	g.values = append(g.values, t)
	return g.values[n : n+1 : n+1]
}

// popSingle releases the slot of the latest pushSingle.
func (g *recursionGuard) popSingle() {
	n := len(g.values) - 1
	g.values[n] = Term{} // do not keep the node alive
	g.values = g.values[:n]
}

// sharedGuard returns ctx's guard, creating it on first use, so that a context
// derived from ctx can be given the same one.
func (ctx *evalContext) sharedGuard() *recursionGuard {
	if ctx.guard == nil {
		ctx.guard = &recursionGuard{}
	}
	return ctx.guard
}

// enter marks (s, node) as in progress. It returns false when the pair already
// is, in which case the caller must treat it as conforming and must not call
// leave.
func (ctx *evalContext) enter(s *Shape, node Term) bool {
	g := ctx.sharedGuard()
	k := guardKey{s.ID, node}
	if g.active == nil {
		for _, busy := range g.stack {
			if busy == k {
				return false
			}
		}
		g.stack = append(g.stack, k)
		if len(g.stack) > guardScanDepth {
			g.active = make(map[guardKey]struct{}, 2*len(g.stack))
			for _, e := range g.stack {
				g.active[e] = struct{}{}
			}
		}
		return true
	}
	if _, busy := g.active[k]; busy {
		return false
	}
	g.active[k] = struct{}{}
	g.stack = append(g.stack, k)
	return true
}

// leave undoes the matching enter. Enter and leave nest, so the pair being
// left is the top of the stack.
func (ctx *evalContext) leave(s *Shape, node Term) {
	g := ctx.guard
	top := g.stack[len(g.stack)-1]
	g.stack = g.stack[:len(g.stack)-1]
	if g.active != nil {
		delete(g.active, top)
		if len(g.stack) <= guardScanDepth/2 {
			g.active = nil // back to scanning; rebuilt if the stack grows again
		}
	}
}

// report hands err to the caller's error handler, if one was installed.
func (ctx *evalContext) report(err error) {
	if err == nil || ctx == nil {
		return
	}
	switch {
	case ctx.cfg != nil:
		ctx.cfg.report(err)
	case ctx.af != nil:
		ctx.af.cfg.report(err)
	case ctx.guard != nil && ctx.guard.cfg != nil:
		ctx.guard.cfg.report(err)
	}
}

// sparqlFuncs returns the functions to bind to a query run for this
// validation: the SHACL-AF functions when SHACL-AF is enabled, and the SHACL
// 1.2 custom functions the shapes graph declares. It is nil when there are
// none.
func (ctx *evalContext) sparqlFuncs() map[string]sparql.ContextFunction {
	if ctx == nil {
		return nil
	}
	return ctx.sparqlFuncsAt(ctx.sharedGuard().fnDepth + 1)
}

// sparqlFuncsAt is sparqlFuncs for a query nested depth levels inside function
// bodies.
func (ctx *evalContext) sparqlFuncsAt(depth int) map[string]sparql.ContextFunction {
	if ctx == nil {
		return nil
	}
	var table map[string]sparql.ContextFunction
	if ctx.af != nil {
		table = ctx.af.functionsAtDepth(depth, ctx.sharedGuard().fail, ctx.guard)
	}
	return ctx.customSPARQLFunctions(table, depth)
}

// parseShapes extracts all NodeShapes and PropertyShapes from the shapes graph.
func parseShapes(g *Graph) map[string]*Shape {
	shapes := make(map[string]*Shape)

	typePred := IRI(RDFType)
	nodeShapeType := IRI(SH + "NodeShape")
	propShapeType := IRI(SH + "PropertyShape")

	for _, t := range g.All(nil, &typePred, &nodeShapeType) {
		s := getOrCreate(shapes, t.Subject)
		s.IsProperty = false
	}
	for _, t := range g.All(nil, &typePred, &propShapeType) {
		s := getOrCreate(shapes, t.Subject)
		s.IsProperty = true
	}
	// Discover sh:ShapeClass shapes (implicit class targets, SHACL 1.2)
	shapeClassType := IRI(SH + "ShapeClass")
	for _, t := range g.All(nil, &typePred, &shapeClassType) {
		s := getOrCreate(shapes, t.Subject)
		s.IsProperty = false
	}

	propPred := IRI(SH + "property")
	for _, t := range g.All(nil, &propPred, nil) {
		ps := getOrCreate(shapes, t.Object)
		ps.IsProperty = true
	}

	pathPred := IRI(SH + "path")
	for _, t := range g.All(nil, &pathPred, nil) {
		ps := getOrCreate(shapes, t.Subject)
		ps.IsProperty = true
	}

	for _, pred := range []string{"targetNode", "targetClass", "targetSubjectsOf", "targetObjectsOf"} {
		p := IRI(SH + pred)
		for _, t := range g.All(nil, &p, nil) {
			getOrCreate(shapes, t.Subject)
		}
	}

	// Discover shapes referenced in logical/shape constraints (may be blank nodes)
	for _, pred := range []string{"and", "or", "xone"} {
		p := IRI(SH + pred)
		for _, t := range g.All(nil, &p, nil) {
			items := g.RDFList(t.Object)
			for _, item := range items {
				getOrCreate(shapes, item)
			}
		}
	}
	for _, pred := range []string{"not", "node", "qualifiedValueShape", "someValue", "memberShape", "reifierShape", "nodeByExpression"} {
		p := IRI(SH + pred)
		for _, t := range g.All(nil, &p, nil) {
			getOrCreate(shapes, t.Object)
		}
	}

	// Discover sh:targetWhere shapes
	twPred := IRI(SH + "targetWhere")
	for _, t := range g.All(nil, &twPred, nil) {
		getOrCreate(shapes, t.Subject)
		// The targetWhere value is a shape-like node — discover it for its constraints
		twNode := t.Object
		twShape := getOrCreate(shapes, twNode)
		twShape.IsProperty = false
	}

	// Pass 1: parse basic shape info (paths, targets, properties) — iterate until stable
	parsed := make(map[string]bool)
	for {
		found := false
		for key, s := range shapes {
			if !parsed[key] {
				parseShapeBasic(g, s, shapes)
				parsed[key] = true
				found = true
			}
		}
		if !found {
			break
		}
	}

	// Parse custom constraint components
	components := parseConstraintComponents(g)

	// Pass 2: parse constraints (now all shapes have their paths resolved)
	for _, s := range shapes {
		s.Constraints = parseConstraints(g, s, shapes)
		// Add custom component constraints
		if len(components) > 0 {
			s.Constraints = append(s.Constraints, buildComponentConstraints(g, s, components)...)
		}
		// SHACL 1.2: Apply annotation-based overrides (sh:severity, sh:deactivated on individual constraints)
		applyConstraintAnnotations(g, s)
	}
	// SHACL 1.2: annotations on sh:property references. This runs after every
	// shape is fully parsed because it copies the referenced property shapes.
	for _, s := range shapes {
		applyPropertyAnnotations(g, s)
	}

	return shapes
}

func getOrCreate(shapes map[string]*Shape, id Term) *Shape {
	key := id.String()
	if s, ok := shapes[key]; ok {
		return s
	}
	s := &Shape{ID: id, Severity: SHViolation}
	shapes[key] = s
	return s
}

func parseShapeBasic(g *Graph, s *Shape, shapes map[string]*Shape) {
	id := s.ID

	selectPred := IRI(SH + "select")
	for _, tn := range g.Objects(id, IRI(SH+"targetNode")) {
		// SHACL 1.2: SPARQL-based target (blank node with sh:select)
		if sels := g.Objects(tn, selectPred); len(sels) > 0 {
			prefixes := resolvePrefixes(g, tn)
			s.Targets = append(s.Targets, Target{Kind: TargetSPARQL, Select: prefixes + sels[0].Value()})
		} else {
			s.Targets = append(s.Targets, Target{Kind: TargetNode, Value: tn})
		}
	}
	for _, tc := range g.Objects(id, IRI(SH+"targetClass")) {
		s.Targets = append(s.Targets, Target{Kind: TargetClass, Value: tc})
	}
	for _, ts := range g.Objects(id, IRI(SH+"targetSubjectsOf")) {
		s.Targets = append(s.Targets, Target{Kind: TargetSubjectsOf, Value: ts})
	}
	for _, to := range g.Objects(id, IRI(SH+"targetObjectsOf")) {
		s.Targets = append(s.Targets, Target{Kind: TargetObjectsOf, Value: to})
	}

	// Implicit class targets: if shape is also an rdfs:Class or sh:ShapeClass
	typePred := IRI(RDFType)
	rdfsClass := IRI(RDFSClass)
	shShapeClass := IRI(SH + "ShapeClass")
	if g.Has(&id, &typePred, &rdfsClass) || g.HasType(id, rdfsClass) ||
		g.Has(&id, &typePred, &shShapeClass) {
		if !s.IsProperty {
			s.Targets = append(s.Targets, Target{Kind: TargetImplicitClass, Value: id})
		}
	}

	// sh:targetWhere (SHACL 1.2)
	for _, tw := range g.Objects(id, IRI(SH+"targetWhere")) {
		s.Targets = append(s.Targets, Target{Kind: TargetWhere, Value: tw})
	}

	if paths := g.Objects(id, IRI(SH+"path")); len(paths) > 0 {
		s.Path = parsePath(g, paths[0])
		s.IsProperty = true
	}

	// SHACL 1.2: sh:values — SPARQL-computed value nodes
	if valNodes := g.Objects(id, IRI(SH+"values")); len(valNodes) > 0 {
		s.valuesNode = valNodes[0]
		s.Values = parseSPARQLValues(g, valNodes[0], selectPred)
	}
	if defNodes := g.Objects(id, IRI(SH+"defaultValue")); len(defNodes) > 0 {
		s.defaultNode = defNodes[0]
		s.DefaultValue = parseSPARQLValues(g, defNodes[0], selectPred)
	}

	if sevs := g.Objects(id, IRI(SH+"severity")); len(sevs) > 0 {
		s.Severity = sevs[0]
	}

	if deacts := g.Objects(id, IRI(SH+"deactivated")); len(deacts) > 0 {
		if deacts[0].IsLiteral() {
			s.Deactivated = deacts[0].Value() == "true"
		} else {
			s.deactivatedNode = deacts[0]
			s.deactivatedSPARQL = parseSPARQLValues(g, deacts[0], selectPred)
		}
	}

	s.Messages = g.Objects(id, IRI(SH+"message"))

	propPred := IRI(SH + "property")
	for _, pn := range g.Objects(id, propPred) {
		ps := getOrCreate(shapes, pn)
		// Written only when it changes: parseAdHocShape runs this during
		// validation, where ps may be a shape shared with other goroutines
		// (CompiledShapes), and a write of the value it already has is still
		// a data race.
		if !ps.IsProperty {
			ps.IsProperty = true
		}
		s.Properties = append(s.Properties, ps)
	}

	if vals := g.Objects(id, IRI(SH+"closed")); len(vals) > 0 {
		v := vals[0]
		if v.Value() == "true" {
			s.Closed = true
		} else if v.IsIRI() && v.Value() == SH+"ByTypes" {
			s.ClosedByTypes = true
		}
	}
	for _, ip := range g.Objects(id, IRI(SH+"ignoredProperties")) {
		s.IgnoredProperties = g.RDFList(ip)
	}
}

// applyConstraintAnnotations checks for RDF-star annotations on constraint triples
// that override sh:severity or sh:deactivated for individual constraints.
// E.g., sh:datatype xsd:integer {| sh:severity sh:Warning |} overrides the result
// severity for that specific constraint.
func applyConstraintAnnotations(g *Graph, s *Shape) {
	annotations := findAnnotations(g, s.ID)
	if len(annotations) == 0 {
		return
	}

	for i, c := range s.Constraints {
		ann, ok := matchConstraintAnnotation(g, c, annotations)
		if !ok {
			continue
		}
		if deact, exists := ann[SH+"deactivated"]; exists && deact.Value() == "true" {
			// Replace with a no-op constraint
			s.Constraints[i] = &deactivatedConstraint{}
			continue
		}
		if sev, exists := ann[SH+"severity"]; exists {
			// Wrap with severity override
			s.Constraints[i] = &severityOverrideConstraint{inner: c, severity: sev}
		}
	}
}

// applyPropertyAnnotations checks for annotations on sh:property references.
// E.g., sh:property ex:Shape2 {| sh:deactivated true |} means that property shape
// should be skipped during validation.
func applyPropertyAnnotations(g *Graph, s *Shape) {
	annotations := findAnnotations(g, s.ID)
	if len(annotations) == 0 {
		return
	}

	propPred := IRI(SH + "property")
	for i, ps := range s.Properties {
		// Check if there's an annotation on (shapeID, sh:property, propShapeID)
		for _, ann := range annotations {
			if ann.predicate.Equal(propPred) && ann.object.Equal(ps.ID) {
				// The annotation describes this one triple, not the property
				// shape: ps is shared with every other shape that references
				// it, so the override goes on a copy held only by s. The copy
				// is shallow on purpose; only Deactivated and Severity are
				// written and everything else stays read-only. Assigned in
				// place, so a copy of s (made by another shape's reference)
				// sees it too.
				cp := *ps
				if deact, exists := ann.props[SH+"deactivated"]; exists && deact.Value() == "true" {
					cp.Deactivated = true
				}
				if sev, exists := ann.props[SH+"severity"]; exists {
					cp.Severity = sev
				}
				s.Properties[i] = &cp
				ps = &cp
			}
		}
	}
}

type tripleAnnotation struct {
	predicate Term
	object    Term
	props     map[string]Term // annotation property IRI → value
}

// findAnnotations discovers RDF-star annotations on triples with the given subject.
// An annotation is: _:r rdf:reifies <<(subject pred obj)>> ; sh:severity ?val ; sh:deactivated ?val .
func findAnnotations(g *Graph, subject Term) []tripleAnnotation {
	reifiesPred := IRI(RDF + "reifies")
	sevPred := IRI(SH + "severity")
	deactPred := IRI(SH + "deactivated")

	var annotations []tripleAnnotation

	// Find all reifiers in the graph that reference triples with our subject
	for _, t := range g.All(nil, &reifiesPred, nil) {
		reifier := t.Subject
		// The object should be a triple term — but in our shacl Term model,
		// triple terms are not directly representable. We need to use the
		// underlying graph to check.
		// Since our Graph wrapper converts TripleTerms to regular terms
		// via fromRDFLib, we can't directly inspect them through the wrapper.
		// Instead, use the annotation properties on the reifier to identify them.
		// The reifier node will have sh:severity or sh:deactivated properties.
		props := make(map[string]Term)
		if sevs := g.Objects(reifier, sevPred); len(sevs) > 0 {
			props[SH+"severity"] = sevs[0]
		}
		if deacts := g.Objects(reifier, deactPred); len(deacts) > 0 {
			props[SH+"deactivated"] = deacts[0]
		}
		if len(props) == 0 {
			continue
		}

		// Now we need to figure out what triple this reifier annotates.
		// The object of rdf:reifies is a TripleTerm. We need to extract its
		// subject/predicate/object. Use the underlying graph.
		ann := extractAnnotatedTriple(g, reifier, subject)
		if ann != nil {
			ann.props = props
			annotations = append(annotations, *ann)
		}
	}
	return annotations
}

// extractAnnotatedTriple extracts the predicate and object from a reifier that
// annotates a triple with the given subject. Returns nil if the reifier doesn't
// annotate a triple with this subject.
func extractAnnotatedTriple(g *Graph, reifier, expectedSubject Term) *tripleAnnotation {
	reifierSubj := toSubject(reifier)
	if reifierSubj == nil {
		return nil
	}

	var result *tripleAnnotation
	// Read from the indexes (see the reifier lookup in shacl12_constraints.go).
	for _, tt := range g.ensureIndexes().reifiesBy[indexKey(reifier)] {
		subj := fromRDFLib(tt.Subject())
		if !subj.Equal(expectedSubject) {
			continue
		}
		return &tripleAnnotation{
			predicate: fromRDFLib(tt.Predicate()),
			object:    fromRDFLib(tt.Object()),
		}
	}
	return result
}

// matchConstraintAnnotation finds the annotation of the triple the constraint
// came from: same predicate AND same object. The predicate alone is not enough,
// a shape may carry several sh:class (or sh:datatype, ...) triples, each with
// its own annotation.
func matchConstraintAnnotation(g *Graph, c Constraint, annotations []tripleAnnotation) (map[string]Term, bool) {
	for _, ann := range annotations {
		if annotatesConstraint(g, c, ann) {
			return ann.props, true
		}
	}
	return nil, false
}

func annotatesConstraint(g *Graph, c Constraint, ann tripleAnnotation) bool {
	pred, obj := ann.predicate.Value(), ann.object
	switch c := c.(type) {
	case *DatatypeConstraint:
		return pred == SH+"datatype" && obj.Equal(c.Datatype)
	case *ClassConstraint:
		return pred == SH+"class" && obj.Equal(c.Class)
	case *NodeKindConstraint:
		return pred == SH+"nodeKind" && obj.Equal(c.NodeKind)
	case *HasValueConstraint:
		return pred == SH+"hasValue" && obj.Equal(c.Value)
	case *MinCountConstraint:
		return pred == SH+"minCount" && obj.IsLiteral() && obj.Value() == strconv.Itoa(c.MinCount)
	case *MaxCountConstraint:
		return pred == SH+"maxCount" && obj.IsLiteral() && obj.Value() == strconv.Itoa(c.MaxCount)
	case *PatternConstraint:
		return pred == SH+"pattern" && obj.IsLiteral() && obj.Value() == c.Pattern
	case *InConstraint:
		// The object of sh:in is the list head; compare the members.
		return pred == SH+"in" && slices.EqualFunc(g.RDFList(obj), c.Values, Term.Equal)
	}
	return false
}

// deactivatedConstraint is a no-op constraint used when an annotation deactivates a constraint.
type deactivatedConstraint struct{}

func (c *deactivatedConstraint) ComponentIRI() string { return "" }
func (c *deactivatedConstraint) Evaluate(_ *evalContext, _ *Shape, _ Term, _ []Term) []ValidationResult {
	return nil
}

// severityOverrideConstraint wraps a constraint and overrides the result severity.
type severityOverrideConstraint struct {
	inner    Constraint
	severity Term
}

func (c *severityOverrideConstraint) ComponentIRI() string { return c.inner.ComponentIRI() }
func (c *severityOverrideConstraint) Evaluate(ctx *evalContext, shape *Shape, focusNode Term, valueNodes []Term) []ValidationResult {
	results := c.inner.Evaluate(ctx, shape, focusNode, valueNodes)
	// In quick mode the results are only counted, and they may be the shared
	// quickFailure placeholder, which must never be written to.
	if ctx != nil && ctx.guard != nil && ctx.guard.quick {
		return results
	}
	for i := range results {
		results[i].ResultSeverity = c.severity
	}
	return results
}

// parseSPARQLValues reads a sh:select / sh:sparqlExpr node expression, or nil
// when vn is some other kind of node expression.
func parseSPARQLValues(g *Graph, vn, selectPred Term) *SPARQLValues {
	if vn.IsLiteral() {
		return nil
	}
	prefixes := resolvePrefixes(g, vn)
	if sels := g.Objects(vn, selectPred); len(sels) > 0 {
		return &SPARQLValues{Select: sels[0].Value(), Prefixes: prefixes}
	}
	if exprs := g.Objects(vn, IRI(SH+"sparqlExpr")); len(exprs) > 0 {
		return &SPARQLValues{Expr: exprs[0].Value(), Prefixes: prefixes}
	}
	return nil
}

// ErrMaxDepth is reported through WithErrorHandler when shape validation or a
// function call nests deeper than the bound (maxGuardDepth, maxFunctionDepth).
// The pair or call that would pass it is not evaluated and is a violation, so
// a run that was cut short never reports conformance.
var ErrMaxDepth = errors.New("shacl: shape or function recursion is too deep")

// maxGuardDepth bounds the (shape, focus node) pairs in progress on one path.
// The guard ends a recursion that returns to a pair; one that mints a fresh
// value at every level (sh:values with sparql:plus, BNODE()) never does, and
// without a bound it ends only when the Go stack overflows, which is fatal.
// Ordinary data is far shallower: one level is a sh:node or sh:property step
// along a path of the data, and a chain of 1000 nodes needs 2000 entries.
const maxGuardDepth = 4096

// depthComponent is the SourceConstraintComponent of the violation a pair cut
// off by maxGuardDepth gets. It is not a SHACL component: the library, not a
// constraint of the shapes graph, reports it.
const depthComponent = "urn:x-rdflib:shacl#MaxDepthConstraintComponent"

// tooDeep reports whether (s, node) cannot be entered because the path is
// already maxGuardDepth long. It then returns the violation that stands in for
// the pair's results. Assuming conformance, as for a pair met again, would
// turn a shapes graph that cannot be evaluated into a conforming report.
func (ctx *evalContext) tooDeep(s *Shape, node Term) (bool, []ValidationResult) {
	g := ctx.sharedGuard()
	if len(g.stack) < maxGuardDepth {
		return false, nil
	}
	if !g.depthReported {
		g.depthReported = true
		ctx.report(fmt.Errorf("%w: more than %d shapes are being validated on one path, at %s on %s",
			ErrMaxDepth, maxGuardDepth, s.ID, node))
	}
	return true, []ValidationResult{makeResult(s, node, node, depthComponent)}
}
