package sparql

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/turtle"
)

// Each distinct combination of GROUP BY values is one group, an unbound value
// included, however the values' text would read when written one after the
// other.
func TestGroupByKeepsCombinationsApart(t *testing.T) {
	res, err := Query(graph.NewGraph(), exPrefix+`SELECT ?a ?b (COUNT(*) AS ?n) WHERE {
  VALUES (?a ?b) {
    (ex:x UNDEF) (UNDEF ex:x) (ex:x ex:x) (ex:x ex:x)
    ("1:x" "y") ("1" ":xy") ("1:x" UNDEF) (UNDEF "1:x")
    (UNDEF UNDEF) (UNDEF UNDEF) (UNDEF UNDEF)
  }
} GROUP BY ?a ?b`)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, b := range res.Bindings {
		key := func(v string) string {
			if b[v] == nil {
				return "-"
			}
			return b[v].N3()
		}
		got[key("a")+" "+key("b")] = b["n"].String()
	}
	want := map[string]string{
		"<http://example.org/x> -":                      "1",
		"- <http://example.org/x>":                      "1",
		"<http://example.org/x> <http://example.org/x>": "2",
		`"1:x" "y"`: "1",
		`"1" ":xy"`: "1",
		`"1:x" -`:   "1",
		`- "1:x"`:   "1",
		"- -":       "3",
	}
	if !maps.Equal(got, want) {
		t.Errorf("groups\n got: %v\nwant: %v", got, want)
	}
}

// GRAPH ?g binds the graph to every row, whether the pattern inside binds it
// itself (a BGP, evaluated with the name substituted) or not (an OPTIONAL
// whose right side matches nothing).
func TestGraphBindsItsVariableInEveryRow(t *testing.T) {
	named := map[string]*graph.Graph{}
	for k := range 3 {
		g := graph.NewGraph()
		if err := turtle.Parse(context.Background(), g, strings.NewReader(fmt.Sprintf("@prefix ex: <http://example.org/> .\nex:s%d ex:p ex:o .\n", k))); err != nil {
			t.Fatal(err)
		}
		named[fmt.Sprintf("http://example.org/g%d", k)] = g
	}
	for _, q := range []string{
		`SELECT ?g ?s WHERE { GRAPH ?g { ?s ex:p ex:o } }`,
		`SELECT ?g ?s WHERE { GRAPH ?g { ?s ex:p ex:o OPTIONAL { ?s ex:missing ?m } } }`,
	} {
		pq, err := Parse(exPrefix + q)
		if err != nil {
			t.Fatal(err)
		}
		pq.NamedGraphs = named
		res, err := EvalQuery(graph.NewGraph(), pq, nil)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, b := range res.Bindings {
			got = append(got, b["g"].N3()+" "+b["s"].N3())
		}
		slices.Sort(got)
		want := []string{
			"<http://example.org/g0> <http://example.org/s0>",
			"<http://example.org/g1> <http://example.org/s1>",
			"<http://example.org/g2> <http://example.org/s2>",
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s\n got: %v\nwant: %v", q, got, want)
		}
	}
}
