package sparql

import (
	"math/rand/v2"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
)

func selectResult(rows ...map[string]rdflibgo.Term) *Result {
	return &Result{Type: "SELECT", Bindings: rows}
}

func bn(l string) rdflibgo.Term { return rdflibgo.NewBNode(l) }

func intLit(s string) rdflibgo.Term {
	return rdflibgo.NewLiteral(s, rdflibgo.WithDatatype(rdflibgo.XSDInteger))
}

// Blank nodes match by isomorphism: one label is one node in a result, so a
// result that repeats a node is not one that uses two.
func TestResultsEqualBlankNodeIsomorphism(t *testing.T) {
	for _, tc := range []struct {
		name string
		a, b *Result
		want bool
	}{
		{"renamed",
			selectResult(map[string]rdflibgo.Term{"x": bn("a"), "y": bn("a")}, map[string]rdflibgo.Term{"x": bn("c"), "y": bn("d")}),
			selectResult(map[string]rdflibgo.Term{"x": bn("p"), "y": bn("q")}, map[string]rdflibgo.Term{"x": bn("r"), "y": bn("r")}), true},
		{"one node against two",
			selectResult(map[string]rdflibgo.Term{"x": bn("a"), "y": bn("a")}),
			selectResult(map[string]rdflibgo.Term{"x": bn("a"), "y": bn("b")}), false},
		{"two nodes against one",
			selectResult(map[string]rdflibgo.Term{"x": bn("a"), "y": bn("b")}),
			selectResult(map[string]rdflibgo.Term{"x": bn("a"), "y": bn("a")}), false},
		{"shared across rows",
			selectResult(map[string]rdflibgo.Term{"x": bn("a")}, map[string]rdflibgo.Term{"x": bn("a")}),
			selectResult(map[string]rdflibgo.Term{"x": bn("b")}, map[string]rdflibgo.Term{"x": bn("c")}), false},
		{"shared across rows, same on both sides",
			selectResult(map[string]rdflibgo.Term{"x": bn("a"), "y": intLit("1")}, map[string]rdflibgo.Term{"x": bn("a"), "y": intLit("2")}),
			selectResult(map[string]rdflibgo.Term{"x": bn("z"), "y": intLit("2")}, map[string]rdflibgo.Term{"x": bn("z"), "y": intLit("1")}), true},
		{"a node against an IRI",
			selectResult(map[string]rdflibgo.Term{"x": bn("a")}),
			selectResult(map[string]rdflibgo.Term{"x": rdflibgo.NewURIRefUnsafe("urn:a")}), false},
		{"unbound against a node",
			selectResult(map[string]rdflibgo.Term{"x": bn("a")}),
			selectResult(map[string]rdflibgo.Term{}), false},
		// An ill-typed number has no value: it is not 0.
		{"ill-typed integer against 0", selectResult(map[string]rdflibgo.Term{"n": intLit("abc")}), selectResult(map[string]rdflibgo.Term{"n": intLit("0")}), false},
		{"numbers by value", selectResult(map[string]rdflibgo.Term{"n": intLit("1")}), selectResult(map[string]rdflibgo.Term{"n": rdflibgo.NewLiteral("1.0", rdflibgo.WithDatatype(rdflibgo.XSDDecimal))}), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResultsEqual(tc.a, tc.b); got != tc.want {
				t.Errorf("ResultsEqual = %v, want %v", got, tc.want)
			}
			if got := ResultsEqual(tc.b, tc.a); got != tc.want {
				t.Errorf("ResultsEqual reversed = %v, want %v", got, tc.want)
			}
		})
	}
}

// A result equals itself with its blank nodes renamed and its rows shuffled.
func TestResultsEqualRenamedAndShuffled(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	for round := range 200 {
		n := 1 + rng.IntN(8)
		var rows []map[string]rdflibgo.Term
		for range n {
			row := map[string]rdflibgo.Term{}
			for _, v := range []string{"x", "y", "z"} {
				switch rng.IntN(3) {
				case 0:
					row[v] = bn([]string{"a", "b", "c", "d"}[rng.IntN(4)])
				case 1:
					row[v] = intLit([]string{"1", "2"}[rng.IntN(2)])
				}
			}
			rows = append(rows, row)
		}
		rename := map[string]string{"a": "w", "b": "x1", "c": "y2", "d": "z3"}
		var other []map[string]rdflibgo.Term
		for _, i := range rng.Perm(n) {
			row := map[string]rdflibgo.Term{}
			for v, term := range rows[i] {
				if b, ok := term.(rdflibgo.BNode); ok {
					term = bn(rename[b.Value()])
				}
				row[v] = term
			}
			other = append(other, row)
		}
		if !ResultsEqual(selectResult(rows...), selectResult(other...)) {
			t.Fatalf("round %d: a renamed, shuffled result is not equal: %v / %v", round, rows, other)
		}
	}
}
