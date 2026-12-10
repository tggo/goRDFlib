package store

import (
	"fmt"
	"testing"

	"github.com/tggo/goRDFlib/term"
)

func TestMemoryStoreAddAndLen(t *testing.T) {
	s := NewMemoryStore()
	sub, _ := term.NewURIRef("http://example.org/s")
	pred, _ := term.NewURIRef("http://example.org/p")
	obj := term.NewLiteral("hello")
	s.Add(t.Context(), term.Triple{Subject: sub, Predicate: pred, Object: obj}, nil)
	if mustV(s.Len(t.Context(), nil)) != 1 {
		t.Errorf("expected 1, got %d", mustV(s.Len(t.Context(), nil)))
	}
}

func TestMemoryStoreDuplicateAdd(t *testing.T) {
	s := NewMemoryStore()
	sub, _ := term.NewURIRef("http://example.org/s")
	pred, _ := term.NewURIRef("http://example.org/p")
	obj := term.NewLiteral("hello")
	s.Add(t.Context(), term.Triple{Subject: sub, Predicate: pred, Object: obj}, nil)
	s.Add(t.Context(), term.Triple{Subject: sub, Predicate: pred, Object: obj}, nil)
	if mustV(s.Len(t.Context(), nil)) != 1 {
		t.Errorf("duplicate add should not increase count, got %d", mustV(s.Len(t.Context(), nil)))
	}
}

func TestMemoryStoreRemove(t *testing.T) {
	s := NewMemoryStore()
	sub, _ := term.NewURIRef("http://example.org/s")
	pred, _ := term.NewURIRef("http://example.org/p")
	obj := term.NewLiteral("hello")
	s.Add(t.Context(), term.Triple{Subject: sub, Predicate: pred, Object: obj}, nil)
	s.Remove(t.Context(), term.TriplePattern{Subject: sub, Predicate: &pred, Object: obj}, nil)
	if mustV(s.Len(t.Context(), nil)) != 0 {
		t.Errorf("expected 0 after remove, got %d", mustV(s.Len(t.Context(), nil)))
	}
}

func TestMemoryStoreTriplesSubjectPattern(t *testing.T) {
	s := NewMemoryStore()
	s1, _ := term.NewURIRef("http://example.org/s1")
	s2, _ := term.NewURIRef("http://example.org/s2")
	p, _ := term.NewURIRef("http://example.org/p")
	o := term.NewLiteral("v")
	s.Add(t.Context(), term.Triple{Subject: s1, Predicate: p, Object: o}, nil)
	s.Add(t.Context(), term.Triple{Subject: s2, Predicate: p, Object: o}, nil)
	count := 0
	s.Triples(t.Context(), term.TriplePattern{Subject: s1}, nil)(func(term.Triple, error) bool { count++; return true })
	if count != 1 {
		t.Errorf("expected 1 match for s1, got %d", count)
	}
}

func TestMemoryStoreTriplesPredPattern(t *testing.T) {
	s := NewMemoryStore()
	sub, _ := term.NewURIRef("http://example.org/s")
	p1, _ := term.NewURIRef("http://example.org/p1")
	p2, _ := term.NewURIRef("http://example.org/p2")
	o := term.NewLiteral("v")
	s.Add(t.Context(), term.Triple{Subject: sub, Predicate: p1, Object: o}, nil)
	s.Add(t.Context(), term.Triple{Subject: sub, Predicate: p2, Object: o}, nil)
	count := 0
	s.Triples(t.Context(), term.TriplePattern{Predicate: &p1}, nil)(func(term.Triple, error) bool { count++; return true })
	if count != 1 {
		t.Errorf("expected 1 match for p1, got %d", count)
	}
}

func TestMemoryStoreTriplesAll(t *testing.T) {
	s := NewMemoryStore()
	sub, _ := term.NewURIRef("http://example.org/s")
	p, _ := term.NewURIRef("http://example.org/p")
	s.Add(t.Context(), term.Triple{Subject: sub, Predicate: p, Object: term.NewLiteral("a")}, nil)
	s.Add(t.Context(), term.Triple{Subject: sub, Predicate: p, Object: term.NewLiteral("b")}, nil)
	count := 0
	s.Triples(t.Context(), term.TriplePattern{}, nil)(func(term.Triple, error) bool { count++; return true })
	if count != 2 {
		t.Errorf("expected 2, got %d", count)
	}
}

func TestMemoryStoreAddNConcurrent(t *testing.T) {
	s := NewMemoryStore()
	sub, _ := term.NewURIRef("http://example.org/s")
	pred, _ := term.NewURIRef("http://example.org/p")
	var quads []term.Quad
	for i := 0; i < 100; i++ {
		quads = append(quads, term.Quad{Triple: term.Triple{Subject: sub, Predicate: pred, Object: term.NewLiteral(fmt.Sprintf("v%d", i))}})
	}
	done := make(chan struct{})
	go func() { s.AddN(t.Context(), quads); close(done) }()
	for i := 0; i < 10; i++ {
		_, _ = s.Len(t.Context(), nil)
	}
	<-done
	if mustV(s.Len(t.Context(), nil)) != 100 {
		t.Errorf("expected 100 after AddN, got %d", mustV(s.Len(t.Context(), nil)))
	}
}

func TestMemoryStoreRemoveConcurrent(t *testing.T) {
	s := NewMemoryStore()
	sub, _ := term.NewURIRef("http://example.org/s")
	pred, _ := term.NewURIRef("http://example.org/p")
	for i := 0; i < 50; i++ {
		s.Add(t.Context(), term.Triple{Subject: sub, Predicate: pred, Object: term.NewLiteral(fmt.Sprintf("v%d", i))}, nil)
	}
	done := make(chan struct{})
	go func() { s.Remove(t.Context(), term.TriplePattern{Subject: sub}, nil); close(done) }()
	for i := 0; i < 10; i++ {
		_, _ = s.Len(t.Context(), nil)
	}
	<-done
	if mustV(s.Len(t.Context(), nil)) != 0 {
		t.Errorf("expected 0 after remove, got %d", mustV(s.Len(t.Context(), nil)))
	}
}

func TestMemoryStoreObjectPattern(t *testing.T) {
	s := NewMemoryStore()
	s1, _ := term.NewURIRef("http://example.org/s1")
	s2, _ := term.NewURIRef("http://example.org/s2")
	p, _ := term.NewURIRef("http://example.org/p")
	o := term.NewLiteral("v")
	s.Add(t.Context(), term.Triple{Subject: s1, Predicate: p, Object: o}, nil)
	s.Add(t.Context(), term.Triple{Subject: s2, Predicate: p, Object: o}, nil)
	count := 0
	s.Triples(t.Context(), term.TriplePattern{Object: o}, nil)(func(term.Triple, error) bool { count++; return true })
	if count != 2 {
		t.Errorf("expected 2 match for object pattern, got %d", count)
	}
}

func TestMemoryStoreExactPattern(t *testing.T) {
	s := NewMemoryStore()
	sub, _ := term.NewURIRef("http://example.org/s")
	pred, _ := term.NewURIRef("http://example.org/p")
	obj := term.NewLiteral("v")
	s.Add(t.Context(), term.Triple{Subject: sub, Predicate: pred, Object: obj}, nil)
	count := 0
	s.Triples(t.Context(), term.TriplePattern{Subject: sub, Predicate: &pred, Object: obj}, nil)(func(term.Triple, error) bool { count++; return true })
	if count != 1 {
		t.Errorf("expected 1, got %d", count)
	}
}

func TestMemoryStoreNamespaces(t *testing.T) {
	s := NewMemoryStore()
	ns, _ := term.NewURIRef("http://example.org/ns#")
	s.Bind(t.Context(), "ex", ns)
	got, ok, _ := s.Namespace(t.Context(), "ex")
	if !ok || got != ns {
		t.Errorf("namespace lookup failed")
	}
	prefix, ok, _ := s.Prefix(t.Context(), ns)
	if !ok || prefix != "ex" {
		t.Errorf("prefix lookup failed")
	}
}

func TestMemoryStoreContexts(t *testing.T) {
	s := NewMemoryStore()
	count := 0
	s.Contexts(t.Context(), nil)(func(term.Term, error) bool { count++; return true })
	if count != 0 {
		t.Errorf("expected 0 contexts, got %d", count)
	}
}

func BenchmarkMemoryStoreAdd(b *testing.B) {
	s := NewMemoryStore()
	pred, _ := term.NewURIRef("http://example.org/p")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sub := term.NewURIRefUnsafe(fmt.Sprintf("http://example.org/s%d", i))
		s.Add(b.Context(), term.Triple{Subject: sub, Predicate: pred, Object: term.NewLiteral(i)}, nil)
	}
}

func BenchmarkMemoryStoreTriples(b *testing.B) {
	s := NewMemoryStore()
	sub, _ := term.NewURIRef("http://example.org/s")
	pred, _ := term.NewURIRef("http://example.org/p")
	for i := 0; i < 1000; i++ {
		s.Add(b.Context(), term.Triple{Subject: sub, Predicate: pred, Object: term.NewLiteral(i)}, nil)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.Triples(b.Context(), term.TriplePattern{Subject: sub}, nil)(func(term.Triple, error) bool { return true })
	}
}

// A transient literal is stored keyed, so index lookups read a cached key.
func TestMemoryStoreKeysTransientLiterals(t *testing.T) {
	s := NewMemoryStore()
	subj, pred := term.NewURIRefUnsafe("http://e/s"), term.NewURIRefUnsafe("http://e/p")
	if err := s.Add(t.Context(), term.Triple{Subject: subj, Predicate: pred, Object: term.NewTransientLiteral("v")}, nil); err != nil {
		t.Fatal(err)
	}
	for tr, err := range s.Triples(t.Context(), term.TriplePattern{}, nil) {
		if err != nil {
			t.Fatal(err)
		}
		if l := tr.Object.(term.Literal); l != l.Keyed() {
			t.Error("the stored literal has no cached key")
		}
	}
}

// BenchmarkMemoryStoreFirstOfMany takes the first triple of a 100k-triple
// match, the shape of a LIMIT 1 over a big predicate.
func BenchmarkMemoryStoreFirstOfMany(b *testing.B) {
	s := NewMemoryStore()
	p := term.NewURIRefUnsafe("http://example.org/p")
	for i := range 100_000 {
		s.Add(b.Context(), term.Triple{Subject: term.NewURIRefUnsafe(fmt.Sprintf("http://example.org/s%d", i)), Predicate: p, Object: term.NewURIRefUnsafe("http://example.org/o")}, nil)
	}
	pat := term.TriplePattern{Predicate: &p}
	b.ReportAllocs()
	for b.Loop() {
		for _, err := range s.Triples(b.Context(), pat, nil) {
			if err != nil {
				b.Fatal(err)
			}
			break
		}
	}
}

// BenchmarkMemoryStoreParallelLookup is a bound lookup from every CPU at
// once: it measures what the read lock costs when it is contended.
func BenchmarkMemoryStoreParallelLookup(b *testing.B) {
	s := NewMemoryStore()
	p := term.NewURIRefUnsafe("http://example.org/p")
	for i := range 10_000 {
		s.Add(b.Context(), term.Triple{Subject: term.NewURIRefUnsafe(fmt.Sprintf("http://example.org/s%d", i)), Predicate: p, Object: term.NewURIRefUnsafe("http://example.org/o")}, nil)
	}
	sub := term.NewURIRefUnsafe("http://example.org/s77")
	pat := term.TriplePattern{Subject: sub, Predicate: &p}
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			for range s.Triples(b.Context(), pat, nil) {
			}
		}
	})
}
