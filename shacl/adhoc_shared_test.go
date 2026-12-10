package shacl

import (
	"errors"
	"sync"
	"testing"
	"time"
)

// RDFLIB-4: a node expression that is an IRI list head pointing at itself
// recursed parseNodeExprAt -> parseNodeExprList -> parseNodeExprAt until the
// stack overflowed (fatal). It is ill-formed: reported, never a crash.
func TestIRIListHeadCycleInExpressionIsIllFormed(t *testing.T) {
	cases := map[string]string{
		"self":            `ex:a rdf:first ex:a ; rdf:rest rdf:nil .`,
		"two heads":       `ex:a rdf:first ex:b ; rdf:rest rdf:nil . ex:b rdf:first ex:a ; rdf:rest rdf:nil .`,
		"through a bnode": `ex:a rdf:first [ shnex:count ex:a ] ; rdf:rest rdf:nil .`,
	}
	data := rbGraph(t, `ex:n ex:p ex:b .`)
	for name, tail := range cases {
		t.Run(name, func(t *testing.T) {
			shapes := rbGraph(t, `ex:S a sh:NodeShape ; sh:targetNode ex:n ; sh:expression ex:a .`+"\n"+tail)
			var got []error
			Validate(data, shapes, WithErrorHandler(func(err error) { got = append(got, err) }))
			found := false
			for _, err := range got {
				found = found || errors.Is(err, ErrIllFormedShape)
			}
			if !found {
				t.Fatalf("no ErrIllFormedShape reported, got %v", got)
			}
		})
	}
}

// A well-formed IRI list head still parses as a list.
func TestIRIListHeadWithoutCycleStaysAList(t *testing.T) {
	g := rbGraph(t, `ex:a rdf:first ex:x ; rdf:rest rdf:nil .`)
	e := parseNodeExpr(g, IRI("http://example.org/a"))
	l, ok := e.(*ListExpr)
	if !ok || len(l.Members) != 1 {
		t.Fatalf("parsed as %T %+v, want a one-member ListExpr", e, e)
	}
}

const adHocSharedTTL = `
ex:Holder a sh:NodeShape ; sh:property ex:P .
ex:P sh:property ex:Q .
ex:Q sh:path ex:q ; sh:minCount 1 .
ex:Root a sh:NodeShape ; sh:targetNode ex:n ;
    sh:expression [ sh:filterShape ex:Ad ; sh:nodes sh:this ] .
ex:Ad sh:nodeKind sh:IRI ; sh:property ex:P .
`

// RDFLIB-35: ex:P is already in the shapes map and has no path and no
// constraints. parseAdHocProperties took that for "just created" and parsed
// it again during validation: a second ex:Q in P.Properties on every run, and
// a data race when runs overlap.
func TestAdHocShapeDoesNotReparseSharedPropertyShape(t *testing.T) {
	shapes := rbGraph(t, adHocSharedTTL)
	compiled, err := CompileShapes(shapes, WithAdvancedFeatures())
	if err != nil {
		t.Fatal(err)
	}
	p := compiled.shapes[IRI("http://example.org/P").String()]
	if p == nil || len(p.Properties) != 1 {
		t.Fatalf("setup: ex:P = %+v, want one property", p)
	}
	for range 3 {
		compiled.Validate(rbGraph(t, `ex:n ex:q ex:v .`))
	}
	if len(p.Properties) != 1 {
		t.Fatalf("shared ex:P has %d properties after validation, want 1", len(p.Properties))
	}
}

// Run with -race: the same shared shape from many goroutines.
func TestCompiledShapesAdHocSharedPropertyRace(t *testing.T) {
	shapes := rbGraph(t, adHocSharedTTL)
	compiled, err := CompileShapes(shapes, WithAdvancedFeatures())
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				compiled.Validate(rbGraph(t, `ex:n ex:q ex:v .`))
			}
		}()
	}
	wg.Wait()
}

// A sh:property cycle made the work queue of parseAdHocProperties create a
// new property shape per lap, forever.
func TestAdHocPropertyCycleTerminates(t *testing.T) {
	cases := map[string]string{
		"self":      `ex:Ad sh:property ex:Ad .`,
		"two":       `ex:Ad sh:property ex:B . ex:B sh:property ex:Ad .`,
		"beside it": `ex:Ad sh:property ex:B . ex:B sh:property ex:C . ex:C sh:property ex:B .`,
	}
	for name, cycle := range cases {
		t.Run(name, func(t *testing.T) {
			g := rbGraph(t, `ex:Ad sh:nodeKind sh:IRI .`+"\n"+cycle)
			done := make(chan *Shape, 1)
			go func() { done <- parseAdHocShape(g, IRI("http://example.org/Ad"), map[string]*Shape{}) }()
			select {
			case s := <-done:
				if s == nil {
					t.Error("the shape with a constraint was dropped")
				}
			case <-time.After(10 * time.Second):
				t.Fatal("parsing a sh:property cycle did not terminate")
			}
		})
	}
}
