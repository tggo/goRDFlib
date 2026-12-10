package sparqlstore_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/tggo/goRDFlib/store/sparqlstore"
	"github.com/tggo/goRDFlib/term"
)

// A term that is not a SPARQL term of its kind must be refused before any
// request is sent: spliced into the text it would end the pattern and add
// operations of its own.
func TestHostileTermsAreRefusedBeforeSending(t *testing.T) {
	var requests atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()
	st := sparqlstore.New(ts.URL+"/query", sparqlstore.WithUpdate(ts.URL+"/update"))

	s := term.NewURIRefUnsafe("http://example.org/s")
	p := term.NewURIRefUnsafe("http://example.org/p")
	o := term.NewURIRefUnsafe("http://example.org/o")
	evilB := term.NewBNode("x } ; DROP ALL ; INSERT DATA { <a> <b> <c>")
	evilV := term.Variable{Name: "x } ; DROP ALL ; #"}
	evilIRI := term.NewURIRefUnsafe("http://e.org/> } ; DROP ALL ; INSERT DATA { <a")
	ctx := t.Context()

	cases := map[string]func() error{
		"add bnode subject":   func() error { return st.Add(ctx, term.Triple{Subject: evilB, Predicate: p, Object: o}, nil) },
		"add bnode object":    func() error { return st.Add(ctx, term.Triple{Subject: s, Predicate: p, Object: evilB}, nil) },
		"add variable object": func() error { return st.Add(ctx, term.Triple{Subject: s, Predicate: p, Object: evilV}, nil) },
		"add bad iri":         func() error { return st.Add(ctx, term.Triple{Subject: evilIRI, Predicate: p, Object: o}, nil) },
		"add bad graph iri":   func() error { return st.Add(ctx, term.Triple{Subject: s, Predicate: p, Object: o}, evilIRI) },
		"addN":                func() error { return st.AddN(ctx, []term.Quad{{Triple: term.Triple{Subject: s, Predicate: p, Object: evilB}}}) },
		"set":                 func() error { return st.Set(ctx, term.Triple{Subject: evilB, Predicate: p, Object: o}, nil) },
		"remove":              func() error { return st.Remove(ctx, term.TriplePattern{Subject: evilB}, nil) },
		"len":                 func() error { _, err := st.Len(ctx, evilIRI); return err },
		"triples": func() error {
			for _, err := range st.Triples(ctx, term.TriplePattern{Object: evilV}, nil) {
				return err
			}
			return nil
		},
		"contexts": func() error {
			for _, err := range st.Contexts(ctx, &term.Triple{Subject: evilB, Predicate: p, Object: o}) {
				return err
			}
			return nil
		},
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			if err := run(); !errors.Is(err, sparqlstore.ErrInvalidTerm) {
				t.Fatalf("err = %v, want ErrInvalidTerm", err)
			}
		})
	}
	if n := requests.Load(); n != 0 {
		t.Fatalf("%d requests were sent", n)
	}
}

func TestOrdinaryTermsAreAccepted(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()
	st := sparqlstore.New(ts.URL+"/query", sparqlstore.WithUpdate(ts.URL+"/update"))
	p := term.NewURIRefUnsafe("http://example.org/p")
	for _, label := range []string{"b0", "N0123abcDEF", "a.b-c_d", "1x", "é"} {
		err := st.Add(t.Context(), term.Triple{Subject: term.NewBNode(label), Predicate: p, Object: term.NewLiteral("v", term.WithLang("en"))}, nil)
		if err != nil {
			t.Errorf("label %q: %v", label, err)
		}
	}
}
