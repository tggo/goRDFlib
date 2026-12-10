package reasoning

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/namespace"
	"github.com/tggo/goRDFlib/term"
)

func hasRule(ic []Inconsistency, rule string) bool {
	for _, i := range ic {
		if i.Rule == rule {
			return true
		}
	}
	return false
}

func has(t *testing.T, g *graph.Graph, s term.Subject, p term.URIRef, o term.Term) bool {
	t.Helper()
	return mustV(g.Contains(t.Context(), s, p, o))
}

func TestOWLRL_EqRepP(t *testing.T) {
	ctx := t.Context()
	g := graph.NewGraph()
	p1, p2 := ex.Term("p1"), ex.Term("p2")
	g.Add(ctx, p1, namespace.OWL.SameAs, p2)
	g.Add(ctx, exA, p1, exB)
	if _, err := OWLRLClosure(ctx, g); err != nil {
		t.Fatal(err)
	}
	if !has(t, g, exA, p2, exB) {
		t.Error("eq-rep-p: a p2 b not inferred")
	}
}

func TestOWLRL_BNodeDisjointClasses(t *testing.T) {
	ctx := t.Context()
	c1, c2 := term.NewBNode("c1"), term.NewBNode("c2")

	g := graph.NewGraph()
	g.Add(ctx, c1, namespace.OWL.DisjointWith, c2)
	g.Add(ctx, exX, namespace.RDF.Type, c1)
	g.Add(ctx, exX, namespace.RDF.Type, c2)
	_, ic, _ := OWLRLClosureCheck(ctx, g)
	if !hasRule(ic, "cax-dw") {
		t.Error("cax-dw missed for blank-node classes")
	}

	g = graph.NewGraph()
	node := term.NewBNode("adc")
	g.Add(ctx, node, namespace.RDF.Type, namespace.OWL.AllDisjointClasses)
	g.Add(ctx, node, namespace.OWL.Members, buildRDFList(g, []term.Term{c1, c2, exA}))
	g.Add(ctx, exX, namespace.RDF.Type, c1)
	g.Add(ctx, exX, namespace.RDF.Type, c2)
	_, ic, _ = OWLRLClosureCheck(ctx, g)
	if !hasRule(ic, "cax-adc") {
		t.Error("cax-adc missed for blank-node classes")
	}
}

// The store yields objects in no fixed order, so each case runs on many fresh
// graphs: with literals first the old anchor on objs[0] found nothing.
func TestOWLRL_SameAsRulesDoNotDependOnObjectOrder(t *testing.T) {
	ctx := t.Context()
	lits := func(g *graph.Graph, p term.URIRef) {
		for i := 0; i < 6; i++ {
			g.Add(ctx, exX, p, term.NewLiteral(fmt.Sprintf("v%d", i)))
		}
		g.Add(ctx, exX, p, exY)
		g.Add(ctx, exX, p, exB)
	}
	for i := 0; i < 30; i++ {
		// prp-fp
		g := graph.NewGraph()
		g.Add(ctx, exP, namespace.RDF.Type, namespace.OWL.FunctionalProperty)
		lits(g, exP)
		OWLRLClosure(ctx, g)
		if !has(t, g, exY, namespace.OWL.SameAs, exB) {
			t.Fatalf("prp-fp: y sameAs b missing (run %d)", i)
		}

		// cls-maxc2
		r := term.NewBNode("r")
		g = graph.NewGraph()
		g.Add(ctx, r, namespace.RDF.Type, namespace.OWL.Restriction)
		g.Add(ctx, r, namespace.OWL.OnProperty, exP)
		g.Add(ctx, r, namespace.OWL.MaxCardinality, term.NewLiteral("1", term.WithDatatype(term.XSDInteger)))
		g.Add(ctx, exX, namespace.RDF.Type, r)
		lits(g, exP)
		OWLRLClosure(ctx, g)
		if !has(t, g, exY, namespace.OWL.SameAs, exB) {
			t.Fatalf("cls-maxc2: y sameAs b missing (run %d)", i)
		}

		// cls-maxqc4 (onClass owl:Thing)
		g = graph.NewGraph()
		g.Add(ctx, r, namespace.RDF.Type, namespace.OWL.Restriction)
		g.Add(ctx, r, namespace.OWL.OnProperty, exP)
		g.Add(ctx, r, namespace.OWL.MaxQualifiedCardinality, term.NewLiteral("1", term.WithDatatype(term.XSDInteger)))
		g.Add(ctx, r, namespace.OWL.OnClass, namespace.OWL.Thing)
		g.Add(ctx, exX, namespace.RDF.Type, r)
		lits(g, exP)
		OWLRLClosure(ctx, g)
		if !has(t, g, exY, namespace.OWL.SameAs, exB) {
			t.Fatalf("cls-maxqc4: y sameAs b missing (run %d)", i)
		}
	}
}

func TestOWLRL_SeveralAxiomsOnOneClass(t *testing.T) {
	ctx := t.Context()
	C := ex.Term("C")
	D, E := ex.Term("D"), ex.Term("E")

	t.Run("intersectionOf", func(t *testing.T) {
		g := graph.NewGraph()
		g.Add(ctx, C, namespace.OWL.IntersectionOf, buildRDFList(g, []term.Term{exA, exB}))
		g.Add(ctx, C, namespace.OWL.IntersectionOf, buildRDFList(g, []term.Term{D, E}))
		g.Add(ctx, exX, namespace.RDF.Type, exA)
		g.Add(ctx, exX, namespace.RDF.Type, exB)
		g.Add(ctx, exY, namespace.RDF.Type, D)
		g.Add(ctx, exY, namespace.RDF.Type, E)
		OWLRLClosure(ctx, g)
		if !has(t, g, exX, namespace.RDF.Type, C) || !has(t, g, exY, namespace.RDF.Type, C) {
			t.Error("both intersectionOf axioms must apply")
		}
	})
	t.Run("unionOf", func(t *testing.T) {
		g := graph.NewGraph()
		g.Add(ctx, C, namespace.OWL.UnionOf, buildRDFList(g, []term.Term{exA, exB}))
		g.Add(ctx, C, namespace.OWL.UnionOf, buildRDFList(g, []term.Term{D, E}))
		g.Add(ctx, exX, namespace.RDF.Type, exA)
		g.Add(ctx, exY, namespace.RDF.Type, E)
		OWLRLClosure(ctx, g)
		if !has(t, g, exX, namespace.RDF.Type, C) || !has(t, g, exY, namespace.RDF.Type, C) {
			t.Error("both unionOf axioms must apply")
		}
	})
	t.Run("oneOf", func(t *testing.T) {
		g := graph.NewGraph()
		g.Add(ctx, C, namespace.OWL.OneOf, buildRDFList(g, []term.Term{exX}))
		g.Add(ctx, C, namespace.OWL.OneOf, buildRDFList(g, []term.Term{exY}))
		OWLRLClosure(ctx, g)
		if !has(t, g, exX, namespace.RDF.Type, C) || !has(t, g, exY, namespace.RDF.Type, C) {
			t.Error("both oneOf axioms must apply")
		}
	})
	t.Run("complementOf", func(t *testing.T) {
		g := graph.NewGraph()
		g.Add(ctx, C, namespace.OWL.ComplementOf, D)
		g.Add(ctx, C, namespace.OWL.ComplementOf, E)
		g.Add(ctx, exX, namespace.RDF.Type, C)
		g.Add(ctx, exX, namespace.RDF.Type, D)
		_, ic, _ := OWLRLClosureCheck(ctx, g)
		if !hasRule(ic, "cls-com") {
			t.Error("cls-com missed the first complementOf")
		}
		g = graph.NewGraph()
		g.Add(ctx, C, namespace.OWL.ComplementOf, D)
		g.Add(ctx, C, namespace.OWL.ComplementOf, E)
		g.Add(ctx, exX, namespace.RDF.Type, C)
		g.Add(ctx, exX, namespace.RDF.Type, E)
		_, ic, _ = OWLRLClosureCheck(ctx, g)
		if !hasRule(ic, "cls-com") {
			t.Error("cls-com missed the second complementOf")
		}
	})
	t.Run("hasKey", func(t *testing.T) {
		// Each axiom alone keys the class: x and y agree on q only.
		// Whichever axiom was written last must not be the only one kept.
		for _, agree := range []term.URIRef{exP, exQ} {
			other := exP
			if agree == exP {
				other = exQ
			}
			g := graph.NewGraph()
			g.Add(ctx, C, namespace.OWL.HasKey, buildRDFList(g, []term.Term{exP}))
			g.Add(ctx, C, namespace.OWL.HasKey, buildRDFList(g, []term.Term{exQ}))
			g.Add(ctx, exX, namespace.RDF.Type, C)
			g.Add(ctx, exY, namespace.RDF.Type, C)
			g.Add(ctx, exX, agree, term.NewLiteral("k"))
			g.Add(ctx, exY, agree, term.NewLiteral("k"))
			g.Add(ctx, exX, other, term.NewLiteral("1"))
			g.Add(ctx, exY, other, term.NewLiteral("2"))
			OWLRLClosure(ctx, g)
			if !has(t, g, exX, namespace.OWL.SameAs, exY) {
				t.Errorf("hasKey axiom on %s not applied", agree.N3())
			}
		}
	})
}

func TestOWLRL_ReflexiveInconsistencies(t *testing.T) {
	ctx := t.Context()
	check := func(name, rule string, build func(g *graph.Graph)) {
		t.Run(name, func(t *testing.T) {
			g := graph.NewGraph()
			build(g)
			_, ic, err := OWLRLClosureCheck(ctx, g)
			if err != nil {
				t.Fatal(err)
			}
			if !hasRule(ic, rule) {
				t.Errorf("%s not reported: %v", rule, ic)
			}
		})
	}
	check("prp-asyp x p x", "prp-asyp", func(g *graph.Graph) {
		g.Add(ctx, exP, namespace.RDF.Type, namespace.OWL.AsymmetricProperty)
		g.Add(ctx, exX, exP, exX)
	})
	check("prp-pdw p disjoint p", "prp-pdw", func(g *graph.Graph) {
		g.Add(ctx, exP, namespace.OWL.PropertyDisjointWith, exP)
		g.Add(ctx, exX, exP, exY)
	})
	check("cax-dw C disjoint C", "cax-dw", func(g *graph.Graph) {
		g.Add(ctx, exA, namespace.OWL.DisjointWith, exA)
		g.Add(ctx, exX, namespace.RDF.Type, exA)
	})
	check("eq-diff1 x differentFrom x", "eq-diff1", func(g *graph.Graph) {
		g.Add(ctx, exX, namespace.OWL.DifferentFrom, exX)
	})
	check("eq-diff1 literal object", "eq-diff1", func(g *graph.Graph) {
		l := term.NewLiteral("v")
		g.Add(ctx, exX, namespace.OWL.SameAs, l)
		g.Add(ctx, exX, namespace.OWL.DifferentFrom, l)
	})
}

// Ladder: n layers of two nodes, each linked to both nodes of the next:
// 2^n routes through a chain of n steps, only 2n distinct nodes.
func TestOWLRL_PropertyChainIsNotExponential(t *testing.T) {
	ctx := t.Context()
	const n = 24
	node := func(l, i int) term.URIRef { return ex.Term(fmt.Sprintf("n%d_%d", l, i)) }
	g := graph.NewGraph()
	var items []term.Term
	for i := 0; i < n; i++ {
		items = append(items, exP)
	}
	q := ex.Term("reach")
	g.Add(ctx, q, namespace.OWL.PropertyChainAxiom, buildRDFList(g, items))
	for l := 0; l < n; l++ {
		for i := 0; i < 2; i++ {
			for j := 0; j < 2; j++ {
				g.Add(ctx, node(l, i), exP, node(l+1, j))
			}
		}
	}
	done := make(chan struct{})
	start := time.Now()
	go func() { defer close(done); OWLRLClosure(ctx, g) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("chain evaluation still running after 10s (exponential)")
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("chain took %v", time.Since(start))
	}
	if !has(t, g, node(0, 0), q, node(n, 1)) {
		t.Error("chain result missing")
	}
}

func TestOWLRL_PropertyChainHonoursContext(t *testing.T) {
	const w = 250
	bctx := t.Context()
	g := graph.NewGraph()
	q := ex.Term("reach")
	g.Add(bctx, q, namespace.OWL.PropertyChainAxiom, buildRDFList(g, []term.Term{exP, exP, exP}))
	node := func(l, i int) term.URIRef { return ex.Term(fmt.Sprintf("m%d_%d", l, i)) }
	for l := 0; l < 3; l++ {
		for i := 0; i < w; i++ {
			for j := 0; j < w; j++ {
				g.Add(bctx, node(l, i), exP, node(l+1, j))
			}
		}
	}
	ctx, cancel := context.WithTimeout(bctx, 5*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := OWLRLClosure(ctx, g)
	if !errors.Is(err, ErrCancelled) {
		t.Fatalf("err = %v, want ErrCancelled", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("returned after %v, context ignored", d)
	}
}
