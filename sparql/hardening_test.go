package sparql

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/graph"
)

// DISTINCT keys must not collide when a blank node label contains the old
// separators.
func TestDistinctKeyCannotBeForged(t *testing.T) {
	g := graph.NewGraph()
	r, err := Query(g, `SELECT DISTINCT ?a ?b {
		{ BIND(BNODE("x|b=1") AS ?a) } UNION { BIND(BNODE("x") AS ?a) BIND(1 AS ?b) } }`)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Bindings) != 2 {
		t.Fatalf("want 2 distinct rows, got %d: %v", len(r.Bindings), r.Bindings)
	}
}

func TestSolutionKeySeparatesNamesAndValues(t *testing.T) {
	x := rdflibgo.NewLiteral("1")
	a := map[string]rdflibgo.Term{"a": rdflibgo.NewLiteral("v|b=" + x.N3())}
	b := map[string]rdflibgo.Term{"a": rdflibgo.NewLiteral("v"), "b": x}
	for _, vars := range [][]string{nil, {"a", "b"}} {
		if solutionKey(a, vars) == solutionKey(b, vars) {
			t.Errorf("vars=%v: keys collide", vars)
		}
	}
}

// A chain of squarings must stop at an error, not grow without bound.
func TestIntegerGrowthIsBounded(t *testing.T) {
	g := graph.NewGraph()
	q := `SELECT ?v { BIND(123456789 AS ?v0)`
	prev := "?v0"
	for i := 1; i <= 20; i++ {
		q += fmt.Sprintf(" BIND(%s*%s AS ?v%d)", prev, prev, i)
		prev = fmt.Sprintf("?v%d", i)
	}
	q += fmt.Sprintf(" BIND(%s AS ?v) }", prev)
	r, err := Query(g, q)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range r.Bindings {
		if v := row["v"]; v != nil {
			t.Fatalf("unbounded integer produced a %d-byte value", len(v.String()))
		}
	}
	// Ordinary big integers still work.
	r, err = Query(g, `SELECT ?v { BIND(1000000000000*1000000000000*1000000000000 AS ?v) }`)
	if err != nil || len(r.Bindings) != 1 || r.Bindings[0]["v"] == nil {
		t.Fatalf("moderate product: %v %v", r, err)
	}
}

func TestRegexCacheIsBounded(t *testing.T) {
	for i := range 3 * maxRegexCache {
		if _, err := cachedRegexpCompile(fmt.Sprintf("^p%d$", i)); err != nil {
			t.Fatal(err)
		}
	}
	regexCache.RLock()
	n := len(regexCache.m)
	regexCache.RUnlock()
	if n > maxRegexCache {
		t.Errorf("cache holds %d patterns, cap %d", n, maxRegexCache)
	}
}

// Run with -race: toggling the cache while queries run.
func TestQueryCacheToggleRaces(t *testing.T) {
	defer DisableQueryCache()
	g := graph.NewGraph()
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				if _, err := QueryContext(context.Background(), g, `ASK {}`); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	for range 50 {
		EnableQueryCache(4)
		DisableQueryCache()
	}
	wg.Wait()
}

// The join with a trailing VALUES builds solutions, so it spends the budget
// and cannot multiply 20 groups by 20 rows unnoticed.
func TestTrailingValuesCountsAgainstMaxSolutions(t *testing.T) {
	g := graph.NewGraph()
	for i := range 20 {
		if err := g.Add(context.Background(), rdflibgo.NewURIRefUnsafe(fmt.Sprintf("http://example.org/s%d", i)),
			rdflibgo.NewURIRefUnsafe("http://example.org/p"), rdflibgo.NewLiteral(i)); err != nil {
			t.Fatal(err)
		}
	}
	vals := ""
	for i := range 20 {
		vals += fmt.Sprintf(" %d", i)
	}
	q := `SELECT ?s ?k { ?s <http://example.org/p> ?o } GROUP BY ?s VALUES ?k {` + vals + ` }`
	pq, err := Parse(q)
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithMaxSolutions(context.Background(), 50)
	if _, err := EvalQueryContext(ctx, g, pq, nil); !errors.Is(err, ErrTooManySolutions) {
		t.Fatalf("want ErrTooManySolutions, got %v", err)
	}
	if _, err := EvalQueryContext(context.Background(), g, pq, nil); err != nil {
		t.Fatalf("no budget: %v", err)
	}
}

func TestPreBindRestrictionsSeesTrailingValues(t *testing.T) {
	pq, err := Parse(`SELECT ?o { ?this <http://example.org/p> ?o } GROUP BY ?o VALUES ?this { 1 2 }`)
	if err != nil {
		t.Fatal(err)
	}
	if err := pq.PreBindRestrictions("this"); !errors.Is(err, ErrPreBindRestriction) {
		t.Fatalf("want ErrPreBindRestriction, got %v", err)
	}
}
