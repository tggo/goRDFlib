package rdfxml

import (
	"context"
	"errors"
	"strings"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
)

const specHdr = `<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#" xmlns:ex="http://example.org/" xmlns:its="http://www.w3.org/2005/11/its" rdf:version="1.2" xml:base="http://example.org/base/" `

// specTriples parses the body of a document and returns its triples as N3 lines.
func specTriples(t *testing.T, body string) (map[string]bool, error) {
	t.Helper()
	g := rdflibgo.NewGraph()
	err := Parse(t.Context(), g, strings.NewReader(specHdr+body+`</rdf:RDF>`))
	got := map[string]bool{}
	for tr, e := range g.Triples(t.Context(), nil, nil, nil) {
		if e != nil {
			t.Fatal(e)
		}
		got[tr.Subject.N3()+" "+tr.Predicate.N3()+" "+tr.Object.N3()] = true
	}
	return got, err
}

// TestNestedXMLBaseIsResolved: xml:base on a nested element is resolved
// against the base in scope (XML Base §4.2). It was assigned as written, so
// the subject came out as the relative IRI <item>.
func TestNestedXMLBaseIsResolved(t *testing.T) {
	got, err := specTriples(t, `><rdf:Description xml:base="sub/" rdf:about="item"><ex:p>x</ex:p></rdf:Description>`)
	if err != nil {
		t.Fatal(err)
	}
	want := `<http://example.org/base/sub/item> <http://example.org/p> "x"`
	if !got[want] || len(got) != 1 {
		t.Fatalf("got %v, want %s", got, want)
	}
	// and on a property element
	got, err = specTriples(t, `><rdf:Description rdf:about="s"><ex:p xml:base="sub/" rdf:resource="r"/></rdf:Description>`)
	if err != nil {
		t.Fatal(err)
	}
	if want := `<http://example.org/base/s> <http://example.org/p> <http://example.org/base/sub/r>`; !got[want] {
		t.Fatalf("got %v, want %s", got, want)
	}
}

// TestITSAttributesAreNotProperties: its:version and its:dir on a node
// element set the direction context; they used to become triples as well.
func TestITSAttributesAreNotProperties(t *testing.T) {
	got, err := specTriples(t, `><rdf:Description rdf:about="s" its:version="2.0" its:dir="rtl" xml:lang="ar" ex:q="v"/>`)
	if err != nil {
		t.Fatal(err)
	}
	want := `<http://example.org/base/s> <http://example.org/q> "v"@ar--rtl`
	if !got[want] || len(got) != 1 {
		t.Fatalf("got %v, want only %s", got, want)
	}
	// the direction still reaches a nested node
	got, err = specTriples(t, `><rdf:Description rdf:about="s" its:version="2.0" its:dir="rtl" xml:lang="ar"><ex:p><rdf:Description rdf:about="n" ex:q="w"/></ex:p></rdf:Description>`)
	if err != nil {
		t.Fatal(err)
	}
	if want := `<http://example.org/base/n> <http://example.org/q> "w"@ar--rtl`; !got[want] {
		t.Fatalf("direction not inherited: %v", got)
	}
}

// TestEmptyResourceWithPropertyAttributes: rdf:resource="" is the base IRI,
// not a missing resource; the property attributes describe it.
func TestEmptyResourceWithPropertyAttributes(t *testing.T) {
	got, err := specTriples(t, `><rdf:Description rdf:about="s"><ex:p rdf:resource="" ex:q="w"/></rdf:Description>`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<http://example.org/base/s> <http://example.org/p> <http://example.org/base/>`,
		`<http://example.org/base/> <http://example.org/q> "w"`,
	} {
		if !got[want] {
			t.Errorf("missing %s in %v", want, got)
		}
	}
	if len(got) != 2 {
		t.Errorf("want 2 triples, got %v", got)
	}
}

// TestEmptyPropertyElementMustBeEmpty: a property element that has rdf:resource,
// rdf:nodeID or property attributes takes no content.
func TestEmptyPropertyElementMustBeEmpty(t *testing.T) {
	for _, body := range []string{
		`<ex:p rdf:resource="r"><ex:child/></ex:p>`,
		`<ex:p rdf:resource="r">text</ex:p>`,
		`<ex:p rdf:nodeID="b"><ex:child/></ex:p>`,
		`<ex:p ex:q="w"><ex:child/></ex:p>`,
	} {
		if _, err := specTriples(t, `><rdf:Description rdf:about="s">`+body+`</rdf:Description>`); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
	// white space and comments are not content
	if _, err := specTriples(t, `><rdf:Description rdf:about="s"><ex:p rdf:resource="r"> <!-- c -->
</ex:p></rdf:Description>`); err != nil {
		t.Errorf("rejected white space: %v", err)
	}
}

// TestParseHonoursDoneContextOnEmptyDocument: Parse reached ctx only through
// g.Add, so a document with no triple never noticed a cancelled context.
func TestParseHonoursDoneContextOnEmptyDocument(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := Parse(ctx, rdflibgo.NewGraph(), strings.NewReader(`<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#"/>`))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}
