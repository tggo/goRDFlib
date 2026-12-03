package shacl

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// Result annotations: SHACL-SPARQL 1.2 "Annotation Properties"
// (sh:resultAnnotation, also in the SHACL-AF note).

// annotationStrings renders a result's annotations as "property=value" with
// local names for IRIs, in the order the result holds them.
func annotationStrings(r ValidationResult) []string {
	out := make([]string, 0, len(r.Annotations))
	for _, a := range r.Annotations {
		v := a.Value.Value()
		if a.Value.IsIRI() {
			v = localName(v)
		}
		out = append(out, localName(a.Property.Value())+"="+v)
	}
	return out
}

func assertAnnotations(t *testing.T, r ValidationResult, want ...string) {
	t.Helper()
	if got := annotationStrings(r); !slices.Equal(got, want) {
		t.Errorf("annotations of result on %s = %q, want %q", r.FocusNode, got, want)
	}
}

func TestAnnotationsOf(t *testing.T) {
	team, ticket := IRI("http://example.org/team"), IRI("http://example.org/ticket")
	teamA, teamB := IRI("http://example.org/teamA"), IRI("http://example.org/teamB")
	none := Literal("none", "", "")
	tests := []struct {
		name  string
		decls []ResultAnnotation
		row   map[string]Term
		want  []string
	}{
		{"no declarations", nil, map[string]Term{"team": teamA}, nil},
		{"bound", []ResultAnnotation{{Property: team, VarName: "team"}},
			map[string]Term{"team": teamA}, []string{"team=teamA"}},
		{"variable named apart from the property", []ResultAnnotation{{Property: team, VarName: "owner"}},
			map[string]Term{"team": teamB, "owner": teamA}, []string{"team=teamA"}},
		{"unbound without default", []ResultAnnotation{{Property: team, VarName: "team"}},
			map[string]Term{"other": teamA}, nil},
		{"unbound uses the defaults", []ResultAnnotation{{Property: ticket, VarName: "ticket", Defaults: []Term{none}}},
			map[string]Term{}, []string{"ticket=none"}},
		{"a binding replaces the defaults", []ResultAnnotation{{Property: ticket, VarName: "ticket", Defaults: []Term{none}}},
			map[string]Term{"ticket": Literal("T-1", "", "")}, []string{"ticket=T-1"}},
		{"no solution binds nothing", []ResultAnnotation{{Property: team, VarName: "team"}, {Property: ticket, VarName: "ticket", Defaults: []Term{none}}},
			nil, []string{"ticket=none"}},
		{"no variable name", []ResultAnnotation{{Property: ticket, Defaults: []Term{none}}},
			map[string]Term{"": teamA}, []string{"ticket=none"}},
		{"sorted, each pair once", []ResultAnnotation{
			{Property: ticket, VarName: "ticket"},
			{Property: team, VarName: "b"},
			{Property: team, VarName: "a"},
			{Property: team, VarName: "again"},
		}, map[string]Term{"ticket": none, "a": teamA, "b": teamB, "again": teamA},
			[]string{"team=teamA", "team=teamB", "ticket=none"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := annotationStrings(ValidationResult{Annotations: annotationsOf(tt.decls, tt.row)})
			if len(got) == 0 {
				got = nil
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestParseResultAnnotationVariableName(t *testing.T) {
	g := loadTurtle(t, messagePrefixes+`
ex:explicit sh:annotationProperty ex:team ; sh:annotationVarName "owner" .
ex:local sh:annotationProperty <http://example.org/vocab#team> .
ex:noLocalName sh:annotationProperty <http://example.org/vocab/> ; sh:annotationValue "x", "y" .
`)
	for node, want := range map[string]string{"explicit": "owner", "local": "team", "noLocalName": ""} {
		a, err := parseResultAnnotation(g, IRI("http://example.org/"+node))
		if err != nil {
			t.Fatalf("%s: %v", node, err)
		}
		if a.VarName != want {
			t.Errorf("%s: VarName = %q, want %q", node, a.VarName, want)
		}
	}
	a, _ := parseResultAnnotation(g, IRI("http://example.org/noLocalName"))
	if len(a.Defaults) != 2 {
		t.Errorf("Defaults = %v, want the two sh:annotationValue values", a.Defaults)
	}
}

func TestSPARQLConstraintResultAnnotations(t *testing.T) {
	report, errs := validateTTL(t, `
ex:S a sh:NodeShape ;
    sh:targetClass ex:Service ;
    sh:sparql [
        sh:message "owned by {?team}" ;
        sh:resultAnnotation
            [ sh:annotationProperty ex:team ] ,
            [ sh:annotationProperty ex:responsible ; sh:annotationVarName "team" ] ,
            [ sh:annotationProperty ex:ticket ; sh:annotationValue "none" ] ,
            [ sh:annotationProperty ex:note ] ;
        sh:select """
            SELECT $this ?team ?ticket WHERE {
                $this ex:ownedBy ?team .
                OPTIONAL { $this ex:ticket ?ticket }
            }""" ;
    ] .
`, `
ex:svc1 a ex:Service ; ex:ownedBy ex:teamA, ex:teamB ; ex:ticket "T-1" .
ex:svc2 a ex:Service ; ex:ownedBy ex:teamA .
`)
	if len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
	if len(report.Results) != 3 {
		t.Fatalf("got %d results, want 3: %+v", len(report.Results), report.Results)
	}
	assertAnnotations(t, report.Results[0], "responsible=teamA", "team=teamA", "ticket=T-1")
	assertAnnotations(t, report.Results[1], "responsible=teamB", "team=teamB", "ticket=T-1")
	assertAnnotations(t, report.Results[2], "responsible=teamA", "team=teamA", "ticket=none")
}

// The example of SHACL-SPARQL 1.2 "Annotation Properties".
func TestSPARQLConstraintResultAnnotationSpecExample(t *testing.T) {
	report, _ := validateTTL(t, `
ex:AnnotationExample
    a sh:NodeShape ;
    sh:targetNode ex:ExampleResource ;
    sh:sparql [
        sh:resultAnnotation [
            sh:annotationProperty ex:time ;
            sh:annotationVarName "time" ;
        ] ;
        sh:select """
            SELECT $this ?message ?time
            WHERE {
                BIND (CONCAT("The ", "message.") AS ?message) .
                BIND (NOW() AS ?time) .
            }
            """ ;
    ] .
`, `ex:ExampleResource ex:p 1 .`)
	if len(report.Results) != 1 {
		t.Fatalf("got %d results, want 1", len(report.Results))
	}
	r := report.Results[0]
	if len(r.ResultMessages) != 1 || r.ResultMessages[0].Value() != "The message." {
		t.Errorf("messages = %v", r.ResultMessages)
	}
	if len(r.Annotations) != 1 || r.Annotations[0].Property.Value() != "http://example.org/time" ||
		r.Annotations[0].Value.Datatype() != XSD+"dateTime" {
		t.Errorf("annotations = %+v, want one ex:time xsd:dateTime", r.Annotations)
	}
}

func TestSPARQLComponentResultAnnotations(t *testing.T) {
	report, errs := validateTTL(t, `
ex:NoOnCall a sh:ConstraintComponent ;
    sh:parameter [ sh:path ex:onCallProperty ] ;
    sh:nodeValidator [
        a sh:SPARQLSelectValidator ;
        sh:resultAnnotation [ sh:annotationProperty ex:team ] ;
        sh:select """
            SELECT $this ?team WHERE {
                $this ex:ownedBy ?team .
                FILTER NOT EXISTS { ?team $onCallProperty ?x }
            }""" ;
    ] .
ex:Lang a sh:ConstraintComponent ;
    sh:parameter [ sh:path ex:requiredLang ] ;
    sh:validator [
        a sh:SPARQLAskValidator ;
        sh:resultAnnotation
            [ sh:annotationProperty ex:rule ; sh:annotationValue ex:languageRule ] ,
            [ sh:annotationProperty ex:value ] ;
        sh:ask """ASK { FILTER (lang($value) = $requiredLang) }""" ;
    ] .
ex:S a sh:NodeShape ;
    sh:targetClass ex:Service ;
    ex:onCallProperty ex:onCall ;
    sh:property [ sh:path ex:label ; ex:requiredLang "en" ] .
`, `
ex:svc1 a ex:Service ; ex:ownedBy ex:teamA, ex:teamB ; ex:label "Dienst"@de .
ex:teamB ex:onCall "+1 555" .
`)
	if len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
	var sel, ask []ValidationResult
	for _, r := range report.Results {
		switch r.SourceConstraintComponent.Value() {
		case "http://example.org/NoOnCall":
			sel = append(sel, r)
		case "http://example.org/Lang":
			ask = append(ask, r)
		}
	}
	if len(sel) != 1 || len(ask) != 1 {
		t.Fatalf("results = %+v", report.Results)
	}
	assertAnnotations(t, sel[0], "team=teamA")
	// An ASK validator has no solution: only the defaults apply, and the
	// pre-bound $value is not a solution binding.
	assertAnnotations(t, ask[0], "rule=languageRule")
}

func TestIllFormedResultAnnotationsAreReported(t *testing.T) {
	shapes := `
ex:S a sh:NodeShape ;
    sh:targetNode ex:svc ;
    sh:sparql [
        sh:resultAnnotation
            [ sh:annotationProperty ex:team ] ,
            [ sh:annotationVarName "team" ] ,
            [ sh:annotationProperty ex:a, ex:b ] ,
            [ sh:annotationProperty "team" ] ,
            [ sh:annotationProperty ex:c ; sh:annotationVarName "team", "other" ] ,
            [ sh:annotationProperty ex:d ; sh:annotationVarName "team"@en ] ,
            [ sh:annotationProperty ex:e ; sh:annotationVarName 1 ] ,
            "team" ;
        sh:select """SELECT $this ?team WHERE { BIND(<http://example.org/t> AS ?team) }""" ;
    ] .
`
	report, errs := validateTTL(t, shapes, `ex:svc ex:p 1 .`)
	if len(errs) != 7 {
		t.Fatalf("got %d errors, want 7: %v", len(errs), errs)
	}
	for _, err := range errs {
		if !errors.Is(err, ErrIllFormedShape) || !strings.Contains(err.Error(), "of shape <http://example.org/S>") {
			t.Errorf("error %q is not an ErrIllFormedShape naming the shape", err)
		}
	}
	if len(report.Results) != 1 {
		t.Fatalf("got %d results, want 1", len(report.Results))
	}
	// The well-formed declaration still applies; the others are left out.
	assertAnnotations(t, report.Results[0], "team=t")

	sg, err := LoadTurtleString(recursionPrefixes+shapes, "http://example.org/")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateContext(context.Background(), NewGraph(), sg, WithStrictShapes()); !errors.Is(err, ErrIllFormedShape) {
		t.Errorf("WithStrictShapes: err = %v, want ErrIllFormedShape", err)
	}
}

// A component validator is shared by every shape using it; its ill-formed
// annotations are reported once.
func TestIllFormedComponentAnnotationReportedOnce(t *testing.T) {
	_, errs := validateTTL(t, `
ex:C a sh:ConstraintComponent ;
    sh:parameter [ sh:path ex:param ] ;
    sh:validator [
        a sh:SPARQLSelectValidator ;
        sh:resultAnnotation [ sh:annotationVarName "x" ] ;
        sh:select "SELECT $this WHERE { FILTER(false) }" ;
    ] .
ex:S1 a sh:NodeShape ; sh:targetNode ex:a ; ex:param 1 .
ex:S2 a sh:NodeShape ; sh:targetNode ex:a ; ex:param 2 .
`, `ex:a ex:p 1 .`)
	if len(errs) != 1 || !errors.Is(errs[0], ErrIllFormedShape) || !strings.Contains(errs[0].Error(), "constraint component <http://example.org/C>") {
		t.Fatalf("errors = %v, want one ErrIllFormedShape naming the component", errs)
	}
}

// Two results that differ only in their annotations are ordered by them, not
// by the order the query returned them in.
func TestOrderResultsByAnnotations(t *testing.T) {
	team := IRI("http://example.org/team")
	result := func(v string) ValidationResult {
		return ValidationResult{
			FocusNode:   IRI("http://example.org/svc"),
			SourceShape: IRI("http://example.org/S"),
			Annotations: []Annotation{{Property: team, Value: IRI("http://example.org/" + v)}},
		}
	}
	rs := []ValidationResult{result("teamB"), result("teamA")}
	orderResults(rs)
	if got := rs[0].Annotations[0].Value.Value(); got != "http://example.org/teamA" {
		t.Errorf("first result has %s, want teamA", got)
	}
}
