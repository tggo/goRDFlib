package jsonld

import (
	"context"
	"fmt"
	"io"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/internal/stream"
)

// QuadHandler receives each statement of a JSON-LD document with its graph
// name (issue #92). graph is nil for the default graph, otherwise the
// URIRef or BNode the document names the graph with: `{"@id": G, "@graph":
// [...]}`. A blank-node graph name is the same BNode as that label anywhere
// else in the document. Returning a non-nil error stops the delivery.
//
// It has the shape of trig.QuadHandler and nq.StreamHandler.
type QuadHandler func(s rdflibgo.Subject, p rdflibgo.URIRef, o rdflibgo.Term, graph rdflibgo.Term) error

// ParseQuadStream is ParseStreamContext keeping graph names: every
// statement reaches h with the graph it was written in, instead of being
// flattened into the default graph. Everything else is as for ParseStream:
// the same options, provenance and error behavior, and nothing is delivered
// unless the whole document converted.
//
// The default graph is delivered first, then each named graph, ordered by
// name (blank-node names sort by json-gold's label, so their place is fixed
// for a document but not meaningful). Within a graph the order is
// json-gold's.
func ParseQuadStream(ctx context.Context, r io.Reader, h QuadHandler, opts ...Option) error {
	if h == nil {
		return ErrNilHandler
	}
	var cfg config
	for _, o := range opts {
		o(&cfg)
	}
	stop := stream.New(ctx)
	if err := stop.Poll(); err != nil {
		return err
	}
	return parse(stop.Reader(r), &cfg, func(st statement) error {
		if err := stop.Tick(); err != nil {
			return err
		}
		if err := h(st.s, st.p, st.o, st.g); err != nil {
			return fmt.Errorf("jsonld: %w", err)
		}
		return nil
	})
}

// ParseDataset parses a JSON-LD document into ds, keeping graph names:
// statements of the default graph go to ds's default graph, those of a
// named graph to ds.Graph(name). It matches trig.ParseDataset. Options and
// failure behavior are ParseQuadStream's; a store failure stops it and is
// returned (wrapped), leaving what was added so far in ds.
//
// A named graph with no statements (`{"@id": G, "@graph": []}`) does not
// create a graph in ds: json-gold's RDF conversion does not report it.
func ParseDataset(ctx context.Context, ds *graph.Dataset, r io.Reader, opts ...Option) error {
	def := ds.DefaultContext()
	return ParseQuadStream(ctx, r, func(s rdflibgo.Subject, p rdflibgo.URIRef, o rdflibgo.Term, g rdflibgo.Term) error {
		target := def
		if g != nil {
			target = ds.Graph(g)
		}
		if err := target.Add(ctx, s, p, o); err != nil {
			return fmt.Errorf("adding to dataset: %w", err)
		}
		return nil
	}, opts...)
}
