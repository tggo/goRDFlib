package sparql

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/turtle"
)

// unreachableStore hides the optional interfaces of the store it embeds, so
// paths are traversed locally and no answer is cached.
type unreachableStore struct{ store.Store }

func reachGraphOf(t *testing.T, data string) *graph.Graph {
	t.Helper()
	g := graph.NewGraph()
	if err := turtle.Parse(t.Context(), g, strings.NewReader("@prefix ex: <http://example.org/> .\n"+data)); err != nil {
		t.Fatal(err)
	}
	return g
}

// reachRows evaluates a query and returns its rows, sorted, with every term
// in N3 and the example namespace cut.
func reachRows(t *testing.T, g *graph.Graph, named map[string]*graph.Graph, q string) []string {
	t.Helper()
	pq, err := Parse("PREFIX ex: <http://example.org/>\n" + q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	pq.NamedGraphs = named
	res, err := EvalQuery(g, pq, nil)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	if res.Type == "ASK" {
		return []string{fmt.Sprint(res.AskResult)}
	}
	rows := make([]string, 0, len(res.Bindings))
	for _, b := range res.Bindings {
		row := make([]string, 0, len(b))
		for v, val := range b {
			row = append(row, v+"="+strings.NewReplacer("<http://example.org/", "", ">", "").Replace(val.N3()))
		}
		slices.Sort(row)
		rows = append(rows, strings.Join(row, " "))
	}
	slices.Sort(rows)
	return rows
}

// A path inside GRAPH is evaluated over that graph (§18.6). The graphs of a
// dataset usually are graphs with stores of their own and the same
// identifier, and one was answered from another's data.
func TestPathsAnswerFromTheirOwnGraph(t *testing.T) {
	def := reachGraphOf(t, `ex:a ex:p ex:d .`)
	named := map[string]*graph.Graph{
		"http://example.org/g1": reachGraphOf(t, `ex:a ex:p ex:b . ex:y1 ex:p ex:z .`),
		"http://example.org/g2": reachGraphOf(t, `ex:a ex:p ex:c . ex:y2 ex:p ex:z .`),
	}
	for _, tc := range []struct {
		name, q string
		want    []string
	}{
		{"GRAPH ?g, one or more", `SELECT ?g ?o { GRAPH ?g { ex:a ex:p+ ?o } }`, []string{"g=g1 o=b", "g=g2 o=c"}},
		{"GRAPH ?g, zero or more", `SELECT ?g ?o { GRAPH ?g { ex:a ex:p* ?o } }`,
			[]string{"g=g1 o=a", "g=g1 o=b", "g=g2 o=a", "g=g2 o=c"}},
		{"GRAPH ?g, object bound", `SELECT ?g ?s { GRAPH ?g { ?s ex:p+ ex:z } }`, []string{"g=g1 s=y1", "g=g2 s=y2"}},
		{"GRAPH ?g, both ends bound", `SELECT ?g { GRAPH ?g { ex:a ex:p+ ex:c } }`, []string{"g=g2"}},
		{"default and named graph", `SELECT ?x ?y { ex:a ex:p+ ?x . GRAPH ex:g1 { ex:a ex:p+ ?y } }`, []string{"x=d y=b"}},
		{"UNION", `SELECT ?o { { GRAPH ex:g1 { ex:a ex:p+ ?o } } UNION { GRAPH ex:g2 { ex:a ex:p+ ?o } } }`, []string{"o=b", "o=c"}},
		{"EXISTS", `SELECT ?o { ex:a ex:p+ ?o FILTER EXISTS { GRAPH ex:g2 { ex:a ex:p+ ex:c } } }`, []string{"o=d"}},
		{"NOT EXISTS", `SELECT ?o { ex:a ex:p+ ?o FILTER NOT EXISTS { GRAPH ex:g2 { ex:a ex:p+ ?o } } }`, []string{"o=d"}},
		{"FROM and FROM NAMED", `SELECT ?x ?y FROM ex:g1 FROM NAMED ex:g2 { ex:a ex:p+ ?x . GRAPH ex:g2 { ex:a ex:p+ ?y } }`,
			[]string{"x=b y=c"}},
		{"ASK", `ASK { ex:a ex:p+ ex:d . GRAPH ex:g1 { ex:a ex:p+ ex:b } }`, []string{"true"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := reachRows(t, def, named, tc.q); !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// The named graphs an update creates are such graphs too.
func TestPathsAnswerFromTheirOwnGraphAfterUpdate(t *testing.T) {
	ds := &Dataset{Default: graph.NewGraph(), NamedGraphs: map[string]*graph.Graph{}}
	if err := Update(ds, `PREFIX ex: <http://example.org/>
INSERT DATA { GRAPH ex:g1 { ex:a ex:p ex:b } GRAPH ex:g2 { ex:a ex:p ex:c } }`); err != nil {
		t.Fatal(err)
	}
	got := reachRows(t, ds.Default, ds.NamedGraphs, `SELECT ?g ?o { GRAPH ?g { ex:a ex:p+ ?o } }`)
	if want := []string{"g=g1 o=b", "g=g2 o=c"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// Random queries with paths in several graphs, from fixed seeds: the rows must
// be the same over stores that are asked for reachability, and whose answers
// are cached, and over the same stores with that turned off.
func TestPathsOverSeveralGraphsMatchLocalTraversal(t *testing.T) {
	n := uint64(1000)
	if testing.Short() {
		n = 200
	}
	nonEmpty := 0
	for seed := range n {
		r := rand.New(rand.NewPCG(20261203, seed))
		pick := func(xs ...string) string { return xs[r.IntN(len(xs))] }
		node := func() string { return fmt.Sprintf("ex:n%d", r.IntN(4)) }

		// build returns a graph of its own, and the same one with no pushdown.
		build := func() (cached, local *graph.Graph) {
			var sb strings.Builder
			for range 2 + r.IntN(6) {
				fmt.Fprintf(&sb, "%s ex:p%d %s .\n", node(), r.IntN(2), pick(node(), node(), node(), `"x"`))
			}
			cached = reachGraphOf(t, sb.String())
			return cached, graph.NewGraph(graph.WithStore(unreachableStore{cached.Store()}))
		}
		def, defLocal := build()
		named, namedLocal := map[string]*graph.Graph{}, map[string]*graph.Graph{}
		for i := range 3 {
			iri := fmt.Sprintf("http://example.org/g%d", i)
			named[iri], namedLocal[iri] = build()
		}

		path := func() string {
			return pick("ex:p0+", "ex:p0*", "ex:p1+", "^ex:p0+", "(ex:p0|ex:p1)+", "(ex:p0|ex:p1)*", "!(ex:p1)+", "ex:p1/ex:p0*")
		}
		end := func() string { return pick("?x", "?y", node(), node()) }
		pattern := func() string { return end() + " " + path() + " " + end() + " . " }
		group := func() string {
			switch r.IntN(3) {
			case 0:
				return pattern()
			case 1:
				return "GRAPH ?g { " + pattern() + "} "
			}
			return "GRAPH " + pick("ex:g0", "ex:g1", "ex:g2") + " { " + pattern() + "} "
		}
		body := group()
		for range 1 + r.IntN(2) {
			switch r.IntN(6) {
			case 0:
				body = "{ " + body + "} UNION { " + group() + "} "
			case 1:
				body += "OPTIONAL { " + group() + "} "
			case 2:
				body += "MINUS { " + group() + "} "
			case 3:
				body += "FILTER " + pick("", "NOT ") + "EXISTS { " + group() + "} "
			default:
				body += group()
			}
		}
		from := pick("", "", "", "FROM ex:g0 FROM NAMED ex:g1 FROM NAMED ex:g2 ")
		q := "SELECT * " + from + "{ " + body + "}"

		got, want := reachRows(t, def, named, q), reachRows(t, defLocal, namedLocal, q)
		if !slices.Equal(got, want) {
			t.Errorf("seed %d: %s\ncached %v\nlocal  %v", seed, q, got, want)
		}
		if len(want) > 0 {
			nonEmpty++
		}
	}
	t.Logf("%d of %d queries have rows", nonEmpty, n)
	if nonEmpty < int(n)/4 {
		t.Error("the generator no longer writes queries with rows")
	}
}
