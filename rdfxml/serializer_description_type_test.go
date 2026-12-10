package rdfxml

import (
	"bytes"
	"strings"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
)

// TestSerializeTypeRDFDescription: (s, rdf:type, rdf:Description) used to be
// written as an empty <rdf:Description>, which parses back to no triples.
func TestSerializeTypeRDFDescription(t *testing.T) {
	s := rdflibgo.NewURIRefUnsafe("http://example.org/s")
	g := rdflibgo.NewGraph()
	g.Add(t.Context(), s, rdflibgo.RDF.Type, rdflibgo.NewURIRefUnsafe("http://www.w3.org/1999/02/22-rdf-syntax-ns#Description"))
	var buf bytes.Buffer
	if err := Serialize(t.Context(), g, &buf); err != nil {
		t.Fatal(err)
	}
	back := rdflibgo.NewGraph()
	if err := Parse(t.Context(), back, strings.NewReader(buf.String())); err != nil {
		t.Fatalf("%v\n%s", err, buf.String())
	}
	if n, _ := back.Len(t.Context()); n != 1 {
		t.Fatalf("round trip gave %d triples, want 1\n%s", n, buf.String())
	}
}
