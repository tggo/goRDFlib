package sparql_test

import (
	"fmt"
	"math/rand/v2"
	"sort"
	"strings"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/sparql"
	"github.com/tggo/goRDFlib/term"
)

// RDFLIB-21. A sub-SELECT that projects (expr AS ?c) while the caller pre-binds
// ?c. SPARQL 1.1 §18.2.4.1 (Extend): if the expression is an error, ?c stays
// unbound in that solution. §18.2.1: the sub-SELECT is evaluated on its own and
// only its projection is visible outside, where it meets the initial binding
// as a Join (§18.5: solutions are compatible when every shared variable agrees,
// an unbound one agrees with anything). So with c=99, the row whose ?o+1 is an
// error survives and carries c=99; the row with ?o+1 = 6 is dropped.
// The answer is the one of `VALUES ?c { 99 }` written in front of the sub-SELECT.
func TestSubqueryProjectExprWithPreBoundVariable(t *testing.T) {
	g := rdflibgo.NewGraph()
	s, p := term.NewURIRefUnsafe("http://e/s"), term.NewURIRefUnsafe("http://e/p")
	g.Add(t.Context(), s, p, term.NewLiteral("notnum"))
	g.Add(t.Context(), s, p, term.NewLiteral(5))

	const sub = `{ SELECT (?o+1 AS ?c) WHERE { <http://e/s> <http://e/p> ?o } }`
	run := func(q string, subst bool, pre map[string]term.Term) []string {
		t.Helper()
		pq, err := sparql.Parse(q)
		if err != nil {
			t.Fatal(err)
		}
		pq.PreBindSubqueries = subst
		r, err := sparql.EvalQuery(g, pq, pre)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, b := range r.Bindings {
			var kv []string
			for k, v := range b {
				kv = append(kv, k+"="+v.N3())
			}
			sort.Strings(kv)
			out = append(out, strings.Join(kv, ","))
		}
		sort.Strings(out)
		return out
	}

	t.Run("error row keeps the pre-bound value", func(t *testing.T) {
		got := run(`SELECT * WHERE { `+sub+` }`, false, map[string]term.Term{"c": term.NewLiteral(99)})
		if len(got) != 1 || got[0] != "c="+term.NewLiteral(99).N3() {
			t.Fatalf("got %v, want only the error row with c=99", got)
		}
	})
	t.Run("computed value equal to the pre-bound one", func(t *testing.T) {
		got := run(`SELECT * WHERE { `+sub+` }`, false, map[string]term.Term{"c": term.NewLiteral(6)})
		if len(got) != 2 {
			t.Fatalf("got %v, want the computed row (c=6) and the error row (c=6 from the binding)", got)
		}
	})

	// Seeded differential: initial binding == VALUES in the text, in both
	// scoping modes, over shapes with and without a second projected variable.
	rng := rand.New(rand.NewPCG(21, 21))
	shapes := []string{
		`SELECT (?o+1 AS ?c)`, `SELECT ?o (?o+1 AS ?c)`, `SELECT ?o (?o+1 AS ?c) ?x`,
		`SELECT DISTINCT (?o+1 AS ?c)`, `SELECT (STR(?o) AS ?c)`,
	}
	values := []term.Term{term.NewLiteral(99), term.NewLiteral(6), term.NewLiteral("5"), term.NewLiteral("notnum")}
	outers := []string{"", "?x ?y ?z . ", "OPTIONAL { ?x ?y ?z } ", "FILTER(true) "}
	for i := 0; i < 60; i++ {
		shape, v, outer := shapes[rng.IntN(len(shapes))], values[rng.IntN(len(values))], outers[rng.IntN(len(outers))]
		subq := fmt.Sprintf(`{ %s WHERE { <http://e/s> <http://e/p> ?o } }`, shape)
		pre := fmt.Sprintf(`SELECT * WHERE { %s%s }`, outer, subq)
		txt := fmt.Sprintf(`SELECT * WHERE { VALUES ?c { %s } %s%s }`, v.N3(), outer, subq)
		for _, subst := range []bool{false, true} {
			if subst && strings.Contains(shape, "DISTINCT") {
				continue // substitution mode writes ?c into the sub-SELECT (SHACL §5.3.1): a separate definition
			}
			a := run(pre, subst, map[string]term.Term{"c": v})
			b := run(txt, subst, nil)
			if strings.Join(a, "|") != strings.Join(b, "|") {
				t.Errorf("subst=%v %s with c=%s:\n pre-bound %v\n VALUES    %v", subst, pre, v.N3(), a, b)
			}
		}
	}
}
