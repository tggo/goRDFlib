package nq

import (
	"bytes"
	"errors"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
)

func TestWriterRefusesForgedBNodeAndLiteralGraph(t *testing.T) {
	s := rdflibgo.NewURIRefUnsafe("http://example.org/s")
	p := rdflibgo.NewURIRefUnsafe("http://example.org/p")
	o := rdflibgo.NewURIRefUnsafe("http://example.org/o")
	forged := rdflibgo.NewBNode("bad\n<http://evil/s> <http://evil/p> <http://evil/o> .\n_:x")

	var buf bytes.Buffer
	w := NewWriter(&buf)
	if err := w.Write(forged, p, o, nil); !errors.Is(err, ErrInvalidBNodeLabel) {
		t.Errorf("forged subject: %v", err)
	}
	if err := w.Write(s, p, forged, nil); !errors.Is(err, ErrInvalidBNodeLabel) {
		t.Errorf("forged object: %v", err)
	}
	if err := w.Write(s, p, o, forged); !errors.Is(err, ErrInvalidBNodeLabel) {
		t.Errorf("forged graph: %v", err)
	}
	if err := w.Write(s, p, o, rdflibgo.NewLiteral("g")); !errors.Is(err, ErrInvalidPosition) {
		t.Errorf("literal graph name: %v", err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != 0 {
		t.Errorf("wrote %q", buf.String())
	}
}
