package jsonld

import (
	"slices"
	"strings"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/internal/bnodes"
	"github.com/tggo/goRDFlib/internal/iricache"
	"github.com/tggo/goRDFlib/term"

	"github.com/piprate/json-gold/ld"
)

// statement is one quad read from json-gold's output. g is the graph name:
// nil for the default graph, otherwise a URIRef or a BNode (issue #92). The
// triple-only entry points ignore it, which is how they flatten.
type statement struct {
	s rdflibgo.Subject
	p rdflibgo.URIRef
	o rdflibgo.Term
	g rdflibgo.Term
}

// defaultGraphName is json-gold's key for the default graph.
const defaultGraphName = "@default"

// graphNames returns the graph names of ds in delivery order: the default
// graph first, then the named graphs sorted by json-gold's name for them.
// Ranging over ds.Graphs directly would deliver graphs in a different order
// on every call; both conversion paths use this order, so they agree.
func graphNames(ds *ld.RDFDataset) []string {
	names := make([]string, 0, len(ds.Graphs))
	for name := range ds.Graphs {
		if name != defaultGraphName {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	if _, ok := ds.Graphs[defaultGraphName]; ok {
		names = slices.Insert(names, 0, defaultGraphName)
	}
	return names
}

// datasetStatements converts json-gold's RDFDataset straight into statements,
// skipping the N-Quads text round trip. ok is false when any node would need
// the N-Quads parser's judgement (an ill-formed IRI, an unusual label, a bad
// language tag); the caller then takes the text path, which reports exactly
// what it always has. A graph name is held to the same rules as a subject.
//
// Every "return nil, false" below is an eligibility rule with a case in
// TestDatasetFastPathEligibility; TestDatasetPathsAgreeOnParse and
// TestDatasetPathsAgreeOnCorpus compare the two paths end to end. A statement
// that could trip the text path's line-length cap also leaves the fast path,
// unless unbounded lines were requested.
func datasetStatements(ds *ld.RDFDataset, preserve, unbounded bool) (stmts []statement, ok bool) {
	return newConverter(preserve, unbounded).statements(ds)
}

// converter turns json-gold datasets into statements. Parse uses one per
// document; a NodeParser keeps one for its whole stream, which is why the
// blank-node labeller and the vocabulary cache are pluggable. Not safe for
// concurrent use.
type converter struct {
	// bnode maps a json-gold label, without "_:", to a node. Both the fast
	// and the text path go through it, so they agree on identity.
	bnode     func(label string) rdflibgo.BNode
	unbounded bool
	// iris remembers the IRIs of one dataset; statements clears it.
	iris map[string]rdflibgo.URIRef
	// vocab, when set, shares predicates and datatypes across datasets
	// (issue #53). Without it they go through iris like every other IRI.
	vocab *iricache.Cache
}

// newConverter is the converter for one Parse call.
func newConverter(preserve, unbounded bool) *converter {
	return &converter{
		bnode:     bnodes.New(preserve).Label,
		unbounded: unbounded,
		iris:      make(map[string]rdflibgo.URIRef, 64),
	}
}

func (c *converter) iri(v string) (rdflibgo.URIRef, bool) {
	if u, hit := c.iris[v]; hit {
		return u, true
	}
	if !absoluteIRI(v) {
		return rdflibgo.URIRef{}, false
	}
	u, err := rdflibgo.NewURIRef(v)
	if err != nil {
		return rdflibgo.URIRef{}, false
	}
	c.iris[v] = u
	return u, true
}

// vocabIRI is iri for a predicate or datatype.
func (c *converter) vocabIRI(v string) (rdflibgo.URIRef, bool) {
	if c.vocab == nil {
		return c.iri(v)
	}
	if u, hit := c.vocab.Get(v); hit {
		return u, true
	}
	if !absoluteIRI(v) {
		return rdflibgo.URIRef{}, false
	}
	u, err := rdflibgo.NewURIRef(v)
	if err != nil {
		return rdflibgo.URIRef{}, false
	}
	c.vocab.Put(u)
	return u, true
}

// statements is datasetStatements for this converter.
func (c *converter) statements(ds *ld.RDFDataset) (stmts []statement, ok bool) {
	clear(c.iris)
	n := 0
	for _, qs := range ds.Graphs {
		n += len(qs)
	}
	stmts = make([]statement, 0, n)
	iri := c.iri
	unbounded := c.unbounded
	bnode := func(v string) (rdflibgo.BNode, bool) {
		if !simpleBNodeLabel(v) {
			return rdflibgo.BNode{}, false
		}
		return c.bnode(v[2:]), true
	}
	for _, name := range graphNames(ds) {
		var g rdflibgo.Term
		switch {
		case name == defaultGraphName:
		case strings.HasPrefix(name, "_:"):
			b, good := bnode(name)
			if !good {
				return nil, false
			}
			g = b
		default:
			u, good := iri(name)
			if !good {
				return nil, false
			}
			g = u
		}
		for _, q := range ds.Graphs[name] {
			var s rdflibgo.Subject
			switch sn := q.Subject.(type) {
			case ld.IRI:
				u, good := iri(sn.Value)
				if !good {
					return nil, false
				}
				s = u
			case ld.BlankNode:
				b, good := bnode(sn.Attribute)
				if !good {
					return nil, false
				}
				s = b
			default:
				return nil, false
			}
			// A blank-node predicate (generalized RDF) is not an ld.IRI, so its
			// value is empty here and fails the absolute-IRI check below.
			pn, _ := q.Predicate.(ld.IRI)
			p, good := c.vocabIRI(pn.Value)
			if !good {
				return nil, false
			}
			var o rdflibgo.Term
			switch on := q.Object.(type) {
			case ld.IRI:
				u, good := iri(on.Value)
				if !good {
					return nil, false
				}
				o = u
			case ld.BlankNode:
				b, good := bnode(on.Attribute)
				if !good {
					return nil, false
				}
				o = b
			case ld.Literal:
				switch {
				case on.Datatype == ld.RDFLangString:
					if !term.ValidLanguageTag(on.Language) {
						return nil, false
					}
					o = rdflibgo.NewLiteral(on.Value, rdflibgo.WithLang(on.Language))
				case on.Language != "":
					return nil, false
				case on.Datatype == rdflibgo.RDFDirLangString.Value():
					// No language: the N-Quads parser rejects this literal
					// ("rdf:dirLangString requires a language tag"), so the
					// text path has to see it and report or skip it.
					return nil, false
				case on.Datatype == ld.XSDString:
					o = rdflibgo.NewLiteral(on.Value)
				default:
					// Checked like any other IRI, as the N-Quads parser does.
					dt, good := c.vocabIRI(on.Datatype)
					if !good {
						return nil, false
					}
					o = rdflibgo.NewLiteral(on.Value, rdflibgo.WithDatatype(dt))
				}
			default:
				return nil, false
			}
			if !unbounded && quadSize(q)+len(name) > maxFastLine {
				// The text path would enforce its line-length cap here.
				return nil, false
			}
			stmts = append(stmts, statement{s, p, o, g})
		}
	}
	return stmts, true
}

// absoluteIRI reports whether s starts with a URI scheme followed by ":",
// the test the N-Quads parser applies before it accepts an IRI.
func absoluteIRI(s string) bool {
	colon := strings.IndexByte(s, ':')
	if colon <= 0 {
		return false
	}
	for i := 0; i < colon; i++ {
		ch := s[i]
		letter := ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z'
		if i == 0 && !letter {
			return false
		}
		if !letter && !(ch >= '0' && ch <= '9') && ch != '+' && ch != '-' && ch != '.' {
			return false
		}
	}
	return true
}

// simpleBNodeLabel accepts "_:" + [A-Za-z0-9_-]+ (json-gold's own _:b0 style).
func simpleBNodeLabel(v string) bool {
	if len(v) < 3 || v[0] != '_' || v[1] != ':' {
		return false
	}
	for i := 2; i < len(v); i++ {
		c := v[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// maxFastLine is a conservative bound (half the default 64 KiB line cap,
// allowing for escaping growth) under which a statement cannot trip the
// N-Quads line-length limit.
const maxFastLine = 28 * 1024

// quadSize is the length of the variable parts of q, a lower bound on the
// length of its N-Quads line.
func quadSize(q *ld.Quad) int {
	n := len(q.Subject.GetValue()) + len(q.Predicate.GetValue()) + len(q.Object.GetValue())
	if l, ok := q.Object.(ld.Literal); ok {
		n += len(l.Datatype) + len(l.Language)
	}
	return n
}
