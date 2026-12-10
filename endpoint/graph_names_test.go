package endpoint_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/tggo/goRDFlib/endpoint"
	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/term"
)

// A relative GRAPH IRI is resolved against the service base wherever it
// stands in a request: also inside a sub-SELECT, which has a prologue of its
// own and used to name the bare "g1".
func TestRelativeGraphIRIsInSubqueries(t *testing.T) {
	const sub = `{ SELECT * WHERE { GRAPH <g1> { ?s ?p ?o } } }`
	t.Run("query", func(t *testing.T) {
		ts, _ := serve(t, fixture(), endpoint.WithBaseIRI(ex))
		r := get(t, ts.URL, url.Values{"query": {`ASK { ` + sub + ` }`}})
		if !askResult(t, r) {
			t.Fatal("GRAPH <g1> in a sub-SELECT did not resolve against the service base")
		}
	})
	for name, upd := range map[string]string{
		"subquery":           `INSERT { GRAPH <c> { ?s ?p ?o } } WHERE { ` + sub + ` }`,
		"subquery in EXISTS": `INSERT { GRAPH <c> { <a:s> <a:p> <a:o> } } WHERE { FILTER EXISTS { ` + sub + ` } }`,
		"direct":             `INSERT { GRAPH <c> { ?s ?p ?o } } WHERE { GRAPH <g1> { ?s ?p ?o } }`,
	} {
		t.Run("update "+name, func(t *testing.T) {
			ds := fixture()
			ts, _ := serve(t, ds, endpoint.WithBaseIRI(ex))
			wantStatus(t, postUpdate(t, ts.URL, upd), http.StatusNoContent)
			if n := namedGraphLen(t, ds, ex+"c"); n != 1 {
				t.Fatalf("<%sc> holds %d triples, want 1: GRAPH <g1> did not resolve against the service base", ex, n)
			}
		})
	}
}

// GRAPH <urn:x-rdflib:default> in a WHERE clause addresses the default graph,
// as it does in FROM, USING, INSERT DATA and the graph management operations.
func TestDefaultGraphIRIInWhere(t *testing.T) {
	const dg = store.DefaultGraphIRI
	t.Run("query", func(t *testing.T) {
		ts, _ := serve(t, fixture())
		r := get(t, ts.URL, url.Values{"query": {`SELECT ?o WHERE { GRAPH <` + dg + `> { ?s ?p ?o } }`}}, "Accept", "text/csv")
		wantStatus(t, r, http.StatusOK)
		if !strings.Contains(r.body, "default") || strings.Contains(r.body, "one") {
			t.Fatalf("GRAPH <default> did not select the default graph: %s", r.body)
		}
	})
	t.Run("query without the IRI does not see the default graph as named", func(t *testing.T) {
		ts, _ := serve(t, fixture())
		r := get(t, ts.URL, url.Values{"query": {`SELECT ?g WHERE { GRAPH ?g { ?s ?p ?o } }`}}, "Accept", "text/csv")
		if strings.Contains(r.body, dg) {
			t.Fatalf("GRAPH ?g ranges over the default graph: %s", r.body)
		}
	})
	t.Run("query with FROM NAMED keeps the dataset", func(t *testing.T) {
		ts, _ := serve(t, fixture())
		r := get(t, ts.URL, url.Values{"query": {`SELECT ?o FROM NAMED <` + ex + `g1> WHERE { GRAPH <` + dg + `> { ?s ?p ?o } }`}}, "Accept", "text/csv")
		wantStatus(t, r, http.StatusOK)
		if strings.Contains(r.body, "default") {
			t.Fatalf("the default graph is outside the FROM NAMED dataset: %s", r.body)
		}
	})
	t.Run("prefixed form", func(t *testing.T) {
		ts, _ := serve(t, fixture())
		r := get(t, ts.URL, url.Values{"query": {`PREFIX d: <urn:x-rdflib:> SELECT ?o WHERE { GRAPH d:default { ?s ?p ?o } }`}}, "Accept", "text/csv")
		wantStatus(t, r, http.StatusOK)
		if !strings.Contains(r.body, "default") {
			t.Fatalf("a prefixed default graph IRI did not select the default graph: %s", r.body)
		}
	})
	t.Run("default-graph-uri excludes it", func(t *testing.T) {
		ts, _ := serve(t, fixture())
		r := get(t, ts.URL, url.Values{"query": {`SELECT ?o WHERE { GRAPH <` + dg + `> { ?s ?p ?o } }`}, "default-graph-uri": {ex + "g1"}}, "Accept", "text/csv")
		wantStatus(t, r, http.StatusOK)
		if strings.Contains(r.body, "default") || strings.Contains(r.body, "one") {
			t.Fatalf("the default graph is outside the protocol dataset: %s", r.body)
		}
	})
	t.Run("update", func(t *testing.T) {
		ds := fixture()
		ts, _ := serve(t, ds)
		wantStatus(t, postUpdate(t, ts.URL, `INSERT { GRAPH <`+ex+`copy> { ?s ?p ?o } } WHERE { GRAPH <`+dg+`> { ?s ?p ?o } }`), http.StatusNoContent)
		if n := namedGraphLen(t, ds, ex+"copy"); n != 1 {
			t.Fatalf("copy holds %d triples, want 1 (the default graph's)", n)
		}
		if _, ok := ds.NamedGraphs[dg]; ok {
			t.Fatal("the default graph alias leaked into the dataset")
		}
	})
	t.Run("update with WITH reads the service's default graph", func(t *testing.T) {
		ds := fixture()
		ts, _ := serve(t, ds)
		wantStatus(t, postUpdate(t, ts.URL, `WITH <`+ex+`g1> INSERT { ?s <`+ex+`seen> ?o } WHERE { GRAPH <`+dg+`> { ?s ?p ?o } }`), http.StatusNoContent)
		if n := namedGraphLen(t, ds, ex+"g1"); n != 2 {
			t.Fatalf("g1 holds %d triples, want 2", n)
		}
	})
	t.Run("store backend", func(t *testing.T) {
		d := graph.NewDataset()
		d.DefaultContext().Add(t.Context(), iri(ex+"s"), iri(ex+"p"), term.NewLiteral("default"))
		ts := httptestServer(t, endpoint.NewForStore(d))
		if !askResult(t, get(t, ts, url.Values{"query": {`ASK { GRAPH <` + dg + `> { ?s ?p "default" } }`}})) {
			t.Fatal("GRAPH <default> did not select the default graph of a store-backed service")
		}
	})
}

// SPARQL 1.1 Protocol §2.2.3: using-graph-uri / using-named-graph-uri with a
// USING, USING NAMED or WITH clause is an error, for every update form and
// whichever graph WITH names, the default graph's IRI included (it used to
// be dropped before the check, and the update ran).
func TestUsingParametersConflictWithDatasetClauses(t *testing.T) {
	params := map[string]string{
		"using-graph-uri":       "?using-graph-uri=" + url.QueryEscape(ex+"g1"),
		"using-named-graph-uri": "?using-named-graph-uri=" + url.QueryEscape(ex+"g1"),
	}
	updates := map[string]string{
		"WITH":                                `WITH <` + ex + `g1> DELETE { ?s ?p ?o } WHERE { ?s ?p ?o }`,
		"WITH the default graph":              `WITH <` + store.DefaultGraphIRI + `> DELETE { ?s ?p ?o } WHERE { ?s ?p ?o }`,
		"WITH DELETE WHERE":                   `WITH <` + ex + `g1> DELETE WHERE { ?s ?p ?o }`,
		"WITH the default graph DELETE WHERE": `WITH <` + store.DefaultGraphIRI + `> DELETE WHERE { ?s ?p ?o }`,
		"WITH insert only":                    `WITH <` + ex + `g1> INSERT { ?s <` + ex + `q> ?o } WHERE { ?s ?p ?o }`,
		"USING":                               `DELETE { ?s ?p ?o } USING <` + ex + `g1> WHERE { ?s ?p ?o }`,
		"USING NAMED":                         `INSERT { ?s <` + ex + `q> ?o } USING NAMED <` + ex + `g1> WHERE { GRAPH ?g { ?s ?p ?o } }`,
		"USING the default graph":             `DELETE { ?s ?p ?o } USING <` + store.DefaultGraphIRI + `> WHERE { ?s ?p ?o }`,
		"second operation":                    `INSERT DATA { <` + ex + `a> <` + ex + `b> 1 } ; WITH <` + ex + `g1> DELETE { ?s ?p ?o } WHERE { ?s ?p ?o }`,
	}
	for pn, q := range params {
		for un, upd := range updates {
			t.Run(pn+" "+un, func(t *testing.T) {
				ds := fixture()
				ts, _ := serve(t, ds)
				r := postUpdate(t, ts.URL+q, upd)
				wantStatus(t, r, http.StatusBadRequest)
				if !strings.Contains(r.body, "§2.2.3") {
					t.Errorf("body %q does not cite §2.2.3", r.body)
				}
				if n, _ := ds.Default.Len(t.Context()); n != 1 {
					t.Errorf("default graph holds %d triples, want 1: a rejected update ran", n)
				}
				if _, ok := ds.NamedGraphs[ex+"q"]; ok || mustV(ds.NamedGraphs[ex+"g1"].Len(t.Context())) != 1 {
					t.Error("a rejected update changed g1")
				}
			})
		}
	}
	// Forms with no WITH or USING take the parameters as their dataset.
	for name, upd := range map[string]string{
		"DELETE WHERE":  `DELETE WHERE { ?s ?p ?o }`,
		"DELETE/INSERT": `DELETE { ?s ?p ?o } INSERT { ?s <` + ex + `q> ?o } WHERE { ?s ?p ?o }`,
		"INSERT DATA":   `INSERT DATA { <` + ex + `a> <` + ex + `b> 1 }`,
		"CLEAR":         `CLEAR SILENT GRAPH <` + ex + `none>`,
	} {
		t.Run("allowed "+name, func(t *testing.T) {
			ts, _ := serve(t, fixture())
			wantStatus(t, postUpdate(t, ts.URL+params["using-graph-uri"], upd), http.StatusNoContent)
		})
	}
}
