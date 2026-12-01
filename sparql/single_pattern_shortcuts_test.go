package sparql

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/term"
	"github.com/tggo/goRDFlib/turtle"
)

// noShortcutStore hides the optional interfaces of the store it embeds, so no
// query is answered by the store alone.
type noShortcutStore struct{ store.Store }

// shortcutSpy counts the calls each shortcut makes to a MemoryStore.
type shortcutSpy struct {
	*store.MemoryStore
	count, exists, limited int
}

func (s *shortcutSpy) Count(ctx context.Context, p term.TriplePattern, g term.Term) (int, error) {
	s.count++
	return s.MemoryStore.Count(ctx, p, g)
}

func (s *shortcutSpy) Exists(ctx context.Context, p term.TriplePattern, g term.Term) (bool, error) {
	s.exists++
	return s.MemoryStore.Exists(ctx, p, g)
}

func (s *shortcutSpy) TriplesWithLimit(ctx context.Context, p term.TriplePattern, g term.Term, limit, offset int) store.TripleIterator {
	s.limited++
	return s.MemoryStore.TriplesWithLimit(ctx, p, g, limit, offset)
}

var _ store.QueryableStore = (*shortcutSpy)(nil)

func shortcutQuery(t *testing.T, g *graph.Graph, q string) *Result {
	t.Helper()
	res, err := Query(g, "PREFIX ex: <http://example.org/>\nPREFIX xsd: <http://www.w3.org/2001/XMLSchema#>\n"+q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return res
}

// shortcutRows returns the rows of a result as sorted strings.
func shortcutRows(res *Result) []string {
	rows := make([]string, 0, len(res.Bindings))
	for _, b := range res.Bindings {
		row := make([]string, 0, len(b))
		for v, val := range b {
			row = append(row, v+"="+val.N3())
		}
		slices.Sort(row)
		rows = append(rows, strings.Join(row, " "))
	}
	slices.Sort(rows)
	return rows
}

func shortcutData(t *testing.T, s store.Store) *graph.Graph {
	t.Helper()
	g := graph.NewGraph(graph.WithStore(s))
	err := turtle.Parse(t.Context(), g, strings.NewReader(`@prefix ex: <http://example.org/> .
ex:a ex:size 1 . ex:b ex:size 2 . ex:c ex:size 3 . ex:d ex:size 4 .`))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// A query whose pattern is a single triple can be answered by the store:
// SELECT with LIMIT or OFFSET, COUNT and ASK. LIMIT 0 then returned every row,
// HAVING was ignored, and a literal subject matched any subject.
func TestSinglePatternShortcutAnswers(t *testing.T) {
	base := shortcutData(t, store.NewMemoryStore())
	graphs := map[string]*graph.Graph{
		"memory": base,
		"union":  graph.NewGraph(graph.WithStore(store.NewUnion(base.Store(), store.NewMemoryStore()))),
		"plain":  graph.NewGraph(graph.WithStore(noShortcutStore{base.Store()})),
	}
	for _, tc := range []struct {
		q    string
		rows int
	}{
		// LIMIT 0 (§15.5)
		{`SELECT ?s { ?s ex:size ?o } LIMIT 0`, 0},
		{`SELECT * { ?s ?p ?o } LIMIT 0`, 0},
		{`SELECT ?s { ?s ex:size ?o } LIMIT 0 OFFSET 2`, 0},
		{`SELECT ?s { ?s ex:size ?o } OFFSET 2 LIMIT 0`, 0},
		{`SELECT ?s { ?s ex:size ?o { SELECT ?s { ?s ex:size ?x } LIMIT 0 } }`, 0},
		{`SELECT ?s { ?s ex:size ?o MINUS { SELECT ?s { ?s ex:size ?x } LIMIT 0 } }`, 4},
		{`SELECT ?s { ?s ex:size ?o FILTER EXISTS { SELECT ?x { ?x ex:size ?y } LIMIT 0 } }`, 0},
		{`SELECT ?s { ?s ex:size ?o } LIMIT 1`, 1},
		{`SELECT ?s { ?s ex:size ?o } LIMIT 10`, 4},
		{`SELECT ?s { ?s ex:size ?o } OFFSET 0`, 4},
		{`SELECT ?s { ?s ex:size ?o } OFFSET 3`, 1},
		{`SELECT ?s { ?s ex:size ?o } LIMIT 2 OFFSET 3`, 1},
		// HAVING (§11.3)
		{`SELECT (COUNT(*) AS ?n) { ?s ex:size ?o } HAVING (COUNT(*) > 100)`, 0},
		{`SELECT (COUNT(*) AS ?n) { ?s ex:size ?o } HAVING (COUNT(*) = 4)`, 1},
		// An alias is not visible in HAVING (§18.2.4.2).
		{`SELECT (COUNT(*) AS ?n) { ?s ex:size ?o } HAVING (?n > 1)`, 0},
		{`SELECT (COUNT(?s) AS ?n) { ?s ex:size ?o } HAVING (false)`, 0},
		{`SELECT (COUNT(*) AS ?n) { ?s ex:size ?o } HAVING (COUNT(*) > 1) (COUNT(*) < 3)`, 0},
		{`SELECT (COUNT(*) AS ?n) { ?s ex:none ?o } HAVING (COUNT(*) > 0)`, 0},
		{`SELECT (COUNT(*) AS ?n) { ?s ex:none ?o } HAVING (COUNT(*) = 0)`, 1},
		{`SELECT ?n { { SELECT (COUNT(*) AS ?n) { ?s ex:size ?o } HAVING (COUNT(*) > 100) } }`, 0},
		{`SELECT (COUNT(*) AS ?n) { ?s ex:size ?o }`, 1},
		// Literal subject (§18.1.5)
		{`SELECT ?o { "x" ex:size ?o } LIMIT 10`, 0},
		{`SELECT ?o { "x" ex:size ?o } OFFSET 1`, 0},
		{`SELECT ?o { 'x'@en ex:size ?o } LIMIT 10`, 0},
		{`SELECT ?o { "1"^^xsd:integer ex:size ?o } LIMIT 10`, 0},
		{`SELECT ?o { "1"^^<http://example.org/type> ex:size ?o } LIMIT 10`, 0},
		{`SELECT ?o { 1 ex:size ?o } LIMIT 10`, 0},
		{`SELECT ?o { -1.5 ex:size ?o } LIMIT 10`, 0},
		{`SELECT ?o { 1e3 ex:size ?o } LIMIT 10`, 0},
		{`SELECT ?o { true ex:size ?o } LIMIT 10`, 0},
		{`SELECT ?o { false ex:size ?o } LIMIT 10`, 0},
		{`SELECT ?o { +1 ex:size ?o } LIMIT 10`, 0},
		{`SELECT ?o { "x"@en--ltr ex:size ?o } LIMIT 10`, 0},
		{`SELECT * { """x""" ?p ?o } LIMIT 10`, 0},
		{`SELECT * { '''x''' ?p ?o } LIMIT 10`, 0},
		{`SELECT ?o { ex:a ex:size ?o } LIMIT 10`, 1},
		{`SELECT ?o { <http://example.org/a> ex:size ?o } LIMIT 10`, 1},
		{`SELECT ?o { _:b ex:size ?o } LIMIT 10`, 4},
	} {
		for name, g := range graphs {
			t.Run(tc.q+"/"+name, func(t *testing.T) {
				if got := shortcutQuery(t, g, tc.q).Bindings; len(got) != tc.rows {
					t.Errorf("%d rows, want %d: %v", len(got), tc.rows, got)
				}
			})
		}
	}
	for name, g := range graphs {
		t.Run("literal subject, ASK and COUNT/"+name, func(t *testing.T) {
			if shortcutQuery(t, g, `ASK { "x" ex:size ?o }`).AskResult {
				t.Error(`ASK { "x" ex:size ?o } = true`)
			}
			if !shortcutQuery(t, g, `ASK { ex:a ex:size ?o }`).AskResult {
				t.Error(`ASK { ex:a ex:size ?o } = false`)
			}
			for _, count := range []string{"COUNT(*)", "COUNT(?o)"} {
				rows := shortcutRows(shortcutQuery(t, g, `SELECT (`+count+` AS ?n) { "x" ex:size ?o }`))
				if want := []string{"n=" + term.NewLiteral(0).N3()}; !slices.Equal(rows, want) {
					t.Errorf("%s = %v, want %v", count, rows, want)
				}
			}
		})
	}
}

// A subquery in an update is evaluated the same way, so a LIMIT 0 one deleted
// what it should have left.
func TestLimitZeroInUpdateDeletesNothing(t *testing.T) {
	g := shortcutData(t, store.NewMemoryStore())
	err := Update(&Dataset{Default: g}, `PREFIX ex: <http://example.org/>
DELETE { ?s ex:size ?o } WHERE { ?s ex:size ?o { SELECT ?s { ?s ex:size ?x } LIMIT 0 } }`)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(shortcutQuery(t, g, `SELECT * { ?s ex:size ?o }`).Bindings); n != 4 {
		t.Errorf("%d triples left, want 4", n)
	}
}

// The store still answers the queries it can answer, and only those.
func TestSinglePatternShortcutsAreStillTaken(t *testing.T) {
	for _, tc := range []struct {
		q                      string
		count, exists, limited int
	}{
		{`SELECT (COUNT(*) AS ?n) { ?s ex:size ?o }`, 1, 0, 0},
		{`SELECT (COUNT(*) AS ?n) { ?s ex:size ?o } HAVING (COUNT(*) > 1)`, 0, 0, 0},
		{`SELECT (COUNT(*) AS ?n) { "x" ex:size ?o }`, 0, 0, 0},
		{`SELECT (COUNT(*) AS ?n) { <http://example.org/a> ex:size ?o }`, 1, 0, 0},
		{`ASK { ?s ex:size 1 }`, 0, 1, 0},
		{`ASK { ex:a ex:size ?o }`, 0, 1, 0},
		{`ASK { "x" ex:size ?o }`, 0, 0, 0},
		{`SELECT ?s { ?s ex:size ?o } LIMIT 2`, 0, 0, 1},
		{`SELECT ?s { ?s ex:size ?o } OFFSET 2`, 0, 0, 1},
		{`SELECT ?s { ?s ex:size ?o } LIMIT 2 OFFSET 1`, 0, 0, 1},
		{`SELECT ?s { ?s ex:size ?o } LIMIT 0`, 0, 0, 0},
		{`SELECT ?s { ?s ex:size ?o } LIMIT 0 OFFSET 2`, 0, 0, 0},
		{`SELECT ?o { "x" ex:size ?o } LIMIT 2`, 0, 0, 0},
	} {
		t.Run(tc.q, func(t *testing.T) {
			spy := &shortcutSpy{MemoryStore: store.NewMemoryStore()}
			g := shortcutData(t, spy)
			spy.count, spy.exists, spy.limited = 0, 0, 0
			shortcutQuery(t, g, tc.q)
			if spy.count != tc.count || spy.exists != tc.exists || spy.limited != tc.limited {
				t.Errorf("Count, Exists, TriplesWithLimit called %d, %d, %d times, want %d, %d, %d",
					spy.count, spy.exists, spy.limited, tc.count, tc.exists, tc.limited)
			}
		})
	}
}

// Random queries, from fixed seeds, over a store that can answer them alone
// and over the same data in one that cannot (the shortcuts off). Rows cut by
// LIMIT or OFFSET may be any of the pattern's, so those are compared by number
// and must all be rows of the query without LIMIT and OFFSET.
func TestSinglePatternShortcutsDoNotChangeAnswers(t *testing.T) {
	n := uint64(3000)
	if testing.Short() {
		n = 500
	}
	limitZero, having, literal := 0, 0, 0
	for seed := range n {
		r := rand.New(rand.NewPCG(20261204, seed))
		pick := func(xs ...string) string { return xs[r.IntN(len(xs))] }
		iri := func() string { return pick("ex:n0", "ex:n1", "ex:n2") }

		var sb strings.Builder
		sb.WriteString("@prefix ex: <http://example.org/> .\n")
		for range r.IntN(12) {
			fmt.Fprintf(&sb, "%s %s %s .\n", pick(iri(), iri(), "_:b"), iri(), pick(iri(), iri(), "0", `"x"`))
		}
		memory := graph.NewGraph()
		if err := turtle.Parse(t.Context(), memory, strings.NewReader(sb.String())); err != nil {
			t.Fatal(err)
		}
		graphs := map[string]*graph.Graph{
			"memory": memory,
			"union":  graph.NewGraph(graph.WithStore(store.NewUnion(memory.Store(), store.NewMemoryStore()))),
		}
		plain := graph.NewGraph(graph.WithStore(noShortcutStore{memory.Store()}))

		node := func() string { return pick("?x", "?y", "?z", "_:l", iri()) }
		subject := node()
		isLiteral := r.IntN(4) == 0
		if isLiteral {
			subject = pick(`"x"`, `"x"@en`, "0", "1.5", "true", `"0"^^xsd:integer`)
			literal++
		}
		where := "{ " + subject + " " + pick("?x", "?y", "?z", iri()) + " " + pick(node(), node(), "0", `"x"`) + " }"

		compare := func(q string) {
			t.Helper()
			want := shortcutQuery(t, plain, q)
			for name, g := range graphs {
				got := shortcutQuery(t, g, q)
				if got.AskResult != want.AskResult || !slices.Equal(shortcutRows(got), shortcutRows(want)) {
					t.Errorf("seed %d, %s: %s\ngot  %v %v\nwant %v %v", seed, name, q,
						got.AskResult, shortcutRows(got), want.AskResult, shortcutRows(want))
				}
			}
		}

		compare("ASK " + where)

		count := "SELECT (" + pick("COUNT(*)", "COUNT(?x)", "COUNT(DISTINCT ?x)") + " AS ?n) " + where
		if r.IntN(2) == 0 {
			count += fmt.Sprintf(" HAVING (COUNT(*) %s %d)", pick("<", "=", ">"), r.IntN(4))
			having++
		}
		compare(count)
		compare("SELECT * { { " + count + " } }")

		window := ""
		if r.IntN(4) > 0 {
			limit := r.IntN(4)
			window += fmt.Sprintf(" LIMIT %d", limit)
			if limit == 0 {
				limitZero++
			}
		}
		if r.IntN(2) == 0 {
			window += fmt.Sprintf(" OFFSET %d", r.IntN(4))
		}
		all := shortcutRows(shortcutQuery(t, plain, "SELECT * "+where))
		q := "SELECT * " + where + window
		want := shortcutQuery(t, plain, q)
		for name, g := range graphs {
			got := shortcutRows(shortcutQuery(t, g, q))
			if len(got) != len(want.Bindings) {
				t.Errorf("seed %d, %s: %s\n%d rows, want %d", seed, name, q, len(got), len(want.Bindings))
			}
			left := slices.Clone(all)
			for _, row := range got {
				i := slices.Index(left, row)
				if i < 0 {
					t.Errorf("seed %d, %s: %s\n%s is not one of the rows left of %v", seed, name, q, row, all)
					break
				}
				left = slices.Delete(left, i, i+1)
			}
		}
		compare("SELECT (COUNT(*) AS ?n) { { " + q + " } }")
	}
	t.Logf("%d queries with LIMIT 0, %d with HAVING, %d patterns with a literal subject", limitZero, having, literal)
	if least := int(n / 10); limitZero < least || having < least || literal < least {
		t.Error("the generator no longer writes the queries this is about")
	}
}
