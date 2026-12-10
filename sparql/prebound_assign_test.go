package sparql

import (
	"fmt"
	"math/rand/v2"
	"sort"
	"strings"
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/term"
)

// A variable assigned by BIND, a SELECT expression or GROUP BY (expr AS ?v)
// while the caller pre-binds it. See fitsInitialBinding for the reasoning:
// the assignment is evaluated as written and the initial binding joins the
// result (§18.5). Error: the binding stays. Equal value: the row stays.
// Different value: the row is dropped. The reference is the same query written
// as `{ <query> } VALUES ?c { v }`.

func preAssignGraph(t testing.TB) *graph.Graph {
	g := graph.NewGraph()
	s, p := term.NewURIRefUnsafe("http://e/s"), term.NewURIRefUnsafe("http://e/p")
	g.Add(t.Context(), s, p, term.NewLiteral("notnum"))
	g.Add(t.Context(), s, p, term.NewLiteral(5))
	return g
}

// runRows evaluates q with initial bindings pre and returns the rows, sorted.
func runRows(t testing.TB, g *graph.Graph, q string, pre map[string]term.Term) []string {
	t.Helper()
	pq, err := Parse(q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	r, err := EvalQuery(g, pq, pre)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	out := make([]string, 0, len(r.Bindings))
	for _, b := range r.Bindings {
		kv := make([]string, 0, len(b))
		for k, v := range b {
			kv = append(kv, k+"="+v.N3())
		}
		sort.Strings(kv)
		out = append(out, strings.Join(kv, ","))
	}
	sort.Strings(out)
	return out
}

const preAssignWhere = `WHERE { <http://e/s> <http://e/p> ?o }`

func TestPreBoundProjectionBindGroupByJoin(t *testing.T) {
	g := preAssignGraph(t)
	c99, c6 := term.NewLiteral(99), term.NewLiteral(6)
	n3 := func(v term.Term) string { return v.N3() }
	cases := []struct {
		name  string
		query string
		pre   term.Term
		want  []string
	}{
		{"projection: error row keeps 99, 6 dropped", `SELECT ?o (?o+1 AS ?c) ` + preAssignWhere, c99,
			[]string{`c=` + n3(c99) + `,o="notnum"`}},
		{"projection: equal value keeps the row, error row gets the binding", `SELECT ?o (?o+1 AS ?c) ` + preAssignWhere, c6,
			[]string{`c=` + n3(c6) + `,o="notnum"`, `c=` + n3(c6) + `,o=` + n3(term.NewLiteral(5))}},
		{"bind: error row keeps 99, 6 dropped", `SELECT * { { <http://e/s> <http://e/p> ?o BIND(?o+1 AS ?c) } }`, c99,
			[]string{`c=` + n3(c99) + `,o="notnum"`}},
		{"bind: equal value", `SELECT * { { <http://e/s> <http://e/p> ?o BIND(?o+1 AS ?c) } }`, c6,
			[]string{`c=` + n3(c6) + `,o="notnum"`, `c=` + n3(c6) + `,o=` + n3(term.NewLiteral(5))}},
		{"group by alias: group 6 dropped, error group keeps 99", `SELECT ?c (COUNT(*) AS ?n) ` + preAssignWhere + ` GROUP BY (?o+1 AS ?c)`, c99,
			[]string{`c=` + n3(c99) + `,n=1`}},
		{"aggregate error keeps the binding", `SELECT (SUM(?o) AS ?c) ` + preAssignWhere, c99,
			[]string{`c=` + n3(c99)}},
		{"aggregate value differs: the only row is dropped", `SELECT (COUNT(*) AS ?c) ` + preAssignWhere, c99, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := runRows(t, g, tc.query, map[string]term.Term{"c": tc.pre})
			if strings.Join(got, "|") != strings.Join(tc.want, "|") {
				t.Fatalf("got\n %v\nwant\n %v", got, tc.want)
			}
		})
	}
}

// The switch restores the overwrite, which proves the cases above bite.
func TestPreBoundAssignSwitchChangesAnswers(t *testing.T) {
	g := preAssignGraph(t)
	pre := map[string]term.Term{"c": term.NewLiteral(99)}
	q := `SELECT ?o (?o+1 AS ?c) ` + preAssignWhere
	on := runRows(t, g, q, pre)
	offPreBoundAssignJoin = true
	defer func() { offPreBoundAssignJoin = false }()
	off := runRows(t, g, q, pre)
	if strings.Join(on, "|") == strings.Join(off, "|") {
		t.Fatalf("switch changed nothing: %v", on)
	}
}

// Seeded differential: initial binding == VALUES written around the query.
func TestPreBoundAssignmentAgreesWithValues(t *testing.T) {
	g := preAssignGraph(t)
	rng := rand.New(rand.NewPCG(18, 5))
	values := []term.Term{term.NewLiteral(99), term.NewLiteral(6), term.NewLiteral(5), term.NewLiteral("5"), term.NewLiteral("notnum")}
	exprs := []string{`?o+1`, `STR(?o)`, `?o`, `IF(ISNUMERIC(?o), ?o+1, "notnum")`, `1/0`, `5`, `?unbound`}
	outers := []string{"", "?x ?y ?z . ", "OPTIONAL { ?x ?y ?z } ", "FILTER(true) ", "{ ?x ?y ?c } ", "{ ?x ?y ?c } UNION { ?x ?y ?z } "}
	aggs := []string{`COUNT(*)`, `SUM(?o)`, `MAX(?o)`, `SAMPLE(?o)`, `GROUP_CONCAT(STR(?o))`}

	type query struct{ pre, text string }
	gen := func(v term.Term) query {
		e := exprs[rng.IntN(len(exprs))]
		outer := outers[rng.IntN(len(outers))]
		vals := fmt.Sprintf("VALUES ?c { %s }", v.N3())
		switch rng.IntN(5) {
		case 0: // projection expression
			sel := []string{`?o (` + e + ` AS ?c)`, `(` + e + ` AS ?c)`, `?o (` + e + ` AS ?c) ?x`}[rng.IntN(3)]
			if strings.Contains(sel, "?x") {
				outer = "OPTIONAL { ?x ?y ?z } "
			} else if strings.Contains(outer, "?c") {
				outer = ""
			}
			inner := fmt.Sprintf(`SELECT %s WHERE { %s<http://e/s> <http://e/p> ?o }`, sel, outer)
			return query{inner, fmt.Sprintf(`SELECT * { { %s } %s }`, inner, vals)}
		case 1: // BIND, in a group of its own
			grp := fmt.Sprintf(`{ %s<http://e/s> <http://e/p> ?o BIND(%s AS ?c) }`, strings.ReplaceAll(strings.ReplaceAll(outer, "{ ?x ?y ?c } ", ""), "UNION { ?x ?y ?z } ", ""), e)
			sib := ""
			if rng.IntN(2) == 0 {
				sib = "{ ?x ?y ?c } " // a sibling group binding ?c: the join sees both
			}
			return query{`SELECT * { ` + sib + grp + ` }`, `SELECT * { ` + sib + grp + ` ` + vals + ` }`}
		case 2: // GROUP BY alias
			agg := aggs[rng.IntN(len(aggs))]
			inner := fmt.Sprintf(`SELECT ?c (%s AS ?n) WHERE { <http://e/s> <http://e/p> ?o } GROUP BY (%s AS ?c)`, agg, e)
			return query{inner, fmt.Sprintf(`SELECT * { { %s } %s }`, inner, vals)}
		case 3: // aggregate assigned to ?c
			agg := aggs[rng.IntN(len(aggs))]
			grp, sel := "", `(`+agg+` AS ?c)`
			switch rng.IntN(3) {
			case 1:
				grp, sel = ` GROUP BY ?o`, `?o `+sel
			case 2:
				grp = ` GROUP BY (?o AS ?k)`
			}
			inner := fmt.Sprintf(`SELECT %s WHERE { <http://e/s> <http://e/p> ?o }%s`, sel, grp)
			return query{inner, fmt.Sprintf(`SELECT * { { %s } %s }`, inner, vals)}
		default: // HAVING on a computed group key
			inner := fmt.Sprintf(`SELECT ?c (COUNT(*) AS ?n) WHERE { <http://e/s> <http://e/p> ?o } GROUP BY (%s AS ?c) HAVING (COUNT(*) > 0)`, e)
			return query{inner, fmt.Sprintf(`SELECT * { { %s } %s }`, inner, vals)}
		}
	}

	checked := 0
	for i := 0; i < 400; i++ {
		v := values[rng.IntN(len(values))]
		q := gen(v)
		a := runRows(t, g, q.pre, map[string]term.Term{"c": v})
		b := runRows(t, g, q.text, nil)
		if strings.Join(a, "|") != strings.Join(b, "|") {
			t.Errorf("c=%s\n pre-bound: %s\n  -> %v\n VALUES:    %s\n  -> %v", v.N3(), q.pre, a, q.text, b)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("no queries ran")
	}
}
