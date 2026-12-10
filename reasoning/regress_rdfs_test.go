package reasoning

import (
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/namespace"
	"github.com/tggo/goRDFlib/term"
)

// RDFSClosure documents rdfs5 and rdfs11, so the transitive subPropertyOf and
// subClassOf triples must be in the graph afterwards, not only used for
// rdfs7/rdfs9.
func TestRDFSClosure_MaterialisesRdfs5AndRdfs11(t *testing.T) {
	ctx := t.Context()
	g := graph.NewGraph()
	g.Add(ctx, exA, namespace.RDFS.SubClassOf, exB)
	g.Add(ctx, exB, namespace.RDFS.SubClassOf, exC)
	g.Add(ctx, exP, namespace.RDFS.SubPropertyOf, exQ)
	g.Add(ctx, exQ, namespace.RDFS.SubPropertyOf, exR)

	if _, err := RDFSClosure(ctx, g); err != nil {
		t.Fatal(err)
	}
	if !mustV(g.Contains(ctx, exA, namespace.RDFS.SubClassOf, exC)) {
		t.Error("rdfs11: A subClassOf C missing")
	}
	if !mustV(g.Contains(ctx, exP, namespace.RDFS.SubPropertyOf, exR)) {
		t.Error("rdfs5: p subPropertyOf r missing")
	}
}

// A blank node label may contain the separator the dedup key uses. Two
// different triples must never share a key, or the second is dropped as a
// duplicate.
func TestDedupKeyIgnoresSeparatorInBNodeLabels(t *testing.T) {
	// Without an unambiguous separator both triples serialize to
	// "<s>|<p>|<o>" with the same pieces.
	s1 := term.NewBNode("a")
	o1 := term.NewBNode("b|" + term.TermKey(exQ) + "|" + term.TermKey(term.NewBNode("c")))
	s2 := term.NewBNode("a|" + term.TermKey(exP) + "|" + term.TermKey(term.NewBNode("b")))
	o2 := term.NewBNode("c")

	d := newDedupSet(4)
	if !d.addNew(s1, exP, o1) {
		t.Fatal("first triple must be new")
	}
	if !d.addNew(s2, exQ, o2) {
		t.Error("distinct triple was treated as a duplicate (key collision)")
	}
}

func TestXMLLiteralRejectsWrapperEscape(t *testing.T) {
	for _, bad := range []string{"</r><r>", "</r>", "<a>", "<"} {
		if wellFormedXMLContent(bad) {
			t.Errorf("%q accepted as well-formed XML content", bad)
		}
	}
	for _, ok := range []string{"", "text", "<b>x</b>", "a<b/>c<d>e</d>"} {
		if !wellFormedXMLContent(ok) {
			t.Errorf("%q rejected", ok)
		}
	}
}
