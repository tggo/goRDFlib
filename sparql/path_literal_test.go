package sparql

import (
	"slices"
	"strings"
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/term"
	"github.com/tggo/goRDFlib/turtle"
)

// A path can start at a literal or pass through one. Such paths found nothing:
// `?x ex:name/^ex:name ?y` (who has the same name as whom) had no solutions.
// Without initial bindings, Oxigraph and rdflib both return the rows below,
// except that Oxigraph returns none for the two zero-length paths from "none",
// which is not in the graph, and rdflib returns none for !(^ex:none).
func TestPathsStartAtAndPassThroughLiterals(t *testing.T) {
	g := graph.NewGraph()
	err := turtle.Parse(t.Context(), g, strings.NewReader(`@prefix ex: <http://example.org/> .
ex:a ex:name "x" ; ex:knows ex:b . ex:b ex:name "x" . ex:c ex:name "y" .`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		q    string
		pre  map[string]term.Term
		want []string
	}{
		{q: `SELECT ?x ?y { ?x ex:name/^ex:name ?y }`, want: []string{"a a", "a b", "b a", "b b", "c c"}},
		{q: `SELECT ?x ?y { ?x ex:name ?n . ?n ^ex:name ?y }`, want: []string{"a a", "a b", "b a", "b b", "c c"}},
		{q: `SELECT ?y { ex:a ex:name/^ex:name ?y }`, want: []string{"a", "b"}},
		{q: `SELECT ?x { ?x ex:name/^ex:name ex:a }`, want: []string{"a", "b"}},
		{q: `SELECT ?y { ex:a (ex:name/^ex:name)+ ?y }`, want: []string{"a", "b"}},
		{q: `SELECT ?y { ex:a (ex:name|^ex:name)+ ?y }`, want: []string{"a", "b", `"x"`}},
		{q: `SELECT ?y { ex:a ex:name/ex:none* ?y }`, want: []string{`"x"`}},
		{q: `SELECT ?x ?y { ?x ex:name/ex:none? ?y }`, want: []string{`a "x"`, `b "x"`, `c "y"`}},
		{q: `SELECT ?s { "x" ^ex:name ?s }`, want: []string{"a", "b"}},
		{q: `SELECT ?s { "x" (^ex:name)+ ?s }`, want: []string{"a", "b"}},
		{q: `SELECT ?s { "x" (^ex:name)* ?s }`, want: []string{"a", "b", `"x"`}},
		{q: `SELECT ?s { "x" ^ex:name/ex:knows ?s }`, want: []string{"b"}},
		{q: `SELECT ?s { "x" (ex:none|^ex:name) ?s }`, want: []string{"a", "b"}},
		{q: `SELECT ?s { "x" !(^ex:none) ?s }`, want: []string{"a", "b"}},
		{q: `SELECT ?v ?s { VALUES ?v { "x" "none" } ?v ^ex:name ?s }`, want: []string{`"x" a`, `"x" b`}},
		{q: `SELECT ?s { ?v ^ex:name ?s }`, pre: map[string]term.Term{"v": term.NewLiteral("x")}, want: []string{"a", "b"}},
		{q: `SELECT ?o { "none" ex:name* ?o }`, want: []string{`"none"`}},
		{q: `SELECT ?o { "none" ex:name? ?o }`, want: []string{`"none"`}},
		{q: `SELECT ?o { "x" ex:name+ ?o }`, want: []string{}},
		{q: `SELECT ?o { "x" ex:name/ex:knows ?o }`, want: []string{}},
		{q: `SELECT ?o { "x" !ex:none ?o }`, want: []string{}},
		{q: `SELECT ("yes" AS ?r) { "x" ex:name* "x" }`, want: []string{`"yes"`}},
		{q: `SELECT ("yes" AS ?r) { "x" ex:name* "y" }`, want: []string{}},
	} {
		t.Run(tc.q, func(t *testing.T) {
			pq, err := Parse("PREFIX ex: <http://example.org/>\n" + tc.q)
			if err != nil {
				t.Fatal(err)
			}
			res, err := EvalQuery(g, pq, tc.pre)
			if err != nil {
				t.Fatal(err)
			}
			got := []string{}
			for _, b := range res.Bindings {
				var row []string
				for _, v := range res.Vars {
					if val := b[v]; val != nil {
						row = append(row, strings.NewReplacer("<http://example.org/", "", ">", "").Replace(val.N3()))
					}
				}
				got = append(got, strings.Join(row, " "))
			}
			slices.Sort(got)
			slices.Sort(tc.want)
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}
