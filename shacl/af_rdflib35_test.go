package shacl

import (
	"context"
	"math/rand/v2"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tggo/goRDFlib/term"
)

// RDFLIB-35: SHACL-AF.

// 10 argument sets of 100 values multiply to 10^20, which overflowed int and
// reached make() with a nonsense capacity.
func TestCartesianIsBoundedAndOverflowSafe(t *testing.T) {
	t.Parallel()
	sets := make([][]term.Term, 10)
	for i := range sets {
		sets[i] = make([]term.Term, 100)
		for j := range sets[i] {
			sets[i][j] = term.NewURIRefUnsafe("http://example.org/" + strconv.Itoa(j))
		}
	}
	if _, err := cartesian(context.Background(), sets, maxFunctionCombinations); err == nil {
		t.Fatal("10^20 combinations were accepted")
	}

	small := [][]term.Term{sets[0][:2], sets[1][:3]}
	rows, err := cartesian(context.Background(), small, 6)
	if err != nil || len(rows) != 6 {
		t.Errorf("2x3 within a limit of 6: got %d rows, err %v", len(rows), err)
	}
	if _, err := cartesian(context.Background(), small, 5); err == nil {
		t.Error("2x3 over a limit of 5 was accepted")
	}

	done, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cartesian(done, small, 6); err == nil {
		t.Error("a done context did not stop the expansion")
	}
}

func TestRulesOfDeactivatedShapeDoNotRun(t *testing.T) {
	t.Parallel()
	g := afGraph(t, `
ex:S a sh:NodeShape ; sh:deactivated true ; sh:targetNode ex:a ;
    sh:rule [ a sh:TripleRule ; sh:subject sh:this ; sh:predicate ex:p ; sh:object ex:o ] .
ex:T a sh:NodeShape ; sh:targetNode ex:b ;
    sh:rule [ a sh:TripleRule ; sh:subject sh:this ; sh:predicate ex:p ; sh:object ex:o ] .
`)
	if n := applyRules(t, g, g); n != 1 {
		t.Errorf("added %d triples, want 1 (only the active shape's rule)", n)
	}
	if hasTriple(g, exIRI("a"), exIRI("p"), exIRI("o")) {
		t.Error("the rule of a deactivated shape ran")
	}
}

// ex:Q (order 1) needs what ex:P (order 2) infers: one ordered pass cannot do
// it, and iteration has to repeat the pass over both shapes, not over each
// shape on its own.
func TestRuleIterationChainsAcrossShapes(t *testing.T) {
	t.Parallel()
	const shapes = `
ex:Q a sh:NodeShape ; sh:order 1 ; sh:targetNode ex:n ;
    sh:rule [ a sh:TripleRule ; sh:subject sh:this ; sh:predicate ex:q ; sh:object [ sh:path ex:p ] ] .
ex:P a sh:NodeShape ; sh:order 2 ; sh:targetNode ex:n ;
    sh:rule [ a sh:TripleRule ; sh:subject sh:this ; sh:predicate ex:p ; sh:object ex:v ] .
`
	one := afGraph(t, shapes)
	if n := applyRules(t, one, one); n != 1 {
		t.Errorf("a single pass added %d, want 1", n)
	}
	it := afGraph(t, shapes)
	if n := applyRules(t, it, it, WithRuleIteration()); n != 2 {
		t.Errorf("with iteration added %d, want 2", n)
	}
	if !hasTriple(it, exIRI("n"), exIRI("q"), exIRI("v")) {
		t.Error("ex:n ex:q ex:v was not inferred")
	}
}

func TestAdHocShapeReadsWhatADeclaredShapeReads(t *testing.T) {
	t.Parallel()
	g := afGraph(t, `
ex:adhoc sh:closed true ; sh:ignoredProperties ( rdf:type ) ; sh:severity sh:Warning ;
    sh:deactivated false ;
    sh:property ex:declared .
ex:declared sh:path ex:age ; sh:minCount 1 ; sh:severity sh:Info .
ex:off sh:deactivated true ; sh:minCount 1 .
`)
	shapes := map[string]*Shape{}
	declared := &Shape{ID: exIRI("declared"), IsProperty: true, Severity: IRI(SH + "Info"),
		Path: &PropertyPath{Kind: PathPredicate, Pred: exIRI("age")}, Constraints: []Constraint{&MinCountConstraint{MinCount: 1}}}
	shapes[exIRI("declared").String()] = declared

	s := parseAdHocShape(g, exIRI("adhoc"), shapes)
	if s == nil {
		t.Fatal("inline shape with sh:closed was dropped")
	}
	if !s.Closed || len(s.IgnoredProperties) != 1 {
		t.Errorf("closed=%v ignored=%v, want closed with rdf:type ignored", s.Closed, s.IgnoredProperties)
	}
	if !s.Severity.Equal(IRI(SH + "Warning")) {
		t.Errorf("severity = %v, want sh:Warning", s.Severity)
	}
	if len(s.Properties) != 1 || s.Properties[0] != declared {
		t.Errorf("the parsed sh:property was replaced: %v", s.Properties)
	}

	off := parseAdHocShape(g, exIRI("off"), map[string]*Shape{})
	if off == nil || !off.Deactivated {
		t.Errorf("sh:deactivated was ignored on an inline shape: %+v", off)
	}
}

func TestAdHocClosedShapeFiltersInExpression(t *testing.T) {
	t.Parallel()
	got := inferObjects(t, `
ex:focus ex:member ex:tidy, ex:messy .
ex:tidy ex:age 3 .
ex:messy ex:age 3 ; ex:extra 1 .
`, `[ sh:filterShape [ sh:closed true ; sh:property [ sh:path ex:age ] ] ;
       sh:nodes [ sh:path ex:member ] ]`)
	if len(got) != 1 || !strings.Contains(got[0], "tidy") {
		t.Errorf("got %v, want only ex:tidy", got)
	}
}

// Graph.Add keeps a built index instead of discarding it, which made a rule
// that infers n triples rebuild the index n times. The result must be the one a
// rebuild gives, for any sequence of adds including repeats.
func TestGraphAddKeepsIndexesEqualToRebuild(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(35, 2026))
	ctx := context.Background()
	name := func(prefix string, n int) Term { return exIRI(prefix + strconv.Itoa(rng.IntN(n))) }

	g := NewGraph()
	if err := g.Add(ctx, exIRI("s0"), exIRI("p0"), exIRI("o0")); err != nil {
		t.Fatal(err)
	}
	built := g.ensureIndexes()
	for range 400 {
		o := name("o", 5)
		if rng.IntN(4) == 0 {
			o = Literal(strconv.Itoa(rng.IntN(3)), "", "")
		}
		if err := g.Add(ctx, name("s", 6), name("p", 3), o); err != nil {
			t.Fatal(err)
		}
	}
	if g.idx.Load() != built {
		t.Fatal("Add discarded the index; it must update it in place")
	}

	key := func(ts []Triple) []string {
		var out []string
		for _, tr := range ts {
			out = append(out, tr.Subject.String()+" "+tr.Predicate.String()+" "+tr.Object.String())
		}
		slices.Sort(out)
		return out
	}
	type answers struct {
		all    []string
		bySubj [6][]string
		byObj  [5][]string
		n      int
	}
	read := func() answers {
		a := answers{all: key(g.Triples()), n: g.Len()}
		for i := range 6 {
			s := exIRI("s" + strconv.Itoa(i))
			a.bySubj[i] = key(g.All(&s, nil, nil))
		}
		for i := range 5 {
			o := exIRI("o" + strconv.Itoa(i))
			a.byObj[i] = key(g.All(nil, nil, &o))
		}
		return a
	}
	incremental := read()
	g.InvalidateIndexes() // rebuild from the store
	rebuilt := read()
	if !reflect.DeepEqual(incremental, rebuilt) {
		t.Errorf("incremental indexes disagree with a rebuild:\n%v\n%v", incremental, rebuilt)
	}
}
