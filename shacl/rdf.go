// Package shacl implements a SHACL Core validator.
//
// The types and helpers in this file provide the RDF abstraction layer used by
// the validator. They wrap rdflibgo's graph and term packages behind a simpler
// API modelled after the original shacl-validator's rdf package.
package shacl

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/jsonld"
	"github.com/tggo/goRDFlib/nq"
	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/term"
	"github.com/tggo/goRDFlib/turtle"
)

// Well-known IRI namespace prefixes.
const (
	RDF  = "http://www.w3.org/1999/02/22-rdf-syntax-ns#"
	RDFS = "http://www.w3.org/2000/01/rdf-schema#"
	XSD  = "http://www.w3.org/2001/XMLSchema#"
	SH   = "http://www.w3.org/ns/shacl#"
	OWL  = "http://www.w3.org/2002/07/owl#"
	MF   = "http://www.w3.org/2001/sw/DataAccess/tests/test-manifest#"
	SHT  = "http://www.w3.org/ns/shacl-test#"
)

// Well-known IRIs used throughout the codebase.
const (
	RDFType        = RDF + "type"
	RDFFirst       = RDF + "first"
	RDFRest        = RDF + "rest"
	RDFNil         = RDF + "nil"
	RDFSClass      = RDFS + "Class"
	RDFSSubClassOf = RDFS + "subClassOf"
)

// TermKind distinguishes the kinds of RDF terms.
type TermKind int

const (
	TermNone TermKind = iota
	TermIRI
	TermLiteral
	TermBlankNode
	// TermTriple is an RDF 1.2 triple term. Its value is the term.TermKey of
	// the triple term, which is injective and decodes back (see toTerm).
	TermTriple
)

func (k TermKind) String() string {
	switch k {
	case TermNone:
		return "None"
	case TermIRI:
		return "IRI"
	case TermLiteral:
		return "Literal"
	case TermBlankNode:
		return "BlankNode"
	case TermTriple:
		return "TripleTerm"
	}
	return "Unknown"
}

// Term represents an RDF term: IRI, literal, or blank node.
type Term struct {
	kind     TermKind
	value    string
	datatype string
	language string
}

func (t Term) Kind() TermKind   { return t.kind }
func (t Term) Value() string    { return t.value }
func (t Term) Datatype() string { return t.datatype }
func (t Term) Language() string { return t.language }
func (t Term) IsNone() bool     { return t.kind == TermNone }
func (t Term) IsIRI() bool      { return t.kind == TermIRI }
func (t Term) IsLiteral() bool  { return t.kind == TermLiteral }
func (t Term) IsBlank() bool    { return t.kind == TermBlankNode }
func (t Term) IsTriple() bool   { return t.kind == TermTriple }

func (t Term) String() string {
	switch t.kind {
	case TermIRI:
		return "<" + t.value + ">"
	case TermLiteral:
		s := `"` + t.value + `"`
		if t.language != "" {
			s += "@" + t.language
		} else if t.datatype != "" && t.datatype != XSD+"string" {
			s += "^^<" + t.datatype + ">"
		}
		return s
	case TermBlankNode:
		return "_:" + t.value
	case TermTriple:
		if tt, ok := toTerm(t).(term.TripleTerm); ok {
			return tt.N3()
		}
		return "<<( )>>"
	}
	return ""
}

func (t Term) TermKey() string {
	switch t.kind {
	case TermIRI:
		return "I:" + t.value
	case TermLiteral:
		if t.language != "" {
			return "L:" + t.value + "@" + t.language
		}
		return "L:" + t.value + "^^" + t.datatype
	case TermBlankNode:
		return "B:" + t.value
	case TermTriple:
		return t.value
	}
	return ""
}

// ikey is the key of the graph indexes. It identifies a term exactly as
// TermKey does (same kind, same lexical value, same datatype or language; a
// language-tagged literal ignores its datatype) but costs nothing for the
// terms looked up most: an IRI or blank node, which is every subject and
// predicate, is a kind and one string, so a lookup hashes that string and
// allocates nothing. A literal has three parts to tell apart and uses its
// TermKey as the string. The kind is part of the key, so <x>, _:x and "x" never
// meet.
type ikey struct {
	kind  TermKind
	value string
}

// indexKey returns the index key of t; see ikey.
func indexKey(t Term) ikey {
	if t.kind == TermLiteral {
		return ikey{TermLiteral, t.TermKey()}
	}
	return ikey{t.kind, t.value}
}

func (t Term) Equal(other Term) bool {
	if t.kind != other.kind {
		return false
	}
	switch t.kind {
	case TermIRI:
		return t.value == other.value
	case TermLiteral:
		return t.value == other.value && t.datatype == other.datatype && t.language == other.language
	case TermBlankNode, TermTriple:
		return t.value == other.value
	}
	return false
}

// IRI constructs a new IRI term.
func IRI(uri string) Term {
	return Term{kind: TermIRI, value: uri}
}

// Literal constructs a new literal term with optional datatype and language.
func Literal(value, datatype, language string) Term {
	if datatype == "" && language == "" {
		datatype = XSD + "string"
	}
	// A loaded literal carries rdf:langString (fromRDFLib); build the same,
	// or Equal and every index lookup would tell them apart.
	if datatype == "" && language != "" {
		if strings.Contains(language, "--") {
			datatype = RDF + "dirLangString"
		} else {
			datatype = RDF + "langString"
		}
	}
	return Term{kind: TermLiteral, value: value, datatype: datatype, language: language}
}

// BlankNode constructs a new blank node term.
func BlankNode(id string) Term {
	return Term{kind: TermBlankNode, value: id}
}

// Triple represents an RDF triple (subject-predicate-object).
type Triple struct {
	Subject   Term
	Predicate Term
	Object    Term
}

// fromRDFLib converts an rdflibgo term to a shacl Term.
func fromRDFLib(t term.Term) Term {
	if t == nil {
		return Term{}
	}
	switch v := t.(type) {
	case term.URIRef:
		return Term{kind: TermIRI, value: v.Value()}
	case term.Literal:
		dt := v.Datatype().Value()
		lang := v.Language()
		dir := v.Dir()
		val := v.Lexical()
		if lang != "" && dt == "" {
			if dir != "" {
				dt = RDF + "dirLangString"
			} else {
				dt = RDF + "langString"
			}
		} else if dt == "" && lang == "" {
			dt = XSD + "string"
		}
		// Combine language and direction into a single tag (e.g. "ar--ltr")
		fullLang := lang
		if dir != "" {
			fullLang = lang + "--" + dir
		}
		return Term{kind: TermLiteral, value: val, datatype: dt, language: fullLang}
	case term.BNode:
		return Term{kind: TermBlankNode, value: v.Value()}
	case term.TripleTerm:
		return Term{kind: TermTriple, value: term.TermKey(v)}
	}
	return Term{}
}

// toSubject converts a shacl Term to an rdflibgo Subject.
func toSubject(t Term) term.Subject {
	switch t.kind {
	case TermIRI:
		return term.NewURIRefUnsafe(t.value)
	case TermBlankNode:
		return term.NewBNode(t.value)
	case TermTriple:
		if tt, err := term.TermFromKey(t.value); err == nil {
			if sub, ok := tt.(term.Subject); ok {
				return sub
			}
		}
	}
	return nil
}

// toURIRef converts a shacl Term to an rdflibgo URIRef.
func toURIRef(t Term) term.URIRef {
	return term.NewURIRefUnsafe(t.value)
}

// toTerm converts a shacl Term to an rdflibgo term.Term.
//
// It is the exact inverse of fromRDFLib, which matters: a term converted out
// and back must produce the same term.TermKey, or anything keyed by it — a
// provenance lookup, an initial binding — silently misses.
func toTerm(t Term) term.Term {
	switch t.kind {
	case TermIRI:
		return term.NewURIRefUnsafe(t.value)
	case TermLiteral:
		if t.language != "" {
			// fromRDFLib folds a base direction into the language as
			// "lang--dir"; unfold it. A BCP 47 tag cannot contain an empty
			// subtag, so "--" is unambiguous. Leaving it folded produced a
			// literal whose N3 — and so whose TermKey — differed from the
			// original by exactly this.
			if lang, dir, found := strings.Cut(t.language, "--"); found {
				return term.NewLiteral(t.value, term.WithLang(lang), term.WithDir(dir))
			}
			return term.NewLiteral(t.value, term.WithLang(t.language))
		}
		if t.datatype != "" && t.datatype != XSD+"string" {
			return term.NewLiteral(t.value, term.WithDatatype(term.NewURIRefUnsafe(t.datatype)))
		}
		return term.NewLiteral(t.value)
	case TermBlankNode:
		return term.NewBNode(t.value)
	case TermTriple:
		if tt, err := term.TermFromKey(t.value); err == nil {
			return tt
		}
	}
	return nil
}

// Graph wraps an rdflibgo graph with lazy SPO/POS indexes.
//
// Concurrency: safe for concurrent reading. Several goroutines may validate
// against the same shapes graph at once, and the indexes each read builds are
// constructed once and published atomically. It is not safe to read a graph
// while another goroutine is calling Add or Merge — those invalidate the
// indexes, and the underlying graph is not itself synchronised.
type Graph struct {
	// rg is the rdflib graph behind this one. A graph loaded from a stream
	// (LoadJsonLD) has none until something needs it — SPARQL, Add, Merge,
	// AF rules — and keeps its triples in src instead: validation reads only
	// the indexes, which are built from src directly (issue #48). Use rdf().
	rg      atomic.Pointer[graph.Graph]
	rgMu    sync.Mutex // serialises building rg from src
	src     []term.Triple
	baseURI string

	// over is set on an overlay graph (Overlay): its rdflib graph is a
	// read-only union built on first use, and it is never written.
	over *overlay

	// idx holds the lazily built lookup indexes. It is replaced wholesale
	// rather than mutated in place, so a reader always sees a complete set.
	idx   atomic.Pointer[graphIndexes]
	idxMu sync.Mutex // serialises index construction

	// readErr is the error of the last lazy index build that failed (see Err).
	errMu   sync.Mutex
	readErr error
}

// Err returns the error of the most recent failed attempt to read the wrapped
// graph's store into the indexes, or nil once a build has succeeded.
//
// The read methods (All, Objects, Triples, Len, ...) have no error result. After
// Add, Merge or InvalidateIndexes the next read rebuilds the indexes from the
// store; if that fails it answers from what it could read and does not keep it,
// and the error is recorded here. Every validation entry point builds the
// indexes first, with its context, and returns the error, so a run never
// proceeds on a partial graph; Err is for code that reads the graph directly.
func (g *Graph) Err() error {
	g.errMu.Lock()
	defer g.errMu.Unlock()
	return g.readErr
}

func (g *Graph) setErr(err error) {
	g.errMu.Lock()
	g.readErr = err
	g.errMu.Unlock()
}

// NewGraph creates an empty graph with no base URI.
func NewGraph() *Graph {
	return wrap(graph.NewGraph(), "")
}

// wrap returns a Graph over an existing rdflib graph.
func wrap(g *graph.Graph, baseURI string) *Graph {
	out := &Graph{baseURI: baseURI}
	out.rg.Store(g)
	return out
}

// rdf returns the rdflib graph, building it from src on first use. Safe for
// concurrent use, like the indexes.
func (g *Graph) rdf(ctx context.Context) (*graph.Graph, error) {
	if rg := g.rg.Load(); rg != nil {
		return rg, nil
	}
	g.rgMu.Lock()
	defer g.rgMu.Unlock()
	if rg := g.rg.Load(); rg != nil {
		return rg, nil
	}
	if g.over != nil {
		rg, err := g.rdfOverlay(ctx)
		if err != nil {
			return nil, err
		}
		g.rg.Store(rg)
		return rg, nil
	}
	rg := graph.NewGraph(graph.WithBase(g.baseURI))
	for _, t := range g.src {
		if err := rg.Add(ctx, t.Subject, t.Predicate, t.Object); err != nil {
			return nil, fmt.Errorf("shacl: building the rdflib graph of a streamed graph: %w", err)
		}
	}
	g.rg.Store(rg)
	return rg, nil
}

// defaultNamespaces are the bindings every new rdflib graph starts with,
// reported for a streamed graph without building one.
var defaultNamespaces = sync.OnceValue(func() []store.NamespaceBinding {
	var out []store.NamespaceBinding
	// A fresh in-memory graph: reading its namespaces cannot fail.
	for b, err := range graph.NewGraph().Namespaces(context.Background()) {
		if err != nil {
			break
		}
		out = append(out, b)
	}
	return out
})

// namespaces returns the prefix bindings, without building the rdflib graph
// of a streamed one (its parser binds none). They are read once, with the
// indexes (buildIndexes), so this does no store I/O of its own; a graph whose
// indexes could not be built reports none.
func (g *Graph) namespaces() []store.NamespaceBinding {
	if g.over != nil {
		return g.over.base.namespaces()
	}
	if g.rg.Load() == nil {
		return defaultNamespaces()
	}
	return g.ensureIndexes().ns
}

// LoadTurtleFile loads a Turtle file from disk.
func LoadTurtleFile(path string, opts ...turtle.Option) (*Graph, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	base := "file://" + path
	g := graph.NewGraph(graph.WithBase(base))
	parseOpts := append([]turtle.Option{}, opts...)
	parseOpts = append(parseOpts, turtle.WithBase(base))
	if err := turtle.Parse(context.Background(), g, f, parseOpts...); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	return wrap(g, base), nil
}

// LoadTurtle parses Turtle data from a reader.
func LoadTurtle(r io.Reader, base string, opts ...turtle.Option) (*Graph, error) {
	g := graph.NewGraph(graph.WithBase(base))
	parseOpts := append([]turtle.Option{}, opts...)
	parseOpts = append(parseOpts, turtle.WithBase(base))
	if err := turtle.Parse(context.Background(), g, r, parseOpts...); err != nil {
		return nil, err
	}
	return wrap(g, base), nil
}

// LoadTurtleString parses Turtle data from a string.
func LoadTurtleString(data, base string, opts ...turtle.Option) (*Graph, error) {
	return LoadTurtle(strings.NewReader(data), base, opts...)
}

// LoadJsonLDFile loads a JSON-LD file from disk.
func LoadJsonLDFile(path string, opts ...jsonld.Option) (*Graph, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	base := "file://" + path
	g := graph.NewGraph(graph.WithBase(base))
	parseOpts := append([]jsonld.Option{}, opts...)
	parseOpts = append(parseOpts, jsonld.WithBase(base))
	if err := jsonld.Parse(context.Background(), g, f, parseOpts...); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	return wrap(g, base), nil
}

// LoadJsonLD parses JSON-LD data from a reader.
//
// The triples are kept as parsed and indexed directly for validation; the
// rdflib graph a SPARQL constraint or Add needs is built only then (issue #48).
func LoadJsonLD(r io.Reader, base string, opts ...jsonld.Option) (*Graph, error) {
	parseOpts := append([]jsonld.Option{}, opts...)
	parseOpts = append(parseOpts, jsonld.WithBase(base))
	var src []term.Triple
	err := jsonld.ParseStream(r, func(s term.Subject, p term.URIRef, o term.Term) error {
		src = append(src, term.Triple{Subject: s, Predicate: p, Object: o})
		return nil
	}, parseOpts...)
	if err != nil {
		return nil, err
	}
	return &Graph{src: src, baseURI: base}, nil
}

// LoadJsonLDString parses JSON-LD data from a string.
func LoadJsonLDString(data, base string, opts ...jsonld.Option) (*Graph, error) {
	return LoadJsonLD(strings.NewReader(data), base, opts...)
}

// LoadNQuadsFile loads an N-Quads file from disk.
func LoadNQuadsFile(path string, opts ...nq.Option) (*Graph, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	base := "file://" + path
	g := graph.NewGraph(graph.WithBase(base))
	parseOpts := append([]nq.Option{}, opts...)
	parseOpts = append(parseOpts, nq.WithBase(base))
	if err := nq.Parse(context.Background(), g, f, parseOpts...); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	return wrap(g, base), nil
}

// LoadNQuads parses N-Quads data from a reader.
func LoadNQuads(r io.Reader, base string, opts ...nq.Option) (*Graph, error) {
	g := graph.NewGraph(graph.WithBase(base))
	parseOpts := append([]nq.Option{}, opts...)
	parseOpts = append(parseOpts, nq.WithBase(base))
	if err := nq.Parse(context.Background(), g, r, parseOpts...); err != nil {
		return nil, err
	}
	return wrap(g, base), nil
}

// LoadNQuadsString parses N-Quads data from a string.
func LoadNQuadsString(data, base string, opts ...nq.Option) (*Graph, error) {
	return LoadNQuads(strings.NewReader(data), base, opts...)
}

// NewGraphFromTriples returns a graph over triples the caller already holds in
// memory, for example triples built by Go code rather than parsed from a file.
//
// The triples are neither parsed nor copied into a store: validation reads the
// indexes built from them on first use, and the rdflib graph that SPARQL-based
// constraints, Add, Merge and SHACL-AF rules need is built only when one of
// them runs, as for LoadJsonLD (issue #48). A repeated triple is held once.
//
// The slice is not copied and must not be modified while the graph is in use.
// Like every Graph, the result is safe for concurrent reads.
func NewGraphFromTriples(triples []term.Triple, baseURI string) *Graph {
	return &Graph{src: triples, baseURI: baseURI}
}

// NewGraphFromRDF wraps an existing *graph.Graph as a *Graph, without copying
// its triples.
//
// This lets a caller pass a graph already loaded or backed by any
// store.Store implementation (including store/badgerstore or
// store/sqlitestore) into Validate without a separate parse/serialize round
// trip. baseURI is used the same way it is for the Load* constructors.
//
// The returned Graph builds its own lazy SPO/POS index over g's triples on
// first read (see ensureIndexes), and that index is a snapshot: it does not
// track later changes made to g directly. Mutate the wrapped graph only
// through this Graph's Add/Merge, which invalidate the index automatically,
// or call InvalidateIndexes after mutating g outside of it. Building the
// index also means every triple in g is materialized into memory at index
// time — wrapping a graph backed by a large persistent store will hold its
// full triple set in memory during validation.
//
// Reading g is store I/O, so the index is built here, with ctx, and a store
// error or a done context is returned instead of a graph that looks empty.
// After it returns, validation reads only the index.
func NewGraphFromRDF(ctx context.Context, g *graph.Graph, baseURI string) (*Graph, error) {
	out := wrap(g, baseURI)
	if _, err := out.ensureIndexesContext(ctx); err != nil {
		return nil, err
	}
	return out, nil
}

// InvalidateIndexes discards the lazily built SPO/POS indexes, forcing the
// next read to rebuild them from the wrapped graph. Call this after mutating
// the graph.Graph passed to NewGraphFromRDF directly, outside of this
// Graph's Add/Merge methods.
//
// On an overlay graph (Overlay) it does nothing: the overlay's indexes are
// all it has, and the base it reads must not change.
func (g *Graph) InvalidateIndexes() {
	if g.over != nil {
		return
	}
	g.invalidateIndexes()
}

// graphIndexes are the lookup tables All, Objects and Subjects read.
type graphIndexes struct {
	// Keyed by indexKey, not TermKey: a lookup builds no string.
	spo map[ikey]map[ikey][]Term // subject → predicate → []object
	pos map[ikey]map[ikey][]Term // predicate → object → []subject
	p   map[ikey][]Triple        // predicate → []Triple
	n   int                      // number of distinct triples
	ns  []store.NamespaceBinding // prefix bindings of a wrapped graph

	// reifies holds the rdf:reifies triples whose object is a triple term.
	// shacl.Term cannot represent a triple term, so spo/pos/p do not see them;
	// the reifier lookups of SHACL 1.2 read this instead of the store.
	reifies   []reifyEntry
	reifiesBy map[ikey][]term.TripleTerm // by reifier

	// under is the base of an overlay graph (Graph.Overlay): these indexes
	// then hold only the triples added over it, and every lookup reads both.
	under *graphIndexes
}

type reifyEntry struct {
	reifier Term
	tt      term.TripleTerm
}

// ensureIndexes returns the indexes, building them on first use.
//
// Validation reads a shapes graph from every goroutine that validates against
// it, so building the indexes lazily has to be safe to race on. Construction is
// serialised and the finished set published atomically; a second caller that
// arrives mid-build waits rather than seeing a half-filled map.
//
// The build reads the store with context.Background, and a failure leaves the
// partial index unpublished. Every entry point that has a context builds the
// indexes first with buildIndexes, so the failure reaches its caller; this form
// is only the lazy rebuild after Add or Merge, and it records the error (Err).
func (g *Graph) ensureIndexes() *graphIndexes {
	idx, err := g.ensureIndexesContext(context.Background())
	if err != nil {
		g.setErr(err)
	}
	return idx
}

// ensureIndexesContext is ensureIndexes reading the wrapped graph with ctx.
// An index built from a failed or abandoned read may be missing triples, so
// the error is returned and the index is not kept (the partial one is returned
// too, for the callers that cannot fail).
func (g *Graph) ensureIndexesContext(ctx context.Context) (*graphIndexes, error) {
	if idx := g.idx.Load(); idx != nil {
		return idx, nil
	}
	g.idxMu.Lock()
	defer g.idxMu.Unlock()
	if idx := g.idx.Load(); idx != nil {
		return idx, nil
	}

	idx := &graphIndexes{
		spo: make(map[ikey]map[ikey][]Term),
		pos: make(map[ikey]map[ikey][]Term),
		p:   make(map[ikey][]Triple),
	}
	// A streamed source may repeat a triple; a graph holds it once.
	dedup := g.rg.Load() == nil
	add := func(t term.Triple) {
		s := fromRDFLib(t.Subject)
		p := fromRDFLib(t.Predicate)
		o := fromRDFLib(t.Object)
		sk, pk, ok := indexKey(s), indexKey(p), indexKey(o)

		sp := idx.spo[sk]
		if sp == nil {
			sp = make(map[ikey][]Term)
			idx.spo[sk] = sp
		}
		if dedup {
			for _, have := range sp[pk] {
				if indexKey(have) == ok {
					return
				}
			}
		}
		sp[pk] = append(sp[pk], o)
		idx.n++

		// After the dedup check: a repeated rdf:reifies triple in a streamed
		// source must not list its reifier twice.
		if tt, ok := t.Object.(term.TripleTerm); ok && t.Predicate.Value() == RDF+"reifies" {
			idx.reifies = append(idx.reifies, reifyEntry{s, tt})
			if idx.reifiesBy == nil {
				idx.reifiesBy = make(map[ikey][]term.TripleTerm)
			}
			idx.reifiesBy[sk] = append(idx.reifiesBy[sk], tt)
		}

		po := idx.pos[pk]
		if po == nil {
			po = make(map[ikey][]Term)
			idx.pos[pk] = po
		}
		po[ok] = append(po[ok], s)

		idx.p[pk] = append(idx.p[pk], Triple{Subject: s, Predicate: p, Object: o})
	}
	if rg := g.rg.Load(); rg != nil {
		for t, err := range rg.Triples(ctx, nil, nil, nil) {
			if err != nil {
				return idx, fmt.Errorf("shacl: reading the graph: %w", err)
			}
			add(t)
		}
		for b, err := range rg.Namespaces(ctx) {
			if err != nil {
				return idx, fmt.Errorf("shacl: reading the graph's namespaces: %w", err)
			}
			idx.ns = append(idx.ns, b)
		}
	} else {
		for _, t := range g.src {
			add(t)
		}
	}

	if err := ctx.Err(); err != nil {
		return idx, err
	}
	g.idx.Store(idx)
	g.setErr(nil)
	return idx, nil
}

func (g *Graph) invalidateIndexes() {
	g.idx.Store(nil)
}

// Triples returns all triples in the graph, from its indexes.
func (g *Graph) Triples() []Triple {
	idx := g.ensureIndexes()
	result := make([]Triple, 0, idx.len())
	for ; idx != nil; idx = idx.under {
		for _, ts := range idx.p {
			result = append(result, ts...)
		}
	}
	return result
}

// All returns all triples matching the pattern. Nil arguments are wildcards.
// All returns every triple matching the pattern. A nil argument is a wildcard.
//
// The indexes cover the patterns the validator asks for most; anything else
// falls through to the underlying graph, which can match any combination.
func (g *Graph) All(s, p, o *Term) []Triple {
	return clip(g.ensureIndexes().all(s, p, o))
}

// all matches the pattern against idx and, for an overlay, its base.
func (idx *graphIndexes) all(s, p, o *Term) []Triple {
	if idx.under == nil {
		return idx.match(s, p, o)
	}
	return concatClipped(idx.under.all(s, p, o), idx.match(s, p, o))
}

// match matches the pattern against the triples idx itself holds.
func (idx *graphIndexes) match(s, p, o *Term) []Triple {
	switch {
	case s != nil && p != nil && o != nil:
		// A fully bound pattern is an existence check. It has to compare the
		// object rather than fall through to a wildcard scan, or Has reports
		// every triple as present in any non-empty graph.
		ok := indexKey(*o)
		for _, obj := range idx.spo[indexKey(*s)][indexKey(*p)] {
			if indexKey(obj) == ok {
				return []Triple{{Subject: *s, Predicate: *p, Object: *o}}
			}
		}
		return nil

	case s != nil && p != nil && o == nil:
		objs := idx.spo[indexKey(*s)][indexKey(*p)]
		result := make([]Triple, len(objs))
		for i, obj := range objs {
			result[i] = Triple{Subject: *s, Predicate: *p, Object: obj}
		}
		return result

	case s == nil && p != nil && o != nil:
		subs := idx.pos[indexKey(*p)][indexKey(*o)]
		result := make([]Triple, len(subs))
		for i, sub := range subs {
			result[i] = Triple{Subject: sub, Predicate: *p, Object: *o}
		}
		return result

	case s == nil && p != nil && o == nil:
		return idx.p[indexKey(*p)]

	case s != nil && p == nil:
		// Subject-bound, with the object possibly bound too.
		// Answered from the SPO index, so a streamed graph never has to
		// build its rdflib graph for it. Predicates are always IRIs, which
		// is what makes the key enough to rebuild one.
		var result []Triple
		var objKey ikey
		if o != nil {
			objKey = indexKey(*o)
		}
		for pk, objs := range idx.spo[indexKey(*s)] {
			pred := IRI(pk.value)
			for _, obj := range objs {
				if o == nil || indexKey(obj) == objKey {
					result = append(result, Triple{Subject: *s, Predicate: pred, Object: obj})
				}
			}
		}
		return result

	case s == nil && p == nil && o != nil:
		ok := o.TermKey()
		var result []Triple
		for _, t := range idx.own() {
			if t.Object.TermKey() == ok {
				result = append(result, t)
			}
		}
		return result
	}

	return idx.own()
}

// own returns the triples idx itself holds (not those of an overlay's base).
func (idx *graphIndexes) own() []Triple {
	result := make([]Triple, 0, idx.n)
	for _, ts := range idx.p {
		result = append(result, ts...)
	}
	return result
}

// One returns the first triple matching the pattern.
func (g *Graph) One(s, p, o *Term) (Triple, bool) {
	triples := g.All(s, p, o)
	if len(triples) == 0 {
		return Triple{}, false
	}
	return triples[0], true
}

// Has returns true if at least one triple matches the pattern.
func (g *Graph) Has(s, p, o *Term) bool {
	return len(g.All(s, p, o)) > 0
}

// Objects returns all objects of triples matching (s, p, ?).
func (g *Graph) Objects(s, p Term) []Term {
	return clip(g.ensureIndexes().objects(indexKey(s), indexKey(p)))
}

func (idx *graphIndexes) objects(sk, pk ikey) []Term {
	var own []Term
	if sp := idx.spo[sk]; sp != nil {
		own = sp[pk]
	}
	if idx.under == nil {
		return own
	}
	return concatClipped(idx.under.objects(sk, pk), own)
}

// Subjects returns all subjects of triples matching (?, p, o).
func (g *Graph) Subjects(p, o Term) []Term {
	return clip(g.ensureIndexes().subjects(indexKey(p), indexKey(o)))
}

func (idx *graphIndexes) subjects(pk, ok ikey) []Term {
	var own []Term
	if po := idx.pos[pk]; po != nil {
		own = po[ok]
	}
	if idx.under == nil {
		return own
	}
	return concatClipped(idx.under.subjects(pk, ok), own)
}

// RDFList follows an RDF list starting at head and returns all elements.
func (g *Graph) RDFList(head Term) []Term {
	var result []Term
	current := head
	nilTerm := IRI(RDFNil)
	firstPred := IRI(RDFFirst)
	restPred := IRI(RDFRest)
	visited := make(map[string]bool)
	for {
		if current.Equal(nilTerm) {
			break
		}
		key := current.TermKey()
		if visited[key] {
			break // cycle detected
		}
		visited[key] = true
		firsts := g.Objects(current, firstPred)
		if len(firsts) == 0 {
			break
		}
		result = append(result, firsts[0])
		rests := g.Objects(current, restPred)
		if len(rests) == 0 {
			break
		}
		current = rests[0]
	}
	return result
}

// Len returns the number of triples in the graph.
func (g *Graph) Len() int {
	return g.ensureIndexes().len()
}

// Add inserts a triple into the graph. The write goes to the wrapped store
// with ctx; a store error or a done context is returned and the triple is not
// indexed.
func (g *Graph) Add(ctx context.Context, s, p, o Term) error {
	if g.over != nil {
		return fmt.Errorf("%w: Add on an overlay graph", ErrReadOnly)
	}
	// Keep a built index up to date instead of discarding it: a caller that
	// adds a triple and then reads (SHACL-AF rules do, per inferred triple)
	// would otherwise rebuild the whole index every time, which is quadratic
	// in the number of triples added. A triple term has more bookkeeping
	// (reifies) and takes the discard path.
	idx := g.idx.Load()
	if idx == nil || s.IsTriple() || o.IsTriple() {
		g.invalidateIndexes()
		idx = nil
	}
	rg, err := g.rdf(ctx)
	if err != nil {
		g.invalidateIndexes()
		return err
	}
	if err := rg.Add(ctx, toSubject(s), toURIRef(p), toTerm(o)); err != nil {
		g.invalidateIndexes()
		return fmt.Errorf("shacl: adding a triple: %w", err)
	}
	if idx != nil {
		g.idxMu.Lock()
		idx.insert(s, p, o)
		g.idxMu.Unlock()
	}
	return nil
}

// Merge adds all triples from other into this graph. other is read from its
// indexes (build them with ctx first when it wraps a store); the writes go to
// this graph's store with ctx, and the first error stops the merge.
func (g *Graph) Merge(ctx context.Context, other *Graph) error {
	if g.over != nil {
		return fmt.Errorf("%w: Merge into an overlay graph", ErrReadOnly)
	}
	g.invalidateIndexes()
	if _, err := other.ensureIndexesContext(ctx); err != nil {
		return err
	}
	dst, err := g.rdf(ctx)
	if err != nil {
		return err
	}
	for _, t := range other.Triples() {
		if err := dst.Add(ctx, toSubject(t.Subject), toURIRef(t.Predicate), toTerm(t.Object)); err != nil {
			return fmt.Errorf("shacl: merging a graph: %w", err)
		}
	}
	return nil
}

// BaseURI returns the base URI of the graph.
func (g *Graph) BaseURI() string {
	return g.baseURI
}

// HasType checks if a node has rdf:type of the given class (including subclass reasoning).
func (g *Graph) HasType(node, class Term) bool {
	typePred := IRI(RDFType)
	types := g.Objects(node, typePred)
	for _, t := range types {
		if t.Equal(class) || g.IsSubClassOf(t, class) {
			return true
		}
	}
	return false
}

// IsSubClassOf checks if sub is a subclass of super (transitive).
func (g *Graph) IsSubClassOf(sub, super Term) bool {
	return g.isSubClassOfVisited(sub, super, make(map[string]bool))
}

func (g *Graph) isSubClassOfVisited(sub, super Term, visited map[string]bool) bool {
	if sub.Equal(super) {
		return true
	}
	key := sub.TermKey()
	if visited[key] {
		return false
	}
	visited[key] = true
	subclassPred := IRI(RDFSSubClassOf)
	parents := g.Objects(sub, subclassPred)
	for _, parent := range parents {
		if g.isSubClassOfVisited(parent, super, visited) {
			return true
		}
	}
	return false
}
