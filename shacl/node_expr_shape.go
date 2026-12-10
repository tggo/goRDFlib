package shacl

// Node expressions that check nodes against a shape: shnex:filterShape,
// shnex:findFirst, shnex:matchAll, shnex:nodesMatching and
// shnex:conformsToShape.

// resolveShape returns the shape ref names, parsing an anonymous or
// constraint-only shape from the shapes graph on first use. A node with no
// constraints at all is not a shape worth checking and yields nil, which every
// caller reads as "everything conforms".
func (ctx *nodeExprContext) resolveShape(ref Term) *Shape {
	if s := ctx.shapesMap[ref.String()]; s != nil {
		return s
	}
	if ctx.shapesMap == nil {
		ctx.shapesMap = make(map[string]*Shape)
	}
	return parseAdHocShape(ctx.shapeDefinitions(), ref, ctx.shapesMap)
}

// evalContext is the SHACL validation context in which shape conformance is
// checked from inside an expression.
func (ctx *nodeExprContext) validation() *evalContext {
	return &evalContext{
		dataGraph:   ctx.dataGraph,
		shapesGraph: ctx.shapeDefinitions(),
		shapesMap:   ctx.shapesMap,
		af:          ctx.af,
		guard:       ctx.sharedGuard(),
	}
}

// conforms reports whether node conforms to shape. A failure of the
// validation it runs (a constraint that is itself a failing expression, a
// query the engine cannot evaluate) is a failure of the expression.
func (ctx *nodeExprContext) conforms(shape *Shape, node Term) (bool, error) {
	eCtx := ctx.validation()
	ok := nodeConforms(eCtx, shape, node)
	if g := ctx.sharedGuard(); g.err != nil {
		return false, failf("checking %s against %s: %w", node, shape.ID, g.err)
	}
	return ok, nil
}

// ---------- FilterShapeExpr ----------

// FilterShapeExpr filters input nodes by conformance to a shape.
type FilterShapeExpr struct {
	ShapeRef Term
	Nodes    NodeExpr
}

func (e *FilterShapeExpr) Eval(ctx *nodeExprContext) []Term { return dropFailure(e.Evaluate(ctx)) }

func (e *FilterShapeExpr) Evaluate(ctx *nodeExprContext) ([]Term, error) {
	nodes, err := evalNodeExpr(ctx, e.Nodes)
	if err != nil {
		return nil, err
	}
	shape := ctx.resolveShape(e.ShapeRef)
	if shape == nil {
		return nodes, nil // no constraints = all pass
	}
	var result []Term
	for _, n := range nodes {
		ok, err := ctx.conforms(shape, n)
		if err != nil {
			return nil, err
		}
		if ok {
			result = append(result, n)
		}
	}
	return result, nil
}

// ---------- FindFirstExpr ----------

// FindFirstExpr returns the first input node that conforms to a shape.
type FindFirstExpr struct {
	ShapeRef Term
	Nodes    NodeExpr // nil: the focus node
}

func (e *FindFirstExpr) Eval(ctx *nodeExprContext) []Term { return dropFailure(e.Evaluate(ctx)) }

func (e *FindFirstExpr) Evaluate(ctx *nodeExprContext) ([]Term, error) {
	nodes, err := nodesOrFocus(ctx, e.Nodes)
	if err != nil || len(nodes) == 0 {
		return nil, err
	}
	shape := ctx.resolveShape(e.ShapeRef)
	if shape == nil {
		return nodes[:1], nil // no constraints = the first node passes
	}
	for _, n := range nodes {
		ok, err := ctx.conforms(shape, n)
		if err != nil {
			return nil, err
		}
		if ok {
			return []Term{n}, nil
		}
	}
	return nil, nil
}

// ---------- MatchAllExpr ----------

// MatchAllExpr returns true if all input nodes conform to a shape, false otherwise.
type MatchAllExpr struct {
	ShapeRef Term
	Nodes    NodeExpr // nil: the focus node
}

func (e *MatchAllExpr) Eval(ctx *nodeExprContext) []Term { return dropFailure(e.Evaluate(ctx)) }

func (e *MatchAllExpr) Evaluate(ctx *nodeExprContext) ([]Term, error) {
	nodes, err := nodesOrFocus(ctx, e.Nodes)
	if err != nil {
		return nil, err
	}
	shape := ctx.resolveShape(e.ShapeRef)
	if shape == nil {
		return []Term{boolTerm(true)}, nil
	}
	for _, n := range nodes {
		ok, err := ctx.conforms(shape, n)
		if err != nil {
			return nil, err
		}
		if !ok {
			return []Term{boolTerm(false)}, nil
		}
	}
	return []Term{boolTerm(true)}, nil
}

// ---------- ConformsToShapeExpr ----------

// ConformsToShapeExpr is [ shnex:conformsToShape ( node shape ) ]: a list
// parameter function whose output is whether the node conforms to the shape.
type ConformsToShapeExpr struct {
	Args []NodeExpr
}

func (e *ConformsToShapeExpr) Eval(ctx *nodeExprContext) []Term {
	return dropFailure(e.Evaluate(ctx))
}

func (e *ConformsToShapeExpr) Evaluate(ctx *nodeExprContext) ([]Term, error) {
	if len(e.Args) != 2 {
		return nil, failf("shnex:conformsToShape takes a node and a shape, not %d arguments", len(e.Args))
	}
	args := evalListArguments(ctx, e.Args)
	if err := firstArgumentFailure(args); err != nil {
		return nil, err
	}
	if !allBound(args) {
		return nil, nil
	}
	node, shapeRef := args[0].node, args[1].node
	shape := ctx.resolveShape(shapeRef)
	if shape == nil {
		return []Term{boolTerm(true)}, nil
	}
	ok, err := ctx.conforms(shape, node)
	if err != nil {
		return nil, err
	}
	return []Term{boolTerm(ok)}, nil
}

// parseAdHocShape parses constraints from an RDF node that may define
// inline shape constraints (like sh:minInclusive, sh:datatype, etc.)
// without being declared as a shape. Used by filterShape, findFirst, matchAll.
func parseAdHocShape(g *Graph, node Term, shapesMap map[string]*Shape) *Shape {
	if s, ok := shapesMap[node.String()]; ok {
		return s
	}
	// The same reading as a declared shape (parseShapeBasic): severity,
	// sh:deactivated, sh:closed, sh:ignoredProperties, sh:values,
	// sh:defaultValue and messages all apply to an inline shape too.
	s := &Shape{ID: node, Severity: SHViolation}
	// Which sh:property shapes parseShapeBasic creates here, as opposed to
	// finds already in shapesMap. Only the created ones are filled in below:
	// a shape from the map may be the one a CompiledShapes shares between
	// goroutines, and a shape is never written during a run.
	fresh := map[string]bool{}
	markNewProperties(g, node, shapesMap, fresh)
	parseShapeBasic(g, s, shapesMap)
	s.Constraints = parseConstraints(g, s, shapesMap)
	s.Properties = parseAdHocProperties(g, s, shapesMap, fresh)
	if len(s.Constraints) == 0 && len(s.Properties) == 0 && !s.Closed && !s.ClosedByTypes {
		return nil
	}
	shapesMap[node.String()] = s
	return s
}

// markNewProperties records in fresh the sh:property objects of node that are
// not in shapesMap yet, so they are the ones parseShapeBasic is about to
// create. It must run before parseShapeBasic.
func markNewProperties(g *Graph, node Term, shapesMap map[string]*Shape, fresh map[string]bool) {
	for _, pn := range g.Objects(node, IRI(SH+"property")) {
		key := pn.String()
		if _, ok := shapesMap[key]; !ok {
			fresh[key] = true
		}
	}
}

// parseAdHocProperties completes the sh:property shapes of an inline shape.
// parseShapeBasic created the ones in fresh in shapesMap; those are filled in
// here, each once (a visited set ends `_:a sh:property _:b . _:b sh:property
// _:a`). A property shape that was already in shapesMap is used as it is,
// never parsed a second time or written to, so what the shapes graph says
// about it (severity, deactivated, annotations) is kept and a shared shape
// stays read-only.
func parseAdHocProperties(g *Graph, s *Shape, shapesMap map[string]*Shape, fresh map[string]bool) []*Shape {
	work := append([]*Shape(nil), s.Properties...)
	visited := map[string]bool{s.ID.String(): true}
	for len(work) > 0 {
		ps := work[0]
		work = work[1:]
		key := ps.ID.String()
		if visited[key] || !fresh[key] {
			continue
		}
		visited[key] = true
		markNewProperties(g, ps.ID, shapesMap, fresh)
		parseShapeBasic(g, ps, shapesMap)
		ps.Constraints = parseConstraints(g, ps, shapesMap)
		work = append(work, ps.Properties...)
	}
	var result []*Shape
	for _, ps := range s.Properties {
		if len(ps.Constraints) > 0 || ps.Path != nil {
			result = append(result, ps)
		}
	}
	return result
}

// parsePropertyShapes parses sh:property shapes for ad-hoc shapes.
func parsePropertyShapes(g *Graph, shapeID Term, shapesMap map[string]*Shape) []*Shape {
	propPred := IRI(SH + "property")
	props := g.Objects(shapeID, propPred)
	var result []*Shape
	for _, p := range props {
		ps := &Shape{
			ID:         p,
			IsProperty: true,
		}
		pathVals := g.Objects(p, IRI(SH+"path"))
		if len(pathVals) > 0 {
			ps.Path = parsePath(g, pathVals[0])
		}
		ps.Constraints = parseConstraints(g, ps, shapesMap)
		if len(ps.Constraints) > 0 || ps.Path != nil {
			result = append(result, ps)
		}
	}
	return result
}
