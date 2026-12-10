package shacl

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// RDFLIB-36: several values of a SPARQL-based component's parameter.
// SHACL 1.0 §2.1.1: "each value of such a parameter declares an individual
// constraint. The interpretation of such declarations is conjunction".

const forbidComponent = `
ex:Forbid a sh:ConstraintComponent ;
    sh:parameter [ sh:path ex:forbid ] ;
    sh:nodeValidator [
        a sh:SPARQLAskValidator ;
        sh:message "forbidden {$forbid}" ;
        sh:ask "ASK { FILTER(!sameTerm($this, $forbid)) }" ;
    ] .
`

func TestComponentEveryValueIsAConstraint(t *testing.T) {
	t.Parallel()
	report, errs := validateTTL(t, forbidComponent+`
ex:S a sh:NodeShape ; sh:targetNode ex:a, ex:b, ex:c ; ex:forbid ex:a, ex:b .
`, `ex:a ex:p 1 . ex:b ex:p 1 . ex:c ex:p 1 .`)
	if len(errs) > 0 {
		t.Fatalf("a single-parameter component with two values is well-formed, got %v", errs)
	}
	got := map[string]string{}
	for _, r := range report.Results {
		got[r.FocusNode.Value()] = strings.Join(componentTermValues(r.ResultMessages), "|")
	}
	want := map[string]string{
		"http://example.org/a": "forbidden http://example.org/a",
		"http://example.org/b": "forbidden http://example.org/b",
	}
	if !reflect.DeepEqual(got, want) || len(report.Results) != 2 {
		t.Errorf("results %v (%d), want %v", got, len(report.Results), want)
	}
}

func componentTermValues(ts []Term) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = t.Value()
	}
	return out
}

func TestComponentTwoValuesOnOneNodeGiveTwoResults(t *testing.T) {
	t.Parallel()
	report, _ := validateTTL(t, `
ex:Never a sh:ConstraintComponent ;
    sh:parameter [ sh:path ex:tag ] ;
    sh:nodeValidator [ a sh:SPARQLAskValidator ; sh:message "tag {$tag}" ; sh:ask "ASK { FILTER(false) }" ] .
ex:S a sh:NodeShape ; sh:targetNode ex:a ; ex:tag "x", "y" .
`, `ex:a ex:p 1 .`)
	var msgs []string
	for _, r := range report.Results {
		msgs = append(msgs, strings.Join(componentTermValues(r.ResultMessages), "|"))
	}
	if !reflect.DeepEqual(msgs, []string{"tag x", "tag y"}) {
		t.Errorf("messages %v, want one per value, in order", msgs)
	}
}

const rangeComponent = `
ex:Range a sh:ConstraintComponent ;
    sh:parameter [ sh:path ex:lo ] , [ sh:path ex:hi ; sh:optional true ] ;
    sh:propertyValidator [
        a sh:SPARQLSelectValidator ;
        sh:message "{$value} outside {$lo}" ;
        sh:select """SELECT $this ?value WHERE {
            $this $PATH ?value .
            FILTER(?value < $lo || (BOUND($hi) && ?value > $hi)) }""" ;
    ] .
`

func TestComponentOptionalParameterMissing(t *testing.T) {
	t.Parallel()
	report, errs := validateTTL(t, rangeComponent+`
ex:S a sh:NodeShape ; sh:targetNode ex:a ;
    sh:property [ sh:path ex:n ; ex:lo 5 ] .
ex:NoMandatory a sh:NodeShape ; sh:targetNode ex:a ;
    sh:property [ sh:path ex:n ; ex:hi 1 ] .
`, `ex:a ex:n 3, 9 .`)
	if len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
	// ex:lo alone: 3 < 5 is a violation, 9 is fine without ex:hi. The shape
	// with only the optional ex:hi does not declare the component.
	if len(report.Results) != 1 || report.Results[0].Value.Value() != "3" {
		t.Errorf("want exactly the value 3 to fail, got %v", report.Results)
	}
}

func TestComponentMultiParameterCombinations(t *testing.T) {
	t.Parallel()
	report, errs := validateTTL(t, rangeComponent+`
ex:S a sh:NodeShape ; sh:targetNode ex:a ;
    sh:property [ sh:path ex:n ; ex:lo 5, 7 ; ex:hi 20 ] .
`, `ex:a ex:n 6 .`)
	// Combinations (lo=5, hi=20) and (lo=7, hi=20): 6 fails only the second.
	if len(report.Results) != 1 || !strings.Contains(strings.Join(componentTermValues(report.Results[0].ResultMessages), ""), "outside 7") {
		t.Errorf("want one result for lo=7, got %v", report.Results)
	}
	// The spec calls a second value of a multi-parameter component ill-formed.
	found := false
	for _, e := range errs {
		found = found || errors.Is(e, ErrIllFormedShape)
	}
	if !found {
		t.Errorf("no ErrIllFormedShape reported: %v", errs)
	}
}

func hasIllFormed(errs []error) bool {
	for _, e := range errs {
		if errors.Is(e, ErrIllFormedShape) {
			return true
		}
	}
	return false
}

func TestComponentSingleParameterIsNotCapped(t *testing.T) {
	t.Parallel()
	n := maxComponentCombinations + 50
	values := make([]string, n)
	for i := range values {
		values[i] = fmt.Sprintf("%d", i)
	}
	report, errs := validateTTL(t, `
ex:Never a sh:ConstraintComponent ;
    sh:parameter [ sh:path ex:tag ] ;
    sh:nodeValidator [ a sh:SPARQLAskValidator ; sh:ask "ASK { FILTER(false) }" ] .
ex:S a sh:NodeShape ; sh:targetNode ex:a ; ex:tag `+strings.Join(values, ", ")+` .
`, `ex:a ex:p 1 .`)
	if len(report.Results) != n {
		t.Errorf("%d results, want one per value (%d)", len(report.Results), n)
	}
	if len(errs) > 0 {
		t.Errorf("a single-parameter component is well-formed with any number of values: %v", errs)
	}
}

func TestComponentProductOverTheBoundFailsClosed(t *testing.T) {
	t.Parallel()
	// 40 x 40 = 1600 combinations, over the bound. The validator would accept
	// every node, so a violation can only come from failing closed.
	many := make([]string, 40)
	for i := range many {
		many[i] = fmt.Sprintf("%d", i)
	}
	list := strings.Join(many, ", ")
	report, errs := validateTTL(t, `
ex:Always a sh:ConstraintComponent ;
    sh:parameter [ sh:path ex:a1 ], [ sh:path ex:a2 ] ;
    sh:nodeValidator [ a sh:SPARQLAskValidator ; sh:ask "ASK { }" ] .
ex:S a sh:NodeShape ; sh:targetNode ex:a, ex:b ; ex:a1 `+list+` ; ex:a2 `+list+` .
`, `ex:a ex:p 1 . ex:b ex:p 1 .`)
	if len(report.Results) != 2 {
		t.Fatalf("want one violation per focus node (2), got %d", len(report.Results))
	}
	for _, r := range report.Results {
		if r.SourceConstraintComponent.Value() != "http://example.org/Always" {
			t.Errorf("wrong component %v", r.SourceConstraintComponent)
		}
	}
	if !hasIllFormed(errs) {
		t.Errorf("exceeding the bound is not reported: %v", errs)
	}
}

func TestComponentProductAtTheBoundIsChecked(t *testing.T) {
	t.Parallel()
	// 32 x 32 = 1024 exactly: every combination is a constraint.
	many := make([]string, 32)
	for i := range many {
		many[i] = fmt.Sprintf("%d", i)
	}
	list := strings.Join(many, ", ")
	report, _ := validateTTL(t, `
ex:Never2 a sh:ConstraintComponent ;
    sh:parameter [ sh:path ex:a1 ], [ sh:path ex:a2 ] ;
    sh:nodeValidator [ a sh:SPARQLAskValidator ; sh:ask "ASK { FILTER(false) }" ] .
ex:S a sh:NodeShape ; sh:targetNode ex:a ; ex:a1 `+list+` ; ex:a2 `+list+` .
`, `ex:a ex:p 1 .`)
	if len(report.Results) != maxComponentCombinations {
		t.Errorf("%d results, want %d", len(report.Results), maxComponentCombinations)
	}
}

func TestComponentValuesOrderIsDeterministic(t *testing.T) {
	t.Parallel()
	shapes := forbidComponent + `
ex:S a sh:NodeShape ; sh:targetNode ex:a, ex:b, ex:c ; ex:forbid ex:c, ex:a, ex:b .
`
	first, _ := validateTTL(t, shapes, `ex:a ex:p 1 . ex:b ex:p 1 . ex:c ex:p 1 .`)
	for i := 0; i < 5; i++ {
		again, _ := validateTTL(t, shapes, `ex:a ex:p 1 . ex:b ex:p 1 . ex:c ex:p 1 .`)
		if !reflect.DeepEqual(first.Results, again.Results) {
			t.Fatalf("run %d differs from the first", i)
		}
	}
	if len(first.Results) != 3 {
		t.Errorf("want 3 results, got %d", len(first.Results))
	}
}
