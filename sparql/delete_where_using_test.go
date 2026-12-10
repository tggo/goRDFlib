package sparql

import (
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/term"
)

// DeleteWhereOp.Using restricts what the WHERE part matches, as USING does
// for DELETE/INSERT: only g1's triples match, and the template still
// deletes from the dataset's own graphs.
func TestDeleteWhereUsing(t *testing.T) {
	ctx := t.Context()
	ex := func(s string) term.URIRef { return term.NewURIRefUnsafe("http://example.org/" + s) }
	def := rdflibgo.NewGraph()
	def.Add(ctx, ex("a"), ex("p"), ex("o"))
	def.Add(ctx, ex("b"), ex("p"), ex("o"))
	g1 := rdflibgo.NewGraph()
	g1.Add(ctx, ex("a"), ex("p"), ex("o"))
	ds := &Dataset{Default: def, NamedGraphs: map[string]*rdflibgo.Graph{"http://example.org/g1": g1}}

	u, err := ParseUpdate(`DELETE WHERE { ?s <http://example.org/p> <http://example.org/o> }`)
	if err != nil {
		t.Fatal(err)
	}
	u.Operations[0].(*DeleteWhereOp).Using = []UsingClause{{IRI: "http://example.org/g1"}}
	if err := EvalUpdateContext(ctx, ds, u); err != nil {
		t.Fatal(err)
	}
	if ok, _ := def.Contains(ctx, ex("a"), ex("p"), ex("o")); ok {
		t.Error("ex:a matched in g1 and was not deleted from the default graph")
	}
	if ok, _ := def.Contains(ctx, ex("b"), ex("p"), ex("o")); !ok {
		t.Error("ex:b is not in the USING dataset but was deleted")
	}
}
