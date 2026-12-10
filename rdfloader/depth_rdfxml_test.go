package rdfloader

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/rdfxml"
)

func TestMaxParseDepthReachesRDFXML(t *testing.T) {
	doc := `<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#" xmlns:ex="http://example.org/">` +
		`<rdf:Description rdf:about="http://example.org/s">` +
		strings.Repeat(`<ex:p rdf:parseType="Resource">`, 20) + strings.Repeat(`</ex:p>`, 20) +
		`</rdf:Description></rdf:RDF>`
	l := &defaultLoader{}
	WithMaxParseDepth(5)(l)
	err := l.parseFormat(context.Background(), graph.NewGraph(), strings.NewReader(doc), "xml")
	if !errors.Is(err, rdfxml.ErrNestingTooDeep) {
		t.Fatalf("err = %v, want rdfxml.ErrNestingTooDeep", err)
	}
}
