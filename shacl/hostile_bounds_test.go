package shacl

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// RDFLIB-4 (round 2): a shape whose sh:deactivated expression asks whether the
// same pair conforms was evaluated before the guard entered the pair, so it
// recursed without bound.
func TestDeactivatedExpressionRecursionIsBounded(t *testing.T) {
	cases := map[string]string{
		"node shape": `ex:S a sh:NodeShape ; sh:targetNode ex:n ; sh:class ex:C ;
  sh:deactivated [ shnex:conformsToShape ( ex:n ex:S ) ] .`,
		"property shape": `ex:S a sh:NodeShape ; sh:targetNode ex:n ;
  sh:property ex:P .
ex:P a sh:PropertyShape ; sh:path ex:p ; sh:class ex:C ;
  sh:deactivated [ shnex:conformsToShape ( ex:n ex:P ) ] .`,
		"through two shapes": `ex:S a sh:NodeShape ; sh:targetNode ex:n ; sh:class ex:C ;
  sh:deactivated [ shnex:conformsToShape ( ex:n ex:T ) ] .
ex:T a sh:NodeShape ; sh:deactivated [ shnex:conformsToShape ( ex:n ex:S ) ] .`,
	}
	for name, ttl := range cases {
		t.Run(name, func(t *testing.T) {
			runHostile(t, "deact-"+name, func() {
				data := rbGraph(t, `ex:n ex:p ex:b .`)
				Validate(data, rbGraph(t, ttl))
			})
		})
	}
}

// Recursive shapes that mint a fresh value at every level never repeat a
// (shape, focus) pair, so only a depth bound ends them.
func TestGuardDepthIsBounded(t *testing.T) {
	cases := map[string]string{
		"sparqlExpr": `ex:S a sh:NodeShape ; sh:targetNode 0 ;
  sh:property [ sh:path ex:p ; sh:values [ sh:sparqlExpr "$this + 1" ] ; sh:node ex:S ] .`,
		"sparql:plus": `ex:S a sh:NodeShape ; sh:targetNode 0 ;
  sh:property [ sh:path ex:p ; sh:values [ <http://www.w3.org/ns/sparql#plus> ( [ shnex:var "focusNode" ] 1 ) ] ; sh:node ex:S ] .`,
		"bnode": `ex:S a sh:NodeShape ; sh:targetNode ex:n ;
  sh:property [ sh:path ex:p ; sh:values [ sh:sparqlExpr "BNODE()" ] ; sh:node ex:S ] .`,
	}
	for name, ttl := range cases {
		t.Run(name, func(t *testing.T) {
			runHostile(t, "depth-"+name, func() {
				data := rbGraph(t, `ex:n ex:q ex:b .`)
				var got []error
				done := make(chan ValidationReport, 1)
				go func() {
					done <- Validate(data, rbGraph(t, ttl), WithErrorHandler(func(err error) { got = append(got, err) }))
				}()
				var report ValidationReport
				select {
				case report = <-done:
				case <-time.After(20 * time.Second):
					t.Fatal("validation does not end")
				}
				if report.Conforms {
					t.Fatalf("a run cut short by the depth bound conforms: it must fail closed")
				}
				for _, err := range got {
					if errors.Is(err, ErrMaxDepth) {
						return
					}
				}
				t.Fatalf("no ErrMaxDepth reported, got %v", got)
			})
		})
	}
}

// A SPARQL function calls a node expression function, whose body asks a shape
// whether a node conforms, whose query calls the SPARQL function again with a
// new number. Every crossing used to start the count at 1, so it never reached
// the bound of maxFunctionDepth.
func TestFunctionDepthCrossesSPARQLAndNodeExpressions(t *testing.T) {
	runHostile(t, "fn-depth", func() {
		data := rbGraph(t, `ex:n ex:q ex:b .`)
		shapes := rbGraph(t, `
ex:S a sh:NodeShape ; sh:targetNode 0 ; sh:sparql [ sh:select """
PREFIX ex: <http://example.org/>
SELECT $this ?value WHERE { BIND (ex:f($this) AS ?value) }""" ] .
ex:f a sh:ListParameterExpressionFunction ;
  sh:bodyExpression [ sh:sparqlExpr "<http://example.org/g>($arg0 + 1)" ] ;
  sh:parameter [ sh:path shnex:arg0 ] .
ex:g a sh:ListParameterExpressionFunction ;
  sh:bodyExpression [ shnex:conformsToShape ( [ shnex:arg 0 ] ex:S ) ] ;
  sh:parameter [ sh:path shnex:arg0 ] .
`)
		var got []error
		start := time.Now()
		Validate(data, shapes, WithErrorHandler(func(err error) { got = append(got, err) }))
		for _, err := range got {
			if errors.Is(err, ErrMaxDepth) && strings.Contains(err.Error(), "levels deep") {
				if d := time.Since(start); d > 10*time.Second {
					t.Fatalf("took %v", d)
				}
				return
			}
		}
		t.Fatalf("the function bound was not reached, got %v", got)

	})
}

// The depth is on the guard, which SPARQL queries and node expressions of one
// run share: a call made from inside a function body starts below it.
func TestFunctionDepthIsCarriedByTheGuard(t *testing.T) {
	g := rbGraph(t, `
ex:f a sh:ListParameterExpressionFunction ;
  sh:bodyExpression [ sh:sparqlExpr "1" ] .`)
	ctx := &evalContext{dataGraph: g, shapesGraph: g, shapesMap: map[string]*Shape{}}
	if table := ctx.sparqlFuncs(); table == nil {
		t.Fatal("no function table outside every function")
	}
	ctx.sharedGuard().fnDepth = maxFunctionDepth
	if table := ctx.sparqlFuncs(); table != nil {
		t.Fatal("a query started inside a function at the depth bound still binds functions")
	}
	ctx.sharedGuard().fnDepth = maxFunctionDepth
	if _, err := callCustomFunction(ctx, "http://example.org/f", nil); !errors.Is(err, ErrNodeExprFailure) {
		t.Fatalf("a node expression function at the depth bound: %v", err)
	}
}

// A diamond DAG of n levels is 2n+1 nodes of Turtle and 2^n expanded nodes.
func diamondExprTurtle(n int) string {
	var b strings.Builder
	b.WriteString("ex:S a sh:NodeShape ; sh:targetNode ex:n ; sh:expression _:e0 .\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "_:e%d shnex:concat ( _:e%d _:e%d ) .\n", i, i+1, i+1)
	}
	fmt.Fprintf(&b, "_:e%d shnex:pathValues ex:q .\n", n)
	return b.String()
}

func diamondPathTurtle(n int) string {
	var b strings.Builder
	b.WriteString("ex:S a sh:NodeShape ; sh:targetNode ex:n ; sh:property [ sh:path _:p0 ] .\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "_:p%d sh:alternativePath ( _:p%d _:p%d ) .\n", i, i+1, i+1)
	}
	fmt.Fprintf(&b, "_:p%d sh:inversePath ex:q .\n", n)
	return b.String()
}

func TestSharedDAGIsNotExpanded(t *testing.T) {
	for name, ttl := range map[string]string{
		"path":       diamondPathTurtle(24),
		"expression": diamondExprTurtle(24),
	} {
		t.Run(name, func(t *testing.T) {
			data := rbGraph(t, `ex:n ex:q ex:b . ex:b ex:q ex:c .`)
			shapes := rbGraph(t, ttl)
			var got []error
			done := make(chan struct{})
			go func() {
				Validate(data, shapes, WithErrorHandler(func(err error) { got = append(got, err) }))
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("a 24-level shared DAG is still being expanded after 10s")
			}
			for _, err := range got {
				if errors.Is(err, ErrIllFormedShape) {
					return
				}
			}
			t.Fatalf("the shape is over the size bound but not reported ill-formed: %v", got)
		})
	}

	t.Run("advanced features expression", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("ex:S a sh:NodeShape ; sh:targetNode ex:n ; sh:expression _:e0 .\n")
		for i := 0; i < 24; i++ {
			fmt.Fprintf(&b, "_:e%d sh:union ( _:e%d _:e%d ) .\n", i, i+1, i+1)
		}
		b.WriteString("_:e24 sh:path ex:q .\n")
		data := rbGraph(t, `ex:n ex:q ex:b .`)
		shapes := rbGraph(t, b.String())
		start := time.Now()
		Validate(data, shapes, WithAdvancedFeatures())
		if d := time.Since(start); d > 5*time.Second {
			t.Fatalf("took %v", d)
		}
	})
}

// Sharing within the bound is still parsed and evaluated as written.
func TestSharedDAGWithinTheBoundStillWorks(t *testing.T) {
	data := rbGraph(t, `ex:n ex:q ex:b .`)

	small := rbGraph(t, diamondPathTurtle(6))
	var root Term
	for _, o := range small.Objects(IRI(rbEx+"S"), IRI(SH+"property")) {
		root = small.Objects(o, IRI(SH+"path"))[0]
	}
	p := parsePath(small, root)
	if p.Kind != PathAlternative {
		t.Fatalf("a 6-level shared path is %v, want alternative", p.Kind)
	}
	got := evalPath(data, p, IRI(rbEx+"b")) // the leaf is sh:inversePath ex:q
	if len(got) != 1 || got[0].Value() != rbEx+"n" {
		t.Fatalf("evalPath = %v, want [ex:n]", got)
	}

	exprs := rbGraph(t, diamondExprTurtle(6))
	e := exprs.Objects(IRI(rbEx+"S"), IRI(SH+"expression"))[0]
	if _, ill := parseNodeExpr(exprs, e).(*IllFormedExpr); ill {
		t.Fatal("a 6-level shared expression is ill-formed")
	}
	big := rbGraph(t, diamondExprTurtle(24))
	e = big.Objects(IRI(rbEx+"S"), IRI(SH+"expression"))[0]
	if _, ill := parseNodeExpr(big, e).(*IllFormedExpr); !ill {
		t.Fatal("a 24-level shared expression is not ill-formed")
	}
}

const rbEx = "http://example.org/"
