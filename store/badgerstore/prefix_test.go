package badgerstore

import (
	"testing"

	"github.com/tggo/goRDFlib/term"
)

// Badger keeps one reverse value per namespace. When that prefix is rebound
// elsewhere, another prefix still bound to the namespace takes over, and the
// moved one is never reported for the old namespace.
func TestPrefixFallsBackAfterRebind(t *testing.T) {
	s, err := New(WithInMemory())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	ex := term.NewURIRefUnsafe("http://example.org/")
	other := term.NewURIRefUnsafe("http://example.org/other/")
	for _, p := range []string{"a", "b", "c"} {
		if err := s.Bind(ctx, p, ex); err != nil {
			t.Fatal(err)
		}
	}
	cur, ok, err := s.Prefix(ctx, ex)
	if err != nil || !ok {
		t.Fatalf("Prefix = %q, %v, %v", cur, ok, err)
	}
	if err := s.Bind(ctx, cur, other); err != nil {
		t.Fatal(err)
	}
	p, ok, err := s.Prefix(ctx, ex)
	if err != nil || !ok || p == cur {
		t.Fatalf("after moving %q: Prefix = %q, %v, %v; want another bound prefix", cur, p, ok, err)
	}
	if ns, ok, _ := s.Namespace(ctx, p); !ok || ns.Value() != ex.Value() {
		t.Errorf("Prefix returned %q, which is bound to %v", p, ns)
	}
}
