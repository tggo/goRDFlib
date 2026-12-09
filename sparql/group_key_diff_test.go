package sparql

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"strings"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/term"
)

// groupValuePool holds values whose text, written one after the other, could
// pass for another combination: separators, length-like prefixes, NUL bytes,
// numbers equal by value but not by term, a language tag, an IRI and UNDEF.
var groupValuePool = []string{
	`"1:x"`, `"1"`, `":x"`, `"a|b"`, `"a"`, `"|b"`, `"\u0000"`, `"a\u0000b"`, `""`,
	`"1"^^<http://www.w3.org/2001/XMLSchema#integer>`, `"01"^^<http://www.w3.org/2001/XMLSchema#integer>`,
	`"x"@en`, `"x"@EN-gb`, `<http://example.org/x>`, `UNDEF`,
}

// GROUP BY makes one group per distinct combination of term identities
// (unbound and an expression error are one value). Seeded random VALUES
// tables over groupValuePool are grouped by the engine and by a reference
// that keys each combination by the TermKeys themselves, and the group
// sizes must agree. An expression that errors on some rows and an AS alias
// take part.
func TestGroupByMatchesReferenceGrouping(t *testing.T) {
	rng := rand.New(rand.NewPCG(95, 1))
	for i := range 150 {
		nvars := 1 + rng.IntN(3)
		vars := make([]string, nvars)
		for j := range vars {
			vars[j] = fmt.Sprintf("?v%d", j)
		}
		var rows strings.Builder
		var table [][]string
		for range 1 + rng.IntN(25) {
			row := make([]string, nvars)
			for j := range row {
				row[j] = groupValuePool[rng.IntN(len(groupValuePool))]
			}
			table = append(table, row)
			rows.WriteString("(" + strings.Join(row, " ") + ") ")
		}
		// STRLEN errors on an IRI and on UNDEF: those rows group together.
		q := fmt.Sprintf(`SELECT (COUNT(*) AS ?n) (SAMPLE(?k) AS ?ks) WHERE { VALUES (%s) { %s } } GROUP BY %s (STRLEN(?v0) AS ?k)`,
			strings.Join(vars, " "), rows.String(), strings.Join(vars, " "))
		res, err := Query(graph.NewGraph(), q)
		if err != nil {
			t.Fatalf("query %d: %v\n%s", i, err, q)
		}
		got := map[int]int{}
		for _, b := range res.Bindings {
			n, _ := b["n"].(rdflibgo.Literal)
			var c int
			fmt.Sscan(n.Lexical(), &c)
			got[c]++
		}

		// The reference: parse each value as the engine would, key the row
		// by the TermKeys, and count the size of each group.
		ref := map[string]int{}
		for _, row := range table {
			parts := make([]string, 0, nvars+1)
			for _, v := range row {
				parts = append(parts, refTermKey(t, v))
			}
			// The alias column: a function of ?v0's term, so it adds no split.
			ref[fmt.Sprintf("%q", parts)]++
		}
		want := map[int]int{}
		for _, n := range ref {
			want[n]++
		}
		if !maps.Equal(got, want) {
			t.Fatalf("query %d: group sizes %v, want %v\n%s", i, got, want, q)
		}
	}
}

// refTermKey is the TermKey of a value written in a VALUES row, "" for UNDEF.
func refTermKey(t *testing.T, v string) string {
	t.Helper()
	if v == "UNDEF" {
		return ""
	}
	res, err := Query(graph.NewGraph(), "SELECT ?x WHERE { VALUES ?x { "+v+" } }")
	if err != nil || len(res.Bindings) != 1 {
		t.Fatalf("value %s: %v", v, err)
	}
	return term.TermKey(res.Bindings[0]["x"])
}

// GRAPH ?g with ?g pre-bound (evalGraphPatternPreBound, which no longer
// copies a row that already binds ?g) answers as the same query with the
// graph written into VALUES, for every pattern shape, and the rows it
// returns are independent maps: writing one changes no other.
func TestGraphPreBoundRowsMatchTextual(t *testing.T) {
	named := map[string]*graph.Graph{}
	for k := range 3 {
		g := graph.NewGraph()
		for j := range 3 {
			g.Add(t.Context(), term.NewURIRefUnsafe(fmt.Sprintf("http://example.org/s%d", j)), term.NewURIRefUnsafe("http://example.org/p"), term.NewLiteral(k*10+j))
		}
		named[fmt.Sprintf("http://example.org/g%d", k)] = g
	}
	g1 := term.NewURIRefUnsafe("http://example.org/g1")
	for _, body := range []string{
		`GRAPH ?g { }`,
		`GRAPH ?g { ?s ex:p ?o }`,
		`GRAPH ?g { ?s ex:p ?o OPTIONAL { ?s ex:missing ?m } }`,
		`GRAPH ?g { { ?s ex:p ?o } UNION { BIND(1 AS ?o) } }`,
		`GRAPH ?g { VALUES ?o { 1 2 } }`,
	} {
		eval := func(q string, pre map[string]rdflibgo.Term) []map[string]rdflibgo.Term {
			pq, err := Parse(exPrefix + q)
			if err != nil {
				t.Fatal(err)
			}
			pq.NamedGraphs = named
			res, err := EvalQuery(graph.NewGraph(), pq, pre)
			if err != nil {
				t.Fatal(err)
			}
			return res.Bindings
		}
		pre := eval(`SELECT * WHERE { `+body+` }`, map[string]rdflibgo.Term{"g": g1})
		text := eval(`SELECT * WHERE { VALUES ?g { ex:g1 } `+body+` }`, nil)
		if a, b := renderRows(pre), renderRows(text); !maps.Equal(rowMultiset(a), rowMultiset(b)) {
			t.Errorf("%s: pre-bound %v, textual %v", body, a, b)
		}
		for i := range pre {
			pre[i]["written"] = term.NewLiteral(i)
		}
		for i := range pre {
			if v := pre[i]["written"].(rdflibgo.Literal).Lexical(); v != fmt.Sprint(i) {
				t.Errorf("%s: row %d shares its map with another row", body, i)
			}
		}
	}
}

func rowMultiset(rows []string) map[string]int {
	m := map[string]int{}
	for _, r := range rows {
		m[r]++
	}
	return m
}
