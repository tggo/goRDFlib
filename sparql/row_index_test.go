package sparql

import (
	"fmt"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
)

// A rowIndex hands a row the rows that can agree with it, in their order:
// every compatible row, and only rows that agree on the variables all rows
// bind. A variable some rows leave unbound is never part of the key, so a row
// that leaves it unbound still reaches the rows that bind it.
func TestRowIndexCandidates(t *testing.T) {
	defer func(n int) { rowIndexMin = n }(rowIndexMin)
	rowIndexMin = 1
	iri := func(s string) rdflibgo.Term { return rdflibgo.NewURIRefUnsafe("http://example.org/" + s) }
	a, b, x, y := iri("a"), iri("b"), iri("x"), iri("y")
	rows := []map[string]rdflibgo.Term{
		{"s": a, "o": x},
		{"s": b, "o": x, "extra": y},
		{"s": a, "o": y, "extra": x},
		{"s": a, "o": x},
	}
	ix := newRowIndex(rows)
	for _, c := range []struct {
		name string
		row  map[string]rdflibgo.Term
		skip map[string]rdflibgo.Term
		want []int
	}{
		{"one key variable", map[string]rdflibgo.Term{"s": a}, nil, []int{0, 2, 3}},
		{"two key variables", map[string]rdflibgo.Term{"s": a, "o": x}, nil, []int{0, 3}},
		{"a variable only some rows bind is not a key", map[string]rdflibgo.Term{"extra": x}, nil, []int{0, 1, 2, 3}},
		{"key variable and a variable only some rows bind", map[string]rdflibgo.Term{"s": b, "extra": x}, nil, []int{1}},
		{"no shared variable", map[string]rdflibgo.Term{"other": a}, nil, []int{0, 1, 2, 3}},
		{"no matching bucket", map[string]rdflibgo.Term{"s": x}, nil, nil},
		{"a skipped variable is not a key", map[string]rdflibgo.Term{"s": a}, map[string]rdflibgo.Term{"s": a}, []int{0, 1, 2, 3}},
	} {
		t.Run(c.name, func(t *testing.T) {
			// The first ask with a set of key variables is answered with
			// every row; the bucketing is built on the second.
			ix.candidates(c.row, c.skip)
			got := ix.candidates(c.row, c.skip)
			if len(got) != len(c.want) {
				t.Fatalf("%d candidates, want %d: %v", len(got), len(c.want), got)
			}
			for i, w := range c.want {
				if !sameRow(got[i], rows[w]) {
					t.Errorf("candidate %d is %v, want row %d %v", i, got[i], w, rows[w])
				}
			}
		})
	}
}

// A caller that appends to the candidates must not write into the bucket.
func TestRowIndexCandidatesCannotBeAppendedInto(t *testing.T) {
	defer func(n int) { rowIndexMin = n }(rowIndexMin)
	rowIndexMin = 1
	a := rdflibgo.NewURIRefUnsafe("http://example.org/a")
	rows := []map[string]rdflibgo.Term{{"s": a}, {"s": a}}
	ix := newRowIndex(rows)
	ix.candidates(map[string]rdflibgo.Term{"s": a}, nil)
	first := ix.candidates(map[string]rdflibgo.Term{"s": a}, nil)
	_ = append(first, map[string]rdflibgo.Term{"s": rdflibgo.NewURIRefUnsafe("http://example.org/b")})
	if again := ix.candidates(map[string]rdflibgo.Term{"s": a}, nil); len(again) != 2 || !sameRow(again[0], rows[0]) || !sameRow(again[1], rows[1]) {
		t.Errorf("the bucket changed: %v", again)
	}
}

func sameRow(a, b map[string]rdflibgo.Term) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || v.N3() != w.N3() {
			return false
		}
	}
	return true
}

// A set of key variables asked with once costs no bucketing: a side joined
// with one row is compared with every row, as without the index.
func TestRowIndexBucketsOnTheSecondAsk(t *testing.T) {
	defer func(n int) { rowIndexMin = n }(rowIndexMin)
	rowIndexMin = 1
	a, b := rdflibgo.NewURIRefUnsafe("http://example.org/a"), rdflibgo.NewURIRefUnsafe("http://example.org/b")
	rows := []map[string]rdflibgo.Term{{"s": a}, {"s": b}}
	ix := newRowIndex(rows)
	if got := ix.candidates(map[string]rdflibgo.Term{"s": a}, nil); len(got) != 2 || len(ix.byMask) != 0 {
		t.Fatalf("first ask: %d candidates, %d bucketings; want every row and none", len(got), len(ix.byMask))
	}
	if got := ix.candidates(map[string]rdflibgo.Term{"s": b}, nil); len(got) != 1 || len(ix.byMask) != 1 {
		t.Fatalf("second ask: %d candidates, %d bucketings; want 1 and 1", len(got), len(ix.byMask))
	}
}

// Rows binding many different subsets of the key variables get at most
// rowIndexMaxMasks bucketings; the rest are answered with every row.
func TestRowIndexBoundsItsBucketings(t *testing.T) {
	defer func(n int) { rowIndexMin = n }(rowIndexMin)
	rowIndexMin = 1
	const vars = 12
	row := map[string]rdflibgo.Term{}
	for i := range vars {
		row[fmt.Sprintf("v%d", i)] = rdflibgo.NewURIRefUnsafe(fmt.Sprintf("http://example.org/%d", i))
	}
	rows := []map[string]rdflibgo.Term{row, row}
	ix := newRowIndex(rows)
	for i := range vars {
		ask := map[string]rdflibgo.Term{}
		for j := 0; j <= i; j++ {
			ask[fmt.Sprintf("v%d", j)] = row[fmt.Sprintf("v%d", j)]
		}
		for range 3 {
			if got := ix.candidates(ask, nil); len(got) != 2 {
				t.Fatalf("subset %d: %d candidates, want both rows", i, len(got))
			}
		}
	}
	if len(ix.byMask) != rowIndexMaxMasks {
		t.Errorf("%d bucketings, want the cap %d", len(ix.byMask), rowIndexMaxMasks)
	}
}
