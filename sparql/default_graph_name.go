package sparql

import (
	"context"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/store"
)

// The default graph has an IRI, store.DefaultGraph (<urn:x-rdflib:default>),
// and a constant GRAPH <that IRI> { ... } addresses the dataset's default
// graph, the way a nil context and DefaultGraph do in every store, and the
// way FROM, USING and the graph management operations of the endpoint do.
//
//   - It is decided on the parsed term, so a prefixed name that expands to the
//     IRI and a relative IRI that resolves to it behave like the written IRI.
//   - A dataset that lists the IRI among its named graphs wins: that entry is
//     found first (an endpoint serving FROM NAMED <urn:x-rdflib:default>).
//   - A dataset clause (FROM, FROM NAMED, USING, USING NAMED) or a caller's
//     WithoutDefaultGraphName excludes the default graph from the dataset, and
//     then the IRI names no graph and matches nothing (§13.2).
//   - GRAPH ?g never ranges over it: the default graph is not a named graph.
//     Only a constant name reaches it.
//   - Nested inside GRAPH <g> it is still the dataset's default graph, not g.

// WithoutDefaultGraphName returns a context under which GRAPH <default-graph
// IRI> matches nothing unless the dataset lists it as a named graph. A caller
// that builds a restricted dataset itself (the endpoint, for protocol
// default-graph-uri and named-graph-uri) uses it, since the graph it passes to
// the engine is then a merge, not the default graph the IRI names.
func WithoutDefaultGraphName(ctx context.Context) context.Context {
	return context.WithValue(ctx, noDefaultGraphNameKey{}, true)
}

type noDefaultGraphNameKey struct{}

func defaultGraphNameExcluded(ctx context.Context) bool {
	b, _ := ctx.Value(noDefaultGraphNameKey{}).(bool)
	return b
}

// setDefaultGraphName makes g the graph a constant GRAPH <default IRI> reads,
// unless the caller excluded it.
func (e *evalCtx) setDefaultGraphName(g *rdflibgo.Graph) {
	if offDefaultGraphName || defaultGraphNameExcluded(e.ctx) {
		return
	}
	e.defaultName = g
}

// graphNamed looks a constant graph name up: the dataset's named graphs first,
// then the default graph under its own IRI.
func (e *evalCtx) graphNamed(named map[string]*rdflibgo.Graph, iri string) (*rdflibgo.Graph, bool) {
	if g, ok := named[iri]; ok {
		return g, true
	}
	if e != nil && e.defaultName != nil && iri == store.DefaultGraphIRI {
		return e.defaultName, true
	}
	return nil, false
}
