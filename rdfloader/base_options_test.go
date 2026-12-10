package rdfloader_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/nq"
	"github.com/tggo/goRDFlib/rdfloader"
	"github.com/tggo/goRDFlib/term"
)

// A relative IRI resolves against where the document was fetched from: the
// file:// URL of a file, the (final) URL of an HTTP response.
func TestLoadResolvesRelativeIRIsAgainstRetrievalURI(t *testing.T) {
	formats := []struct{ ext, mime, data string }{
		{".ttl", "text/turtle", `<s> <p> <o> .`},
		{".trig", "application/trig", `<g> { <s> <p> <o> . }`},
		{".rdf", "application/rdf+xml", `<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#"><rdf:Description rdf:about="s"><p xmlns="http://example.org/vocab#" rdf:resource="o"/></rdf:Description></rdf:RDF>`},
		{".jsonld", "application/ld+json", `{"@id":"s","http://example.org/vocab#p":{"@id":"o"}}`},
	}
	for _, f := range formats {
		t.Run(f.ext, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "doc"+f.ext)
			if err := os.WriteFile(path, []byte(f.data), 0o600); err != nil {
				t.Fatal(err)
			}
			g := graph.NewGraph()
			if err := rdfloader.DefaultLoader().Load(context.Background(), g, "file://"+path); err != nil {
				t.Fatal(err)
			}
			wantS := term.NewURIRefUnsafe("file://" + filepath.ToSlash(dir) + "/s")
			if n := countSubject(t, g, wantS); n == 0 {
				t.Errorf("file: no triple with subject %s; graph holds %d triples", wantS.N3(), mustLen(t, g))
			}

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/start" {
					http.Redirect(w, r, "/dir/final", http.StatusFound)
					return
				}
				w.Header().Set("Content-Type", f.mime)
				_, _ = w.Write([]byte(f.data))
			}))
			defer srv.Close()
			g = graph.NewGraph()
			if err := rdfloader.DefaultLoader().Load(context.Background(), g, srv.URL+"/start"); err != nil {
				t.Fatal(err)
			}
			wantS = term.NewURIRefUnsafe(srv.URL + "/dir/s")
			if n := countSubject(t, g, wantS); n == 0 {
				t.Errorf("http: no triple with subject %s; graph holds %d triples", wantS.N3(), mustLen(t, g))
			}
		})
	}
}

func countSubject(t *testing.T, g *graph.Graph, s term.Subject) int {
	t.Helper()
	n := 0
	for tr, err := range g.Triples(context.Background(), s, nil, nil) {
		if err != nil {
			t.Fatal(err)
		}
		_ = tr
		n++
	}
	return n
}

func mustLen(t *testing.T, g *graph.Graph) int {
	t.Helper()
	n, err := g.Len(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// WithUnboundedLines reaches JSON-LD, whose expansion runs through N-Quads
// lines: a literal past the default cap loads only with it.
func TestLoadUnboundedLinesReachesJSONLD(t *testing.T) {
	doc := `{"@id":"http://example.org/s","http://example.org/p":"` + strings.Repeat("x", 100000) + `"}`
	path := filepath.Join(t.TempDir(), "big.jsonld")
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	err := rdfloader.DefaultLoader().Load(context.Background(), graph.NewGraph(), path)
	if !errors.Is(err, nq.ErrLineTooLong) {
		t.Fatalf("default loader: err = %v, want nq.ErrLineTooLong", err)
	}
	g := graph.NewGraph()
	if err := rdfloader.DefaultLoader(rdfloader.WithUnboundedLines()).Load(context.Background(), g, path); err != nil {
		t.Fatalf("unbounded: %v", err)
	}
	if mustLen(t, g) != 1 {
		t.Errorf("want 1 triple, got %d", mustLen(t, g))
	}
}

type failingBody struct{}

func (failingBody) Read([]byte) (int, error) { return 0, errors.New("connection reset") }
func (failingBody) Close() error             { return nil }

type bodyTransport struct{}

func (bodyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: failingBody{}, Request: r}, nil
}

// A read error while sniffing the format is reported as itself, not as an
// empty file or an undetectable format.
func TestLoadSniffReadErrorIsReported(t *testing.T) {
	t.Run("http", func(t *testing.T) {
		l := rdfloader.DefaultLoader(rdfloader.WithHTTPClient(&http.Client{Transport: bodyTransport{}}))
		err := l.Load(context.Background(), graph.NewGraph(), "http://example.org/data")
		if err == nil || !strings.Contains(err.Error(), "connection reset") {
			t.Fatalf("err = %v, want the read error", err)
		}
	})
	t.Run("file", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "noext") // reading a directory fails with EISDIR
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		err := rdfloader.DefaultLoader().Load(context.Background(), graph.NewGraph(), dir)
		if err == nil || strings.Contains(err.Error(), "empty file") {
			t.Fatalf("err = %v, want the read error, not %q", err, "empty file")
		}
		var pe *os.PathError
		if !errors.As(err, &pe) {
			t.Errorf("err = %v does not wrap the *os.PathError", err)
		}
	})
}

