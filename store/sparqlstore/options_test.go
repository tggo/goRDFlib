package sparqlstore_test

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tggo/goRDFlib/store/sparqlstore"
	"github.com/tggo/goRDFlib/term"
)

func slowServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// WithTimeout used to write into the caller's client, and to panic without
// one; the timeout also depended on the order of the options.
func TestWithTimeoutDoesNotTouchTheCallersClient(t *testing.T) {
	srv := slowServer(t)
	for name, order := range map[string]func(*http.Client) []sparqlstore.Option{
		"client first": func(c *http.Client) []sparqlstore.Option {
			return []sparqlstore.Option{sparqlstore.WithHTTPClient(c), sparqlstore.WithTimeout(50 * time.Millisecond)}
		},
		"timeout first": func(c *http.Client) []sparqlstore.Option {
			return []sparqlstore.Option{sparqlstore.WithTimeout(50 * time.Millisecond), sparqlstore.WithHTTPClient(c)}
		},
	} {
		t.Run(name, func(t *testing.T) {
			custom := &http.Client{}
			st := sparqlstore.New(srv.URL, order(custom)...)
			if custom.Timeout != 0 {
				t.Errorf("the caller's client now has Timeout %v", custom.Timeout)
			}
			start := time.Now()
			_, err := st.Len(t.Context(), nil)
			if err == nil || time.Since(start) > time.Second {
				t.Errorf("Len = %v after %v; want a timeout error within 50ms", err, time.Since(start))
			}
		})
	}
}

func TestWithTimeoutOnANilClient(t *testing.T) {
	srv := slowServer(t)
	st := sparqlstore.New(srv.URL, sparqlstore.WithHTTPClient(nil), sparqlstore.WithTimeout(50*time.Millisecond))
	if _, err := st.Len(t.Context(), nil); err == nil {
		t.Error("want a timeout error")
	}
}

// A 2xx answer with a body must be read to its end, or the connection is
// dropped instead of reused: three updates used to open three connections.
func TestUpdateReusesTheConnectionAfterABigBody(t *testing.T) {
	var conns atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Write(bytes.Repeat([]byte("x"), 256<<10))
	}))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()

	st := sparqlstore.New(srv.URL, sparqlstore.WithUpdate(srv.URL))
	tr := term.Triple{Subject: term.NewURIRefUnsafe("http://example.org/s"), Predicate: term.NewURIRefUnsafe("http://example.org/p"), Object: term.NewLiteral("o")}
	for range 3 {
		if err := st.Add(t.Context(), tr, nil); err != nil {
			t.Fatal(err)
		}
	}
	if n := conns.Load(); n != 1 {
		t.Errorf("%d connections for 3 updates, want 1", n)
	}
}
