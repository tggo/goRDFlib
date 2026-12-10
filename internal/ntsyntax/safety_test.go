package ntsyntax

import (
	"errors"
	"strings"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
)

func TestValidBNodeLabel(t *testing.T) {
	good := []string{"a", "b1", "0", "_x", "a.b", "a-b", "é"}
	bad := []string{"", "a b", "a.", "-a", ".a", "a\nb", "bad\n<http://evil/s> <http://evil/p> <http://evil/o> .\n_:x", "a<b", "a\"b", "a\xffb", "\xff", "a\xc3", "a\xed\xa0\x80b"}
	for _, l := range good {
		if !ValidBNodeLabel(l) {
			t.Errorf("%q rejected", l)
		}
	}
	for _, l := range bad {
		if ValidBNodeLabel(l) {
			t.Errorf("%q accepted", l)
		}
	}
}

func TestTermRefusesForgedBNodeLabel(t *testing.T) {
	for _, l := range []string{"bad\n<http://evil/s> <http://evil/p> <http://evil/o> .\n_:x", "a b", "x."} {
		_, err := Term(rdflibgo.NewBNode(l))
		if !errors.Is(err, ErrInvalidBNodeLabel) {
			t.Errorf("%q: err = %v", l, err)
		}
	}
	if s, err := Term(rdflibgo.NewBNode("b1")); err != nil || s != "_:b1" {
		t.Errorf("good label: %q, %v", s, err)
	}
}

func TestTermRefusesLiteralsTheParserRefuses(t *testing.T) {
	lits := []rdflibgo.Literal{
		rdflibgo.NewLiteral("x", rdflibgo.WithDatatype(rdflibgo.RDFLangString)),
		rdflibgo.NewLiteral("x", rdflibgo.WithDatatype(rdflibgo.RDFDirLangString)),
	}
	for _, l := range lits {
		if _, err := Term(l); !errors.Is(err, ErrInvalidLiteral) {
			t.Errorf("%q lang=%q dt=%v: err = %v, want ErrInvalidLiteral", l.Lexical(), l.Language(), l.Datatype(), err)
		}
	}
	ok := rdflibgo.NewLiteral("x", rdflibgo.WithLang("en"))
	if _, err := Term(ok); err != nil {
		t.Errorf("en literal: %v", err)
	}
}

func TestTripleTermSubjectRefused(t *testing.T) {
	iri := rdflibgo.NewURIRefUnsafe("http://example.org/a")
	inner := rdflibgo.NewTripleTerm(iri, iri, iri)
	outer := rdflibgo.NewTripleTerm(inner, iri, iri)
	if _, err := Term(outer); !errors.Is(err, ErrInvalidPosition) {
		t.Errorf("err = %v, want ErrInvalidPosition", err)
	}
	if err := CheckSubject(rdflibgo.NewLiteral("x")); !errors.Is(err, ErrInvalidPosition) {
		t.Errorf("literal subject: %v", err)
	}
	if err := CheckGraphName(rdflibgo.NewLiteral("x")); !errors.Is(err, ErrInvalidPosition) {
		t.Errorf("literal graph: %v", err)
	}
}

// ReadObject and ReadTripleTerm recurse; a Go stack overflow is fatal, so an
// unbounded line must be refused instead.
func TestTripleTermNestingIsBounded(t *testing.T) {
	n := 200000
	line := "<http://a/s> <http://a/p> " + strings.Repeat("<<( <http://a/s> <http://a/p> ", n) + "<http://a/o>" + strings.Repeat(" )>>", n) + " ."
	p := &LineParser{Line: line, LineNum: 1}
	if _, err := p.ReadSubject(); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ReadPredicate(); err != nil {
		t.Fatal(err)
	}
	_, err := p.ReadObject()
	if !errors.Is(err, ErrNestingTooDeep) {
		t.Fatalf("err = %v, want ErrNestingTooDeep", err)
	}
}

func TestTripleTermNestingWithinLimit(t *testing.T) {
	n := 50
	line := "<http://a/s> <http://a/p> " + strings.Repeat("<<( <http://a/s> <http://a/p> ", n) + "<http://a/o>" + strings.Repeat(" )>>", n) + " ."
	p := &LineParser{Line: line, LineNum: 1}
	p.ReadSubject()
	p.ReadPredicate()
	if _, err := p.ReadObject(); err != nil {
		t.Fatal(err)
	}
}
