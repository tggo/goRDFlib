package sparql

import (
	"context"
	"errors"
	"strings"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/graph"
)

// A ContextFunction that cancels the context, or fails because it is done,
// must end the query with the cancellation, though far fewer than
// cancelCheckInterval rows were evaluated.
func TestContextFunctionCancellationIsReported(t *testing.T) {
	g := graph.NewGraph()
	for i := range 3 {
		if err := g.Add(t.Context(), rdflibgo.NewURIRefUnsafe("urn:s"), rdflibgo.NewURIRefUnsafe("urn:p"), rdflibgo.NewLiteral(i)); err != nil {
			t.Fatal(err)
		}
	}
	for name, ret := range map[string]func(ctx context.Context) (rdflibgo.Term, error){
		"returns an error": func(ctx context.Context) (rdflibgo.Term, error) { return nil, ctx.Err() },
		"returns a value":  func(ctx context.Context) (rdflibgo.Term, error) { return rdflibgo.NewLiteral(1), nil },
	} {
		t.Run(name, func(t *testing.T) {
			var cancel context.CancelFunc
			iri := "http://example.org/fn#cancelling-" + strings.ReplaceAll(name, " ", "-")
			MustRegisterContextFunction(iri, func(ctx context.Context, _ []rdflibgo.Term) (rdflibgo.Term, error) {
				cancel()
				return ret(ctx)
			})
			t.Cleanup(func() { UnregisterFunction(iri) })
			ctx, c := context.WithCancel(t.Context())
			cancel = c
			defer c()
			res, err := QueryContext(ctx, g, `SELECT ?o (<`+iri+`>(?o) AS ?x) WHERE { <urn:s> <urn:p> ?o }`)
			if !errors.Is(err, ErrQueryCancelled) || !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want ErrQueryCancelled wrapping context.Canceled", err)
			}
			if res != nil {
				t.Errorf("got a result with the error: %v", res)
			}
		})
	}
}
