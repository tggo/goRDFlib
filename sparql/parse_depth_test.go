package sparql

import (
	"errors"
	"strings"
	"testing"
)

// Nesting past maxParseDepth is ErrQueryTooDeep, never a stack overflow
// (which kills the process). Each shape below crashed before the limit at
// 3 million levels.
func TestParseDepthIsBounded(t *testing.T) {
	const n = 3_000_000
	deep := map[string]string{
		"brackets":     "SELECT * WHERE { FILTER(" + strings.Repeat("(", n) + "true" + strings.Repeat(")", n) + ") }",
		"groups":       "SELECT * WHERE " + strings.Repeat("{", n) + strings.Repeat("}", n),
		"negation":     "SELECT * WHERE { FILTER(" + strings.Repeat("!", n) + "true) }",
		"paths":        "SELECT * WHERE { ?s " + strings.Repeat("(", n) + "<p>" + strings.Repeat(")", n) + " ?o }",
		"bnode lists":  "SELECT * WHERE { ?s <p> " + strings.Repeat("[ <p> ", n) + "1" + strings.Repeat(" ]", n) + " }",
		"triple terms": "SELECT * WHERE { ?s <p> " + strings.Repeat("<<( <a> <b> ", n) + "<c>" + strings.Repeat(" )>>", n) + " }",
	}
	for name, q := range deep {
		if _, err := Parse(q); !errors.Is(err, ErrQueryTooDeep) {
			t.Errorf("%s: err = %v, want ErrQueryTooDeep", name, err)
		}
	}
	if _, err := ParseUpdate("INSERT { <a> <b> <c> } WHERE " + strings.Repeat("{", n) + strings.Repeat("}", n)); !errors.Is(err, ErrQueryTooDeep) {
		t.Errorf("update: err = %v, want ErrQueryTooDeep", err)
	}
	// Realistic nesting is untouched.
	q := "SELECT * WHERE { FILTER(" + strings.Repeat("(", 200) + "true" + strings.Repeat(")", 200) + ") " +
		strings.Repeat("{", 100) + "?s ?p ?o" + strings.Repeat("}", 100) + " }"
	if _, err := Parse(q); err != nil {
		t.Fatalf("200 brackets and 100 groups: %v", err)
	}
}
