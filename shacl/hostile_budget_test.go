package shacl

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// RDFLIB-4 (round 3): a shapes graph under 1 KB of Turtle that stays inside
// every depth and size bound and still costs exponential time or memory. Each
// test runs in a child process (runHostile) with a time limit, and the ones
// that rely on the work budget (budget.go) check that the run fails closed.

type budgetRun struct {
	report  ValidationReport
	errs    []error
	elapsed time.Duration
}

// runBounded validates data against shapes and fails the test if the run is
// still going after limit.
func runBounded(t *testing.T, data, shapes string, limit time.Duration, opts ...Option) budgetRun {
	t.Helper()
	if os.Getenv("SHACL_HOSTILE_CHILD") != "" {
		// Alone in a child process, so writing the budget races nothing.
		// The production value takes too long under -race; the mechanism
		// is the same at any size. TestWorkBudgetIsGenerous keeps the real one.
		workBase = 1 << 20
	}
	var out budgetRun
	d, s := rbGraph(t, data), rbGraph(t, shapes)
	done := make(chan struct{})
	start := time.Now()
	go func() {
		defer close(done)
		out.report = Validate(d, s, append(opts, WithErrorHandler(func(err error) { out.errs = append(out.errs, err) }))...)
	}()
	select {
	case <-done:
	case <-time.After(limit):
		t.Fatalf("the run is still going after %v", limit)
	}
	out.elapsed = time.Since(start)
	return out
}

func (r budgetRun) count(target error) int {
	n := 0
	for _, err := range r.errs {
		if errors.Is(err, target) {
			n++
		}
	}
	return n
}

// failsClosed checks that the run spent its work budget, said so once, and did
// not conform.
func (r budgetRun) failsClosed(t *testing.T) {
	t.Helper()
	if r.report.Conforms {
		t.Fatal("a run that spent its work budget conforms")
	}
	if n := r.count(ErrWorkLimit); n != 1 {
		t.Fatalf("ErrWorkLimit reported %d times, want once: %v", n, r.errs)
	}
	if r.report.Err != nil { // a node expression that failed ends the run with its error
		return
	}
	for _, res := range r.report.Results {
		if res.SourceConstraintComponent.Value() == workComponent {
			return
		}
	}
	t.Fatalf("no result of component %s in %v", workComponent, r.report.Results)
}

// A shared DAG of sh:and: 24 levels, 2^24 visits, no pair repeated on a path.
func TestWorkBudgetStopsShapeDAG(t *testing.T) {
	runHostile(t, "dag", func() {
		var b strings.Builder
		b.WriteString("ex:S0 a sh:NodeShape ; sh:targetNode ex:n .\n")
		for i := 0; i < 24; i++ {
			fmt.Fprintf(&b, "ex:S%d a sh:NodeShape ; sh:and ( ex:S%d ex:S%d ) .\n", i, i+1, i+1)
		}
		b.WriteString("ex:S24 a sh:NodeShape .\n")
		r := runBounded(t, `ex:n ex:p ex:b .`, b.String(), 60*time.Second)
		r.failsClosed(t)
		t.Logf("shape DAG: %v", r.elapsed)
	})
}

// Two sibling property shapes that each mint a new value at every level: the
// depth cap of 4096 allows 2^4096 paths.
func TestWorkBudgetStopsBranchingMintedValues(t *testing.T) {
	runHostile(t, "minted", func() {
		r := runBounded(t, `ex:n ex:q ex:b .`, `
ex:S a sh:NodeShape ; sh:targetNode 0 ;
  sh:property [ sh:path ex:p ; sh:values [ sh:sparqlExpr "$this + 1" ] ; sh:node ex:S ] ;
  sh:property [ sh:path ex:r ; sh:values [ sh:sparqlExpr "$this + 1" ] ; sh:node ex:S ] .`, 60*time.Second)
		r.failsClosed(t)
		t.Logf("minted values: %v", r.elapsed)
	})
}

// A node expression function whose body calls itself twice under
// sparql:coalesce, each time through something that fails, so that every
// failure is absorbed and the second call is made.
func TestWorkBudgetStopsCoalesceRecursion(t *testing.T) {
	cases := map[string]string{
		"node expression": `
ex:S a sh:NodeShape ; sh:targetNode ex:n ; sh:expression [ ex:f ( 1 ) ] .
ex:f a sh:ListParameterExpressionFunction ;
  sh:parameter [ sh:path shnex:arg0 ] ;
  sh:bodyExpression [ <http://www.w3.org/ns/sparql#coalesce> (
    [ <http://www.w3.org/ns/sparql#divide> ( [ ex:f ( [ shnex:arg 0 ] ) ] 0 ) ]
    [ <http://www.w3.org/ns/sparql#divide> ( [ ex:f ( [ shnex:arg 0 ] ) ] 0 ) ]
    0 ) ] .`,
		"sparql": `
ex:S a sh:NodeShape ; sh:targetNode 0 ; sh:sparql [ sh:select """
PREFIX ex: <http://example.org/>
SELECT $this ?value WHERE { BIND (ex:f($this) AS ?value) }""" ] .
ex:f a sh:ListParameterExpressionFunction ;
  sh:parameter [ sh:path shnex:arg0 ] ;
  sh:bodyExpression [ sh:sparqlExpr """COALESCE(
    IF(<http://example.org/f>($arg0 + 1) = "never", 1, 1/0),
    IF(<http://example.org/f>($arg0 + 1) = "never", 1, 1/0), 0)""" ] .`,
	}
	for name, ttl := range cases {
		t.Run(name, func(t *testing.T) {
			runHostile(t, "coalesce-"+name, func() {
				r := runBounded(t, `ex:n ex:q ex:b .`, ttl, 60*time.Second)
				r.failsClosed(t)
				t.Logf("coalesce %s: %v", name, r.elapsed)
			})
		})
	}
}

// A named parameter function evaluates its arguments by name, inside the body:
// an argument that is a call of the function itself doubles the work at each
// level, and CustomNamedExpr counted only a local depth.
func TestWorkBudgetStopsCallByName(t *testing.T) {
	runHostile(t, "by-name", func() {
		r := runBounded(t, `ex:n ex:q ex:b .`, `
ex:S a sh:NodeShape ; sh:targetNode ex:n ; sh:expression [ ex:k 1 ] .
ex:f a sh:NamedParameterExpressionFunction ;
  sh:parameter [ sh:path ex:k ; sh:keyParameter true ] ;
  sh:bodyExpression [ <http://www.w3.org/ns/sparql#coalesce> (
    [ <http://www.w3.org/ns/sparql#divide> ( [ ex:k [ shnex:arg ex:k ] ] 0 ) ]
    [ <http://www.w3.org/ns/sparql#divide> ( [ ex:k [ shnex:arg ex:k ] ] 0 ) ]
    0 ) ] .`, 60*time.Second)
		r.failsClosed(t)
	})
}

// shnex:flatMap over two nodes, nested: 2^23 terms from 22 short lines.
func TestWorkBudgetCountsEmittedTerms(t *testing.T) {
	runHostile(t, "flatmap", func() {
		var b strings.Builder
		b.WriteString("ex:S a sh:NodeShape ; sh:targetNode ex:n ; sh:expression [ shnex:count _:e0 ] .\n")
		for i := 0; i < 22; i++ {
			fmt.Fprintf(&b, "_:e%d shnex:flatMap _:e%d ; shnex:nodes ( 1 2 ) .\n", i, i+1)
		}
		b.WriteString("_:e22 shnex:flatMap ( 1 2 ) ; shnex:nodes ( 1 2 ) .\n")
		r := runBounded(t, `ex:n ex:q ex:b .`, b.String(), 60*time.Second)
		r.failsClosed(t)
		t.Logf("flatMap: %v", r.elapsed)
	})
}

// A 24-level sh:union diamond over the size bound, whose leaf also has a cycle
// through a predicate the expression does not read, was expanded to 2^24
// nodes: the size bound was waived for a structure that has a cycle.
func afDiamondWithCycle(levels int) string {
	var b strings.Builder
	b.WriteString("ex:S a sh:NodeShape ; sh:targetNode ex:n ; sh:expression _:e0 .\n")
	for i := 0; i < levels; i++ {
		fmt.Fprintf(&b, "_:e%d sh:union ( _:e%d _:e%d ) .\n", i, i+1, i+1)
	}
	fmt.Fprintf(&b, "_:e%d sh:path ex:q ; ex:dummy _:e%d .\n", levels, levels)
	return b.String()
}

func TestAFDiamondWithIgnoredCycleIsMalformed(t *testing.T) {
	g := rbGraph(t, afDiamondWithCycle(24))
	root := g.Objects(IRI(rbEx+"S"), IRI(SH+"expression"))[0]
	start := time.Now()
	_, err := parseAFNodeExpr(&afContext{shapesGraph: g, dataGraph: g}, root, 0)
	if !errors.Is(err, ErrMalformedExpression) {
		t.Fatalf("parseAFNodeExpr = %v, want ErrMalformedExpression", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestAFDiamondWithIgnoredCycleEndsQuickly(t *testing.T) {
	runHostile(t, "af-diamond", func() {
		r := runBounded(t, `ex:n ex:q ex:b .`, afDiamondWithCycle(24), 20*time.Second, WithAdvancedFeatures())
		if r.count(ErrMalformedExpression)+r.count(ErrIllFormedShape) == 0 {
			t.Fatalf("the expression is over the size bound but not reported: %v", r.errs)
		}
		if r.elapsed > 2*time.Second {
			t.Fatalf("took %v", r.elapsed)
		}
	})
}

// A custom function counts its calls on the guard like every other function,
// not on a depth of its own: nested more than maxFunctionDepth levels is an
// ErrMaxDepth, and a call that returns gives its level back.
func TestCustomNodeExpressionFunctionsCountFunctionDepth(t *testing.T) {
	r := runBounded(t, `ex:n ex:q ex:b .`, `
ex:S a sh:NodeShape ; sh:targetNode ex:n ; sh:expression [ ex:f ( 1 ) ] .
ex:f a sh:ListParameterExpressionFunction ;
  sh:parameter [ sh:path shnex:arg0 ] ;
  sh:bodyExpression [ ex:f ( [ shnex:arg 0 ] ) ] .`, 20*time.Second)
	if r.count(ErrMaxDepth) != 1 {
		t.Fatalf("ErrMaxDepth reported %d times, want once: %v", r.count(ErrMaxDepth), r.errs)
	}
	if !strings.Contains(fmt.Sprint(r.errs), fmt.Sprintf("%d levels deep", maxFunctionDepth)) {
		t.Fatalf("the bound is not maxFunctionDepth (%d): %v", maxFunctionDepth, r.errs)
	}
	g := &recursionGuard{}
	ctx := &nodeExprContext{guard: g}
	for i := 0; i < 3; i++ {
		if err := ctx.enterCall(IRI(rbEx + "f")); err != nil {
			t.Fatal(err)
		}
	}
	if g.fnDepth != 3 {
		t.Fatalf("fnDepth = %d after three calls", g.fnDepth)
	}
	for i := 0; i < 3; i++ {
		g.leaveCall()
	}
	if g.fnDepth != 0 {
		t.Fatalf("fnDepth = %d after the calls returned", g.fnDepth)
	}
}

// A spent budget stays spent: a caller that turns the failure into a value
// (COALESCE, sh:not) gets the same failure from the next spend.
func TestWorkBudgetIsSticky(t *testing.T) {
	g := &recursionGuard{workChunks: 2}
	n := 0
	for g.spend(1) {
		n++
		if n > 10*workChunk {
			t.Fatal("the budget is never spent")
		}
	}
	if n < workChunk || !g.workExhausted() {
		t.Fatalf("stopped after %d units, exhausted %v", n, g.workExhausted())
	}
	for i := 0; i < 5; i++ {
		if g.spend(1) {
			t.Fatal("a spent budget allows another unit")
		}
	}
	if !errors.Is(g.workFailure(), ErrWorkLimit) {
		t.Fatalf("workFailure = %v", g.workFailure())
	}
	var nilGuard *recursionGuard
	if !nilGuard.spend(1 << 30) {
		t.Fatal("a nil guard has a budget")
	}
}

// Nested inverses are pushed down to predicates and nested closures are one
// closure, so neither costs the data's size to the power of the nesting.
func TestPathsAreSimplifiedAndCheap(t *testing.T) {
	cases := map[string]struct {
		data, shapes string
	}{
		"8 nested inversePath over 10 nodes": {
			data: func() string {
				var b strings.Builder
				for i := 0; i < 10; i++ {
					for j := 0; j < 10; j++ {
						fmt.Fprintf(&b, "ex:n%d ex:q ex:n%d .\n", i, j)
					}
				}
				return b.String()
			}(),
			shapes: func() string {
				var b strings.Builder
				b.WriteString("ex:S a sh:NodeShape ; sh:targetNode ex:n0 ; sh:property [ sh:path _:p0 ; sh:maxCount 100 ] .\n")
				for i := 0; i < 7; i++ {
					fmt.Fprintf(&b, "_:p%d sh:inversePath _:p%d .\n", i, i+1)
				}
				b.WriteString("_:p7 sh:inversePath [ sh:zeroOrMorePath ex:q ] .\n")
				return b.String()
			}(),
		},
		"22 nested zeroOrMorePath over a 2-node cycle": {
			data: `ex:a ex:q ex:b . ex:b ex:q ex:a .`,
			shapes: func() string {
				var b strings.Builder
				b.WriteString("ex:S a sh:NodeShape ; sh:targetNode ex:a ; sh:property [ sh:path _:p0 ; sh:maxCount 10 ] .\n")
				for i := 0; i < 21; i++ {
					fmt.Fprintf(&b, "_:p%d sh:zeroOrMorePath _:p%d .\n", i, i+1)
				}
				b.WriteString("_:p21 sh:zeroOrMorePath ex:q .\n")
				return b.String()
			}(),
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			runHostile(t, "path-"+name, func() {
				r := runBounded(t, c.data, c.shapes, 30*time.Second)
				if r.elapsed > time.Second {
					t.Fatalf("took %v, the nesting is not simplified", r.elapsed)
				}
				if r.count(ErrWorkLimit) != 0 {
					t.Fatalf("the simplified path still spends the budget: %v", r.errs)
				}
			})
		})
	}
}

func TestSimplifyPathShapes(t *testing.T) {
	p := IRI(rbEx + "p")
	q := IRI(rbEx + "q")
	pred := func(t Term) *PropertyPath { return &PropertyPath{Kind: PathPredicate, Pred: t, Node: t} }
	inv := func(s *PropertyPath) *PropertyPath { return &PropertyPath{Kind: PathInverse, Sub: s} }
	cl := func(k PathKind, s *PropertyPath) *PropertyPath { return &PropertyPath{Kind: k, Sub: s} }

	if got := simplifyPath(inv(inv(pred(p)))); got.Kind != PathPredicate || got.Pred != p {
		t.Fatalf("^^p = %+v", got)
	}
	seq := simplifyPath(inv(&PropertyPath{Kind: PathSequence, Elements: []*PropertyPath{pred(p), pred(q)}}))
	if seq.Kind != PathSequence || seq.Elements[0].Kind != PathInverse || seq.Elements[0].Sub.Pred != q || seq.Elements[1].Sub.Pred != p {
		t.Fatalf("^(p/q) is not ^q/^p: %+v", seq)
	}
	if got := simplifyPath(cl(PathZeroOrMore, cl(PathOneOrMore, cl(PathZeroOrOne, pred(p))))); got.Kind != PathZeroOrMore || got.Sub.Kind != PathPredicate {
		t.Fatalf("((p?)+)* = %+v", got)
	}
	for _, c := range []struct{ outer, inner, want PathKind }{
		{PathOneOrMore, PathOneOrMore, PathOneOrMore},
		{PathZeroOrOne, PathZeroOrOne, PathZeroOrOne},
		{PathOneOrMore, PathZeroOrOne, PathZeroOrMore},
		{PathZeroOrOne, PathOneOrMore, PathZeroOrMore},
		{PathZeroOrMore, PathZeroOrOne, PathZeroOrMore},
	} {
		if got := simplifyPath(cl(c.outer, cl(c.inner, pred(p)))); got.Kind != c.want {
			t.Errorf("%v of %v = %v, want %v", c.outer, c.inner, got.Kind, c.want)
		}
	}
	top := IRI(rbEx + "top")
	if got := simplifyPath(&PropertyPath{Kind: PathInverse, Sub: inv(pred(p)), Node: top}); got.Node != top {
		t.Fatalf("the simplified path lost the node it is reported under: %v", got.Node)
	}
}

// Differential: a random path, evaluated as written (the general inverse
// scans every node) and simplified, reaches the same nodes from every node.
func TestSimplifyPathAgreesWithEvaluationAsWritten(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 11))
	data := rbGraph(t, `
ex:a ex:p ex:b . ex:b ex:p ex:c . ex:c ex:p ex:a . ex:a ex:q ex:a .
ex:b ex:q ex:d . ex:d ex:p ex:b . ex:e ex:q ex:a . ex:c ex:q ex:e .`)
	nodes := []Term{IRI(rbEx + "a"), IRI(rbEx + "b"), IRI(rbEx + "c"), IRI(rbEx + "d"), IRI(rbEx + "e"), IRI(rbEx + "z")}
	preds := []Term{IRI(rbEx + "p"), IRI(rbEx + "q")}
	var gen func(depth int) *PropertyPath
	gen = func(depth int) *PropertyPath {
		if depth == 0 || rng.IntN(4) == 0 {
			p := preds[rng.IntN(len(preds))]
			return &PropertyPath{Kind: PathPredicate, Pred: p, Node: p}
		}
		switch rng.IntN(6) {
		case 0:
			return &PropertyPath{Kind: PathInverse, Sub: gen(depth - 1)}
		case 1, 2:
			n := 2 + rng.IntN(2)
			el := make([]*PropertyPath, n)
			for i := range el {
				el[i] = gen(depth - 1)
			}
			kind := PathSequence
			if rng.IntN(2) == 0 {
				kind = PathAlternative
			}
			return &PropertyPath{Kind: kind, Elements: el}
		default:
			kind := []PathKind{PathZeroOrMore, PathOneOrMore, PathZeroOrOne}[rng.IntN(3)]
			return &PropertyPath{Kind: kind, Sub: gen(depth - 1)}
		}
	}
	keys := func(ts []Term) []string {
		out := make([]string, len(ts))
		for i, t := range ts {
			out[i] = t.TermKey()
		}
		slices.Sort(out)
		return out
	}
	for i := 0; i < 400; i++ {
		p := gen(4)
		s := simplifyPath(p)
		for _, n := range nodes {
			want, got := keys(evalPath(data, p, n)), keys(evalPath(data, s, n))
			if !slices.Equal(want, got) {
				t.Fatalf("path %d from %s: as written %v, simplified %v", i, n, want, got)
			}
		}
	}
}

// The budget is read from the run's own context too: a cancelled run is
// stopped from inside the loops, without a store call to notice it.
func TestWorkBudgetPollsTheContext(t *testing.T) {
	runHostile(t, "poll", func() {
		var b strings.Builder
		b.WriteString("ex:S0 a sh:NodeShape ; sh:targetNode ex:n .\n")
		for i := 0; i < 24; i++ {
			fmt.Fprintf(&b, "ex:S%d a sh:NodeShape ; sh:and ( ex:S%d ex:S%d ) .\n", i, i+1, i+1)
		}
		b.WriteString("ex:S24 a sh:NodeShape .\n")
		d, s := rbGraph(t, `ex:n ex:p ex:b .`), rbGraph(t, b.String())
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, err := ValidateContext(ctx, d, s)
		if !errors.Is(err, ErrCancelled) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want ErrCancelled and DeadlineExceeded", err)
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Fatalf("the cancelled run took %v to stop", d)
		}
	})
}

// A run well inside its budget never notices it.
func TestWorkBudgetIsGenerous(t *testing.T) {
	var b strings.Builder
	b.WriteString("ex:S a sh:NodeShape ; sh:targetClass ex:C ; sh:property [ sh:path ex:p ; sh:minCount 1 ; sh:node ex:T ] .\nex:T a sh:NodeShape ; sh:closed false .\n")
	var d strings.Builder
	for i := 0; i < 5000; i++ {
		fmt.Fprintf(&d, "ex:n%d a ex:C ; ex:p ex:m%d .\n", i, i)
	}
	r := runBounded(t, d.String(), b.String(), 30*time.Second)
	if r.count(ErrWorkLimit) != 0 || !r.report.Conforms {
		t.Fatalf("an ordinary run hit the budget: %v %v", r.errs, r.report.Conforms)
	}
}
