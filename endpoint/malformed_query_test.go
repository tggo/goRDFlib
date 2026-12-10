package endpoint_test

import (
	"context"
	"net/http"
	"net/url"
	"testing"
)

// A malformed URL query is a 400, never a request whose bad parameter reads
// as absent: DELETE ?default&graph=%ZZ used to clear the default graph, and a
// bad default-graph-uri or using-graph-uri lifted the dataset restriction.
func TestMalformedURLQueryIsRejected(t *testing.T) {
	ds := fixture()
	ts, _ := serve(t, ds)
	for _, tc := range []struct{ method, query, ct, body string }{
		{http.MethodDelete, "default&graph=http://example.org/%ZZ", "", ""},
		{http.MethodGet, "query=ASK%7B%7D&default-graph-uri=http://example.org/%ZZ", "", ""},
		{http.MethodPost, "using-graph-uri=http://example.org/%ZZ", "application/sparql-update", "DELETE WHERE { ?s ?p ?o }"},
	} {
		r := do(t, newReq(t, tc.method, ts.URL+"?"+tc.query, tc.ct, tc.body))
		wantStatus(t, r, http.StatusBadRequest)
	}
	if n, _ := ds.Default.Len(context.Background()); n != 1 {
		t.Fatalf("default graph holds %d triples after rejected requests, want 1", n)
	}
}

// using-graph-uri restricts what DELETE WHERE matches (SPARQL 1.1 Protocol
// §2.2.3): a pattern matching only the default graph deletes nothing when
// the dataset is g1. It used to be ignored, so the default graph was emptied.
func TestDeleteWhereHonoursUsingGraphURI(t *testing.T) {
	ds := fixture()
	ts, _ := serve(t, ds)
	r := postUpdate(t, ts.URL+"?using-graph-uri="+url.QueryEscape(ex+"g1"), `DELETE WHERE { ?s ?p "default" }`)
	wantStatus(t, r, http.StatusNoContent)
	if n, _ := ds.Default.Len(context.Background()); n != 1 {
		t.Fatalf("default graph holds %d triples, want 1: DELETE WHERE matched outside the using-graph-uri dataset", n)
	}
}
