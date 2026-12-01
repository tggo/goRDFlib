package shacl

import (
	"slices"
	"testing"

	"github.com/tggo/goRDFlib/term"
)

// askFocusNodes validates data and returns the local names of the focus nodes
// with a result, sorted.
func askFocusNodes(t *testing.T, data, shapes *Graph, opts ...Option) []string {
	t.Helper()
	report, err := ValidateContext(t.Context(), data, shapes, opts...)
	if err != nil {
		t.Fatalf("ValidateContext: %v", err)
	}
	nodes := []string{}
	for _, r := range report.Results {
		nodes = append(nodes, localName(r.FocusNode.Value()))
	}
	slices.Sort(nodes)
	if report.Conforms != (len(nodes) == 0) {
		t.Errorf("conforms = %v with results for %v", report.Conforms, nodes)
	}
	return nodes
}

// An ASK validator whose query is a single triple pattern must use $value and
// the parameters, which are pre-bound: it answered true for every value as
// soon as any node matched the pattern, so the shape conformed.
func TestAskValidatorWithOneTriplePattern(t *testing.T) {
	const dataTTL = `
ex:a a ex:Thing ; ex:size 1 ; ex:color ex:red .
ex:b a ex:Thing ; ex:size 2 ; ex:color ex:blue .
ex:Palette ex:has ex:red .
`
	component := func(kind, ask string) string {
		return `
ex:Component a sh:ConstraintComponent ; sh:parameter [ sh:path ex:wanted ] ;
    ` + kind + ` [ a sh:SPARQLAskValidator ; sh:ask "` + ask + `" ] .
`
	}
	const nodeShape = `ex:S a sh:NodeShape ; sh:targetClass ex:Thing ; ex:wanted `
	const propertyShape = `ex:S a sh:NodeShape ; sh:targetClass ex:Thing ; sh:property [ sh:path ex:color ; ex:wanted true ] .`

	for name, tc := range map[string]struct {
		shapes string
		want   []string // focus nodes with a result
	}{
		"bound subject":                  {component("sh:validator", "ASK { $value ex:size 1 }") + nodeShape + `true .`, []string{"b"}},
		"bound subject, every node":      {component("sh:validator", "ASK { $value a ex:Thing }") + nodeShape + `true .`, []string{}},
		"bound subject, no node":         {component("sh:validator", "ASK { $value ex:size 3 }") + nodeShape + `true .`, []string{"a", "b"}},
		"bound object":                   {component("sh:propertyValidator", "ASK { ex:Palette ex:has $value }") + propertyShape, []string{"b"}},
		"bound subject and parameter":    {component("sh:validator", "ASK { $value ex:size $wanted }") + nodeShape + `2 .`, []string{"a"}},
		"parameter that matches no node": {component("sh:validator", "ASK { $value ex:size $wanted }") + nodeShape + `3 .`, []string{"a", "b"}},
	} {
		t.Run(name, func(t *testing.T) {
			data, shapes := afGraph(t, dataTTL), afGraph(t, tc.shapes)
			if got := askFocusNodes(t, data, shapes); !slices.Equal(got, tc.want) {
				t.Errorf("results for %v, want %v", got, tc.want)
			}

			// The same data, with ex:b's triples in an overlay.
			base := afGraph(t, `ex:a a ex:Thing ; ex:size 1 ; ex:color ex:red . ex:Palette ex:has ex:red .`)
			u := func(s string) term.URIRef { return term.NewURIRefUnsafe(ex + s) }
			over, err := base.Overlay(t.Context(), []term.Triple{
				{Subject: u("b"), Predicate: term.NewURIRefUnsafe(RDFType), Object: u("Thing")},
				{Subject: u("b"), Predicate: u("size"), Object: term.NewLiteral(2)},
				{Subject: u("b"), Predicate: u("color"), Object: u("blue")},
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := askFocusNodes(t, over, shapes); !slices.Equal(got, tc.want) {
				t.Errorf("overlay: results for %v, want %v", got, tc.want)
			}
		})
	}
}

// The same for the sh:ask of a SHACL function, whose arguments are pre-bound.
func TestAF_AskFunctionWithOneTriplePattern(t *testing.T) {
	data := afGraph(t, `ex:a a ex:Thing ; ex:size 1 . ex:b a ex:Thing ; ex:size 2 .`)
	shapes := afGraph(t, `
ex:isSmall a sh:SPARQLFunction ; sh:parameter [ sh:path ex:node ] ; sh:ask "ASK { $node ex:size 1 }" .
ex:S a sh:NodeShape ; sh:targetClass ex:Thing ;
    sh:sparql [ sh:select "SELECT $this WHERE { FILTER (!ex:isSmall($this)) }" ] .
`)
	if got := askFocusNodes(t, data, shapes, WithAdvancedFeatures()); !slices.Equal(got, []string{"b"}) {
		t.Errorf("results for %v, want [b]", got)
	}
}
