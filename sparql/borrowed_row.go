package sparql

import rdflibgo "github.com/tggo/goRDFlib"

// A BGP builds the row for each matched triple in one working map per
// nesting level and passes it to yield borrowed: it is valid only during the
// call and is overwritten by the next triple (issue #98). Most rows of a scan
// are rejected by a FILTER or by the next pattern, and they used to cost a
// map each. A consumer that keeps a row (collects it, stores it in a result)
// copies it with keepRow; one that only reads it during the call, or passes
// it on to another yield, does not. A merge into a new map
// (mergeBindings) is a copy.
//
// offBorrowedRows restores a fresh map per triple and the materialized
// FILTER, which is what TestOptimisationsDoNotChangeAnswers compares with.

// borrowedRow returns bindings copied into this level's working map,
// *scratch, allocating it the first time.
func borrowedRow(scratch *map[string]rdflibgo.Term, bindings map[string]rdflibgo.Term) map[string]rdflibgo.Term {
	if offBorrowedRows {
		return copyBindings(bindings)
	}
	if borrowedRowHook != nil {
		borrowedRowHook()
	}
	row := *scratch
	if row == nil {
		row = make(map[string]rdflibgo.Term, len(bindings)+3)
		*scratch = row
	} else {
		clear(row)
	}
	for k, v := range bindings {
		row[k] = v
	}
	return row
}

// keepRow returns a row a consumer may keep: a copy of a borrowed one.
func keepRow(b map[string]rdflibgo.Term) map[string]rdflibgo.Term {
	if offBorrowedRows {
		return b // already the consumer's own (borrowedRow copied it)
	}
	return copyBindings(b)
}
