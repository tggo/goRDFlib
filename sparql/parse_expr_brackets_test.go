package sparql

import (
	"strings"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
)

// A bracketed expression followed by an operator is one expression, and
// nothing after the query is silently dropped.
func TestBracketedExpressionIsWhole(t *testing.T) {
	r, err := Query(rdflibgo.NewGraph(), `SELECT ?x WHERE { BIND((1+2)*3 AS ?x) }`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Bindings) != 1 || r.Bindings[0]["x"].(rdflibgo.Literal).Lexical() != "9" {
		t.Fatalf("BIND((1+2)*3) = %v, want 9", r.Bindings)
	}
	// ORDER BY (?a)*2 is not grammar; LIMIT after it used to be dropped
	// without an error, returning every row.
	for _, q := range []string{
		`SELECT * WHERE { ?s ?p ?o } ORDER BY (?s)*2 LIMIT 1`,
		`SELECT * WHERE { ?s ?p ?o } LIMIT 1 GARBAGE`,
	} {
		pq, err := Parse(q)
		if err == nil {
			if pq.Limit == 1 && strings.Contains(q, "ORDER BY") {
				continue // the expression was read whole and LIMIT kept
			}
			t.Errorf("%s: parsed with LIMIT %d, want an error", q, pq.Limit)
		}
	}
}
