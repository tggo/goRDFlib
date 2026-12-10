package sparql

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/term"
)

const dgIRI = store.DefaultGraphIRI

func dgData(t testing.TB) (*graph.Graph, map[string]*graph.Graph) {
	t.Helper()
	iri := term.NewURIRefUnsafe
	def, g1 := graph.NewGraph(), graph.NewGraph()
	def.Add(t.Context(), iri("http://example.org/s"), iri("http://example.org/p"), term.NewLiteral("default"))
	g1.Add(t.Context(), iri("http://example.org/s1"), iri("http://example.org/p"), term.NewLiteral("one"))
	return def, map[string]*graph.Graph{"http://example.org/g1": g1}
}

func dgRows(t testing.TB, def *graph.Graph, named map[string]*graph.Graph, query string) []string {
	t.Helper()
	pq, err := Parse(query)
	if err != nil {
		t.Fatalf("%v\n%s", err, query)
	}
	pq.NamedGraphs = named
	res, err := EvalQuery(def, pq, nil)
	if err != nil {
		t.Fatalf("%v\n%s", err, query)
	}
	if res.Type == "ASK" {
		return []string{fmt.Sprint(res.AskResult)}
	}
	out := renderRows(res.Bindings)
	slices.Sort(out)
	return out
}

// GRAPH <default graph IRI> reads the default graph, however the IRI is
// written, and GRAPH ?g never lists it.
func TestGraphDefaultIRIAddressesDefaultGraph(t *testing.T) {
	def, named := dgData(t)
	for name, c := range map[string]struct {
		query string
		want  []string
	}{
		"full IRI":                           {`SELECT ?o WHERE { GRAPH <` + dgIRI + `> { ?s ?p ?o } }`, []string{`o="default" `}},
		"prefixed":                           {`PREFIX d: <urn:x-rdflib:> SELECT ?o WHERE { GRAPH d:default { ?s ?p ?o } }`, []string{`o="default" `}},
		"inside GRAPH":                       {`PREFIX ex: <http://example.org/> SELECT ?o WHERE { GRAPH ex:g1 { GRAPH <` + dgIRI + `> { ?s ?p ?o } } }`, []string{`o="default" `}},
		"in EXISTS":                          {`SELECT ?o WHERE { ?s ?p ?o FILTER EXISTS { GRAPH <` + dgIRI + `> { ?s ?p ?o } } }`, []string{`o="default" `}},
		"GRAPH ?g never lists it":            {`SELECT ?g WHERE { GRAPH ?g { ?s ?p ?o } }`, []string{`g=<http://example.org/g1> `}},
		"GRAPH ?g with the IRI also written": {`SELECT ?g ?o WHERE { GRAPH ?g { ?s ?p ?o } GRAPH <` + dgIRI + `> { ?x ?y ?z } }`, []string{`g=<http://example.org/g1> o="one" `}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := dgRows(t, def, named, c.query); !slices.Equal(got, c.want) {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
	t.Run("off switch", func(t *testing.T) {
		offDefaultGraphName = true
		defer func() { offDefaultGraphName = false }()
		if got := dgRows(t, def, named, `SELECT ?o WHERE { GRAPH <`+dgIRI+`> { ?s ?p ?o } }`); len(got) != 0 {
			t.Fatalf("with the switch off the IRI is an absent graph, got %q", got)
		}
	})
}

// A dataset clause excludes the default graph, and then the IRI names no
// graph unless the dataset lists it.
func TestGraphDefaultIRIRespectsDatasetClause(t *testing.T) {
	def, named := dgData(t)
	for name, c := range map[string]struct {
		query string
		want  int
	}{
		"FROM":               {`SELECT * FROM <http://example.org/g1> WHERE { GRAPH <` + dgIRI + `> { ?s ?p ?o } }`, 0},
		"FROM NAMED":         {`SELECT * FROM NAMED <http://example.org/g1> WHERE { GRAPH <` + dgIRI + `> { ?s ?p ?o } }`, 0},
		"FROM NAMED the IRI": {`SELECT * FROM NAMED <` + dgIRI + `> WHERE { GRAPH <` + dgIRI + `> { ?s ?p ?o } }`, 0},
	} {
		t.Run(name, func(t *testing.T) {
			if got := dgRows(t, def, named, c.query); len(got) != c.want {
				t.Fatalf("got %q, want %d rows", got, c.want)
			}
		})
	}
	// A caller that built the dataset itself lists the IRI: that entry wins.
	t.Run("listed by the caller", func(t *testing.T) {
		withDefault := map[string]*graph.Graph{dgIRI: named["http://example.org/g1"]}
		got := dgRows(t, def, withDefault, `SELECT ?o WHERE { GRAPH <`+dgIRI+`> { ?s ?p ?o } }`)
		if !slices.Equal(got, []string{`o="one" `}) {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("WithoutDefaultGraphName", func(t *testing.T) {
		pq, _ := Parse(`SELECT ?o WHERE { GRAPH <` + dgIRI + `> { ?s ?p ?o } }`)
		res, err := EvalQueryContext(WithoutDefaultGraphName(t.Context()), def, pq, nil)
		if err != nil || len(res.Bindings) != 0 {
			t.Fatalf("got %v, %v; want no rows", res, err)
		}
	})
}

// In updates, the default graph is the dataset's default graph even under
// WITH, and a USING clause excludes it unless USING <it> names it.
func TestGraphDefaultIRIInUpdateWhere(t *testing.T) {
	const pre = "PREFIX ex: <http://example.org/>\nPREFIX d: <urn:x-rdflib:>\n"
	for name, c := range map[string]struct {
		update string
		inG1   int // triples in ex:g1 afterwards
		inC    int // triples in ex:c afterwards
	}{
		"plain":          {`INSERT { GRAPH ex:c { ?s ?p ?o } } WHERE { GRAPH d:default { ?s ?p ?o } }`, 1, 1},
		"full IRI":       {`INSERT { GRAPH ex:c { ?s ?p ?o } } WHERE { GRAPH <` + dgIRI + `> { ?s ?p ?o } }`, 1, 1},
		"WITH g1":        {`WITH ex:g1 INSERT { ?s ex:seen ?o } WHERE { GRAPH d:default { ?s ?p ?o } }`, 2, 0},
		"USING g1":       {`INSERT { GRAPH ex:c { ?s ?p ?o } } USING ex:g1 WHERE { GRAPH d:default { ?s ?p ?o } }`, 1, 0},
		"USING NAMED g1": {`INSERT { GRAPH ex:c { ?s ?p ?o } } USING NAMED ex:g1 WHERE { GRAPH d:default { ?s ?p ?o } }`, 1, 0},
		"USING default":  {`INSERT { GRAPH ex:c { ?s ?p ?o } } USING d:default WHERE { ?s ?p ?o }`, 1, 1},
		"DELETE WHERE":   {`DELETE WHERE { GRAPH d:default { ?s ?p ?o } }`, 1, 0},
	} {
		t.Run(name, func(t *testing.T) {
			def, named := dgData(t)
			ds := &Dataset{Default: def, NamedGraphs: named}
			if err := Update(ds, pre+c.update); err != nil {
				t.Fatal(err)
			}
			count := func(g *rdflibgo.Graph) int {
				if g == nil {
					return 0
				}
				n, _ := g.Len(t.Context())
				return n
			}
			if got := count(ds.NamedGraphs["http://example.org/g1"]); got != c.inG1 {
				t.Errorf("g1 holds %d, want %d", got, c.inG1)
			}
			if got := count(ds.NamedGraphs["http://example.org/c"]); got != c.inC {
				t.Errorf("c holds %d, want %d", got, c.inC)
			}
			if _, ok := ds.NamedGraphs[dgIRI]; ok {
				t.Error("the default graph became a named graph")
			}
		})
	}
}

// Seeded differential test: GRAPH <default IRI> { P }, written in full, as a
// prefixed name or nested in GRAPH <g>, answers exactly what P answers
// without the wrapper, for random group patterns over random data.
func TestGraphDefaultIRIMatchesUnwrappedPattern(t *testing.T) {
	rng := rand.New(rand.NewPCG(97, 3))
	subj := []string{"a", "b", "c"}
	pred := []string{"p", "q"}
	randTerm := func(vars []string) string {
		if rng.IntN(5) == 0 {
			return fmt.Sprintf("ex:%s", subj[rng.IntN(len(subj))])
		}
		return vars[rng.IntN(len(vars))]
	}
	randTriple := func() string {
		vars := []string{"?x", "?y", "?z"}
		return fmt.Sprintf("%s ex:%s %s .", randTerm(vars), pred[rng.IntN(2)], randTerm(vars))
	}
	randPattern := func() string {
		var sb strings.Builder
		for range 1 + rng.IntN(3) {
			sb.WriteString(randTriple() + " ")
		}
		switch rng.IntN(5) {
		case 0:
			sb.WriteString("OPTIONAL { " + randTriple() + " } ")
		case 1:
			sb.WriteString("FILTER NOT EXISTS { " + randTriple() + " } ")
		case 2:
			sb.WriteString("{ " + randTriple() + " } UNION { " + randTriple() + " } ")
		case 3:
			sb.WriteString("FILTER(?x != ?y) ")
		}
		return sb.String()
	}
	wrap := []func(p string) string{
		func(p string) string { return "GRAPH <" + dgIRI + "> { " + p + " }" },
		func(p string) string { return "GRAPH d:default { " + p + " }" },
		func(p string) string { return "GRAPH ex:g1 { GRAPH d:default { " + p + " } }" },
	}
	const pre = "PREFIX ex: <http://example.org/>\nPREFIX d: <urn:x-rdflib:>\n"
	nonEmpty := 0
	for i := range 300 {
		def, named := graph.NewGraph(), map[string]*graph.Graph{"http://example.org/g1": graph.NewGraph()}
		fill := func(g *graph.Graph, n int) {
			for range n {
				g.Add(t.Context(), term.NewURIRefUnsafe("http://example.org/"+subj[rng.IntN(3)]),
					term.NewURIRefUnsafe("http://example.org/"+pred[rng.IntN(2)]),
					term.NewURIRefUnsafe("http://example.org/"+subj[rng.IntN(3)]))
			}
		}
		fill(def, 4+rng.IntN(8))
		fill(named["http://example.org/g1"], 1+rng.IntN(6)) // g1 exists, and holds other data
		p := randPattern()
		plain := dgRows(t, def, named, pre+"SELECT * WHERE { "+p+" }")
		if len(plain) > 0 {
			nonEmpty++
		}
		for w, f := range wrap {
			got := dgRows(t, def, named, pre+"SELECT * WHERE { "+f(p)+" }")
			if !slices.Equal(plain, got) {
				t.Fatalf("case %d, wrapper %d: wrapped answers differ\npattern: %s\nplain:   %q\nwrapped: %q", i, w, p, plain, got)
			}
		}
	}
	if nonEmpty < 100 {
		t.Fatalf("only %d of 300 patterns matched anything: the generator proves little", nonEmpty)
	}
}
