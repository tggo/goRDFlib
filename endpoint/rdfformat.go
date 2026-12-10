package endpoint

import (
	"context"
	"errors"
	"io"
	"sync/atomic"

	"github.com/piprate/json-gold/ld"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/jsonld"
	"github.com/tggo/goRDFlib/nq"
	"github.com/tggo/goRDFlib/nt"
	"github.com/tggo/goRDFlib/rdfxml"
	"github.com/tggo/goRDFlib/trig"
	"github.com/tggo/goRDFlib/turtle"
)

// rdfFormat is an RDF serialization the handler writes (CONSTRUCT results,
// graph reads, the service description) and possibly reads (Graph Store PUT
// and POST).
type rdfFormat struct {
	offer
	contentType string
	// formatIRI is the W3C format IRI for the service description.
	formatIRI string
	serialize func(ctx context.Context, g *graph.Graph, w io.Writer) error
	// parse is nil for formats that describe a dataset rather than one graph.
	parse func(ctx context.Context, g *graph.Graph, r io.Reader, base string) error
}

// ErrRemoteContext is returned when a JSON-LD body references a remote
// @context. The handler never fetches one: doing so on behalf of a client is a
// server-side request forgery risk. Inline the context instead.
var ErrRemoteContext = errors.New("endpoint: remote JSON-LD contexts are not fetched; inline the @context")

// remoteContextError is a JSON-LD parse failure caused by a remote @context.
// Its text is the parser's own; errors.Is tells the cause.
type remoteContextError struct{ err error }

func (e remoteContextError) Error() string        { return e.err.Error() }
func (e remoteContextError) Unwrap() error        { return e.err }
func (e remoteContextError) Is(target error) bool { return target == ErrRemoteContext }

// noRemoteLoader refuses every document and remembers that it did. One per
// parse.
type noRemoteLoader struct{ refused atomic.Bool }

func (l *noRemoteLoader) LoadDocument(u string) (*ld.RemoteDocument, error) {
	l.refused.Store(true)
	return nil, ld.NewJsonLdError(ld.LoadingRemoteContextFailed, ErrRemoteContext.Error()+": "+u)
}

// rdfFormats is the server preference order for RDF responses. Turtle comes
// first: GSP §5.2 requires RDF/XML, Turtle or N-Triples when there is no
// Accept header.
var rdfFormats = []rdfFormat{
	{
		offer:       offer{mediaType: "text/turtle", aliases: []string{"application/x-turtle", "text/n3", "text/rdf+n3"}},
		contentType: "text/turtle; charset=utf-8",
		formatIRI:   "http://www.w3.org/ns/formats/Turtle",
		serialize:   func(ctx context.Context, g *graph.Graph, w io.Writer) error { return turtle.Serialize(ctx, g, w) },
		parse: func(ctx context.Context, g *graph.Graph, r io.Reader, base string) error {
			return turtle.Parse(ctx, g, r, turtle.WithBase(base))
		},
	},
	{
		offer:       offer{mediaType: "application/n-triples", aliases: []string{"text/plain"}},
		contentType: "application/n-triples",
		formatIRI:   "http://www.w3.org/ns/formats/N-Triples",
		serialize:   func(ctx context.Context, g *graph.Graph, w io.Writer) error { return nt.Serialize(ctx, g, w) },
		parse: func(ctx context.Context, g *graph.Graph, r io.Reader, base string) error {
			return nt.Parse(ctx, g, r, nt.WithBase(base))
		},
	},
	{
		offer:       offer{mediaType: "application/ld+json", aliases: []string{"application/json"}},
		contentType: "application/ld+json",
		formatIRI:   "http://www.w3.org/ns/formats/JSON-LD",
		serialize:   func(ctx context.Context, g *graph.Graph, w io.Writer) error { return jsonld.Serialize(ctx, g, w) },
		parse: func(ctx context.Context, g *graph.Graph, r io.Reader, base string) error {
			loader := &noRemoteLoader{}
			err := jsonld.Parse(ctx, g, r, jsonld.WithBase(base), jsonld.WithDocumentLoader(loader))
			if err != nil && loader.refused.Load() {
				// json-gold flattens the loader's error to text; keep the
				// sentinel so errors.Is(err, ErrRemoteContext) holds.
				return remoteContextError{err}
			}
			return err
		},
	},
	{
		offer:       offer{mediaType: "application/rdf+xml", aliases: []string{"application/xml", "text/xml"}},
		contentType: "application/rdf+xml",
		formatIRI:   "http://www.w3.org/ns/formats/RDF_XML",
		serialize:   func(ctx context.Context, g *graph.Graph, w io.Writer) error { return rdfxml.Serialize(ctx, g, w) },
		parse: func(ctx context.Context, g *graph.Graph, r io.Reader, base string) error {
			return rdfxml.Parse(ctx, g, r, rdfxml.WithBase(base))
		},
	},
	{
		offer:       offer{mediaType: "application/trig"},
		contentType: "application/trig",
		formatIRI:   "http://www.w3.org/ns/formats/TriG",
		serialize:   func(ctx context.Context, g *graph.Graph, w io.Writer) error { return trig.Serialize(ctx, g, w) },
	},
	{
		offer:       offer{mediaType: "application/n-quads"},
		contentType: "application/n-quads",
		formatIRI:   "http://www.w3.org/ns/formats/N-Quads",
		serialize:   func(ctx context.Context, g *graph.Graph, w io.Writer) error { return nq.Serialize(ctx, g, w) },
	},
}

var rdfOffers = func() []offer {
	out := make([]offer, len(rdfFormats))
	for i, f := range rdfFormats {
		out[i] = f.offer
	}
	return out
}()

// negotiateRDF returns the RDF format for an Accept header, or nil.
func negotiateRDF(accept string) *rdfFormat {
	i := negotiate(accept, rdfOffers)
	if i < 0 {
		return nil
	}
	return &rdfFormats[i]
}

// rdfFormatFor returns the parseable RDF format for a request media type, or
// nil. An empty media type is RDF/XML, as GSP §5.3 recommends.
func rdfFormatFor(mt string) *rdfFormat {
	if mt == "" {
		mt = "application/rdf+xml"
	}
	for i := range rdfFormats {
		f := &rdfFormats[i]
		if f.parse == nil {
			continue
		}
		if f.mediaType == mt {
			return f
		}
		for _, a := range f.aliases {
			if a == mt {
				return f
			}
		}
	}
	return nil
}
