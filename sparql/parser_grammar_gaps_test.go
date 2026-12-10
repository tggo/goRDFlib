package sparql

import (
	"strings"
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/turtle"
)

func grammarGapGraph(t *testing.T) *graph.Graph {
	t.Helper()
	g := graph.NewGraph()
	data := `@prefix e: <http://example.org/> . @prefix : <http://example.org/x/> .
e:s e:p ((42)) .
e:s e:p e:o .
e:o e:q e:z .
e:s e:l "hola"@es-419 .
:c.:d :e :f .`
	if err := turtle.Parse(t.Context(), g, strings.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	return g
}

// Valid SPARQL the parser used to reject or to read wrongly (grammar [88]
// PathAlternative / [89] PathSequence allow whitespace around "/" and "|";
// [102] CollectionPath nests; LANGTAG subtags hold digits).
func TestGrammarGapsAcceptedAndEvaluated(t *testing.T) {
	g := grammarGapGraph(t)
	for _, tc := range []struct {
		name, q string
		rows    int
		check   func(t *testing.T, res *Result)
	}{
		{"sequence with spaces", `SELECT ?o WHERE { ?s e:p / e:q ?o }`, 1, nil},
		{"alternative with spaces", `SELECT ?o WHERE { e:s e:p | e:q ?o }`, 2, nil},
		{"alternative then variable object", `SELECT ?o WHERE { e:s e:l ?o }`, 1, nil},
		{"number object after a predicate", `SELECT * WHERE { ?s e:p +1 }`, 0, nil},
		{"nested collection", `SELECT ?x WHERE { e:s e:p ((?x)) }`, 1, func(t *testing.T, res *Result) {
			if x := res.Bindings[0]["x"]; x == nil || x.String() != "42" {
				t.Errorf("?x = %v, want 42", x)
			}
		}},
		{"subtag with digits", `SELECT ?s WHERE { ?s e:l "hola"@es-419 }`, 1, nil},
		{"dot inside a local name", `SELECT * WHERE { :c.:d :e :f }`, 1, nil},
		{"@ and quote inside a long literal", `SELECT * WHERE { ?s ?p """a " b @c--bad""" }`, 0, nil},
		{"direction ok", `SELECT * WHERE { ?s ?p """a " b"""@en--ltr }`, 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := Query(g, "PREFIX e: <http://example.org/>\nPREFIX : <http://example.org/x/>\n"+tc.q)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Bindings) != tc.rows {
				t.Fatalf("%d rows, want %d: %v", len(res.Bindings), tc.rows, res.Bindings)
			}
			if tc.check != nil {
				tc.check(t, res)
			}
		})
	}
}

// Text that is no SPARQL and used to be accepted. Each error carries a
// position, the BIND scope ones included (they are found on the finished tree
// and report where the BIND started).
func TestGrammarGapsRejected(t *testing.T) {
	for _, tc := range []struct {
		name, q string
		noPos   bool
	}{
		{"bad direction after a long literal", `SELECT * WHERE { ?s ?p """a " b"""@en--bad }`, false},
		{"bad escape in a CONSTRUCT template", `CONSTRUCT { ?s <urn:p> "bad\qescape" . } WHERE {}`, false},
		{"bad direction in a CONSTRUCT template", `CONSTRUCT { ?s <urn:p> "hi"@en--bad . } WHERE {}`, false},
		{"bare word in FILTER brackets", `SELECT * WHERE { ?s ?p ?o FILTER(notavar) }`, false},
		{"unterminated VALUES row", `SELECT * WHERE { ?s ?p ?o } VALUES (?x) { (1`, false},
		{"unterminated VALUES block", `SELECT * WHERE { ?s ?p ?o } VALUES (?x) { (1)`, false},
		{"unterminated collection", `SELECT * WHERE { ?s ?p (1 2`, false},
		{"missing close bracket", `SELECT * WHERE { ?s ?p ?o FILTER((?o) }`, false},
		{"missing comma in arguments", `SELECT (CONCAT("a" "b") AS ?x) WHERE {}`, false},
		{"trailing garbage", `SELECT * WHERE { ?s ?p ?o } garbage`, false},
		{"BIND over a GRAPH variable", `SELECT * WHERE { GRAPH ?o { ?s ?p ?x } BIND(1 AS ?o) }`, false},
		{"BIND over a VALUES variable", `SELECT * WHERE { VALUES ?o { 1 } BIND(1 AS ?o) }`, false},
		{"BIND over a triple term variable", `SELECT * WHERE { ?s ?p <<( ?a ?b ?o )>> BIND(1 AS ?o) }`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(tc.q)
			if err == nil {
				t.Fatalf("accepted %q", tc.q)
			}
			if !tc.noPos && !strings.Contains(err.Error(), "pos ") {
				t.Errorf("error has no position: %v", err)
			}
		})
	}
}

// MINUS and a scope that does not reach the BIND are legal.
func TestGrammarGapsBindScopeStaysLegal(t *testing.T) {
	for _, q := range []string{
		`SELECT * WHERE { ?s ?p ?x MINUS { ?s ?p ?o } BIND(1 AS ?o) }`,
		`SELECT * WHERE { { GRAPH ?g { ?s ?p ?x } } BIND(1 AS ?o) }`,
		`SELECT * WHERE { BIND(1 AS ?o) VALUES ?x { 1 } }`,
	} {
		if _, err := Parse(q); err != nil {
			t.Errorf("rejected %q: %v", q, err)
		}
	}
}

// A relative function IRI is resolved against BASE (§4.1.1.1).
func TestRelativeFunctionIRIUsesBase(t *testing.T) {
	g := graph.NewGraph()
	res, err := Query(g, `BASE <http://www.w3.org/2001/>
SELECT (<XMLSchema#integer>("42") AS ?n) WHERE {}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Bindings) != 1 || res.Bindings[0]["n"] == nil || res.Bindings[0]["n"].String() != "42" {
		t.Errorf("bindings = %v, want ?n = 42", res.Bindings)
	}
}
