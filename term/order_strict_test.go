package term

import (
	"math/rand/v2"
	"testing"
)

// 1e400 < 2e0 < 10e0 < 1e400 used to hold: values compared numerically
// except when ParseFloat failed on the range, then by text.
func TestCompareTermLiteralsHaveNoCycle(t *testing.T) {
	d := func(s string) Literal { return NewLiteral(s, WithDatatype(XSDDouble)) }
	if c := CompareTerm(d("1e400"), d("10e0")); c <= 0 {
		t.Errorf("1e400 vs 10e0 = %d, want > 0", c)
	}
	big, ten, two := d("1e400"), d("10e0"), d("2e0")
	if CompareTerm(big, two) < 0 && CompareTerm(two, ten) < 0 && CompareTerm(ten, big) < 0 {
		t.Error("1e400 < 2e0 < 10e0 < 1e400: cycle")
	}
	if c := CompareTerm(d("NaN"), d("NaN")); c != 0 {
		t.Errorf("NaN vs NaN = %d", c)
	}
	if c := CompareTerm(d("NaN"), d("1")); c == 0 {
		t.Errorf("NaN vs 1 = 0")
	}
}

// Seeded random triples must obey transitivity and antisymmetry over a pool
// that mixes numeric datatypes, out-of-range and ill-typed lexical forms,
// NaN and non-numeric literals whose text falls between numbers.
func TestCompareTermIsAStrictOrder(t *testing.T) {
	lex := []string{"1", "2", "10", "007", "1e400", "10e0", "2e0", "-1e400", "NaN", "INF", "-INF", "1.0", "1.00",
		"9223372036854775808", "99999999999999999999", "abc", "", "1_0", "+5", "-3", "0.5"}
	dts := []URIRef{XSDInteger, XSDInt, XSDLong, XSDFloat, XSDDouble, XSDDecimal, XSDString}
	var pool []Term
	for _, l := range lex {
		for _, dt := range dts {
			pool = append(pool, NewLiteral(l, WithDatatype(dt)))
		}
		pool = append(pool, NewLiteral(l+"x"), NewLiteral(l, WithLang("en")))
	}
	pool = append(pool, NewURIRefUnsafe("http://example.org/a"), NewBNode("b"))
	r := rand.New(rand.NewPCG(1, 2))
	for i := 0; i < 200000; i++ {
		a, b, c := pool[r.IntN(len(pool))], pool[r.IntN(len(pool))], pool[r.IntN(len(pool))]
		ab, ba := CompareTerm(a, b), CompareTerm(b, a)
		if ab != -ba {
			t.Fatalf("not antisymmetric: %v %v: %d %d", a, b, ab, ba)
		}
		if ab == 0 && TermKey(a) != TermKey(b) {
			t.Fatalf("distinct terms compare equal: %v %v", a, b)
		}
		if ab < 0 && CompareTerm(b, c) < 0 && CompareTerm(a, c) >= 0 {
			t.Fatalf("not transitive: %v < %v < %v", a, b, c)
		}
	}
}

// NewURIRefWithBase resolves with internal/iri (RFC 3986 on strings), not net/url.
func TestNewURIRefWithBaseResolvesLikeRFC3986(t *testing.T) {
	for _, c := range []struct{ ref, base, want string }{
		{"café", "http://example.org/d/", "http://example.org/d/café"},
		{"#", "http://example.org/doc", "http://example.org/doc#"},
		{"b", "urn:x:a", "urn:b"}, // §5.2.3: merge replaces the last path segment; net/url gave urn:///b
		{"../x", "http://example.org/a/b/c", "http://example.org/a/x"},
	} {
		got, err := NewURIRefWithBase(c.ref, c.base)
		if err != nil || got.Value() != c.want {
			t.Errorf("NewURIRefWithBase(%q, %q) = %q, %v; want %q", c.ref, c.base, got.Value(), err, c.want)
		}
	}
}
