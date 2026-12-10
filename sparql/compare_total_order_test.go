package sparql

import (
	"math/rand/v2"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
)

func orderTestTerms(rng *rand.Rand, n int) []rdflibgo.Term {
	lex := func(dt rdflibgo.URIRef, forms ...string) rdflibgo.Term {
		return rdflibgo.NewLiteral(forms[rng.IntN(len(forms))], rdflibgo.WithDatatype(dt))
	}
	out := make([]rdflibgo.Term, 0, n)
	for len(out) < n {
		switch rng.IntN(12) {
		case 0:
			out = append(out, rdflibgo.NewLiteral([]string{"9", "10", "abc", "1", ""}[rng.IntN(5)]))
		case 1:
			out = append(out, lex(rdflibgo.XSDInteger, "5", "10", "9", "-3", "007", "abc"))
		case 2:
			out = append(out, lex(rdflibgo.XSDDouble, "5", "10", "9.5", "NaN", "INF", "-INF", "1e3"))
		case 3:
			out = append(out, lex(rdflibgo.XSDDecimal, "5.0", "10", "9.5", "-3.25"))
		case 4:
			out = append(out, lex(rdflibgo.XSDDateTime, "2020-01-01T00:00:00Z", "2020-01-01T01:00:00+01:00", "2021-06-01T12:00:00Z", "bad"))
		case 5:
			out = append(out, lex(rdflibgo.XSDDate, "2020-01-01", "2021-06-01", "2019-12-31"))
		case 6:
			out = append(out, lex(rdflibgo.XSDTime, "00:00:00Z", "12:30:00Z"))
		case 7:
			out = append(out, rdflibgo.NewLiteral("a", rdflibgo.WithLang([]string{"en", "fr"}[rng.IntN(2)])))
		case 8:
			out = append(out, rdflibgo.NewURIRefUnsafe([]string{"urn:a", "urn:b", "urn:5"}[rng.IntN(3)]))
		case 9:
			out = append(out, rdflibgo.NewBNode())
		case 10:
			out = append(out, lex(rdflibgo.XSDBoolean, "true", "false"))
		default:
			out = append(out, rdflibgo.NewLiteral("x", rdflibgo.WithDatatype(rdflibgo.NewURIRefUnsafe("urn:dt"))))
		}
	}
	return out
}

func sign(n int) int {
	switch {
	case n < 0:
		return -1
	case n > 0:
		return 1
	}
	return 0
}

// ORDER BY, MIN and MAX use one order, and it must be a total preorder:
// antisymmetric and transitive over every kind of term at once. It was a cycle
// (5 < "10"^^xsd:double < "9" < 5), so MIN depended on the input order.
func TestCompareTermValuesIsATotalPreorder(t *testing.T) {
	// The cycle that was reported.
	five := rdflibgo.NewLiteral("5", rdflibgo.WithDatatype(rdflibgo.XSDInteger))
	ten := rdflibgo.NewLiteral("10", rdflibgo.WithDatatype(rdflibgo.XSDDouble))
	nine := rdflibgo.NewLiteral("9")
	if compareTermValues(five, ten) < 0 && compareTermValues(ten, nine) < 0 && compareTermValues(nine, five) < 0 {
		t.Fatal("5 < 10 < \"9\" < 5 is a cycle")
	}

	rng := rand.New(rand.NewPCG(1, 2))
	for round := range 20 {
		terms := orderTestTerms(rng, 36)
		for _, a := range terms {
			if compareTermValues(a, a) != 0 {
				t.Fatalf("round %d: %s differs from itself", round, a.N3())
			}
			for _, b := range terms {
				ab, ba := sign(compareTermValues(a, b)), sign(compareTermValues(b, a))
				if ab != -ba {
					t.Fatalf("round %d: not antisymmetric: %s vs %s gives %d and %d", round, a.N3(), b.N3(), ab, ba)
				}
				for _, c := range terms {
					if ab <= 0 && sign(compareTermValues(b, c)) <= 0 && sign(compareTermValues(a, c)) > 0 {
						t.Fatalf("round %d: not transitive: %s <= %s <= %s but %s > %s", round, a.N3(), b.N3(), c.N3(), a.N3(), c.N3())
					}
				}
			}
		}
		// MIN and MAX fold the list, so they must not depend on its order
		// (equal-valued terms may be either, so compare by the order itself).
		want := aggregate("MIN", terms)
		wantMax := aggregate("MAX", terms)
		for range 10 {
			rng.Shuffle(len(terms), func(i, j int) { terms[i], terms[j] = terms[j], terms[i] })
			if got := aggregate("MIN", terms); compareTermValues(got, want) != 0 {
				t.Fatalf("round %d: MIN is %s, then %s after a shuffle", round, want.N3(), got.N3())
			}
			if got := aggregate("MAX", terms); compareTermValues(got, wantMax) != 0 {
				t.Fatalf("round %d: MAX is %s, then %s after a shuffle", round, wantMax.N3(), got.N3())
			}
		}
	}
}

// aggregate is MIN or MAX over terms by the fold the evaluator uses.
func aggregate(name string, terms []rdflibgo.Term) rdflibgo.Term {
	m := terms[0]
	for _, v := range terms[1:] {
		c := compareTermValues(v, m)
		if (name == "MIN" && c < 0) || (name == "MAX" && c > 0) {
			m = v
		}
	}
	return m
}
