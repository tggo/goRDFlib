package sparql

import (
	"context"
	"strings"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/graph"
)

func groupAliasGraph(t *testing.T) *graph.Graph {
	g := graph.NewGraph()
	for _, s := range []string{"a", "b"} {
		if err := g.Add(context.Background(), rdflibgo.NewURIRefUnsafe("http://example.org/"+s),
			rdflibgo.NewURIRefUnsafe("http://example.org/p"), rdflibgo.NewLiteral(10)); err != nil {
			t.Fatal(err)
		}
	}
	return g
}

// GROUP BY (expr AS ?v): ?v is visible to HAVING and to projection
// expressions, and is listed once in the result variables.
func TestGroupByAliasScope(t *testing.T) {
	g := groupAliasGraph(t)
	const pre = `PREFIX e: <http://example.org/> `
	r, err := Query(g, pre+`SELECT ?a (COUNT(*) AS ?c) { ?s e:p ?x } GROUP BY (?x+1 AS ?a) HAVING (?a > 5)`)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Bindings) != 1 || r.Bindings[0]["c"].String() != "2" {
		t.Fatalf("HAVING on alias: %v", r.Bindings)
	}
	if strings.Join(r.Vars, ",") != "a,c" {
		t.Errorf("vars %v, want [a c]", r.Vars)
	}

	r, err = Query(g, pre+`SELECT (?a+COUNT(*) AS ?sum) { ?s e:p ?x } GROUP BY (?x+1 AS ?a)`)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Bindings) != 1 || r.Bindings[0]["sum"] == nil || r.Bindings[0]["sum"].String() != "13" {
		t.Fatalf("projection over alias: %v", r.Bindings)
	}

	r, err = Query(g, pre+`SELECT ?g (COUNT(*) AS ?c) { ?s e:p ?x } GROUP BY (?x AS ?g)`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(r.Vars, ",") != "g,c" {
		t.Errorf("vars %v, want [g c]", r.Vars)
	}
}

func TestSelectStarWithGroupByAliasIsRejected(t *testing.T) {
	_, err := Parse(`PREFIX e: <http://example.org/> SELECT * { ?s e:p ?x } GROUP BY (?x AS ?g)`)
	if err == nil {
		t.Fatal("SELECT * with GROUP BY must be an error")
	}
}
