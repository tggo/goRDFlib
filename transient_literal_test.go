package rdflibgo

import "testing"

// The root re-export builds the same term as NewLiteral, without the key.
func TestNewTransientLiteral(t *testing.T) {
	a, b := NewTransientLiteral("x", WithLang("en")), NewLiteral("x", WithLang("en"))
	if !a.Equal(b) || a.N3() != b.N3() {
		t.Fatalf("%v / %v", a, b)
	}
}
