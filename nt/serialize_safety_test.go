package nt

import (
	"bytes"
	"errors"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
)

func TestSerializeRefusesForgedBNodeLabel(t *testing.T) {
	g := rdflibgo.NewGraph()
	forged := rdflibgo.NewBNode("bad\n<http://evil/s> <http://evil/p> <http://evil/o> .\n_:x")
	if err := g.Add(t.Context(), forged, rdflibgo.NewURIRefUnsafe("http://example.org/p"), rdflibgo.NewLiteral("v")); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	err := Serialize(t.Context(), g, &buf)
	if !errors.Is(err, ErrInvalidBNodeLabel) {
		t.Fatalf("err = %v, want ErrInvalidBNodeLabel", err)
	}
	if buf.Len() != 0 {
		t.Errorf("wrote %q", buf.String())
	}
}
