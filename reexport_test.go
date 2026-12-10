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
