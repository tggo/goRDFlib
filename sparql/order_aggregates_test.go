package sparql

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/turtle"
)

func aggregateGraph(t *testing.T, data string) *graph.Graph {
	t.Helper()
	g := graph.NewGraph()
	if err := turtle.Parse(t.Context(), g, strings.NewReader("@prefix ex: <http://example.org/> .\n"+data)); err != nil {
		t.Fatal(err)
	}
	return g
}

// aggregateRows returns the rows of a SELECT in order, each with the values of
// its variables in order.
func aggregateRows(t *testing.T, g *graph.Graph, q string) []string {
	t.Helper()
	res, err := Query(g, "PREFIX ex: <http://example.org/>\n"+q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	rows := []string{}
	for _, b := range res.Bindings {
		var row []string
		for _, v := range res.Vars {
			if b[v] != nil {
				row = append(row, strings.TrimPrefix(b[v].String(), "http://example.org/"))
			}
		}
		for v := range b {
			if isInternalVar(v) {
				t.Errorf("%s: the row has the internal variable %q", q, v)
			}
		}
		rows = append(rows, strings.Join(row, " "))
	}
	return rows
}

const aggregateData = `
ex:a ex:p 1 ; ex:q 10 ; ex:r 5 . ex:b ex:p 2 ; ex:q 20 ; ex:r 6 .
ex:c ex:p 3 ; ex:r 7 . ex:d ex:p 4 .`

// An aggregate in ORDER BY was not computed, so it did not sort, and one in
// HAVING or ORDER BY did not group the solutions. Oxigraph and rdflib both
// return the rows below, except for the aggregate with a trailing VALUES, where
// rdflib returns none.
func TestAggregatesInHavingAndOrderBy(t *testing.T) {
	g := aggregateGraph(t, aggregateData)
	for _, tc := range []struct {
		q    string
		want []string
	}{
		{`SELECT ?p (COUNT(?s) AS ?n) { ?s ?p ?o } GROUP BY ?p ORDER BY COUNT(?s)`, []string{"q 2", "r 3", "p 4"}},
		{`SELECT ?p (COUNT(?s) AS ?n) { ?s ?p ?o } GROUP BY ?p ORDER BY DESC(COUNT(?s))`, []string{"p 4", "r 3", "q 2"}},
		{`SELECT ?p { ?s ?p ?o } GROUP BY ?p ORDER BY DESC(SUM(?o)) LIMIT 1`, []string{"q"}},
		{`SELECT ?p { ?s ?p ?o } GROUP BY ?p ORDER BY (0 - SUM(?o))`, []string{"q", "r", "p"}},
		{`SELECT ?p { ?s ?p ?o } GROUP BY ?p ORDER BY ABS(0 - COUNT(?s))`, []string{"q", "r", "p"}},
		{`SELECT ?p { ?s ?p ?o } GROUP BY ?p ORDER BY (!(COUNT(?s) = 3)) ?p`, []string{"r", "p", "q"}},
		{`SELECT * { { SELECT ?p { ?s ?p ?o } GROUP BY ?p ORDER BY COUNT(?s) LIMIT 1 } }`, []string{"q"}},
		{`SELECT ?p { ?s ?p ?o } GROUP BY ?p HAVING (COUNT(?s) > 2) ORDER BY DESC(COUNT(?s))`, []string{"p", "r"}},
		{`SELECT DISTINCT ?p { ?s ?p ?o } GROUP BY ?p ORDER BY COUNT(?s)`, []string{"q", "r", "p"}},
		{`SELECT (MAX(?n) AS ?m) { { SELECT ?p (COUNT(?s) AS ?n) { ?s ?p ?o } GROUP BY ?p ORDER BY COUNT(?s) LIMIT 2 } }`, []string{"3"}},
		{`SELECT (1 AS ?one) { ?s ex:p ?o } HAVING (COUNT(*) > 100)`, []string{}},
		{`SELECT (1 AS ?one) { ?s ex:p ?o } HAVING (COUNT(*) > 1)`, []string{"1"}},
		{`SELECT (1 AS ?one) { ?s ex:none ?o } HAVING (COUNT(*) = 0)`, []string{"1"}},
		{`SELECT (1 AS ?one) { ?s ex:p ?o } ORDER BY COUNT(*)`, []string{"1"}},
		{`SELECT (1 AS ?one) { ?s ex:p ?o } HAVING (COUNT(*) > 1) LIMIT 3`, []string{"1"}},
		{`SELECT (1 AS ?one) ?v { ?s ex:p ?o } HAVING (COUNT(*) > 1) VALUES ?v { 7 }`, []string{"1 7"}},
		// Without an aggregate nothing is grouped, and HAVING filters.
		{`SELECT ?s { ?s ex:p ?o } HAVING (?o > 2) ORDER BY ?s`, []string{"c", "d"}},
		{`SELECT ?s { ?s ex:p ?o } HAVING (?o > 3) LIMIT 1`, []string{"d"}},
		{`SELECT ?s { ?s ex:p ?o } HAVING (?none > 3)`, []string{}},
		{`SELECT ?s { { SELECT ?s { ?s ex:p ?o } HAVING (?o > 3) } }`, []string{"d"}},
		// VALUES is joined after HAVING, which does not see it.
		{`SELECT ?s ?v { ?s ex:p ?o } HAVING (!BOUND(?v) && ?o > 3) ORDER BY ?v VALUES ?v { 1 2 }`, []string{"d 1", "d 2"}},
		{`SELECT ?s ?v { ?s ex:p ?o } HAVING (?v > 1) VALUES ?v { 1 2 }`, []string{}},
		{`SELECT ?s ?v { { SELECT ?s ?v { ?s ex:p ?o } HAVING (!BOUND(?v) && ?o > 3) VALUES ?v { 1 } } }`, []string{"d 1"}},
	} {
		t.Run(tc.q, func(t *testing.T) {
			if got := aggregateRows(t, g, tc.q); !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// HAVING filters in the other query forms too.
func TestHavingWithoutGroupsInEveryQueryForm(t *testing.T) {
	g := aggregateGraph(t, aggregateData)
	for q, want := range map[string]int{
		`ASK { ?s ex:p ?o } HAVING (?o > 100)`:                                  0,
		`ASK { ?s ex:p ?o } HAVING (?o > 3)`:                                    1,
		`CONSTRUCT { ?s ex:z ?o } WHERE { ?s ex:p ?o } HAVING (?o > 3)`:         1,
		`CONSTRUCT { ?s ex:z ?o } WHERE { ?s ex:p ?o } HAVING (?o > 2) LIMIT 1`: 1,
		`CONSTRUCT WHERE { ?s ex:p ?o } HAVING (?o > 2)`:                        2,
		`DESCRIBE ?s WHERE { ?s ex:p ?o } HAVING (?o > 3)`:                      1,
	} {
		res, err := Query(g, "PREFIX ex: <http://example.org/>\n"+q)
		if err != nil {
			t.Errorf("%s: %v", q, err)
			continue
		}
		got := 0
		if res.Graph != nil {
			if got, err = res.Graph.Len(t.Context()); err != nil {
				t.Fatal(err)
			}
		} else if res.AskResult {
			got = 1
		}
		if got != want {
			t.Errorf("%s: %d, want %d", q, got, want)
		}
	}
}

// A HAVING that is always true must not change what CONSTRUCT WHERE builds: a
// blank-node label in it still stands for the node it matches.
func TestHavingKeepsTheConstructWhereTemplate(t *testing.T) {
	g := aggregateGraph(t, `ex:a ex:p ex:x . ex:x ex:q 1 . ex:t ex:says <<( ex:a ex:p ex:x )>> .`)
	for _, where := range []string{
		`{ ex:a ex:p _:b . _:b ex:q ?z }`,
		`{ ex:a ex:p [ ex:q ?z ] }`,
		`{ ?t ex:says <<( _:b ex:p ?z )>> }`,
		`{ ?s ex:q ?z }`,
	} {
		var built [2][]string
		for i, having := range []string{"", " HAVING (BOUND(?z))"} {
			res, err := Query(g, "PREFIX ex: <http://example.org/>\nCONSTRUCT WHERE "+where+having)
			if err != nil {
				t.Fatal(err)
			}
			for tr, err := range res.Graph.Triples(t.Context(), nil, nil, nil) {
				if err != nil {
					t.Fatal(err)
				}
				built[i] = append(built[i], tr.Subject.N3()+" "+tr.Predicate.N3()+" "+tr.Object.N3())
			}
			slices.Sort(built[i])
		}
		if len(built[0]) == 0 || !slices.Equal(built[0], built[1]) {
			t.Errorf("%s: %v without HAVING, %v with it", where, built[0], built[1])
		}
	}
}

// Only a HAVING that needs a group stays in ParsedQuery.Having.
func TestHavingAfterParsing(t *testing.T) {
	for q, kept := range map[string]bool{
		`SELECT ?s { ?s ?p ?o } HAVING (?o > 1)`:                false,
		`ASK { ?s ?p ?o } HAVING (?o > 1)`:                      false,
		`DESCRIBE <urn:x> HAVING (false)`:                       false,
		`SELECT ?s { ?s ?p ?o } GROUP BY ?s HAVING (BOUND(?s))`: true,
		`SELECT (COUNT(*) AS ?n) { ?s ?p ?o } HAVING (true)`:    true,
		`SELECT (1 AS ?one) { ?s ?p ?o } HAVING (COUNT(*) > 1)`: true,
	} {
		pq, err := Parse(q)
		if err != nil {
			t.Fatal(err)
		}
		_, filter := pq.Where.(*FilterPattern)
		if (pq.Having != nil) != kept || filter == kept {
			t.Errorf("%s: Having kept: %v, a filter: %v, want %v and %v", q, pq.Having != nil, filter, kept, !kept)
		}
	}
}

// Where an aggregate groups the solutions, a plain variable cannot be
// projected (§11.4), in HAVING and ORDER BY as in SELECT.
func TestAggregateProjectionRestrictions(t *testing.T) {
	for q, ok := range map[string]bool{
		`SELECT ?s { ?s ?p ?o } HAVING (COUNT(*) > 1)`:                                          false,
		`SELECT ?s { ?s ?p ?o } ORDER BY COUNT(*)`:                                              false,
		`SELECT * { ?s ?p ?o } HAVING (COUNT(*) > 1)`:                                           false,
		`SELECT * { ?s ?p ?o } ORDER BY COUNT(*)`:                                               false,
		`SELECT ?s { { SELECT ?s { ?s ?p ?o } ORDER BY COUNT(*) } }`:                            false,
		`SELECT ?s { { SELECT * { ?s ?p ?o } HAVING (COUNT(*) > 1) } }`:                         false,
		`SELECT ?s { ?s ?p ?o FILTER EXISTS { SELECT ?s { ?s ?p ?o } HAVING (COUNT(*) > 1) } }`: false,
		`SELECT ?s { { SELECT ?s { ?s ?p ?o } GROUP BY ?s HAVING (COUNT(*) > 1) } }`:            true,
		`SELECT ?n { { SELECT ?s (COUNT(*) AS ?n) { ?s ?p ?o } } }`:                             true, // not checked in a subquery
		`SELECT ?s (COUNT(*) AS ?n) { ?s ?p ?o }`:                                               false,
		`SELECT ?s { ?s ?p ?o } GROUP BY ?s HAVING (COUNT(*) > 1)`:                              true,
		`SELECT ?s { ?s ?p ?o } GROUP BY ?s ORDER BY COUNT(*)`:                                  true,
		`SELECT (SAMPLE(?s) AS ?x) { ?s ?p ?o } HAVING (COUNT(*) > 1)`:                          true,
		`SELECT ?v (COUNT(*) AS ?n) { ?s ?p ?o } VALUES ?v { 1 }`:                               true,
		`SELECT * { ?s ?p ?o } HAVING (?o > 1) ORDER BY ?o`:                                     true,
		`SELECT * { ?s ?p ?o FILTER EXISTS { SELECT (COUNT(*) AS ?n) { ?s ?p ?o } } }`:          true,
	} {
		if _, err := Parse(q); (err == nil) != ok {
			t.Errorf("%s: %v, want it accepted: %v", q, err, ok)
		}
	}
}

// A parsed query can be evaluated concurrently (run with -race).
func TestOrderByAggregateDoesNotChangeTheQuery(t *testing.T) {
	g := aggregateGraph(t, aggregateData)
	q, err := Parse(`SELECT ?p { ?s ?p ?o } GROUP BY ?p ORDER BY ABS(0 - COUNT(?s)) DESC(SUM(?o) + 1)`)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 20 {
				res, err := EvalQuery(g, q, nil)
				if err != nil || len(res.Bindings) != 3 || res.Bindings[0]["p"].String() != "http://example.org/q" {
					t.Errorf("%v, %v", res, err)
					return
				}
			}
		})
	}
	wg.Wait()
}

// Random queries, from fixed seeds. Sorting by an aggregate must give the
// order that sorting by its alias gives, and HAVING the rows that a FILTER
// around the grouped query gives. The group key breaks ties.
func TestAggregatesMatchTheirAliases(t *testing.T) {
	n := uint64(1500)
	if testing.Short() {
		n = 300
	}
	sorted, removed := 0, 0
	for seed := range n {
		r := rand.New(rand.NewPCG(20261207, seed))
		pick := func(xs ...string) string { return xs[r.IntN(len(xs))] }
		var data strings.Builder
		for i := range r.IntN(16) {
			fmt.Fprintf(&data, "ex:s%d ex:p%d %s .\n", i%6, r.IntN(4), pick("1", "2", "3", "2.5", `"x"`, "ex:o"))
		}
		g := aggregateGraph(t, data.String())
		agg := func() string {
			return pick("COUNT(*)", "COUNT(?s)", "COUNT(DISTINCT ?o)", "SUM(?o)", "MIN(?o)", "MAX(?o)", "AVG(?o)")
		}
		a, b, op, limit := agg(), agg(), pick("<", "=", ">="), r.IntN(4)
		wrap := func(x string) string { return x }
		switch r.IntN(4) {
		case 0:
			wrap = func(x string) string { return "ABS(0 - " + x + ")" }
		case 1:
			wrap = func(x string) string { return "(" + x + " * 2)" }
		case 2:
			wrap = func(x string) string { return "DESC(" + x + ")" }
		}
		where := "{ ?s ?p ?o }"

		byAggregate := aggregateRows(t, g, "SELECT ?p "+where+" GROUP BY ?p ORDER BY "+wrap(a)+" ("+b+") ?p")
		byAlias := aggregateRows(t, g, "SELECT ?p { { SELECT ?p ("+a+" AS ?a) ("+b+" AS ?b) "+where+" GROUP BY ?p } } ORDER BY "+wrap("(?a)")+" ?b ?p")
		if !slices.Equal(byAggregate, byAlias) {
			t.Errorf("seed %d: ORDER BY %s (%s)\nby aggregate %v\nby alias     %v\n%s", seed, wrap(a), b, byAggregate, byAlias, data.String())
		}
		if !slices.IsSorted(byAlias) {
			sorted++
		}

		for _, group := range []string{" GROUP BY ?p", ""} {
			key, order := "?p", " ORDER BY ?p"
			if group == "" {
				key, order = "(1 AS ?one)", ""
			}
			having := aggregateRows(t, g, fmt.Sprintf("SELECT %s %s%s HAVING (%s %s %d)%s", key, where, group, a, op, limit, order))
			out := strings.TrimSuffix(strings.TrimPrefix(key, "(1 AS "), ")")
			filter := aggregateRows(t, g, fmt.Sprintf("SELECT %s { { SELECT %s (%s AS ?a) %s%s } FILTER (?a %s %d) }%s", out, key, a, where, group, op, limit, order))
			if !slices.Equal(having, filter) {
				t.Errorf("seed %d:%s HAVING (%s %s %d)\nhaving %v\nfilter %v\n%s", seed, group, a, op, limit, having, filter, data.String())
			}
			if group == "" && len(having) == 0 {
				removed++
			}
		}
	}
	t.Logf("%d orders that differ from the group key's, %d single groups removed by HAVING", sorted, removed)
	if sorted < int(n)/10 || removed < int(n)/10 {
		t.Error("the generator no longer exercises ORDER BY and HAVING")
	}
}
