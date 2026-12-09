package jsonld

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/term"

	"github.com/piprate/json-gold/ld"
)

// quadNamer renders quads with blank nodes renamed b1, b2, ... in order of
// first appearance, so two runs (which mint different nodes) can be compared
// exactly.
func quadNamer() func(s, p, o, g rdflibgo.Term) string {
	names := map[string]string{}
	name := func(x rdflibgo.Term) string {
		if x == nil {
			return "DEFAULT"
		}
		if b, ok := x.(rdflibgo.BNode); ok {
			k := b.Value()
			if _, seen := names[k]; !seen {
				names[k] = fmt.Sprintf("_:b%d", len(names)+1)
			}
			return names[k]
		}
		return term.TermKey(x)
	}
	return func(s, p, o, g rdflibgo.Term) string {
		return name(s) + " " + name(p) + " " + name(o) + " | " + name(g)
	}
}

// quadsOf parses doc with ParseQuadStream and returns its quads in delivery
// order.
func quadsOf(t *testing.T, doc string, opts ...Option) ([]string, error) {
	t.Helper()
	render := quadNamer()
	var got []string
	err := ParseQuadStream(context.Background(), strings.NewReader(doc), func(s rdflibgo.Subject, p rdflibgo.URIRef, o rdflibgo.Term, g rdflibgo.Term) error {
		got = append(got, render(s, p, o, g))
		return nil
	}, opts...)
	return got, err
}

// datasetQuads runs one expanded dataset through addDataset and returns the
// quads in delivery order. The order of statements within a graph is
// json-gold's and may change between expansions, so the two paths are
// compared on one expansion.
func datasetQuads(ds *ld.RDFDataset, cfg config, forceText bool) ([]string, error) {
	render := quadNamer()
	var got []string
	cfg.forceTextPath = forceText
	err := addDataset(func(st statement) error {
		got = append(got, render(st.s, st.p, st.o, st.g))
		return nil
	}, ds, &cfg, nil)
	return got, err
}

func TestParseQuadStreamKeepsGraphNames(t *testing.T) {
	const doc = `{
	  "@context": {"ex": "http://example.org/"},
	  "@graph": [
	    {"@id": "ex:top", "ex:p": "d"},
	    {"@id": "ex:g1", "@graph": [{"@id": "ex:s", "ex:p": "o"}]},
	    {"@id": "_:g", "@graph": [{"@id": "ex:t", "ex:p": "q"}]},
	    {"@id": "ex:meta", "ex:about": {"@id": "_:g"}}
	  ]
	}`
	type quad struct{ s, p, o, g rdflibgo.Term }
	var got []quad
	err := ParseQuadStream(t.Context(), strings.NewReader(doc), func(s rdflibgo.Subject, p rdflibgo.URIRef, o rdflibgo.Term, g rdflibgo.Term) error {
		got = append(got, quad{s, p, o, g})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Fatalf("got %d quads, want 4: %v", len(got), got)
	}
	var bnodeGraph, aboutObject rdflibgo.Term
	byGraph := map[string]int{}
	for _, q := range got {
		switch {
		case q.g == nil:
			byGraph["default"]++
			if q.p.(rdflibgo.URIRef).Value() == "http://example.org/about" {
				aboutObject = q.o
			}
		case q.g == rdflibgo.Term(rdflibgo.NewURIRefUnsafe("http://example.org/g1")):
			byGraph["g1"]++
			if q.s.(rdflibgo.URIRef).Value() != "http://example.org/s" {
				t.Errorf("wrong statement in ex:g1: %v", q)
			}
		default:
			if _, ok := q.g.(rdflibgo.BNode); !ok {
				t.Fatalf("unexpected graph name %v", q.g)
			}
			byGraph["bnode"]++
			bnodeGraph = q.g
		}
	}
	if byGraph["default"] != 2 || byGraph["g1"] != 1 || byGraph["bnode"] != 1 {
		t.Errorf("statements per graph = %v", byGraph)
	}
	if bnodeGraph == nil || aboutObject != bnodeGraph {
		t.Errorf("the blank-node graph name %v must be the node ex:about refers to (%v)", bnodeGraph, aboutObject)
	}
	// Default graph first.
	if got[0].g != nil || got[1].g != nil {
		t.Errorf("the default graph must be delivered first: %v", got)
	}
}

// The flattening entry points are unchanged: the same document gives the
// same triples as the quads without their graph names.
func TestParseStillFlattens(t *testing.T) {
	const doc = `{"@id":"http://e/g","@graph":[{"@id":"http://e/s","http://e/p":"o"}]}`
	g := rdflibgo.NewGraph()
	if err := Parse(t.Context(), g, strings.NewReader(doc)); err != nil {
		t.Fatal(err)
	}
	if n := mustV(g.Len(t.Context())); n != 1 {
		t.Fatalf("Parse: %d triples, want 1", n)
	}
}

// The graph order is deterministic, though json-gold keeps its graphs in a
// map: default first, then by name. (Within a graph the order is json-gold's.)
func TestParseQuadStreamGraphOrderIsDeterministic(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"@graph":[`)
	for i := range 20 {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"@id":"http://e/g%02d","@graph":[{"@id":"http://e/s%d","http://e/p":"%d"}]}`, i, i, i)
	}
	b.WriteString(`,{"@id":"http://e/d","http://e/p":"x"}]}`)
	doc := b.String()
	for _, forceText := range []bool{false, true} {
		for range 10 {
			got, err := quadsOf(t, doc, func(c *config) { c.forceTextPath = forceText })
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasSuffix(got[0], "| DEFAULT") {
				t.Fatalf("default graph not first: %v", got[0])
			}
			if !slices.IsSortedFunc(got[1:], func(a, b string) int {
				return strings.Compare(a[strings.Index(a, "|"):], b[strings.Index(b, "|"):])
			}) {
				t.Fatalf("named graphs not in name order (text path %v): %v", forceText, got)
			}
		}
	}
}

// graphDocs are documents with named graphs, for the path comparison.
func graphDocs() []string {
	return []string{
		`{"@id":"http://e/g","@graph":[{"@id":"http://e/s","http://e/p":{"@id":"_:a"}},{"@id":"_:a","http://e/q":"v"}]}`,
		`{"@graph":[{"@id":"_:g","@graph":[{"@id":"_:g","http://e/p":"self"}]},{"@id":"http://e/x","http://e/r":{"@id":"_:g"}}]}`,
		// A relative graph name: ill-formed, dropped by both paths.
		`{"@id":"rel","@graph":[{"@id":"http://e/s","http://e/p":"o"}]}`,
		`{"@context":{"@base":"http://b/"},"@id":"g","@graph":[{"@id":"s","http://e/p":"o"}]}`,
		// A graph name with a character no IRI may hold.
		`{"@id":"http://e/a b","@graph":[{"@id":"http://e/s","http://e/p":"o"}]}`,
		`{"@id":"http://e/g","@graph":[{"@id":"http://e/s","http://e/p":"` + bigLiteral(40000) + `"}]}`,
	}
}

// The fast path and the text path deliver the same quads in the same
// order, for the corpus, the graph documents and seeded random documents.
func TestQuadPathsAgree(t *testing.T) {
	docs := append(corpus(), graphDocs()...)
	rng := rand.New(rand.NewPCG(92, 1))
	for range 200 {
		docs = append(docs, randomGraphDoc(rng))
	}
	variants := map[string]config{
		"default":   {},
		"strict":    {strictIRIs: true},
		"unbounded": {unbounded: true},
		"preserve":  {preserveBlankNodeIDs: true},
	}
	for i, doc := range docs {
		var parsed any
		if err := json.Unmarshal([]byte(doc), &parsed); err != nil {
			t.Fatal(err)
		}
		result, err := ld.NewJsonLdProcessor().ToRDF(parsed, ld.NewJsonLdOptions(""))
		if err != nil {
			continue // not a document json-gold converts; nothing to compare
		}
		ds, ok := result.(*ld.RDFDataset)
		if !ok {
			continue
		}
		for name, cfg := range variants {
			fast, errFast := datasetQuads(ds, cfg, false)
			text, errText := datasetQuads(ds, cfg, true)
			if (errFast == nil) != (errText == nil) {
				t.Fatalf("doc%d/%s: errors differ: fast %v, text %v\n%s", i, name, errFast, errText, doc)
			}
			if !slices.Equal(fast, text) {
				t.Fatalf("doc%d/%s: paths disagree\nfast %v\ntext %v\n%s", i, name, fast, text, doc)
			}
		}
	}
}

// randomGraphDoc builds a document mixing default and named graphs, IRI and
// blank-node graph names, blank nodes shared across graphs, and the odd
// ill-formed name.
func randomGraphDoc(rng *rand.Rand) string {
	names := []string{"http://e/g1", "http://e/g2", "_:g1", "_:g2", "urn:x:g", "rel", "http://e/b c"}
	nodes := []string{"http://e/s1", "http://e/s2", "_:a", "_:b", "_:g1"}
	node := func() string {
		var b strings.Builder
		fmt.Fprintf(&b, `{"@id":%q`, nodes[rng.IntN(len(nodes))])
		for range 1 + rng.IntN(3) {
			switch rng.IntN(3) {
			case 0:
				fmt.Fprintf(&b, `,"http://e/p%d":%q`, rng.IntN(3), fmt.Sprint(rng.IntN(5)))
			case 1:
				fmt.Fprintf(&b, `,"http://e/p%d":{"@id":%q}`, rng.IntN(3), nodes[rng.IntN(len(nodes))])
			default:
				fmt.Fprintf(&b, `,"http://e/p%d":{"http://e/q":"nested"}`, rng.IntN(3))
			}
		}
		b.WriteString("}")
		return b.String()
	}
	var b strings.Builder
	b.WriteString(`{"@graph":[`)
	for i := range 1 + rng.IntN(5) {
		if i > 0 {
			b.WriteString(",")
		}
		if rng.IntN(2) == 0 {
			b.WriteString(node())
			continue
		}
		fmt.Fprintf(&b, `{"@id":%q,"@graph":[`, names[rng.IntN(len(names))])
		for j := range 1 + rng.IntN(3) {
			if j > 0 {
				b.WriteString(",")
			}
			b.WriteString(node())
		}
		b.WriteString("]}")
	}
	b.WriteString("]}")
	return b.String()
}

func TestParseDatasetKeepsGraphs(t *testing.T) {
	const doc = `{"@graph":[
	  {"@id":"http://e/d","http://e/p":"x"},
	  {"@id":"http://e/g1","@graph":[{"@id":"http://e/s","http://e/p":"o"},{"@id":"http://e/s","http://e/p":"o2"}]},
	  {"@id":"_:g","@graph":[{"@id":"http://e/t","http://e/p":"q"}]}
	]}`
	ds := graph.NewDataset()
	if err := ParseDataset(t.Context(), ds, strings.NewReader(doc)); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if n := mustV(ds.DefaultContext().Len(ctx)); n != 1 {
		t.Errorf("default graph: %d triples, want 1", n)
	}
	if n := mustV(ds.Graph(rdflibgo.NewURIRefUnsafe("http://e/g1")).Len(ctx)); n != 2 {
		t.Errorf("ex:g1: %d triples, want 2", n)
	}
	var named int
	for c, err := range ds.Contexts(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		named++
		_ = c
	}
	if named != 2 {
		t.Errorf("%d named graphs, want 2 (an IRI and a blank node)", named)
	}
}

// A store failure stops ParseDataset and is returned.
func TestParseDatasetReportsStoreErrors(t *testing.T) {
	boom := errors.New("boom")
	err := ParseQuadStream(t.Context(), strings.NewReader(`{"@id":"http://e/g","@graph":[{"@id":"http://e/s","http://e/p":"o"}]}`),
		func(rdflibgo.Subject, rdflibgo.URIRef, rdflibgo.Term, rdflibgo.Term) error { return boom })
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
	if err := ParseQuadStream(t.Context(), strings.NewReader(`{}`), nil); !errors.Is(err, ErrNilHandler) {
		t.Fatalf("nil handler: %v", err)
	}
}

// Provenance inside a named graph reports the line of the node that
// produced the statement.
func TestParseQuadStreamProvenanceInNamedGraph(t *testing.T) {
	const doc = "{\"@id\":\"http://e/g\",\n\"@graph\":[\n{\"@id\":\"http://e/s\",\n\"http://e/p\":\"o\"}]}"
	var line int
	err := ParseQuadStream(t.Context(), strings.NewReader(doc), func(rdflibgo.Subject, rdflibgo.URIRef, rdflibgo.Term, rdflibgo.Term) error { return nil },
		WithProvenance(func(_ rdflibgo.Subject, _ rdflibgo.URIRef, _ rdflibgo.Term, l int) { line = l }))
	if err != nil {
		t.Fatal(err)
	}
	if line != 3 {
		t.Errorf("provenance line = %d, want 3", line)
	}
}

func TestParseNodesQuadStream(t *testing.T) {
	const input = `{"@id":"ex:d","ex:p":"x"}
{"@id":"ex:g","@graph":[{"@id":"ex:s","ex:p":{"@id":"_:a"}}]}
{"@id":"_:a","ex:q":"v"}
`
	ctxDoc := map[string]any{"ex": "http://example.org/"}
	type quad struct{ s, o, g rdflibgo.Term }
	var got []quad
	err := ParseNodesQuadStream(t.Context(), strings.NewReader(input), ctxDoc, func(s rdflibgo.Subject, _ rdflibgo.URIRef, o rdflibgo.Term, g rdflibgo.Term) error {
		got = append(got, quad{s, o, g})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d quads: %v", len(got), got)
	}
	var inGraph, aSubject rdflibgo.Term
	for _, q := range got {
		if q.g != nil {
			if q.g != rdflibgo.Term(rdflibgo.NewURIRefUnsafe("http://example.org/g")) {
				t.Errorf("graph = %v", q.g)
			}
			inGraph = q.o
		}
		if _, ok := q.s.(rdflibgo.BNode); ok {
			aSubject = q.s
			if q.g != nil {
				t.Errorf("_:a's own statement belongs to the default graph: %v", q)
			}
		}
	}
	if inGraph == nil || inGraph != aSubject {
		t.Errorf("_:a must be one node across lines and graphs: %v vs %v", inGraph, aSubject)
	}
	if err := ParseNodesQuadStream(t.Context(), strings.NewReader(""), nil, nil); !errors.Is(err, ErrNilHandler) {
		t.Errorf("nil handler: %v", err)
	}
	if _, err := NewNodeQuadParser(nil, nil); !errors.Is(err, ErrNilHandler) {
		t.Errorf("nil handler: %v", err)
	}
}
