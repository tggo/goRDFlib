package shacl

import (
	"fmt"
	"slices"
	"strings"
)

// Result annotations (SHACL-SPARQL 1.2 "Annotation Properties"; the same
// feature as in the SHACL-AF note). A SPARQL-based constraint or a validator
// of a SPARQL-based constraint component declares them with
// sh:resultAnnotation, and every result its query produces carries the
// solution's binding of the annotation's variable as a value of the
// annotation property. The feature is optional in SHACL-SPARQL 1.2 and uses
// only sh: vocabulary that has no other meaning, so it is always on.

// ResultAnnotation is one value of sh:resultAnnotation: it says which solution
// variable becomes a value of which property on each validation result.
//
// A ResultAnnotation is read-only once parsed and safe for concurrent use.
type ResultAnnotation struct {
	// Node is the sh:ResultAnnotation node in the shapes graph.
	Node Term
	// Property is the value of sh:annotationProperty, an IRI.
	Property Term
	// VarName is the SPARQL variable the value comes from, without "?": the
	// value of sh:annotationVarName, or else the local name of Property. It
	// is empty when neither gives a name; the annotation then always uses
	// Defaults.
	VarName string
	// Defaults are the values of sh:annotationValue, used for a solution
	// that leaves VarName unbound.
	Defaults []Term
}

// Annotation is one annotation property value of a validation result. In the
// RDF form of a validation report it is the triple
// (result node, Property, Value).
//
// An Annotation is a plain value and safe for concurrent use.
type Annotation struct {
	Property Term // the sh:annotationProperty of the declaring ResultAnnotation
	Value    Term // the variable's binding, or one of the default values
}

// parseResultAnnotations reads the result annotations declared on host, the
// subject of an sh:select or sh:ask triple. Ill-formed declarations are left
// out; illFormedShapes reports them through parseResultAnnotation.
func parseResultAnnotations(g *Graph, host Term) []ResultAnnotation {
	nodes := g.Objects(host, IRI(SH+"resultAnnotation"))
	if len(nodes) == 0 {
		return nil
	}
	out := make([]ResultAnnotation, 0, len(nodes))
	for _, n := range nodes {
		if a, err := parseResultAnnotation(g, n); err == nil {
			out = append(out, a)
		}
	}
	return out
}

// parseResultAnnotation reads one sh:ResultAnnotation node and checks it
// against the syntax rules resultAnnotation-nodeKind, annotationProperty and
// annotationVarName. The error wraps ErrIllFormedShape.
func parseResultAnnotation(g *Graph, node Term) (ResultAnnotation, error) {
	if !node.IsIRI() && !node.IsBlank() {
		return ResultAnnotation{}, fmt.Errorf("%w: sh:resultAnnotation %s is not an IRI or a blank node (SHACL-SPARQL 1.2, Annotation Properties)",
			ErrIllFormedShape, node)
	}
	props := g.Objects(node, IRI(SH+"annotationProperty"))
	if len(props) != 1 || !props[0].IsIRI() {
		return ResultAnnotation{}, fmt.Errorf("%w: result annotation %s has %s as sh:annotationProperty; it needs exactly one IRI (SHACL-SPARQL 1.2, Annotation Properties)",
			ErrIllFormedShape, node, termList(props))
	}
	a := ResultAnnotation{
		Node:     node,
		Property: props[0],
		Defaults: uniqueTerms(g.Objects(node, IRI(SH+"annotationValue"))),
	}
	switch names := g.Objects(node, IRI(SH+"annotationVarName")); {
	case len(names) == 0:
		// A property whose local name is not a variable name (urn:x:a-b,
		// a trailing "/") names no variable: the annotation always uses its
		// defaults. That is the spec's rule, not a malformed shape.
		if v := localName(a.Property.Value()); validVarName(v) {
			a.VarName = v
		}
	case len(names) > 1 || !names[0].IsLiteral() || names[0].Language() != "" || names[0].Datatype() != XSD+"string":
		return ResultAnnotation{}, fmt.Errorf("%w: result annotation %s has %s as sh:annotationVarName; it takes at most one xsd:string literal (SHACL-SPARQL 1.2, Annotation Properties)",
			ErrIllFormedShape, node, termList(names))
	case !validVarName(names[0].Value()):
		// A name no solution can bind would silently fall back to the
		// defaults for every result; "?team" for "team" is the usual slip.
		return ResultAnnotation{}, fmt.Errorf("%w: result annotation %s has sh:annotationVarName %q, which is not a SPARQL variable name (VARNAME, without ? or $) (SHACL-SPARQL 1.2, Annotation Properties)",
			ErrIllFormedShape, node, names[0].Value())
	default:
		a.VarName = names[0].Value()
	}
	return a, nil
}

// validVarName reports whether v is a SPARQL 1.1 VARNAME (grammar [166]):
// PN_CHARS_U or a digit first, then PN_CHARS_U, digits, U+00B7,
// U+0300-U+036F and U+203F-U+2040.
func validVarName(v string) bool {
	if v == "" {
		return false
	}
	for i, r := range v {
		switch {
		case r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
		case r >= 0xC0 && r <= 0xD6, r >= 0xD8 && r <= 0xF6, r >= 0xF8 && r <= 0x2FF,
			r >= 0x370 && r <= 0x37D, r >= 0x37F && r <= 0x1FFF, r >= 0x200C && r <= 0x200D,
			r >= 0x2070 && r <= 0x218F, r >= 0x2C00 && r <= 0x2FEF, r >= 0x3001 && r <= 0xD7FF,
			r >= 0xF900 && r <= 0xFDCF, r >= 0xFDF0 && r <= 0xFFFD, r >= 0x10000 && r <= 0xEFFFF:
		case i > 0 && (r == 0xB7 || r >= 0x300 && r <= 0x36F || r >= 0x203F && r <= 0x2040):
		default:
			return false
		}
	}
	return true
}

// uniqueTerms returns ts without repeats, in first-seen order.
func uniqueTerms(ts []Term) []Term {
	if len(ts) < 2 {
		return ts
	}
	seen := make(map[string]bool, len(ts))
	out := make([]Term, 0, len(ts))
	for _, t := range ts {
		if k := t.TermKey(); !seen[k] {
			seen[k] = true
			out = append(out, t)
		}
	}
	return out
}

// termList names terms in an error message.
func termList(ts []Term) string {
	if len(ts) == 0 {
		return "no value"
	}
	var sb strings.Builder
	for i, t := range ts {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(t.String())
	}
	return sb.String()
}

// annotationsOf returns the annotations of the result produced for one
// solution: per declaration, the binding of its variable, or its default
// values when the solution leaves the variable unbound. row is nil for a
// result without a solution (an ASK validator), which binds nothing. The result is sorted by property and value and holds
// each pair once, as the triples of an RDF report would.
func annotationsOf(decls []ResultAnnotation, row map[string]Term) []Annotation {
	if len(decls) == 0 {
		return nil
	}
	n := 0
	for i := range decls {
		n += max(1, len(decls[i].Defaults))
	}
	out := make([]Annotation, 0, n)
	for i := range decls {
		d := &decls[i]
		if v, ok := row[d.VarName]; ok && d.VarName != "" && !v.IsNone() {
			out = append(out, Annotation{Property: d.Property, Value: v})
			continue
		}
		for _, v := range d.Defaults {
			out = append(out, Annotation{Property: d.Property, Value: v})
		}
	}
	if len(out) == 0 {
		return nil
	}
	// Sort, then drop repeats (two declarations of one property can yield
	// the same pair): O(n log n) in the declared values, where a scan per
	// append was quadratic in what a shapes graph may declare.
	cmp := func(a, b Annotation) int {
		if c := strings.Compare(a.Property.Value(), b.Property.Value()); c != 0 {
			return c
		}
		return strings.Compare(a.Value.TermKey(), b.Value.TermKey())
	}
	slices.SortFunc(out, cmp)
	return slices.CompactFunc(out, func(a, b Annotation) bool { return cmp(a, b) == 0 })
}

// illFormedAnnotations checks the result annotations declared by the SPARQL
// constraints and component validators of s. seen holds the declaring nodes
// already checked: a component validator is shared by every shape using it,
// and its problems are reported once.
func illFormedAnnotations(g *Graph, s *Shape, seen map[string]bool) []error {
	var errs []error
	check := func(host Term, what, ownerKind string, owner Term) {
		if host.IsNone() || seen[host.TermKey()] {
			return
		}
		seen[host.TermKey()] = true
		for _, n := range g.Objects(host, IRI(SH+"resultAnnotation")) {
			if _, err := parseResultAnnotation(g, n); err != nil {
				errs = append(errs, fmt.Errorf("%w (declared by %s %s of %s %s)", err, what, host, ownerKind, owner))
			}
		}
	}
	for _, c := range s.Constraints {
		switch c := c.(type) {
		case *SPARQLConstraint:
			check(c.Node, "the sh:sparql constraint", "shape", s.ID)
		case *SPARQLComponentConstraint:
			// Every validator of the component, not only the one this shape
			// selected: the shapes graph is ill-formed either way, and a
			// property shape would otherwise never report its node validator.
			for _, pred := range []string{"validator", "nodeValidator", "propertyValidator"} {
				for _, v := range g.Objects(c.ComponentNode, IRI(SH+pred)) {
					check(v, "the sh:"+pred, "constraint component", c.ComponentNode)
				}
			}
		}
	}
	return errs
}
