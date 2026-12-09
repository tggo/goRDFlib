package shacl

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// A constraint whose query cannot run yields a fail-closed result; it is not
// a solution and must not carry default annotations that would pass it off
// as an ordinary violation.
func TestFailedQueryResultHasNoAnnotations(t *testing.T) {
	report, errs := validateTTL(t, `
ex:S a sh:NodeShape ;
    sh:targetNode ex:svc ;
    sh:sparql [
        sh:resultAnnotation [ sh:annotationProperty ex:team ; sh:annotationValue ex:core ] ;
        sh:select "SELECT $this WHERE { this is not SPARQL" ;
    ] .
`, `ex:svc ex:p 1 .`)
	if len(errs) == 0 {
		t.Fatal("the malformed query was not reported")
	}
	if len(report.Results) != 1 {
		t.Fatalf("got %d results, want the fail-closed one", len(report.Results))
	}
	if got := report.Results[0].Annotations; got != nil {
		t.Errorf("fail-closed result carries annotations %v", got)
	}
}

// sh:annotationVarName must be a variable name a solution can bind.
func TestAnnotationVarNameMustBeAVariable(t *testing.T) {
	for _, name := range []string{"?team", "$team", "a b", "", "-x", "a:b"} {
		g := loadTurtle(t, messagePrefixes+fmt.Sprintf(`ex:a sh:annotationProperty ex:team ; sh:annotationVarName %q .`, name))
		if _, err := parseResultAnnotation(g, IRI("http://example.org/a")); !errors.Is(err, ErrIllFormedShape) {
			t.Errorf("sh:annotationVarName %q: err = %v, want ErrIllFormedShape", name, err)
		}
	}
	for _, name := range []string{"team", "_t", "1st", "équipe", "a·b"} {
		g := loadTurtle(t, messagePrefixes+fmt.Sprintf(`ex:a sh:annotationProperty ex:team ; sh:annotationVarName %q .`, name))
		if a, err := parseResultAnnotation(g, IRI("http://example.org/a")); err != nil || a.VarName != name {
			t.Errorf("sh:annotationVarName %q: VarName %q, err %v", name, a.VarName, err)
		}
	}
	// A property whose local name is no variable name names no variable;
	// that is the spec's rule, not an ill-formed shape.
	g := loadTurtle(t, messagePrefixes+`ex:a sh:annotationProperty <urn:x:team-a.b> ; sh:annotationValue "d" .`)
	a, err := parseResultAnnotation(g, IRI("http://example.org/a"))
	if err != nil || a.VarName != "" {
		t.Errorf("urn local name: VarName %q, err %v; want no variable and no error", a.VarName, err)
	}
}

// An ill-formed annotation on a validator the shape did not select is still
// reported: here a property shape selects sh:propertyValidator, and the
// broken declaration is on sh:nodeValidator.
func TestIllFormedAnnotationOnUnselectedValidator(t *testing.T) {
	_, errs := validateTTL(t, `
ex:C a sh:ConstraintComponent ;
    sh:parameter [ sh:path ex:param ] ;
    sh:propertyValidator [
        a sh:SPARQLSelectValidator ;
        sh:select "SELECT $this WHERE { FILTER(false) }" ;
    ] ;
    sh:nodeValidator [
        a sh:SPARQLSelectValidator ;
        sh:resultAnnotation [ sh:annotationVarName "x" ] ;
        sh:select "SELECT $this WHERE { FILTER(false) }" ;
    ] .
ex:S a sh:NodeShape ; sh:targetNode ex:a ;
    sh:property [ sh:path ex:p ; ex:param 1 ] .
`, `ex:a ex:p 1 .`)
	if len(errs) != 1 || !errors.Is(errs[0], ErrIllFormedShape) || !strings.Contains(errs[0].Error(), "sh:nodeValidator") {
		t.Fatalf("errors = %v, want one ErrIllFormedShape naming the sh:nodeValidator", errs)
	}
}

// Many declared defaults cost time linear-ish in their number: repeats are
// dropped at parse time and the result is built by sort and compact, not a
// scan per value. 20000 values with a quadratic scan take seconds.
func TestManyAnnotationDefaultsStayCheap(t *testing.T) {
	var b strings.Builder
	b.WriteString(messagePrefixes + `ex:a sh:annotationProperty ex:team ; sh:annotationValue `)
	for i := range 20000 {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, `"v%d", "v%d"`, i, i%100)
	}
	b.WriteString(" .")
	g := loadTurtle(t, b.String())
	a, err := parseResultAnnotation(g, IRI("http://example.org/a"))
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Defaults) != 20000 {
		t.Fatalf("Defaults: %d, want 20000 after removing repeats", len(a.Defaults))
	}
	decls := []ResultAnnotation{a, a} // the same pairs twice
	got := annotationsOf(decls, nil)
	if len(got) != 20000 {
		t.Fatalf("annotations: %d, want 20000 (each pair once)", len(got))
	}
	start := time.Now()
	annotationsOf(decls, nil)
	if d := time.Since(start); d > time.Second {
		t.Errorf("annotationsOf took %v for 40000 values", d)
	}
}
