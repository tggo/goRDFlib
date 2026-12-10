package term

import (
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/tggo/goRDFlib/internal/iri"
)

// NamespaceManager provides prefix lookup for compact term representations.
type NamespaceManager interface {
	// Prefix attempts to compact a full IRI into a prefixed (CURIE) form such
	// as "foaf:name". It returns the compact form and true if a matching prefix
	// binding was found, or ("", false) otherwise.
	Prefix(uri string) (string, bool)
}

// Term is the interface implemented by all RDF term types.
type Term interface {
	// N3 returns the N-Triples/N3 representation of the term.
	// An optional NamespaceManager can be provided for prefixed output.
	N3(ns ...NamespaceManager) string

	// String returns a human-readable string representation.
	String() string

	// Equal returns true if this term is identical to other.
	Equal(other Term) bool

	// termType is a sealed marker preventing external implementations.
	termType() string
}

// Subject can be URIRef or BNode.
// The subject() marker method restricts implementations to URIRef and BNode.
type Subject interface {
	Term
	subject()
}

// Predicate is always URIRef.
type Predicate = URIRef

// --- URIRef ---

// URIRef represents an IRI reference.
// Ported from: rdflib.term.URIRef
//
// Only the TermKey ("U:" + IRI) is stored; the IRI is a substring of it. One
// string per IRI instead of two, and a 16-byte struct (issue #53).
type URIRef struct {
	key string
}

// uriKey builds a URIRef key.
func uriKey(value string) string { return "U:" + value }

func (u URIRef) subject()         {}
func (u URIRef) termType() string { return "URIRef" }

// Value returns the IRI string.
func (u URIRef) Value() string { return u.value() }

// value strips the "U:" from the key; the zero URIRef has an empty value.
func (u URIRef) value() string {
	if u.key == "" {
		return ""
	}
	return u.key[2:]
}

// String returns the IRI string.
func (u URIRef) String() string { return u.value() }

// Equal returns true if other is a URIRef with the same value.
func (u URIRef) Equal(other Term) bool {
	if o, ok := other.(URIRef); ok {
		return u.value() == o.value()
	}
	return false
}

// N3 returns the N-Triples representation: <iri>.
// If a NamespaceManager is provided and can abbreviate the IRI, the prefixed form is returned.
func (u URIRef) N3(ns ...NamespaceManager) string {
	if len(ns) > 0 && ns[0] != nil {
		if prefix, ok := ns[0].Prefix(u.value()); ok {
			return prefix
		}
	}
	return "<" + u.value() + ">"
}

// Defrag returns a new URIRef without the fragment identifier.
func (u URIRef) Defrag() URIRef {
	if i := strings.Index(u.value(), "#"); i >= 0 {
		return NewURIRefUnsafe(u.value()[:i])
	}
	return u
}

// Fragment returns the fragment identifier (without #), or empty string.
func (u URIRef) Fragment() string {
	if i := strings.Index(u.value(), "#"); i >= 0 {
		return u.value()[i+1:]
	}
	return ""
}

// isValidIRI checks that an IRI does not contain forbidden characters.
// Forbidden: the control characters and space (#x00-#x20) and < > " { } | \ ^ `,
// which is the set Turtle 1.1 [18] IRIREF and N-Triples exclude, and which
// RFC 3987 does not allow unescaped either. rdflib #625: a TAB used to pass.
// Ported from: rdflib.term._is_valid_uri
func isValidIRI(s string) bool {
	for _, c := range s {
		if c <= 0x20 {
			return false
		}
		switch c {
		case '<', '>', '"', '{', '}', '|', '\\', '^', '`':
			return false
		}
	}
	return true
}

// ValidIRI reports whether s contains none of the characters an IRI in
// Turtle, TriG, N-Triples or N-Quads can never hold: #x00-#x20 and
// < > " { } | \ ^ `. These cannot be written even as \u escapes. It does
// not check that s is absolute or otherwise well-formed. NewURIRef applies the
// same check; NewURIRefUnsafe does not.
func ValidIRI(s string) bool {
	return isValidIRI(s)
}

// NewURIRefUnsafe creates a URIRef without validation.
// Use for trusted/internal IRIs only. For user-provided input, use NewURIRef.
func NewURIRefUnsafe(value string) URIRef {
	return URIRef{key: uriKey(value)}
}

// MustURIRef is like NewURIRefUnsafe but exported for cross-package use.
func MustURIRef(value string) URIRef {
	return URIRef{key: uriKey(value)}
}

// NewURIRef creates a new URIRef, validating that it contains no forbidden
// characters (see ValidIRI).
// Ported from: rdflib.term.URIRef.__new__
func NewURIRef(value string) (URIRef, error) {
	if !isValidIRI(value) {
		return URIRef{}, fmt.Errorf("%w: %q contains forbidden characters", ErrInvalidIRI, value)
	}
	return URIRef{key: uriKey(value)}, nil
}

// NewURIRefWithBase creates a new URIRef by resolving value against a base IRI.
// Ported from: rdflib.term.URIRef.__new__ with base parameter
func NewURIRefWithBase(value, base string) (URIRef, error) {
	if base != "" {
		// RFC 3986 §5.1: a base has a scheme. internal/iri.Resolve returns the
		// reference unchanged for one that has none, which would hide the error.
		if !iri.IsAbsolute(base) {
			return URIRef{}, fmt.Errorf("%w: invalid base %q: no scheme", ErrInvalidIRI, base)
		}
		// Never net/url here: it percent-encodes non-ASCII, drops an empty
		// fragment and mangles opaque bases such as urn:x:a.
		value = iri.Resolve(base, value)
	}
	return NewURIRef(value)
}

// --- BNode ---

// BNode represents a blank node.
// Ported from: rdflib.term.BNode
//
// Only the TermKey ("B:" + label) is stored, as for URIRef.
type BNode struct {
	key string
}

func (b BNode) subject()         {}
func (b BNode) termType() string { return "BNode" }

// Value returns the blank node identifier.
func (b BNode) Value() string { return b.value() }

// value strips the "B:" from the key; the zero BNode has an empty value.
func (b BNode) value() string {
	if b.key == "" {
		return ""
	}
	return b.key[2:]
}

// String returns the blank node identifier.
func (b BNode) String() string { return b.value() }

// Equal returns true if other is a BNode with the same identifier.
func (b BNode) Equal(other Term) bool {
	if o, ok := other.(BNode); ok {
		return b.value() == o.value()
	}
	return false
}

// N3 returns the N-Triples representation: _:id.
func (b BNode) N3(ns ...NamespaceManager) string {
	return "_:" + b.value()
}

// Skolemize returns a URIRef that deterministically represents this blank node.
// The optional basepath parameter specifies the path prefix (default: ".well-known/genid/").
// Ported from: rdflib.term.BNode.skolemize
func (b BNode) Skolemize(authority string, basepath ...string) URIRef {
	if !strings.HasSuffix(authority, "/") {
		authority += "/"
	}
	bp := ".well-known/genid/"
	if len(basepath) > 0 && basepath[0] != "" {
		bp = basepath[0]
		if !strings.HasSuffix(bp, "/") {
			bp += "/"
		}
	}
	return NewURIRefUnsafe(authority + bp + b.value())
}

// NewBNode creates a new BNode with a unique auto-generated identifier.
// The id format is "N" + 32 hex chars from a UUID4, matching Python rdflib's default.
// Ported from: rdflib.term.BNode.__new__
func NewBNode(id ...string) BNode {
	var v string
	if len(id) > 0 && id[0] != "" {
		v = id[0]
	} else {
		u := uuid.New()
		v = "N" + hex.EncodeToString(u[:])
	}
	return BNode{key: "B:" + v}
}

// --- Variable ---

// Variable represents a SPARQL query variable.
// Ported from: rdflib.term.Variable
type Variable struct {
	Name string
}

func (v Variable) termType() string { return "Variable" }

// String returns "?name".
func (v Variable) String() string {
	return "?" + v.Name
}

// N3 returns "?name".
func (v Variable) N3(ns ...NamespaceManager) string {
	return "?" + v.Name
}

// Equal returns true if other is a Variable with the same name.
func (v Variable) Equal(other Term) bool {
	if o, ok := other.(Variable); ok {
		return v.Name == o.Name
	}
	return false
}

// NewVariable creates a new Variable.
func NewVariable(name string) Variable {
	return Variable{Name: name}
}
