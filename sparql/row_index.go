package sparql

import (
	"strconv"
	"strings"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/term"
)

// rowIndexMin is the number of rows from which a rowIndex buckets them: below
// it, comparing a row with each of them costs no more than hashing it. A
// variable so a test can bucket every side it compares.
var rowIndexMin = 16

// rowIndex finds the rows of one side of a join, OPTIONAL or MINUS that can
// match a row of the other side without comparing that row with every one of
// them: a hash join. It buckets the rows by their values of the variables
// every row binds (certain), and a row of the other side asks with its values
// of those it binds too. A row that agrees with it on every variable both bind
// has the same values for these, so it is in the bucket; the caller still
// checks each candidate for the variables outside the key. A bucket keeps the
// rows in their order, so the rows a join yields, and their order, are the
// ones of comparing with every row.
//
// The bucketing for a set of key variables is built when a row first asks
// with that set. A rowIndex is not safe for concurrent use.
type rowIndex struct {
	rows []map[string]rdflibgo.Term
	// certain holds the variables every row binds, at most 64 of them, so a
	// set of them is a bit mask; nil when the rows are not bucketed.
	certain []string
	byMask  map[uint64]map[string][]map[string]rdflibgo.Term
}

func newRowIndex(rows []map[string]rdflibgo.Term) *rowIndex {
	ix := &rowIndex{rows: rows}
	if offRowIndex || len(rows) < rowIndexMin {
		return ix
	}
	for v := range rows[0] {
		if len(ix.certain) == 64 {
			break
		}
		every := true
		for _, r := range rows[1:] {
			if _, ok := r[v]; !ok {
				every = false
				break
			}
		}
		if every {
			ix.certain = append(ix.certain, v)
		}
	}
	return ix
}

// candidates returns the rows that can be compatible with row on the
// variables outside skip: those with its values of the certain variables it
// binds, or every row when it binds none of them.
func (ix *rowIndex) candidates(row, skip map[string]rdflibgo.Term) []map[string]rdflibgo.Term {
	var mask uint64
	for i, v := range ix.certain {
		if _, ok := row[v]; !ok {
			continue
		}
		if _, ok := skip[v]; ok {
			continue
		}
		mask |= 1 << i
	}
	if mask == 0 {
		return ix.rows
	}
	if rowIndexHook != nil {
		rowIndexHook()
	}
	buckets, ok := ix.byMask[mask]
	if !ok {
		buckets = make(map[string][]map[string]rdflibgo.Term)
		for _, r := range ix.rows {
			k := ix.key(r, mask)
			buckets[k] = append(buckets[k], r)
		}
		if ix.byMask == nil {
			ix.byMask = make(map[uint64]map[string][]map[string]rdflibgo.Term)
		}
		ix.byMask[mask] = buckets
	}
	b := buckets[ix.key(row, mask)]
	// A full slice expression, so a caller appending to it cannot write into
	// the bucket.
	return b[:len(b):len(b)]
}

// key is the bucket of row for the certain variables in mask: the TermKey of
// the one variable, or of each, prefixed with its length.
func (ix *rowIndex) key(row map[string]rdflibgo.Term, mask uint64) string {
	if mask&(mask-1) == 0 {
		for i, v := range ix.certain {
			if mask == 1<<i {
				return term.TermKey(row[v])
			}
		}
	}
	var sb strings.Builder
	for i, v := range ix.certain {
		if mask&(1<<i) == 0 {
			continue
		}
		k := term.TermKey(row[v])
		sb.WriteString(strconv.Itoa(len(k)))
		sb.WriteByte(':')
		sb.WriteString(k)
	}
	return sb.String()
}
