package shacl

import (
	"errors"
	"strings"
	"testing"
)

const rbPrefixes = `
@prefix sh: <http://www.w3.org/ns/shacl#> .
@prefix shnex: <http://www.w3.org/ns/shacl-node-expr#> .
@prefix ex: <http://example.org/> .
@prefix rdf: <http://www.w3.org/1999/02/22-rdf-syntax-ns#> .
`

func rbGraph(t *testing.T, body string) *Graph {
	t.Helper()
	g, err := LoadTurtleString(rbPrefixes+body, "")
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// A path or expression that contains itself used to recurse until the stack
// overflowed, which kills the process. It is an ill-formed shape: reported,
// never a crash.
func TestCyclicPathAndExpressionAreIllFormed(t *testing.T) {
	cases := map[string]string{
		"path": `ex:S a sh:NodeShape ; sh:targetNode ex:a ; sh:property [ sh:path _:p ] .
_:p sh:inversePath _:p .`,
		"path through a list": `ex:S a sh:NodeShape ; sh:targetNode ex:a ; sh:property [ sh:path _:p ] .
_:p sh:zeroOrMorePath _:q . _:q sh:oneOrMorePath _:p .`,
		"expression": `ex:S a sh:NodeShape ; sh:targetNode ex:a ; sh:expression _:e .
_:e shnex:count _:e .`,
	}
	data := rbGraph(t, `ex:a ex:p ex:b .`)
	for name, shapes := range cases {
		t.Run(name, func(t *testing.T) {
			var got []error
			report := Validate(data, rbGraph(t, shapes), WithErrorHandler(func(err error) { got = append(got, err) }))
			_ = report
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

// The SRL parser recursed once per nesting level with no limit: 20k levels
// took seconds, 300k never finished.
func TestSRLNestingIsBounded(t *testing.T) {
	const n = 5000
	cases := map[string]string{
		"brackets":   `RULE { ?s <http://e/q> ` + strings.Repeat("[ <http://e/p> ", n) + `1` + strings.Repeat(" ]", n) + ` } WHERE { ?s <http://e/p> ?o }`,
		"collection": `RULE { ?s <http://e/q> ` + strings.Repeat("( ", n) + `1` + strings.Repeat(" )", n) + ` } WHERE { ?s <http://e/p> ?o }`,
		"path":       `RULE { ?s <http://e/q> ?o } WHERE { ?s ` + strings.Repeat("( ", n) + `<http://e/p>` + strings.Repeat(" )", n) + ` ?o }`,
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseSRL(src)
			if !errors.Is(err, ErrSRLSyntax) || !strings.Contains(err.Error(), "nesting deeper") {
				t.Fatalf("want a nesting-depth syntax error, got %v", err)
			}
		})
	}
	// Ordinary nesting is still fine.
	if _, err := ParseSRL(`RULE { ?s <http://e/q> [ <http://e/p> ( 1 2 ) ] } WHERE { ?s <http://e/p> ?o }`); err != nil {
		t.Fatal(err)
	}
}

// A SPARQL target selecting ?this and another column took a random column of
// the row as the focus node (Go map order): a false violation on some runs.
func TestSPARQLTargetReadsThis(t *testing.T) {
	data := rbGraph(t, `ex:a a ex:P ; ex:name "A" . ex:b a ex:P ; ex:name "B" .`)
	shapes := rbGraph(t, `
ex:S a sh:NodeShape ;
  sh:targetNode [ sh:select "SELECT ?name ?this WHERE { ?this a <http://example.org/P> ; <http://example.org/name> ?name }" ] ;
  sh:property [ sh:path ex:name ; sh:minCount 1 ] .`)
	for i := 0; i < 100; i++ {
		if report := Validate(data, shapes); !report.Conforms {
			t.Fatalf("run %d: a column other than ?this became a focus node: %+v", i, report.Results)
		}
	}
}

// sh:values with a select must project exactly one variable; with two there is
// no way to say which one is meant, so it is reported, not guessed.
func TestSPARQLValuesNeedOneColumn(t *testing.T) {
	data := rbGraph(t, `ex:a ex:x 1 ; ex:y 2 .`)
	mk := func(sel string) *Graph {
		return rbGraph(t, `ex:S a sh:NodeShape ; sh:targetNode ex:a ;
  sh:property [ sh:path ex:none ; sh:values [ sh:select "`+sel+`" ] ; sh:hasValue 1 ] .`)
	}
	one := `SELECT ?v WHERE { $this <http://example.org/x> ?v }`
	for i := 0; i < 50; i++ {
		if r := Validate(data, mk(one)); !r.Conforms {
			t.Fatalf("one column: %+v", r.Results)
		}
	}
	var got []error
	two := `SELECT ?v ?w WHERE { $this <http://example.org/x> ?v ; <http://example.org/y> ?w }`
	Validate(data, mk(two), WithErrorHandler(func(err error) { got = append(got, err) }))
	found := false
	for _, err := range got {
		found = found || errors.Is(err, ErrMalformedConstraint)
	}
	if !found {
		t.Fatalf("two columns not reported: %v", got)
	}
}

// SHACL 1.2: an annotation describes one triple. ex:SA's {| sh:deactivated |}
// on its sh:property triple must not silence ex:SB, which references the same
// property shape; it used to be written into the shared property shape.
func TestPropertyAnnotationDoesNotLeakToOtherReferences(t *testing.T) {
	data := rbGraph(t, `ex:a ex:q 1 . ex:b ex:q 1 .`)
	shapes := rbGraph(t, `
ex:SA a sh:NodeShape ; sh:targetNode ex:a ; sh:property ex:Req {| sh:deactivated true |} .
ex:SB a sh:NodeShape ; sh:targetNode ex:b ; sh:property ex:Req .
ex:Req sh:path ex:name ; sh:minCount 1 .`)
	for i := 0; i < 20; i++ { // shape parse order is a map order
		report := Validate(data, shapes)
		if len(report.Results) != 1 || report.Results[0].FocusNode.Value() != "http://example.org/b" {
			t.Fatalf("want exactly one violation, on ex:b (ex:SB); got %+v", report.Results)
		}
	}
}

// Two sh:class triples on one shape, only the first deactivated: the second
// still applies. Matching on the predicate alone silenced both.
func TestConstraintAnnotationMatchesTheObject(t *testing.T) {
	data := rbGraph(t, `ex:a a ex:C1 .`) // ex:C2 is missing
	shapes := rbGraph(t, `
ex:S a sh:NodeShape ; sh:targetNode ex:a ;
  sh:class ex:C1 {| sh:deactivated true |} ;
  sh:class ex:C2 .`)
	report := Validate(data, shapes)
	if report.Conforms || len(report.Results) != 1 {
		t.Fatalf("the sh:class ex:C2 violation was silenced: %+v", report)
	}
	// And the annotated one is the one that is off.
	data2 := rbGraph(t, `ex:a a ex:C2 .`)
	if r := Validate(data2, shapes); !r.Conforms {
		t.Fatalf("the deactivated sh:class ex:C1 still applied: %+v", r.Results)
	}
}
