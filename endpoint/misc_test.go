package endpoint_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/tggo/goRDFlib/endpoint"
	"github.com/tggo/goRDFlib/sparql"
	"github.com/tggo/goRDFlib/store"
)

// A graph named by a request IRI that is not an IRI was stored and made the
// next CONSTRUCT fail with 500.
func TestDirectGraphIRIMustBeValid(t *testing.T) {
	ds := fixture()
	h := endpoint.New(ds)
	ts := httptest.NewServer(h.GraphStoreHandler())
	defer ts.Close()
	// Go's client escapes "|", so the request is written by hand.
	conn, err := net.Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	body := `<http://example.org/s> <http://example.org/p> "x" .`
	fmt.Fprintf(conn, "PUT /rdf-graphs/a|b HTTP/1.1\r\nHost: example.org\r\nContent-Type: text/turtle\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(body), body)
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
	for name := range ds.NamedGraphs {
		if strings.Contains(name, "|") {
			t.Fatalf("graph %q was stored", name)
		}
	}
}

func namedGraphLen(t *testing.T, ds *sparql.Dataset, name string) int {
	t.Helper()
	g, ok := ds.NamedGraphs[name]
	if !ok {
		return -1
	}
	n, err := g.Len(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// INSERT DATA { GRAPH <g1> } named the graph "g1" when the update had no BASE.
func TestRelativeGraphNameInUpdateIsResolved(t *testing.T) {
	ds := fixture()
	ts, _ := serve(t, ds, endpoint.WithBaseIRI("http://example.org/base/"))
	r := postUpdate(t, ts.URL, `INSERT DATA { GRAPH <rel> { <http://example.org/a> <http://example.org/b> <http://example.org/c> } }`)
	wantStatus(t, r, http.StatusNoContent)
	if _, bare := ds.NamedGraphs["rel"]; bare {
		t.Fatal(`graph stored under the bare name "rel"`)
	}
	if n := namedGraphLen(t, ds, "http://example.org/base/rel"); n != 1 {
		t.Fatalf("resolved graph holds %d triples, want 1", n)
	}
}

// The default graph's own IRI must mean the default graph in every update
// form, or INSERT writes one place and DELETE looks in another.
func TestDefaultGraphIRIInUpdates(t *testing.T) {
	const dg = store.DefaultGraphIRI
	t.Run("insert data and delete data", func(t *testing.T) {
		ds := fixture()
		ts, _ := serve(t, ds)
		wantStatus(t, postUpdate(t, ts.URL, `INSERT DATA { GRAPH <`+dg+`> { <http://example.org/a> <http://example.org/b> <http://example.org/c> } }`), 204)
		if _, ok := ds.NamedGraphs[dg]; ok {
			t.Fatal("INSERT DATA created a named graph called the default graph's IRI")
		}
		if n, _ := ds.Default.Len(context.Background()); n != 2 {
			t.Fatalf("default graph holds %d triples, want 2", n)
		}
		wantStatus(t, postUpdate(t, ts.URL, `DELETE DATA { GRAPH <`+dg+`> { <http://example.org/a> <http://example.org/b> <http://example.org/c> } }`), 204)
		if n, _ := ds.Default.Len(context.Background()); n != 1 {
			t.Fatalf("default graph holds %d triples after DELETE DATA, want 1", n)
		}
	})
	t.Run("using-graph-uri", func(t *testing.T) {
		ds := fixture()
		ts, _ := serve(t, ds)
		form := url.Values{
			"update":          {`INSERT { GRAPH <http://example.org/copy> { ?s ?p ?o } } WHERE { ?s ?p ?o }`},
			"using-graph-uri": {dg},
		}
		wantStatus(t, postForm(t, ts.URL, form), 204)
		if n := namedGraphLen(t, ds, "http://example.org/copy"); n != 1 {
			t.Fatalf("copy holds %d triples, want 1 (the default graph's)", n)
		}
		if _, ok := ds.NamedGraphs[dg]; ok {
			t.Fatal("the default graph alias leaked into the dataset")
		}
	})
	t.Run("graph management", func(t *testing.T) {
		ds := fixture()
		ts, _ := serve(t, ds)
		wantStatus(t, postUpdate(t, ts.URL, `CLEAR GRAPH <`+dg+`>`), 204)
		if n, _ := ds.Default.Len(context.Background()); n != 0 {
			t.Fatalf("default graph holds %d triples after CLEAR, want 0", n)
		}
	})
}

// The hook must be able to tell why a request failed.
func TestHookErrorsKeepTheirSentinels(t *testing.T) {
	var mu sync.Mutex
	var errs []error
	hook := endpoint.WithRequestHook(func(_ *http.Request, info endpoint.RequestInfo) {
		mu.Lock()
		defer mu.Unlock()
		errs = append(errs, info.Err)
	})
	last := func() error {
		mu.Lock()
		defer mu.Unlock()
		return errs[len(errs)-1]
	}
	t.Run("rejected update", func(t *testing.T) {
		ts, _ := serve(t, fixture(), hook)
		r := postUpdate(t, ts.URL, `MOVE <http://example.org/nope> TO <http://example.org/x>`)
		wantStatus(t, r, http.StatusBadRequest)
		if !errors.Is(last(), sparql.ErrUpdateRejected) {
			t.Fatalf("hook error %v does not wrap sparql.ErrUpdateRejected", last())
		}
	})
	t.Run("remote JSON-LD context", func(t *testing.T) {
		h := endpoint.New(fixture(), hook)
		base := httptestServer(t, h.GraphStoreHandler())
		body := `{"@context":"http://example.org/ctx.jsonld","@id":"http://example.org/s","http://example.org/p":"x"}`
		r := do(t, newReq(t, http.MethodPut, base+"/?graph="+url.QueryEscape("http://example.org/g"), "application/ld+json", body))
		wantStatus(t, r, http.StatusBadRequest)
		if !errors.Is(last(), endpoint.ErrRemoteContext) {
			t.Fatalf("hook error %v does not wrap ErrRemoteContext", last())
		}
	})
}

func TestFormPostCharset(t *testing.T) {
	ts, _ := serve(t, fixture())
	body := url.Values{"query": {"ASK {}"}}.Encode()
	r := do(t, newReq(t, http.MethodPost, ts.URL, "application/x-www-form-urlencoded; charset=iso-8859-1", body))
	wantStatus(t, r, http.StatusUnsupportedMediaType)
	r = do(t, newReq(t, http.MethodPost, ts.URL, "application/x-www-form-urlencoded; charset=UTF-8", body))
	wantStatus(t, r, http.StatusOK)
}

func TestReadWriteRefuseADoneContext(t *testing.T) {
	h := endpoint.New(fixture())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ran := false
	if err := h.Read(ctx, func() { ran = true }); !errors.Is(err, context.Canceled) || ran {
		t.Fatalf("Read with a done context: err %v, ran %v", err, ran)
	}
	if err := h.Write(ctx, func() { ran = true }); !errors.Is(err, context.Canceled) || ran {
		t.Fatalf("Write with a done context: err %v, ran %v", err, ran)
	}
}

// A handler that only answers queries must not advertise updates.
func TestQueryHandlerServiceDescriptionHasNoUpdate(t *testing.T) {
	h := endpoint.New(fixture())
	desc := func(hh http.Handler) string {
		ts := httptestServer(t, hh)
		r := do(t, newReq(t, http.MethodGet, ts, "", "", "Accept", "application/n-triples"))
		wantStatus(t, r, http.StatusOK)
		return r.body
	}
	if !strings.Contains(desc(h), "SPARQL11Update") {
		t.Fatal("the full handler should advertise SPARQL11Update")
	}
	if strings.Contains(desc(h.QueryHandler()), "SPARQL11Update") {
		t.Fatal("QueryHandler advertises SPARQL11Update")
	}
}
