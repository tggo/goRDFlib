package sparql

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/turtle"
)

// GROUP BY and HAVING belong to every query form (SPARQL 1.1 §18.2.4.1: the
// grammar gives CONSTRUCT, DESCRIBE and ASK the same SolutionModifier as
// SELECT). They used to be ignored outside SELECT.
func TestGroupingInEveryQueryForm(t *testing.T) {
	g := rdflibgo.NewGraph()
	data := `@prefix ex: <http://example.org/> .
ex:a ex:p 1, 2, 3 .
ex:b ex:p 4 .
ex:c ex:p 5, 6 .
ex:b ex:name "b" .
ex:c ex:name "c" .`
	if err := turtle.Parse(t.Context(), g, strings.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	const pfx = "PREFIX ex: <http://example.org/>\n"

	construct := func(t *testing.T, q string) []string {
		t.Helper()
		r, err := Query(g, pfx+q)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for tr, err := range r.Graph.Triples(t.Context(), nil, nil, nil) {
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, tr.Subject.N3()+" "+tr.Object.N3())
		}
		slices.Sort(out)
		return out
	}
	ask := func(t *testing.T, q string) bool {
		t.Helper()
		r, err := Query(g, pfx+q)
		if err != nil {
			t.Fatal(err)
		}
		return r.AskResult
	}

	t.Run("CONSTRUCT GROUP BY HAVING", func(t *testing.T) {
		got := construct(t, `CONSTRUCT { ?s ex:many true } WHERE { ?s ex:p ?o } GROUP BY ?s HAVING (COUNT(?o) > 1)`)
		want := []string{"<http://example.org/a> true", "<http://example.org/c> true"}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})
	t.Run("CONSTRUCT ungrouped variable is unbound", func(t *testing.T) {
		// ?o is not a group key, so the template triple is not instantiated.
		if got := construct(t, `CONSTRUCT { ?s ex:p ?o } WHERE { ?s ex:p ?o } GROUP BY ?s`); len(got) != 0 {
			t.Fatalf("got %v, want nothing", got)
		}
	})
	t.Run("CONSTRUCT HAVING aggregate without GROUP BY", func(t *testing.T) {
		if got := construct(t, `CONSTRUCT { ex:g ex:big true } WHERE { ?s ex:p ?o } HAVING (COUNT(*) > 100)`); len(got) != 0 {
			t.Fatalf("got %v, want nothing", got)
		}
		if got := construct(t, `CONSTRUCT { ex:g ex:big true } WHERE { ?s ex:p ?o } HAVING (COUNT(*) > 5)`); len(got) != 1 {
			t.Fatalf("got %v, want one triple", got)
		}
	})
	t.Run("CONSTRUCT ORDER BY aggregate with LIMIT", func(t *testing.T) {
		got := construct(t, `CONSTRUCT { ?s ex:top true } WHERE { ?s ex:p ?o } GROUP BY ?s ORDER BY DESC(COUNT(?o)) LIMIT 1`)
		if len(got) != 1 || !strings.HasPrefix(got[0], "<http://example.org/a>") {
			t.Fatalf("got %v, want ex:a only", got)
		}
	})
	t.Run("DESCRIBE GROUP BY HAVING", func(t *testing.T) {
		r, err := Query(g, pfx+`DESCRIBE ?s WHERE { ?s ex:p ?o } GROUP BY ?s HAVING (COUNT(?o) = 1)`)
		if err != nil {
			t.Fatal(err)
		}
		subjects := map[string]bool{}
		for tr, err := range r.Graph.Triples(t.Context(), nil, nil, nil) {
			if err != nil {
				t.Fatal(err)
			}
			subjects[tr.Subject.N3()] = true
		}
		if len(subjects) != 1 || !subjects["<http://example.org/b>"] {
			t.Fatalf("described %v, want ex:b only", subjects)
		}
	})
	t.Run("ASK GROUP BY HAVING", func(t *testing.T) {
		if ask(t, `ASK { ?s ex:p ?o } GROUP BY ?s HAVING (COUNT(?o) > 3)`) {
			t.Fatal("true, but no subject has more than 3 values")
		}
		if !ask(t, `ASK { ?s ex:p ?o } GROUP BY ?s HAVING (COUNT(?o) > 2)`) {
			t.Fatal("false, but ex:a has 3 values")
		}
	})
	t.Run("ASK single pattern with HAVING skips Exists shortcut", func(t *testing.T) {
		if ask(t, `ASK { ?s ex:p ?o } HAVING (COUNT(*) > 100)`) {
			t.Fatal("true: the store Exists shortcut ignored HAVING")
		}
	})
	t.Run("ASK HAVING after first solution", func(t *testing.T) {
		// LIMIT pushdown must not stop at the first solution: its group may fail.
		if !ask(t, `ASK { ?s ex:p ?o } GROUP BY ?s HAVING (COUNT(?o) = 2)`) {
			t.Fatal("false, but ex:c has 2 values")
		}
	})
}

// TestGroupedFormsAgreeWithSelect: an ASK, CONSTRUCT or DESCRIBE with GROUP BY,
// HAVING, ORDER BY and LIMIT sees exactly the rows the same SELECT returns.
// ASK must not stop at the first solution (pushdownLimit) nor ask the store
// (Exists) when it groups.
func TestGroupedFormsAgreeWithSelect(t *testing.T) {
	rng := rand.New(rand.NewPCG(20261202, 7))
	for round := range 40 {
		g := rdflibgo.NewGraph()
		var b strings.Builder
		b.WriteString("@prefix ex: <http://example.org/> .\n")
		for range 1 + rng.IntN(30) {
			fmt.Fprintf(&b, "ex:s%d ex:p %d .\n", rng.IntN(8), rng.IntN(10))
		}
		if err := turtle.Parse(t.Context(), g, strings.NewReader(b.String())); err != nil {
			t.Fatal(err)
		}
		ops := []string{">", "<", "=", ">="}
		having := fmt.Sprintf("HAVING (COUNT(?o) %s %d)", ops[rng.IntN(len(ops))], rng.IntN(5))
		mods := "GROUP BY ?s " + having
		if rng.IntN(2) == 0 {
			mods += fmt.Sprintf(" ORDER BY DESC(COUNT(?o)) ?s LIMIT %d", 1+rng.IntN(4))
		}
		const pfx = "PREFIX ex: <http://example.org/>\n"

		sel, err := Query(g, pfx+"SELECT ?s WHERE { ?s ex:p ?o } "+mods)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]bool{}
		for _, row := range sel.Bindings {
			want[row["s"].N3()] = true
		}

		askR, err := Query(g, pfx+"ASK { ?s ex:p ?o } "+mods)
		if err != nil {
			t.Fatal(err)
		}
		if askR.AskResult != (len(want) > 0) {
			t.Fatalf("round %d %q: ASK %v, SELECT has %d rows", round, mods, askR.AskResult, len(want))
		}

		con, err := Query(g, pfx+"CONSTRUCT { ?s ex:kept true } WHERE { ?s ex:p ?o } "+mods)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for tr, err := range con.Graph.Triples(t.Context(), nil, nil, nil) {
			if err != nil {
				t.Fatal(err)
			}
			got[tr.Subject.N3()] = true
		}
		if !maps.Equal(got, want) {
			t.Fatalf("round %d %q: CONSTRUCT subjects %v, SELECT %v", round, mods, got, want)
		}
	}
}
