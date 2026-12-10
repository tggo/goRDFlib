package sparql

import (
	"fmt"
	"strings"
	"testing"
)

// A BIND scope error names the offset of the BIND keyword (SPARQL 1.1
// section 18.2.1), so a long query can be searched for it.
func TestBindScopeErrorHasPosition(t *testing.T) {
	q := "SELECT * WHERE {\n  ?s ?p ?name .\n  BIND(?s AS ?name)\n}"
	_, err := Parse(q)
	if err == nil {
		t.Fatal("accepted a BIND over a variable in scope")
	}
	want := fmt.Sprintf("at pos %d:", strings.Index(q, "BIND"))
	if !strings.Contains(err.Error(), want) {
		t.Errorf("error %q lacks %q", err, want)
	}
	if !strings.Contains(err.Error(), "?name") {
		t.Errorf("error %q does not name the variable", err)
	}
}
