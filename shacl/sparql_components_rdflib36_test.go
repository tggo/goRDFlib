package shacl

import (
	"errors"
	"testing"

	"github.com/tggo/goRDFlib/term"
)

// RDFLIB-36.

func TestComponentSeesShapesGraph(t *testing.T) {
	t.Parallel()
	report, errs := validateTTL(t, `
ex:InShapes a sh:ConstraintComponent ;
    sh:parameter [ sh:path ex:marker ] ;
    sh:nodeValidator [
        a sh:SPARQLAskValidator ;
        sh:ask """ASK { GRAPH $shapesGraph { $currentShape ex:marker ?m } }""" ;
    ] .
ex:S a sh:NodeShape ; sh:targetNode ex:a ; ex:marker "yes" .
`, `ex:a ex:p 1 .`)
	if len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
	if !report.Conforms {
		t.Errorf("GRAPH $shapesGraph found nothing in a component validator: %v", report.Results)
	}
}

func TestFailedComponentQueryGetsNoAnnotations(t *testing.T) {
	t.Parallel()
	report, _ := validateTTL(t, `
ex:Broken a sh:ConstraintComponent ;
    sh:parameter [ sh:path ex:flag ] ;
    sh:nodeValidator [
        a sh:SPARQLAskValidator ;
        sh:resultAnnotation [ sh:annotationProperty ex:team ; sh:annotationValue "core" ] ;
        sh:ask "ASK { NOT SPARQL {{{" ;
    ] .
ex:S a sh:NodeShape ; sh:targetNode ex:a ; ex:flag true .
`, `ex:a ex:p 1 .`)
	if len(report.Results) != 1 {
		t.Fatalf("want one fail-closed result, got %d", len(report.Results))
	}
	if got := report.Results[0].Annotations; len(got) != 0 {
		t.Errorf("a query that did not run carries annotations %v", got)
	}
}

func TestComponentWithTwoTypesIsOneComponent(t *testing.T) {
	t.Parallel()
	report, _ := validateTTL(t, `
ex:Sub rdfs:subClassOf sh:ConstraintComponent .
ex:C a sh:ConstraintComponent, ex:Sub ;
    sh:parameter [ sh:path ex:flag ] ;
    sh:nodeValidator [ a sh:SPARQLAskValidator ; sh:ask "ASK { FILTER(false) }" ] .
ex:S a sh:NodeShape ; sh:targetNode ex:a ; ex:flag true .
`, `ex:a ex:p 1 .`)
	if len(report.Results) != 1 {
		t.Errorf("one violation expected, got %d", len(report.Results))
	}
}

// `$PATH+` does not parse before the path is substituted, and a query that does
// not parse skipped the MINUS restriction.
func TestComponentPathPlusStillChecksMinus(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"$PATH", "$PATH+"} {
		report, _ := validateTTL(t, `
ex:C a sh:ConstraintComponent ;
    sh:parameter [ sh:path ex:flag ] ;
    sh:propertyValidator [ a sh:SPARQLSelectValidator ;
        sh:select "SELECT $this ?value WHERE { $this `+path+` ?value . MINUS { ?value a ex:Z } }" ] .
ex:S a sh:NodeShape ; sh:targetNode ex:a ;
    sh:property [ sh:path ex:p ; ex:flag true ] .
`, `ex:a ex:p ex:b . ex:b a ex:Z .`)
		if !errors.Is(report.Err, ErrPreBoundRestriction) {
			t.Errorf("%s: report.Err = %v, want ErrPreBoundRestriction", path, report.Err)
		}
	}
}

func TestNormalizeDollarVarsLeavesNonVariablesAlone(t *testing.T) {
	t.Parallel()
	cases := []struct{ in, want string }{
		{`SELECT $this WHERE { $this ?p $v }`, `SELECT ?this WHERE { ?this ?p ?v }`},
		{`SELECT * { ?s <http://example.org/$foo> $o }`, `SELECT * { ?s <http://example.org/$foo> ?o }`},
		{`SELECT * { $s ?p """a $x " b""" . $s ?q $o }`, `SELECT * { ?s ?p """a $x " b""" . ?s ?q ?o }`},
		{`SELECT * { $s ?p '''a $x ' b''' . $s ?q $o }`, `SELECT * { ?s ?p '''a $x ' b''' . ?s ?q ?o }`},
		{`SELECT * { $s ?p "a\\" . $o ?q "$z" }`, `SELECT * { ?s ?p "a\\" . ?o ?q "$z" }`},
		{`SELECT * { $s ?p "a\"$x" }`, `SELECT * { ?s ?p "a\"$x" }`},
		{"SELECT * { $s ?p ?o } # $c's\nSELECT $d", "SELECT * { ?s ?p ?o } # $c's\nSELECT ?d"},
		{`SELECT * { ?s ?p ?o FILTER($a < $b) }`, `SELECT * { ?s ?p ?o FILTER(?a < ?b) }`},
	}
	for _, c := range cases {
		if got := normalizeDollarVars(c.in); got != c.want {
			t.Errorf("normalizeDollarVars(%q)\n got  %q\n want %q", c.in, got, c.want)
		}
	}
}

func TestLiteralWithLanguageEqualsLoadedLiteral(t *testing.T) {
	t.Parallel()
	loaded := fromRDFLib(term.NewLiteral("chat", term.WithLang("fr")))
	if made := Literal("chat", "", "fr"); !made.Equal(loaded) || made.TermKey() != loaded.TermKey() {
		t.Errorf("Literal(chat, , fr) = %+v differs from the loaded %+v", made, loaded)
	}
}
