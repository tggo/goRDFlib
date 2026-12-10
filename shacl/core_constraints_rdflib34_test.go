package shacl

import (
	"strings"
	"testing"
)

// conformsTTL validates data against shapes and returns the report.
func rl34Validate(t *testing.T, data, shapes string, opts ...Option) ValidationReport {
	t.Helper()
	d, err := LoadTurtleString(data, "")
	if err != nil {
		t.Fatal(err)
	}
	s, err := LoadTurtleString(shapes, "")
	if err != nil {
		t.Fatal(err)
	}
	return Validate(d, s, opts...)
}

const rl34Prefixes = `@prefix sh: <http://www.w3.org/ns/shacl#> .
@prefix ex: <http://example.org/> .
@prefix xsd: <http://www.w3.org/2001/XMLSchema#> .
`

func TestLanguageInIsCaseInsensitiveAndStar(t *testing.T) {
	t.Parallel()
	cases := []struct {
		lang  string
		allow string
		want  bool
	}{
		{"en-US", "en", true},
		{"en-US", "EN", true},
		{"EN", "en", true},
		{"fr", "*", true},
		{"", "*", false},
		{"de", "en", false},
		{"english", "en", false},
	}
	for _, c := range cases {
		if got := matchesLanguage(c.lang, []string{c.allow}); got != c.want {
			t.Errorf("matchesLanguage(%q, [%q]) = %v, want %v", c.lang, c.allow, got, c.want)
		}
	}
}

func TestOneOrMoreReachesFocusThroughCycle(t *testing.T) {
	t.Parallel()
	g := mustGraph(t, `@prefix ex: <http://example.org/> .
ex:a ex:p ex:a .
ex:b ex:p ex:c . ex:c ex:p ex:b .`)
	sub := &PropertyPath{Kind: PathPredicate, Pred: IRI(ex + "p")}
	p := &PropertyPath{Kind: PathOneOrMore, Sub: sub}
	assertTermValues(t, evalPath(g, p, IRI(ex+"a")), []string{ex + "a"})
	assertTermValues(t, evalPath(g, p, IRI(ex+"b")), []string{ex + "b", ex + "c"})
}

func TestInverseZeroOrMoreIncludesAbsentFocus(t *testing.T) {
	t.Parallel()
	g := mustGraph(t, `@prefix ex: <http://example.org/> . ex:a ex:p ex:b .`)
	sub := &PropertyPath{Kind: PathPredicate, Pred: IRI(ex + "p")}
	p := &PropertyPath{Kind: PathInverse, Sub: &PropertyPath{Kind: PathZeroOrMore, Sub: sub}}
	// ex:z appears in no triple; it still reaches itself in zero steps.
	assertTermValues(t, evalPath(g, p, IRI(ex+"z")), []string{ex + "z"})
}

func TestPatternBlankNodeFailsAndBadPatternIsReported(t *testing.T) {
	t.Parallel()
	shapes := rl34Prefixes + `ex:S a sh:NodeShape ; sh:targetNode ex:a ;
  sh:property [ sh:path ex:p ; sh:pattern ".*" ] .`
	rep := rl34Validate(t, `@prefix ex: <http://example.org/> . ex:a ex:p [] .`, shapes)
	if rep.Conforms {
		t.Error("a blank node value matched sh:pattern .*; it has no string value and must fail")
	}

	var reported []error
	bad := rl34Prefixes + `ex:S a sh:NodeShape ; sh:targetNode ex:a ;
  sh:property [ sh:path ex:p ; sh:pattern "[unclosed" ] ;
  sh:property [ sh:path ex:q ; sh:pattern "a" ; sh:flags "z" ] .`
	rl34Validate(t, `@prefix ex: <http://example.org/> . ex:a ex:p "x" .`, bad,
		WithErrorHandler(func(err error) { reported = append(reported, err) }))
	if len(reported) != 2 {
		t.Fatalf("want 2 reported patterns, got %v", reported)
	}
	for _, e := range reported {
		if !strings.Contains(e.Error(), "sh:pattern") {
			t.Errorf("unhelpful error: %v", e)
		}
	}
}

func TestPatternFlagX(t *testing.T) {
	t.Parallel()
	shapes := rl34Prefixes + `ex:S a sh:NodeShape ; sh:targetNode ex:a ;
  sh:property [ sh:path ex:p ; sh:pattern "^a b c$" ; sh:flags "x" ] .`
	rep := rl34Validate(t, `@prefix ex: <http://example.org/> . ex:a ex:p "abc" .`, shapes)
	if !rep.Conforms {
		t.Errorf("flag x must ignore whitespace in the pattern: %v", rep.Results)
	}
}

func TestValueRangeEdges(t *testing.T) {
	t.Parallel()
	lit := func(v, dt string) Term { return Literal(v, dt, "") }
	cases := []struct {
		name   string
		a, b   Term
		cmp    int
		wantOK bool
	}{
		{"fraction is not a decimal", lit("1/2", XSD+"decimal"), lit("0", XSD+"integer"), 0, false},
		{"INF above finite", lit("INF", XSD+"double"), lit("5", XSD+"integer"), 1, true},
		{"-INF below finite", lit("-INF", XSD+"double"), lit("5", XSD+"integer"), -1, true},
		{"NaN unordered", lit("NaN", XSD+"double"), lit("5", XSD+"integer"), 0, false},
		{"false < true", lit("false", XSD+"boolean"), lit("true", XSD+"boolean"), -1, true},
		{"0 == false", lit("0", XSD+"boolean"), lit("false", XSD+"boolean"), 0, true},
		{"dateTimeStamp by instant", lit("2020-01-01T10:00:00+02:00", XSD+"dateTimeStamp"), lit("2020-01-01T09:00:00Z", XSD+"dateTimeStamp"), -1, true},
		{"date without zone vs dateTime without zone", lit("2020-01-01", XSD+"date"), lit("2020-01-01T00:00:00", XSD+"dateTime"), 0, true},
		{"date no zone vs zoned", lit("2020-01-01", XSD+"date"), lit("2020-01-01Z", XSD+"date"), 0, false},
		{"lang strings unordered", Literal("a", "", "en"), Literal("b", "", "en"), 0, false},
		{"plain strings ordered", Literal("a", "", ""), Literal("b", "", ""), -1, true},
	}
	for _, c := range cases {
		cmp, ok := compareLiterals(c.a, c.b)
		if ok != c.wantOK || (ok && cmp != c.cmp) {
			t.Errorf("%s: compareLiterals = (%d, %v), want (%d, %v)", c.name, cmp, ok, c.cmp, c.wantOK)
		}
	}
	if hasTimezone("2020-01-01") || !hasTimezone("2020-01-01Z") || !hasTimezone("2020-01-01-05:00") ||
		hasTimezone("2020-01-01T10:00:00") || !hasTimezone("2020-01-01T10:00:00+01:00") {
		t.Error("hasTimezone misjudges a zone")
	}
}
