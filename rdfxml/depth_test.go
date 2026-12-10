package rdfxml

import (
	"context"
	"errors"
	"strings"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
)

func nestedResources(n int) string {
	var sb strings.Builder
	sb.WriteString(`<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#" xmlns:ex="http://example.org/">` +
		`<rdf:Description rdf:about="http://example.org/s">`)
	sb.WriteString(strings.Repeat(`<ex:p rdf:parseType="Resource">`, n))
	sb.WriteString(strings.Repeat(`</ex:p>`, n))
	sb.WriteString(`</rdf:Description></rdf:RDF>`)
	return sb.String()
}

func TestNestingBeyondLimitIsRefused(t *testing.T) {
	// Without the bound a million levels is a fatal stack overflow, not a test failure.
	err := ParseStream(strings.NewReader(nestedResources(DefaultMaxParseDepth+10)),
		func(rdflibgo.Subject, rdflibgo.URIRef, rdflibgo.Term) error { return nil })
	if !errors.Is(err, ErrNestingTooDeep) {
		t.Fatalf("err = %v, want ErrNestingTooDeep", err)
	}
	if !strings.Contains(err.Error(), "WithMaxParseDepth") || !strings.Contains(err.Error(), "line 1") {
		t.Errorf("error must name the option and the position: %v", err)
	}
}

func TestMaxParseDepthIsAnOption(t *testing.T) {
	doc := nestedResources(50)
	g := rdflibgo.NewGraph()
	if err := Parse(context.Background(), g, strings.NewReader(doc), WithMaxParseDepth(10)); !errors.Is(err, ErrNestingTooDeep) {
		t.Fatalf("limit 10: err = %v, want ErrNestingTooDeep", err)
	}
	g = rdflibgo.NewGraph()
	if err := Parse(context.Background(), g, strings.NewReader(doc), WithMaxParseDepth(100)); err != nil {
		t.Fatalf("limit 100: %v", err)
	}
}
