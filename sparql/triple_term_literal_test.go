package sparql

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/turtle"
)

// bareStore hides the optional interfaces of the store it embeds, so no query
// is answered by the store alone.
type bareStore struct{ store.Store }

// tripleTermGraphs returns the data in a store that can answer a query alone
// and in one that cannot.
func tripleTermGraphs(t *testing.T, data string) map[string]*graph.Graph {
	t.Helper()
	g := graph.NewGraph()
	if err := turtle.Parse(t.Context(), g, strings.NewReader("@prefix ex: <http://example.org/> .\n"+data)); err != nil {
		t.Fatal(err)
	}
	return map[string]*graph.Graph{"memory": g, "bare": graph.NewGraph(graph.WithStore(bareStore{g.Store()}))}
}

func tripleTermQuery(t *testing.T, g *graph.Graph, q string) *Result {
	t.Helper()
	res, err := Query(g, "PREFIX ex: <http://example.org/>\n"+q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return res
}

// A triple term with a literal as its subject is no RDF term, so a pattern
// with one matches nothing. It matched every triple.
func TestTripleTermWithLiteralSubjectMatchesNothing(t *testing.T) {
	graphs := tripleTermGraphs(t, `
ex:t1 ex:says <<( ex:a ex:b ex:c )>> .
ex:t2 ex:says <<( ex:a ex:b <<( ex:a ex:b 1 )>> )>> .
ex:t3 ex:says "x" .
ex:t4 ex:says <<( <http://example.org/it's> ex:b ex:c )>> .
ex:t5 ex:says <<( ex:a <http://example.org/it's> "x y" )>> .
ex:t6 ex:says <<( ex:a ex:p "a\"b c" )>> .
ex:t7 ex:says <<( ex:a ex:p "l'a b"@fr )>> .`)
	for _, tc := range []struct {
		object string
		rows   int
	}{
		{`<<( "x" ex:b ex:c )>>`, 0},
		{`<<( "x"@en ex:b ex:c )>>`, 0},
		{`<<( "a b" ex:b ex:c )>>`, 0},
		{`<<( 1 ex:b ex:c )>>`, 0},
		{`<<( true ex:b ex:c )>>`, 0},
		{`<<( "x" ex:b "y" )>>`, 0},
		{`<<( "x" ex:b ?o )>>`, 0},
		{`<<( ex:a ex:b <<( "x" ex:b ex:c )>> )>>`, 0},
		{`<<( ex:a ex:b <<( 1 ex:b ?o )>> )>>`, 0},
		{`<<( <<( "x" ex:b ex:c )>> ex:b ex:c )>>`, 0},
		{`<<( ex:a "x" ex:c )>>`, 0},
		{`<<( ex:a <<( ex:a ex:b ex:c )>> ex:c )>>`, 0},
		// A quote in an IRI or a prefixed name starts no string.
		{`<<( <http://example.org/it's> ex:b ex:c )>>`, 1},
		{`<<( <http://example.org/it's> ex:b ?o )>>`, 1},
		{`<<( ex:it\'s ex:b ex:c )>>`, 1},
		{`<<( ex:it\'s ex:b ?o )>>`, 1},
		{`<<( ex:a <http://example.org/it's> "x y" )>>`, 1},
		{`<<( ex:a ex:it\'s "x y" )>>`, 1},
		{`<<( <http://example.org/it's> ex:b "it's" )>>`, 0},
		// Nor does one inside a long string end it.
		{`<<( ex:a ex:p """a"b c""" )>>`, 1},
		{`<<( ex:a ex:p '''a"b c''' )>>`, 1},
		{`<<( ex:a ex:p "a\"b c" )>>`, 1},
		{`<<( ?s ex:p """a"b c""" )>>`, 1},
		{`<<( ex:a ?p """a"b c""" )>>`, 1},
		{`<<( ex:a ex:p '''l'a b'''@fr )>>`, 1},
		{`<<( ex:a ex:p """a" b""" )>>`, 0},
		{`<<( """a"b c""" ex:p ex:c )>>`, 0},
		{`<<( ex:a )>>`, 0}, // not a triple term, but the parser accepts it
		{`<<( "it's" ex:b ex:c )>>`, 0},
		{`<<( ex:a ex:b ex:c )>>`, 1},
		{`<<( ex:a ex:b <<( ex:a ex:b 1 )>> )>>`, 1},
		{`<<( ex:a ex:b <<( ex:a ex:b "x" )>> )>>`, 0},
		{`<<( ex:a ex:b ?o )>>`, 2},
		{`<<( ?s ex:b ex:c )>>`, 2},
	} {
		for name, g := range graphs {
			t.Run(tc.object+"/"+name, func(t *testing.T) {
				where := "{ ?t ex:says " + tc.object + " }"
				for _, q := range []string{
					"SELECT ?t " + where,
					"SELECT ?t " + where + " LIMIT 10",
					"SELECT ?t { ?t ex:says ?any . ?t ex:says " + tc.object + " }",
					"SELECT ?t { ?t ex:says ?any FILTER EXISTS " + where + " }",
				} {
					if got := len(tripleTermQuery(t, g, q).Bindings); got != tc.rows {
						t.Errorf("%s: %d rows, want %d", q, got, tc.rows)
					}
				}
				if got := tripleTermQuery(t, g, "ASK "+where).AskResult; got != (tc.rows > 0) {
					t.Errorf("ASK = %v", got)
				}
				count := tripleTermQuery(t, g, "SELECT (COUNT(*) AS ?n) "+where).Bindings[0]["n"]
				if count.String() != fmt.Sprint(tc.rows) {
					t.Errorf("COUNT = %v, want %d", count, tc.rows)
				}
			})
		}
	}
}

// The same with the triple term as the subject of the pattern.
func TestTripleTermWithLiteralSubjectAsSubjectMatchesNothing(t *testing.T) {
	for name, g := range tripleTermGraphs(t, `ex:t1 ex:says ex:a . ex:t2 ex:says "x" .`) {
		t.Run(name, func(t *testing.T) {
			const where = `{ <<( "x" ex:b ex:c )>> ex:says ?o }`
			for _, q := range []string{"SELECT ?o " + where, "SELECT ?o " + where + " LIMIT 10"} {
				if got := len(tripleTermQuery(t, g, q).Bindings); got != 0 {
					t.Errorf("%s: %d rows, want 0", q, got)
				}
			}
			if tripleTermQuery(t, g, "ASK "+where).AskResult {
				t.Error("ASK = true")
			}
		})
	}
}

func TestTripleTermWithLiteralSubjectDeletesNothing(t *testing.T) {
	g := tripleTermGraphs(t, `ex:t1 ex:says <<( ex:a ex:b ex:c )>> . ex:t2 ex:says "x" .`)["memory"]
	if err := Update(&Dataset{Default: g}, `PREFIX ex: <http://example.org/>
DELETE { ?t ex:says ?o } WHERE { ?t ex:says ?o . ?t ex:says <<( "x" ex:b ex:c )>> }`); err != nil {
		t.Fatal(err)
	}
	if n := len(tripleTermQuery(t, g, "SELECT * { ?s ?p ?o }").Bindings); n != 2 {
		t.Errorf("%d triples left, want 2", n)
	}
}

// The terms of data blocks and templates are split in the same way. One with a
// quote in an IRI or a long string was silently left out.
func TestTripleTermWithQuotesInUpdatesAndTemplates(t *testing.T) {
	for _, tt := range []string{
		`<<( <http://example.org/it's> ex:b ex:c )>>`,
		`<<( ex:it\'s ex:b ex:c )>>`,
		`<<( ex:a ex:b """a"b c""" )>>`,
	} {
		t.Run(tt, func(t *testing.T) {
			ds := &Dataset{Default: graph.NewGraph()}
			for _, step := range []struct {
				update string
				left   int
			}{
				{"INSERT DATA { ex:t ex:says " + tt + " }", 1},
				{"DELETE DATA { ex:t ex:says " + tt + " }", 0},
				{"INSERT DATA { ex:t ex:is ex:here }", 1},
				{"INSERT { ?t ex:says " + tt + " } WHERE { ?t ex:is ex:here }", 2},
			} {
				if err := Update(ds, "PREFIX ex: <http://example.org/>\n"+step.update); err != nil {
					t.Fatal(err)
				}
				if n, err := ds.Default.Len(t.Context()); err != nil || n != step.left {
					t.Errorf("after %s: %d triples (%v), want %d", step.update, n, err, step.left)
				}
			}
			for q, want := range map[string]int{
				"SELECT ?t { ?t ex:says " + tt + " }":                  1,
				"SELECT ?t { VALUES ?o { " + tt + " } ?t ex:says ?o }": 1,
			} {
				if got := len(tripleTermQuery(t, ds.Default, q).Bindings); got != want {
					t.Errorf("%s: %d rows, want %d", q, got, want)
				}
			}
			built := tripleTermQuery(t, ds.Default, "CONSTRUCT { ?t ex:said "+tt+" } WHERE { ?t ex:is ex:here }")
			if n, err := built.Graph.Len(t.Context()); err != nil || n != 1 {
				t.Errorf("CONSTRUCT: %d triples (%v), want 1", n, err)
			}
		})
	}
}

// Random triple terms without variables, from fixed seeds: a pattern matches
// the triples that have exactly that term, so none when there is a literal
// subject in it, whether or not the store answers the query alone.
func TestConstantTripleTermsMatchOnlyThemselves(t *testing.T) {
	n := uint64(1000)
	if testing.Short() {
		n = 200
	}
	withLiteral, matched := 0, 0
	for seed := range n {
		r := rand.New(rand.NewPCG(20261206, seed))
		pick := func(xs ...string) string { return xs[r.IntN(len(xs))] }
		// tripleTerm writes a random triple term. Only a pattern may have a
		// literal subject (literals): it is no RDF term.
		var tripleTerm func(depth int, literals bool) (s string, hasLiteral bool)
		tripleTerm = func(depth int, literals bool) (string, bool) {
			subject, hasLiteral := pick("ex:a", "ex:b", "<http://example.org/it's>"), false
			if literals && r.IntN(4) == 0 {
				subject, hasLiteral = pick(`"x"`, `"x y"`, "1", "true", `"it's"`), true
			}
			object := pick("ex:a", "ex:b", "1", `"x"`, `"l'a \"b c"`)
			if depth > 0 && r.IntN(2) == 0 {
				var nested bool
				object, nested = tripleTerm(depth-1, literals)
				hasLiteral = hasLiteral || nested
			}
			return "<<( " + subject + " ex:p " + object + " )>>", hasLiteral
		}

		var data strings.Builder
		has := map[string]int{}
		for i := range 6 {
			tt, _ := tripleTerm(2, false)
			has[tt]++
			fmt.Fprintf(&data, "ex:t%d ex:says %s .\n", i, tt)
		}
		graphs := tripleTermGraphs(t, data.String())
		for range 4 {
			pattern, hasLiteral := tripleTerm(2, true)
			want := has[pattern]
			if r.IntN(2) == 0 { // the same string, written as a long one
				pattern = strings.ReplaceAll(pattern, `"l'a \"b c"`, `"""l'a "b c"""`)
			}
			if hasLiteral {
				withLiteral++
				if want != 0 {
					t.Fatalf("seed %d: the data has %s", seed, pattern)
				}
			}
			if want > 0 {
				matched++
			}
			for name, g := range graphs {
				where := "{ ?t ex:says " + pattern + " }"
				if got := len(tripleTermQuery(t, g, "SELECT ?t "+where).Bindings); got != want {
					t.Errorf("seed %d, %s: %s has %d rows, want %d", seed, name, where, got, want)
				}
				if got := len(tripleTermQuery(t, g, "SELECT ?t "+where+" LIMIT 10").Bindings); got != want {
					t.Errorf("seed %d, %s: %s LIMIT 10 has %d rows, want %d", seed, name, where, got, want)
				}
				if got := tripleTermQuery(t, g, "ASK "+where).AskResult; got != (want > 0) {
					t.Errorf("seed %d, %s: ASK %s = %v", seed, name, where, got)
				}
			}
		}
	}
	t.Logf("%d patterns with a literal subject, %d patterns with a match", withLiteral, matched)
	if withLiteral < int(n) || matched < int(n)/5 {
		t.Error("the generator no longer exercises triple terms")
	}
}
