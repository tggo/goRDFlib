package sqlitestore

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/tggo/goRDFlib/term"
)

// A file written by the old schema (namespace UNIQUE) must open, keep its
// bindings and then accept a second prefix for one namespace.
func TestMigrateOldNamespacesSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`
		CREATE TABLE namespaces (prefix TEXT PRIMARY KEY, namespace TEXT NOT NULL UNIQUE);
		INSERT INTO namespaces VALUES ('ex', 'http://example.org/'), ('foaf', 'http://xmlns.com/foaf/0.1/');`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	ctx := t.Context()
	ex := term.NewURIRefUnsafe("http://example.org/")
	for round := 0; round < 2; round++ { // second open: migration is idempotent
		s, err := New(WithFile(path))
		if err != nil {
			t.Fatalf("open old file (round %d): %v", round, err)
		}
		if ns, ok, _ := s.Namespace(ctx, "foaf"); !ok || ns.Value() != "http://xmlns.com/foaf/0.1/" {
			t.Errorf("round %d: foaf binding lost: %v %v", round, ns, ok)
		}
		if p, ok, _ := s.Prefix(ctx, ex); !ok || (round == 0 && p != "ex") {
			t.Errorf("round %d: Prefix(ex ns) = %q, %v", round, p, ok)
		}
		if round == 0 {
			if err := s.Bind(ctx, "ex2", ex); err != nil {
				t.Fatal(err)
			}
		}
		s.Close()
	}

	s, err := New(WithFile(path))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, p := range []string{"ex", "ex2"} {
		if ns, ok, _ := s.Namespace(ctx, p); !ok || ns.Value() != ex.Value() {
			t.Errorf("Namespace(%s) = %v, %v; want both prefixes kept", p, ns, ok)
		}
	}
	if p, _, _ := s.Prefix(ctx, ex); p != "ex2" {
		t.Errorf("Prefix = %q, want latest bound ex2", p)
	}
}

// Prefix answers the most recently bound prefix, also when an older one is
// rebound (moved back) or the latest one moves away.
func TestPrefixIsLatestBound(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	ex := term.NewURIRefUnsafe("http://example.org/")
	other := term.NewURIRefUnsafe("http://example.org/other/")
	s.Bind(ctx, "a", ex)
	s.Bind(ctx, "b", ex)
	s.Bind(ctx, "c", ex)
	if p, _, _ := s.Prefix(ctx, ex); p != "c" {
		t.Fatalf("Prefix = %q, want c", p)
	}
	s.Bind(ctx, "a", ex) // rebinding a makes it the latest
	if p, _, _ := s.Prefix(ctx, ex); p != "a" {
		t.Fatalf("after rebinding a: Prefix = %q, want a", p)
	}
	s.Bind(ctx, "a", other) // a leaves; c is the latest of the rest
	if p, _, _ := s.Prefix(ctx, ex); p != "c" {
		t.Fatalf("after a moved: Prefix = %q, want c", p)
	}
}
