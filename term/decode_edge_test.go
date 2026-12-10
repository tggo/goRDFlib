package term

import "testing"

// A literal inside a nested triple term may contain ")>>"; the scanner must
// not take it for the end of the triple term.
func TestTripleTermN3LiteralContainingCloser(t *testing.T) {
	inner := NewTripleTerm(NewBNode("s"), MustURIRef("http://example.org/p"), NewLiteral(`a )>> b`))
	outer := NewTripleTerm(MustURIRef("http://example.org/s"), MustURIRef("http://example.org/q"), inner)
	for _, key := range []string{TermKey(outer), "T:" + outer.N3()} {
		got, err := TermFromKey(key)
		if err != nil {
			t.Fatalf("TermFromKey(%q): %v", key, err)
		}
		if TermKey(got) != TermKey(outer) {
			t.Errorf("round trip: got %q want %q", TermKey(got), TermKey(outer))
		}
	}
}

// Text after the closing quote that is neither @lang nor ^^<dt> is an error,
// not a silently truncated literal.
func TestLiteralKeyTrailingGarbage(t *testing.T) {
	for _, key := range []string{`L:"hello"garbage`, `L:"hello" `, `L:"hello"^`, `L:"""hello"""x`} {
		if got, err := TermFromKey(key); err == nil {
			t.Errorf("TermFromKey(%q) = %v, want error", key, got)
		}
	}
	if _, err := TermFromKey(`L:"hello"@en`); err != nil {
		t.Errorf("lang literal: %v", err)
	}
}
