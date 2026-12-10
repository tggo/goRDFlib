package shacl

import "github.com/tggo/goRDFlib/term"

// SPARQLComponentConstraint implements custom SPARQL-based constraint components
// defined via sh:ConstraintComponent with sh:validator / sh:nodeValidator / sh:propertyValidator.
type SPARQLComponentConstraint struct {
	ComponentNode Term            // the IRI of the sh:ConstraintComponent
	Parameters    []paramDef      // sh:parameter definitions
	ParamValues   map[string]Term // parameter path IRI → value from the shape
	Validator     *validatorDef   // selected validator (node/property/generic)
	Prefixes      string          // PREFIX preamble for the validator query
	Messages      []Term          // sh:message on the component itself, the fallback for the validator's
}

type paramDef struct {
	Path     Term // sh:path value (the parameter's predicate)
	Optional bool // sh:optional
}

type validatorDef struct {
	Node        Term               // the sh:validator / sh:nodeValidator / sh:propertyValidator node
	IsASK       bool               // true=ASK, false=SELECT
	Query       string             // sh:ask or sh:select
	Messages    []Term             // sh:message on the validator
	Annotations []ResultAnnotation // sh:resultAnnotation on the validator (SHACL-SPARQL 1.2)
}

func (c *SPARQLComponentConstraint) ComponentIRI() string {
	return c.ComponentNode.Value()
}

func (c *SPARQLComponentConstraint) Evaluate(ctx *evalContext, shape *Shape, focusNode Term, valueNodes []Term) []ValidationResult {
	if c.Validator == nil {
		return nil
	}

	fullQuery := normalizeDollarVars(c.Prefixes + c.Validator.Query)

	if c.Validator.IsASK {
		return c.evaluateASK(ctx, shape, focusNode, valueNodes, fullQuery)
	}
	return c.evaluateSELECT(ctx, shape, focusNode, valueNodes, fullQuery)
}

func (c *SPARQLComponentConstraint) evaluateASK(ctx *evalContext, shape *Shape, focusNode Term, valueNodes []Term, queryTemplate string) []ValidationResult {
	var results []ValidationResult

	named, err := ctx.shapesGraphDataset()
	if err != nil {
		ctx.guard.fail(err)
		return nil
	}
	for _, value := range valueNodes {
		bindings, initBindings := c.buildBindings(ctx, shape, focusNode, value)
		if err := checkComponentPreBound(queryTemplate, bindings, initBindings); err != nil {
			ctx.guard.fail(err)
			return nil
		}
		query := preBindQuery(queryTemplate, bindings)

		askResult, err := executeSPARQLAsk(ctx.goContext(), ctx.dataGraph, query, initBindings, named, ctx.sparqlFuncs())
		if err != nil {
			ctx.guard.fail(err)
			ctx.reportMalformed(c, c.ComponentNode, err)
			results = append(results, c.failedResult(shape, focusNode, value))
			continue
		}

		// ASK returns true if the value conforms; false = violation
		if !askResult {
			results = append(results, c.result(shape, focusNode, value, nil))
		}
	}
	return results
}

func (c *SPARQLComponentConstraint) evaluateSELECT(ctx *evalContext, shape *Shape, focusNode Term, valueNodes []Term, queryTemplate string) []ValidationResult {
	named, err := ctx.shapesGraphDataset()
	if err != nil {
		ctx.guard.fail(err)
		return nil
	}
	bindings, initBindings := c.buildBindings(ctx, shape, focusNode, Term{})
	if err := checkComponentPreBound(queryTemplate, bindings, initBindings); err != nil {
		ctx.guard.fail(err)
		return nil
	}
	query := preBindQuery(queryTemplate, bindings)

	rows, err := executeSPARQL(ctx.goContext(), ctx.dataGraph, query, initBindings, named, ctx.sparqlFuncs())
	if err != nil {
		ctx.guard.fail(err)
		ctx.reportMalformed(c, c.ComponentNode, err)
		return []ValidationResult{c.failedResult(shape, focusNode, focusNode)}
	}

	var results []ValidationResult
	for _, row := range rows {
		if isFailureTrue(row) {
			ctx.guard.fail(failureError(c.ComponentNode))
			return nil
		}
		value := focusNode
		if v, ok := row["value"]; ok && !v.IsNone() {
			value = v
		}
		results = append(results, c.result(shape, focusNode, value, row))
	}
	return results
}

// result builds one validation result. row is the SELECT solution, or nil for
// an ASK validator and for a query that failed to run.
func (c *SPARQLComponentConstraint) result(shape *Shape, focusNode, value Term, row map[string]Term) ValidationResult {
	r := makeResult(shape, focusNode, value, c.ComponentIRI())
	if p, ok := row["path"]; ok && !p.IsNone() {
		r.ResultPath = p
	}
	vars := func() map[string]Term {
		params := make(map[string]Term, len(c.ParamValues))
		for _, param := range c.Parameters {
			if v, ok := c.ParamValues[param.Path.Value()]; ok {
				params[localName(param.Path.Value())] = v
			}
		}
		return messageVars(focusNode, value, r.ResultPath, shape.ID, params, row)
	}
	// The component's own sh:message is the last resort: a shape's sh:message
	// (already set by makeResult) applies to every result of that shape
	// (SHACL §2.1.5), so it outranks a message shared by all users of the
	// component. The validator's message is specific to this query and keeps
	// overriding it, as it always has.
	componentMessages := c.Messages
	if len(shape.Messages) > 0 {
		componentMessages = nil
	}
	if msgs := resultMessages(row, vars, c.Validator.Messages, componentMessages); msgs != nil {
		r.ResultMessages = msgs
	}
	r.Annotations = annotationsOf(c.Validator.Annotations, row)
	return r
}

// failedResult is the result for a query that could not run. It carries no
// annotations: it reports a failure, not a solution, and a default such as
// ex:team "core" would pass it off as an ordinary violation to whoever routes
// by annotation (the same rule as SPARQLConstraint).
func (c *SPARQLComponentConstraint) failedResult(shape *Shape, focusNode, value Term) ValidationResult {
	r := c.result(shape, focusNode, value, nil)
	r.Annotations = nil
	return r
}

// buildBindings returns the pre-bound variables split into textual bindings
// (IRI/literal values spliced into query text) and initial bindings
// (blank-node values, which cannot be referenced by label in SPARQL query
// text — see preBindTerm).
func (c *SPARQLComponentConstraint) buildBindings(ctx *evalContext, shape *Shape, focusNode, value Term) (map[string]string, map[string]term.Term) {
	bindings := map[string]string{}
	initBindings := map[string]term.Term{}
	preBindTerm(bindings, initBindings, "this", focusNode)

	if !value.IsNone() {
		preBindTerm(bindings, initBindings, "value", value)
	}

	if p := shape.Path.sparqlSyntax(); p != "" {
		bindings["PATH"] = p
	}

	preBindTerm(bindings, initBindings, "currentShape", shape.ID)
	if ctx.shapesGraph != nil && ctx.shapesGraph.baseURI != "" {
		initBindings["shapesGraph"] = term.NewURIRefUnsafe(ctx.shapesGraph.baseURI)
	}

	// Bind parameter values
	for _, param := range c.Parameters {
		paramName := localName(param.Path.Value())
		if v, ok := c.ParamValues[param.Path.Value()]; ok {
			preBindTerm(bindings, initBindings, paramName, v)
		}
	}

	return bindings, initBindings
}

// parseConstraintComponents finds all sh:ConstraintComponent definitions in
// the shapes graph and returns constraints for shapes that use them.
func parseConstraintComponents(g *Graph) []componentDef {
	typePred := IRI(RDFType)

	constraintCompType := IRI(SH + "ConstraintComponent")
	var components []componentDef
	// A node typed both sh:ConstraintComponent and a subclass of it, or typed
	// with two subclasses, is one component: listing it twice would run its
	// validator twice and report every violation twice.
	seen := make(map[string]bool)
	add := func(node Term) {
		if key := node.String(); !seen[key] {
			seen[key] = true
			if cd := parseOneComponent(g, node); cd != nil {
				components = append(components, *cd)
			}
		}
	}

	// Direct instances
	for _, t := range g.All(nil, &typePred, &constraintCompType) {
		add(t.Subject)
	}

	// Instances of subclasses of sh:ConstraintComponent
	subClassPred := IRI(RDFSSubClassOf)
	for _, t := range g.All(nil, &subClassPred, &constraintCompType) {
		subClass := t.Subject
		for _, inst := range g.All(nil, &typePred, &subClass) {
			add(inst.Subject)
		}
	}

	return components
}

type componentDef struct {
	Node       Term
	Parameters []paramDef
	Validator  *validatorDef // sh:validator (generic)
	NodeVal    *validatorDef // sh:nodeValidator
	PropVal    *validatorDef // sh:propertyValidator
	Messages   []Term        // sh:message on the component
}

func parseOneComponent(g *Graph, node Term) *componentDef {
	cd := &componentDef{Node: node}

	paramPred := IRI(SH + "parameter")
	for _, pn := range g.Objects(node, paramPred) {
		pd := paramDef{}
		if paths := g.Objects(pn, IRI(SH+"path")); len(paths) > 0 {
			pd.Path = paths[0]
		} else {
			continue
		}
		if opts := g.Objects(pn, IRI(SH+"optional")); len(opts) > 0 {
			pd.Optional = opts[0].Value() == "true"
		}
		cd.Parameters = append(cd.Parameters, pd)
	}

	if len(cd.Parameters) == 0 {
		return nil
	}

	cd.Validator = parseValidator(g, node, SH+"validator")
	cd.NodeVal = parseValidator(g, node, SH+"nodeValidator")
	cd.PropVal = parseValidator(g, node, SH+"propertyValidator")
	cd.Messages = g.Objects(node, IRI(SH+"message"))

	if cd.Validator == nil && cd.NodeVal == nil && cd.PropVal == nil {
		return nil
	}

	return cd
}

func parseValidator(g *Graph, compNode Term, pred string) *validatorDef {
	vals := g.Objects(compNode, IRI(pred))
	if len(vals) == 0 {
		return nil
	}
	vn := vals[0]
	vd := &validatorDef{Node: vn}

	if ask := g.Objects(vn, IRI(SH+"ask")); len(ask) > 0 {
		vd.IsASK = true
		vd.Query = ask[0].Value()
	} else if sel := g.Objects(vn, IRI(SH+"select")); len(sel) > 0 {
		vd.IsASK = false
		vd.Query = sel[0].Value()
	} else {
		return nil
	}

	vd.Messages = g.Objects(vn, IRI(SH+"message"))
	vd.Annotations = parseResultAnnotations(g, vn)

	return vd
}

// buildComponentConstraints creates SPARQLComponentConstraints for a given shape
// based on discovered constraint component definitions.
func buildComponentConstraints(g *Graph, s *Shape, components []componentDef) []Constraint {
	var result []Constraint

	for _, cd := range components {
		paramValues := make(map[string]Term)
		allRequired := true
		for _, param := range cd.Parameters {
			vals := g.Objects(s.ID, param.Path)
			if len(vals) > 0 {
				paramValues[param.Path.Value()] = vals[0]
			} else if !param.Optional {
				allRequired = false
				break
			}
		}
		if !allRequired || len(paramValues) == 0 {
			continue
		}

		var validator *validatorDef
		if s.IsProperty {
			if cd.PropVal != nil {
				validator = cd.PropVal
			} else if cd.Validator != nil {
				validator = cd.Validator
			}
		} else {
			if cd.NodeVal != nil {
				validator = cd.NodeVal
			} else if cd.Validator != nil {
				validator = cd.Validator
			}
		}
		if validator == nil {
			continue
		}

		prefixes := resolvePrefixesForValidator(g, cd, validator)

		result = append(result, &SPARQLComponentConstraint{
			ComponentNode: cd.Node,
			Parameters:    cd.Parameters,
			ParamValues:   paramValues,
			Validator:     validator,
			Prefixes:      prefixes,
			Messages:      cd.Messages,
		})
	}

	return result
}

func resolvePrefixesForValidator(g *Graph, cd componentDef, vd *validatorDef) string {
	var pred string
	if vd == cd.Validator {
		pred = SH + "validator"
	} else if vd == cd.NodeVal {
		pred = SH + "nodeValidator"
	} else {
		pred = SH + "propertyValidator"
	}

	vals := g.Objects(cd.Node, IRI(pred))
	if len(vals) == 0 {
		return ""
	}
	vn := vals[0]

	return resolvePrefixes(g, vn)
}

// checkComponentPreBound applies the pre-binding restrictions to a validator.
// $PATH is text, not a variable, so it is substituted before the check: a
// template with `$PATH+` does not parse as written, and a query that does not
// parse passes the check — which let a MINUS through.
func checkComponentPreBound(queryTemplate string, bindings map[string]string, initBindings map[string]term.Term) error {
	if path, ok := bindings["PATH"]; ok {
		queryTemplate = preBindQuery(queryTemplate, map[string]string{"PATH": path})
	}
	return checkPreBound(queryTemplate, bindings, initBindings)
}
