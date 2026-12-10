package jsonld

import (
	"context"
	"errors"
	"testing"

	"github.com/piprate/json-gold/ld"
	rdflibgo "github.com/tggo/goRDFlib"
)

type panicLoader struct{}

func (panicLoader) LoadDocument(string) (*ld.RemoteDocument, error) { panic("loader blew up") }

// Every json-gold entry point is behind guard (CLAUDE.md): a panic in the
// provenance expander or in GraphToRDF during Flush is ErrProcessorPanic, not
// a crashed process.
func TestProvenanceExpansionPanicIsAnError(t *testing.T) {
	cfg := &config{documentLoader: panicLoader{}, base: "http://example.org/"}
	_, err := guardedSubjectLines([]byte(`{"@context":"http://example.org/ctx","@id":"a"}`), cfg)
	if !errors.Is(err, ErrProcessorPanic) {
		t.Fatalf("err = %v, want ErrProcessorPanic", err)
	}
}

func TestFlushPanicIsAnError(t *testing.T) {
	p, err := NewNodeParser(nil, func(rdflibgo.Subject, rdflibgo.URIRef, rdflibgo.Term) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	// A malformed graph map makes GraphToRDF's caller panic on a type assertion.
	p.batch = map[string]any{"http://example.org/g": "not a node map"}
	p.batchNodes = 1
	if err := p.Flush(context.Background()); !errors.Is(err, ErrProcessorPanic) {
		t.Fatalf("err = %v, want ErrProcessorPanic", err)
	}
}
