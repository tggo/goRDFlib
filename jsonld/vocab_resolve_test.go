package jsonld

import "testing"

// resolveIRI is RFC 3986 on strings: no percent-encoding of non-ASCII, empty
// fragment kept, opaque bases merged by the RFC, not by net/url.
func TestResolveIRIIsRFC3986(t *testing.T) {
	for _, c := range []struct{ base, ref, want string }{
		{"http://example.org/d/", "café", "http://example.org/d/café"},
		{"http://example.org/doc", "#", "http://example.org/doc#"},
		{"urn:x:a", "b", "urn:b"},
		{"relative/base", "x", "x"},
	} {
		if got := resolveIRI(c.base, c.ref); got != c.want {
			t.Errorf("resolveIRI(%q, %q) = %q, want %q", c.base, c.ref, got, c.want)
		}
	}
}
