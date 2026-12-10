package rdflibgo

import "testing"

// NewTransientLiteral builds the same term as NewLiteral, without the key.
func TestNewTransientLiteral(t *testing.T) {
	a, b := NewTransientLiteral("x", WithLang("en")), NewLiteral("x", WithLang("en"))
	if !a.Equal(b) || a.N3() != b.N3() {
		t.Fatalf("%v / %v", a, b)
	}
}

func TestQuadStoreReexport(t *testing.T) {
	q := NewQuadStore()
	if err := q.Add(t.Context(), Triple{Subject: NewURIRefUnsafe("urn:s"), Predicate: NewURIRefUnsafe("urn:p"), Object: NewLiteral("o")}, NewURIRefUnsafe("urn:g")); err != nil {
		t.Fatal(err)
	}
	if n, _ := q.Len(t.Context(), UnionGraph); n != 1 || !IsUnionGraph(UnionGraph) {
		t.Fatalf("union holds %d", n)
	}
}

// The store constructors take the read-mode option through the root package.
func TestStoreConstructorsTakeOptions(t *testing.T) {
	for name, s := range map[string]Store{
		"memory":        NewMemoryStore(),
		"memory atomic": NewMemoryStore(WithAtomicReads()),
		"quad":          NewQuadStore(),
		"quad atomic":   NewQuadStore(WithAtomicReads()),
	} {
		tr := Triple{Subject: NewURIRefUnsafe("http://e/s"), Predicate: NewURIRefUnsafe("http://e/p"), Object: NewLiteral("o")}
		if err := s.Add(t.Context(), tr, nil); err != nil {
			t.Fatal(name, err)
		}
		n := 0
		for _, err := range s.Triples(t.Context(), TriplePattern{}, nil) {
			if err != nil {
				t.Fatal(name, err)
			}
			n++
		}
		if n != 1 {
			t.Errorf("%s: %d triples, want 1", name, n)
		}
	}
}
