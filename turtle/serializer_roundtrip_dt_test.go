package turtle

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
)

// TestSerializeDatatypeTextInLexicalForm: a lexical form that contains the
// text ^^<datatype> must survive. Replacing the first occurrence in the N3
// form rewrote the string's content instead of the datatype suffix.
func TestSerializeDatatypeTextInLexicalForm(t *testing.T) {
	dt := rdflibgo.NewURIRefUnsafe("http://example.org/dt")
	s := rdflibgo.NewURIRefUnsafe("http://example.org/s")
	p := rdflibgo.NewURIRefUnsafe("http://example.org/p")
	lit := rdflibgo.NewLiteral("a ^^<http://example.org/dt> b", rdflibgo.WithDatatype(dt))
	g := rdflibgo.NewGraph()
	g.Bind(t.Context(), "ex", rdflibgo.NewURIRefUnsafe("http://example.org/"))
	g.Add(t.Context(), s, p, lit)
	var buf bytes.Buffer
	if err := Serialize(t.Context(), g, &buf); err != nil {
		t.Fatal(err)
	}
	back := rdflibgo.NewGraph()
	if err := Parse(t.Context(), back, strings.NewReader(buf.String())); err != nil {
		t.Fatalf("output does not parse: %v\n%s", err, buf.String())
	}
	var got rdflibgo.Term
	for tr, err := range back.Triples(t.Context(), nil, nil, nil) {
		if err != nil {
			t.Fatal(err)
		}
		got = tr.Object
	}
	if got == nil || got.(rdflibgo.Literal).Lexical() != lit.Lexical() || got.(rdflibgo.Literal).Datatype() != dt {
		t.Fatalf("round trip gave %v\n%s", got, buf.String())
	}
}

// TestSerializeTripleTermDatatypeIRIChecked: a datatype IRI nobody can write
// inside <<( )>> is an error, as it is outside one.
func TestSerializeTripleTermDatatypeIRIChecked(t *testing.T) {
	p := rdflibgo.NewURIRefUnsafe("http://example.org/p")
	bad := rdflibgo.NewURIRefUnsafe("urn:bad|dt")
	g := rdflibgo.NewGraph()
	g.Add(t.Context(), p, p, rdflibgo.NewTripleTerm(p, p, rdflibgo.NewLiteral("x", rdflibgo.WithDatatype(bad))))
	var buf bytes.Buffer
	if err := Serialize(t.Context(), g, &buf); !errors.Is(err, rdflibgo.ErrInvalidIRI) {
		t.Fatalf("err = %v, want ErrInvalidIRI; output:\n%s", err, buf.String())
	}
}
