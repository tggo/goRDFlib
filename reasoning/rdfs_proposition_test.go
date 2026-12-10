package reasoning

import (
	"testing"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/term"
)

// TestClosureAndEntailsAgreeOnPropositions holds RDFSClosure to the same
// answer as Entails for "is this triple term an rdfs:Proposition?".
//
// Entails stops typing a triple term that holds an ill-typed literal, because
// an ill-typed literal of a recognized datatype has no denotation (RDF 1.2
// Semantics §7). RDFSClosure takes no datatype option: it recognizes only
// what Entails recognizes by default (xsd:string, rdf:langString,
// rdf:dirLangString), and no lexical form is ill-typed for those. So
// "x"^^xsd:integer is an opaque datatype to the closure and denotes, and the
// closure agrees with Entails run without WithRecognizedDatatypes. The
// remaining difference, Entails with xsd:integer recognized, is the
// caller's choice of datatypes, which the closure cannot be given. If the
// closure ever grows a recognized-datatype option, the last column must
// follow Entails and this test must be extended.
func TestClosureAndEntailsAgreeOnPropositions(t *testing.T) {
	iri := func(s string) term.URIRef { return term.NewURIRefUnsafe("http://example.org/" + s) }
	typed := func(lex, dt string) term.Literal {
		return term.NewLiteral(lex, term.WithDatatype(term.NewURIRefUnsafe(dt)))
	}
	tt := func(o term.Term) term.TripleTerm { return term.NewTripleTerm(iri("a"), iri("b"), o) }
	tests := []struct {
		name string
		obj  term.Term
	}{
		{"well-typed integer", typed("5", nsXSD+"integer")},
		{"ill-typed integer, integer not recognized", typed("x", nsXSD+"integer")},
		{"nested ill-typed integer", tt(typed("x", nsXSD+"integer"))},
		{"plain string", term.NewLiteral("x")},
		{"language string", term.NewLiteral("x", term.WithLang("en"))},
		{"xsd:string with odd content", typed("<\x00 {", nsXSD+"string")},
	}
	rdfType, prop := term.NewURIRefUnsafe(nsRDF+"type"), term.NewURIRefUnsafe(nsRDFS+"Proposition")
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			subject := tt(tc.obj)
			// The triple term sits in object position of the premise.
			premise := func() *graph.Graph {
				g := graph.NewGraph()
				if err := g.Add(t.Context(), iri("s"), iri("p"), subject); err != nil {
					t.Fatal(err)
				}
				return g
			}
			closed := premise()
			if _, err := RDFSClosure(t.Context(), closed); err != nil {
				t.Fatal(err)
			}
			inClosure, err := closed.Contains(t.Context(), subject, rdfType, prop)
			if err != nil {
				t.Fatal(err)
			}
			concl := graph.NewGraph()
			if err := concl.Add(t.Context(), subject, rdfType, prop); err != nil {
				t.Fatal(err)
			}
			entailed, err := Entails(t.Context(), premise(), concl, WithSemantics(RDFSEntailment))
			if err != nil {
				t.Fatal(err)
			}
			if inClosure != entailed {
				t.Errorf("closure typed it a proposition = %v, Entails = %v", inClosure, entailed)
			}
			if !inClosure {
				t.Errorf("a triple term of denoting components must be a proposition")
			}
		})
	}
}

// TestClosureReportsNoIllTypedInconsistency pins what the closure does with an
// ill-typed literal: nothing. ExpandCheck's inconsistencies are the OWL 2 RL
// ones; datatype recognition belongs to Entails and Satisfiable.
func TestClosureReportsNoIllTypedInconsistency(t *testing.T) {
	g := graph.NewGraph()
	bad := term.NewLiteral("x", term.WithDatatype(term.NewURIRefUnsafe(nsXSD+"integer")))
	if err := g.Add(t.Context(), term.NewURIRefUnsafe("http://example.org/s"), term.NewURIRefUnsafe("http://example.org/p"), bad); err != nil {
		t.Fatal(err)
	}
	_, incon, err := ExpandCheck(g, RDFS|OWLRL)
	if err != nil {
		t.Fatal(err)
	}
	if len(incon) != 0 {
		t.Errorf("inconsistencies = %v, want none", incon)
	}
}
