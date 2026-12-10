package sparqlstore

import (
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/term"
)

// ErrInvalidTerm is returned, before anything is sent, for a term that cannot
// be written into a SPARQL request as itself: an IRI with forbidden
// characters, a blank node label that is not a SPARQL BLANK_NODE_LABEL, a
// variable name that is not a VARNAME, or a bad language tag. Splicing such a
// term into the text would let it end the pattern and add its own operations.
var ErrInvalidTerm = errors.New("sparqlstore: term cannot be written into SPARQL")

// checkTerm reports ErrInvalidTerm for a term whose N3 form would not stay
// one SPARQL term. nil is accepted (a wildcard).
func checkTerm(t term.Term) error {
	switch v := t.(type) {
	case nil:
		return nil
	case term.URIRef:
		if !term.ValidIRI(v.Value()) {
			return fmt.Errorf("%w: IRI %q has forbidden characters", ErrInvalidTerm, v.Value())
		}
	case term.BNode:
		if !validBlankNodeLabel(v.Value()) {
			return fmt.Errorf("%w: %q is not a SPARQL BLANK_NODE_LABEL", ErrInvalidTerm, v.Value())
		}
	case term.Variable:
		if !validVarName(v.Name) {
			return fmt.Errorf("%w: %q is not a SPARQL VARNAME", ErrInvalidTerm, v.Name)
		}
	case term.Literal:
		if dt := v.Datatype(); dt.Value() != "" {
			if err := checkTerm(dt); err != nil {
				return err
			}
		}
		if lang := v.Language(); lang != "" && !term.ValidLanguageTag(lang) {
			return fmt.Errorf("%w: language tag %q", ErrInvalidTerm, lang)
		}
	case term.TripleTerm:
		for _, c := range []term.Term{v.Subject(), v.Predicate(), v.Object()} {
			if err := checkTerm(c); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkTriple(t term.Triple) error {
	for _, c := range []term.Term{t.Subject, t.Predicate, t.Object} {
		if err := checkTerm(c); err != nil {
			return err
		}
	}
	return nil
}

func checkPattern(p term.TriplePattern) error {
	if err := checkTerm(p.Subject); err != nil {
		return err
	}
	if p.Predicate != nil {
		if err := checkTerm(*p.Predicate); err != nil {
			return err
		}
	}
	return checkTerm(p.Object)
}

// checkGraph validates a graph name. The default graph and a blank-node
// context are never written into the text (see wrapGraph), so they pass.
func checkGraph(g term.Term) error {
	if store.IsDefaultGraph(g) {
		return nil
	}
	if _, ok := g.(term.BNode); ok {
		return nil
	}
	return checkTerm(g)
}

// pnCharsBase is PN_CHARS_BASE of the SPARQL grammar.
func pnCharsBase(r rune) bool {
	switch {
	case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z',
		r >= 0x00C0 && r <= 0x00D6, r >= 0x00D8 && r <= 0x00F6,
		r >= 0x00F8 && r <= 0x02FF, r >= 0x0370 && r <= 0x037D,
		r >= 0x037F && r <= 0x1FFF, r >= 0x200C && r <= 0x200D,
		r >= 0x2070 && r <= 0x218F, r >= 0x2C00 && r <= 0x2FEF,
		r >= 0x3001 && r <= 0xD7FF, r >= 0xF900 && r <= 0xFDCF,
		r >= 0xFDF0 && r <= 0xFFFD, r >= 0x10000 && r <= 0xEFFFF:
		return true
	}
	return false
}

func pnCharsU(r rune) bool { return pnCharsBase(r) || r == '_' }

// pnChars is PN_CHARS (without '.').
func pnChars(r rune) bool {
	return pnCharsU(r) || r == '-' || (r >= '0' && r <= '9') || r == 0x00B7 ||
		(r >= 0x0300 && r <= 0x036F) || (r >= 0x203F && r <= 0x2040)
}

// validBlankNodeLabel: BLANK_NODE_LABEL ::= (PN_CHARS_U | [0-9]) ((PN_CHARS | '.')* PN_CHARS)?
func validBlankNodeLabel(s string) bool {
	if s == "" || !utf8.ValidString(s) {
		return false
	}
	rs := []rune(s)
	if !(pnCharsU(rs[0]) || (rs[0] >= '0' && rs[0] <= '9')) {
		return false
	}
	for _, r := range rs[1:] {
		if !pnChars(r) && r != '.' {
			return false
		}
	}
	return rs[len(rs)-1] != '.'
}

// validVarName: VARNAME ::= (PN_CHARS_U | [0-9]) (PN_CHARS_U | [0-9] | #x00B7 | [#x0300-#x036F] | [#x203F-#x2040])*
func validVarName(s string) bool {
	if s == "" || !utf8.ValidString(s) {
		return false
	}
	for i, r := range s {
		digit := r >= '0' && r <= '9'
		switch {
		case pnCharsU(r), digit:
		case i > 0 && (r == 0x00B7 || (r >= 0x0300 && r <= 0x036F) || (r >= 0x203F && r <= 0x2040)):
		default:
			return false
		}
	}
	return true
}
