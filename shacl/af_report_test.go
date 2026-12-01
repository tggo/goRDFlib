package shacl

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/tggo/goRDFlib/sparql"
	"github.com/tggo/goRDFlib/term"
)

// Tests for what reaches WithErrorHandler when several functions, targets or
// rules of a shapes graph have a problem.

const afReportData = `ex:a a ex:Thing ; ex:size 1 . ex:b a ex:Thing ; ex:size 2 .`

// Building blocks: each is broken in its own way and named by an IRI, so an
// error can be matched to it.
const (
	badTarget1   = `ex:T1 a sh:NodeShape ; sh:target ex:target1 . ex:target1 a sh:SPARQLTarget .`
	badTarget2   = `ex:T2 a sh:NodeShape ; sh:target ex:target2 . ex:target2 a sh:SPARQLTarget .`
	badFunction1 = `ex:function1 a sh:SPARQLFunction .`
	badFunction2 = `ex:function2 a sh:SPARQLFunction .`
	noConstruct1 = `ex:N1 a sh:NodeShape ; sh:targetClass ex:Thing ; sh:rule ex:empty1 . ex:empty1 a sh:SPARQLRule .`
	noConstruct2 = `ex:N2 a sh:NodeShape ; sh:targetClass ex:Thing ; sh:rule ex:empty2 . ex:empty2 a sh:SPARQLRule .`
	unparsable1  = `ex:U1 a sh:NodeShape ; sh:targetClass ex:Thing ; sh:rule ex:broken1 . ex:broken1 a sh:SPARQLRule ; sh:construct "CONSTRUCT { $this " .`
	unparsable2  = `ex:U2 a sh:NodeShape ; sh:targetClass ex:Thing ; sh:rule ex:broken2 . ex:broken2 a sh:SPARQLRule ; sh:construct "CONSTRUCT { $this " .`
	unparsable3  = `ex:U1 sh:rule ex:broken3 . ex:broken3 a sh:SPARQLRule ; sh:construct "CONSTRUCT { $this " .`
	workingRule  = `ex:W a sh:NodeShape ; sh:targetClass ex:Thing ; sh:rule [ a sh:TripleRule ; sh:subject sh:this ; sh:predicate ex:seen ; sh:object true ] .`
)

// reportedNames returns the local names of the broken nodes errs mention, one
// per error, sorted. An error that names none of them is returned as it is.
func reportedNames(errs []error) []string {
	names := []string{}
	for _, err := range errs {
		name := err.Error()
		for _, n := range []string{
			"target1", "target2", "function1", "function2", "empty1", "empty2", "broken1", "broken2", "broken3",
		} {
			if strings.Contains(err.Error(), "<"+ex+n+">") {
				name = n
				break
			}
		}
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// In these combinations, the problem of one declaration does not hide that of
// another, and a load problem is not reported again. The shared target
// and the shared rule give the same message for two shapes, which is reported
// once.
func TestAF_ProblemsOfSeveralDeclarations(t *testing.T) {
	for name, tc := range map[string]struct {
		shapes string
		want   []string // sorted
	}{
		"two targets":                 {badTarget1 + badTarget2, []string{"target1", "target2"}},
		"two functions":               {badFunction1 + badFunction2, []string{"function1", "function2"}},
		"function and target":         {badFunction1 + badTarget1, []string{"function1", "target1"}},
		"two rules that do not load":  {noConstruct1 + noConstruct2, []string{"empty1", "empty2"}},
		"two rules that do not parse": {unparsable1 + unparsable2, []string{"broken1", "broken2"}},
		"two rules of one shape":      {unparsable1 + unparsable3, []string{"broken1", "broken3"}},
		"rule that does not load and one that does not parse": {noConstruct1 + unparsable1, []string{"broken1", "empty1"}},
		"target and working rule":                             {badTarget1 + workingRule, []string{"target1"}},
		"target and rule that does not load":                  {badTarget1 + noConstruct1, []string{"empty1", "target1"}},
		"target and rule that does not parse":                 {badTarget1 + unparsable1, []string{"broken1", "target1"}},
		"target shared by two shapes": {
			badTarget1 + `ex:T3 a sh:NodeShape ; sh:target ex:target1 .`, []string{"target1"},
		},
		"rule shared by two shapes": {
			unparsable1 + `ex:U3 a sh:NodeShape ; sh:targetClass ex:Thing ; sh:rule ex:broken1 .`, []string{"broken1"},
		},
		"one of each": {
			badFunction1 + badTarget1 + noConstruct1 + unparsable1 + workingRule,
			[]string{"broken1", "empty1", "function1", "target1"},
		},
	} {
		for option, opts := range map[string][]Option{
			"one pass":  {WithAdvancedFeatures()},
			"iteration": {WithAdvancedFeatures(), WithRuleIteration()},
		} {
			t.Run(name+"/"+option, func(t *testing.T) {
				data, shapes := afGraph(t, afReportData), afGraph(t, tc.shapes)
				var got []error
				opts := append(slices.Clone(opts), WithErrorHandler(func(e error) { got = append(got, e) }))
				check := func(entry string) {
					t.Helper()
					if names := reportedNames(got); !slices.Equal(names, tc.want) {
						t.Errorf("%s reported %q, want %q", entry, names, tc.want)
					}
					for _, err := range got {
						if !errors.Is(err, ErrAdvancedFeatures) {
							t.Errorf("%s reported %v, which does not match ErrAdvancedFeatures", entry, err)
						}
					}
					got = nil
				}

				Validate(data, shapes, opts...)
				check("Validate")

				if _, err := ValidateContext(t.Context(), data, shapes, opts...); err != nil {
					t.Fatalf("ValidateContext: %v", err)
				}
				check("ValidateContext")

				compiled, err := CompileShapes(shapes, opts...)
				if err != nil {
					t.Fatalf("CompileShapes: %v", err)
				}
				if len(got) != 0 {
					t.Errorf("CompileShapes reported %v, want the runs to report it", got)
					got = nil
				}
				for range 2 {
					compiled.Validate(data)
					check("CompiledShapes.Validate")
				}
			})
		}
	}
}

// Each shape that reaches the iteration limit is reported.
func TestAF_EachIterationLimitIsReported(t *testing.T) {
	shapes := afGraph(t, workingRule+strings.ReplaceAll(workingRule, "ex:W a", "ex:V a")+
		`ex:W sh:order 1 . ex:V sh:order 2 . ex:V sh:rule [ a sh:TripleRule ; sh:subject sh:this ; sh:predicate ex:other ; sh:object true ] .`)
	var got []error
	Validate(afGraph(t, afReportData), shapes, WithAdvancedFeatures(), WithRuleIteration(), WithRuleIterationLimit(1),
		WithErrorHandler(func(e error) { got = append(got, e) }))
	if len(got) != 2 || !errors.Is(got[0], ErrRuleIterationLimit) || !strings.Contains(got[0].Error(), "<"+ex+"W>") ||
		!errors.Is(got[1], ErrRuleIterationLimit) || !strings.Contains(got[1].Error(), "<"+ex+"V>") {
		t.Errorf("reported %v, want ErrRuleIterationLimit for ex:W, then for ex:V", got)
	}
}

// Load problems are sorted by message within each kind: functions, then
// targets, then rules. Each declaration here has a single problem, and its
// message names only IRIs, so it is the same on every load.
func TestAF_LoadProblemsAreSortedByMessage(t *testing.T) {
	want := []string{"function1", "function2", "target1", "target2", "empty1", "empty2"}
	for range 20 {
		shapes := afGraph(t, noConstruct2+noConstruct1+badTarget2+badTarget1+badFunction2+badFunction1)
		var got []string
		Validate(afGraph(t, afReportData), shapes, WithAdvancedFeatures(),
			WithErrorHandler(func(e error) { got = append(got, reportedNames([]error{e})...) }))
		if !slices.Equal(got, want) {
			t.Fatalf("reported %q, want %q", got, want)
		}
	}
}

// ApplyRules returns a single problem, as before: that of a rule that does not
// load, otherwise of a function, otherwise of a target, otherwise of a rule
// that failed when it ran. Here nothing goes to its error handler.
func TestAF_ApplyRulesReturnsOneProblem(t *testing.T) {
	for name, tc := range map[string]struct{ shapes, want string }{
		"rule that does not load": {unparsable1 + badFunction1 + noConstruct1 + workingRule, "empty1"},
		"function":                {unparsable1 + badTarget1 + badFunction1 + workingRule, "function1"},
		"target":                  {unparsable1 + badTarget1 + workingRule, "target1"},
		"rule that fails":         {unparsable1 + workingRule, "broken1"},
	} {
		t.Run(name, func(t *testing.T) {
			var handled []error
			n, err := ApplyRules(afGraph(t, afReportData), afGraph(t, tc.shapes),
				WithErrorHandler(func(e error) { handled = append(handled, e) }))
			if len(handled) != 0 {
				t.Errorf("the handler got %v, want nothing", handled)
			}
			if n != 2 {
				t.Errorf("added %d triples, want 2: the working rule still runs", n)
			}
			if err == nil {
				t.Fatal("ApplyRules returned no error")
			}
			if names := reportedNames([]error{err}); names[0] != tc.want || strings.Contains(err.Error(), "\n") {
				t.Errorf("err = %v, want the problem of %s alone", err, tc.want)
			}
		})
	}
}

// A sh:SPARQLFunction whose query does not parse is reported on both runs. A
// SPARQL call to it is an expression error, as before, so the FILTER here
// drops every solution and the shape conforms.
func TestAF_FunctionThatDoesNotParseIsReported(t *testing.T) {
	for name, body := range map[string]string{
		"sh:select":         `sh:select "SELECT ?v WHERE { $node "`,
		"sh:ask":            `sh:ask "ASK { $node "`,
		"undeclared prefix": `sh:select "SELECT ?v WHERE { $node nosuch:size ?v }"`,
	} {
		t.Run(name, func(t *testing.T) {
			data := afGraph(t, afReportData)
			shapes := afGraph(t, `
ex:function1 a sh:SPARQLFunction ; sh:parameter [ sh:path ex:node ] ; `+body+` .
ex:S a sh:NodeShape ; sh:targetClass ex:Thing ;
    sh:sparql [ sh:select "SELECT $this WHERE { FILTER (ex:function1($this)) }" ] .
`)
			compiled, err := CompileShapes(shapes, WithAdvancedFeatures())
			if err != nil {
				t.Fatalf("CompileShapes: %v", err)
			}
			for range 2 {
				var got []error
				report := compiled.Validate(data, WithErrorHandler(func(e error) { got = append(got, e) }))
				if !report.Conforms {
					t.Errorf("got results %v, want none: the call is still an expression error", report.Results)
				}
				if len(got) != 1 || !errors.Is(got[0], ErrMalformedFunction) || !strings.Contains(got[0].Error(), ex+"function1") {
					t.Errorf("reported %v, want one ErrMalformedFunction that names the function", got)
				}
			}

			if _, err := ApplyRules(data, shapes); !errors.Is(err, ErrMalformedFunction) {
				t.Errorf("ApplyRules err = %v, want ErrMalformedFunction", err)
			}
		})
	}
}

// It is reported when nothing calls it too, and ApplyRules then returns its
// error. The rules still run.
func TestAF_UnusedFunctionThatDoesNotParseIsReported(t *testing.T) {
	shapes := afGraph(t, workingRule+`
ex:function1 a sh:SPARQLFunction ; sh:parameter [ sh:path ex:node ] ; sh:select "SELECT ?v WHERE { $node " .
`)
	var got []error
	Validate(afGraph(t, afReportData), shapes, WithAdvancedFeatures(), WithErrorHandler(func(e error) { got = append(got, e) }))
	if len(got) != 1 || !errors.Is(got[0], ErrMalformedFunction) {
		t.Errorf("reported %v, want one ErrMalformedFunction", got)
	}
	if n, err := ApplyRules(afGraph(t, afReportData), shapes); n != 2 || !errors.Is(err, ErrMalformedFunction) {
		t.Errorf("ApplyRules = (%d, %v), want (2, ErrMalformedFunction)", n, err)
	}
}

// Such a function stays declared: a node expression that calls it still loads,
// and the other part of this union keeps its value.
func TestAF_FunctionThatDoesNotParseStaysDeclared(t *testing.T) {
	data := afGraph(t, `ex:a a ex:Thing .`)
	shapes := afGraph(t, `
ex:function1 a sh:SPARQLFunction ; sh:parameter [ sh:path ex:node ] ; sh:select "SELECT ?v WHERE { $node " .
ex:S a sh:NodeShape ; sh:targetClass ex:Thing ;
    sh:rule [ a sh:TripleRule ; sh:subject sh:this ; sh:predicate ex:p ;
        sh:object [ sh:union ( ex:constant [ ex:function1 ( sh:this ) ] ) ] ] .
`)
	n, err := ApplyRules(data, shapes)
	if !errors.Is(err, ErrMalformedFunction) {
		t.Errorf("err = %v, want ErrMalformedFunction", err)
	}
	if n != 1 || !hasTriple(data, exIRI("a"), exIRI("p"), exIRI("constant")) {
		t.Errorf("added %d triples, want ex:a ex:p ex:constant", n)
	}
}

// cancelFunction registers a SPARQL function that cancels the context it
// returns, and returns the function's IRI.
func cancelFunction(t *testing.T) (context.Context, string) {
	t.Helper()
	const iri = "http://example.org/test-af-report-cancel"
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	if err := sparql.RegisterFunction(iri, func([]term.Term) (term.Term, error) {
		cancel()
		return term.NewLiteral(true), nil
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sparql.UnregisterFunction(iri) })
	return ctx, iri
}

// When the pass stops early, the problems of the rules that already ran are
// not reported, as before. Here ex:U1's rule fails first, and then ex:Z's rule
// cancels the context or cannot be evaluated. The query that cannot be
// evaluated is reported, and the cancellation is not.
func TestAF_StoppedPassDropsRuleProblems(t *testing.T) {
	ctx, iri := cancelFunction(t)
	for name, tc := range map[string]struct {
		ctx      context.Context
		where    string
		want     error
		reported int
	}{
		"cancelled":    {ctx, "BIND (<" + iri + ">() AS ?v)", ErrCancelled, 0},
		"query failed": {t.Context(), "SERVICE ex:service { $this ex:size ?v }", ErrQueryFailed, 1}, // no handler for SERVICE
	} {
		t.Run(name, func(t *testing.T) {
			shapes := afGraph(t, unparsable1+`
ex:Z a sh:NodeShape ; sh:targetClass ex:Thing ;
    sh:rule [ a sh:SPARQLRule ; sh:construct "CONSTRUCT { $this ex:seen ?v } WHERE { `+tc.where+` }" ] .
`)
			var got []error
			_, err := ValidateContext(tc.ctx, afGraph(t, afReportData), shapes, WithAdvancedFeatures(),
				WithErrorHandler(func(e error) { got = append(got, e) }))
			if !errors.Is(err, tc.want) {
				t.Fatalf("ValidateContext err = %v, want %v", err, tc.want)
			}
			if len(got) != tc.reported {
				t.Fatalf("reported %v, want %d error(s)", got, tc.reported)
			}
			for _, e := range got {
				if !errors.Is(e, tc.want) {
					t.Errorf("reported %v, want %v", e, tc.want)
				}
			}
		})
	}
}

// Load problems are reported even when a cancellation stops the pass.
func TestAF_StoppedPassKeepsLoadProblems(t *testing.T) {
	ctx, iri := cancelFunction(t)
	shapes := afGraph(t, badTarget1+noConstruct1+`
ex:Z a sh:NodeShape ; sh:targetClass ex:Thing ;
    sh:rule [ a sh:SPARQLRule ; sh:construct "CONSTRUCT { $this ex:seen ?v } WHERE { BIND (<`+iri+`>() AS ?v) }" ] .
`)
	var got []error
	_, err := ValidateContext(ctx, afGraph(t, afReportData), shapes, WithAdvancedFeatures(),
		WithErrorHandler(func(e error) { got = append(got, e) }))
	if !errors.Is(err, ErrCancelled) {
		t.Fatalf("ValidateContext err = %v, want ErrCancelled", err)
	}
	if names := reportedNames(got); !slices.Equal(names, []string{"empty1", "target1"}) {
		t.Errorf("reported %q, want empty1 and target1", names)
	}
}

// With WithRuleIteration, a shape stops after the round in which one of its
// rules failed, as before: only the first step of the chain is inferred. The
// failed rule is reported once.
func TestAF_FailedRuleEndsTheIterationOfItsShape(t *testing.T) {
	const reach = `
ex:R a sh:NodeShape ; sh:targetNode ex:n0 ; sh:rule [ a sh:SPARQLRule ;
    sh:construct "CONSTRUCT { $this ex:reaches ?n } WHERE { { $this ex:next ?n } UNION { $this ex:reaches/ex:next ?n } }" ] .
`
	const chain = `ex:n0 ex:next ex:n1 . ex:n1 ex:next ex:n2 . ex:n2 ex:next ex:n3 .`
	if n := applyRules(t, afGraph(t, chain), afGraph(t, reach), WithRuleIteration()); n != 3 {
		t.Fatalf("without the broken rule: added %d triples, want 3", n)
	}

	shapes := afGraph(t, reach+`ex:R sh:rule ex:broken1 . ex:broken1 a sh:SPARQLRule ; sh:construct "CONSTRUCT { $this " .`)
	if n, err := ApplyRules(afGraph(t, chain), shapes, WithRuleIteration()); n != 1 || !errors.Is(err, ErrMalformedRule) {
		t.Errorf("ApplyRules = (%d, %v), want (1, ErrMalformedRule)", n, err)
	}
	var got []error
	Validate(afGraph(t, chain), shapes, WithAdvancedFeatures(), WithRuleIteration(),
		WithErrorHandler(func(e error) { got = append(got, e) }))
	if names := reportedNames(got); !slices.Equal(names, []string{"broken1"}) {
		t.Errorf("reported %q, want broken1 once", names)
	}
}
