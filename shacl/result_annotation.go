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
		Defaults: g.Objects(node, IRI(SH+"annotationValue")),
	}
	switch names := g.Objects(node, IRI(SH+"annotationVarName")); {
	case len(names) == 0:
		a.VarName = localName(a.Property.Value())
	case len(names) > 1 || !names[0].IsLiteral() || names[0].Language() != "" || names[0].Datatype() != XSD+"string":
		return ResultAnnotation{}, fmt.Errorf("%w: result annotation %s has %s as sh:annotationVarName; it takes at most one xsd:string literal (SHACL-SPARQL 1.2, Annotation Properties)",
			ErrIllFormedShape, node, termList(names))
	default:
		a.VarName = names[0].Value()
	}
	return a, nil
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
// result without a solution (an ASK validator, a query that failed to run),
// which binds nothing. The result is sorted by property and value and holds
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
			out = appendAnnotation(out, d.Property, v)
			continue
		}
		for _, v := range d.Defaults {
			out = appendAnnotation(out, d.Property, v)
		}
	}
	if len(out) == 0 {
		return nil
	}
	slices.SortFunc(out, func(a, b Annotation) int {
		if c := strings.Compare(a.Property.Value(), b.Property.Value()); c != 0 {
			return c
		}
		return strings.Compare(a.Value.TermKey(), b.Value.TermKey())
	})
	return out
}

// appendAnnotation appends (p, v) unless out already holds it. A result has a
// handful of annotations, so a scan is cheaper than a set.
func appendAnnotation(out []Annotation, p, v Term) []Annotation {
	for _, a := range out {
		if a.Property.Equal(p) && a.Value.Equal(v) {
			return out
		}
	}
	return append(out, Annotation{Property: p, Value: v})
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
			if c.Validator != nil {
				check(c.Validator.Node, "the validator", "constraint component", c.ComponentNode)
			}
		}
	}
	return errs
}
