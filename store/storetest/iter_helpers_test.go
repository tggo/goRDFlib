package storetest

import (
	"errors"
	"testing"

	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/term"
)

// recorder is a testing.TB that records Errorf instead of failing.
type recorder struct {
	testing.TB
	failed bool
}

func (r *recorder) Helper()               {}
func (r *recorder) Errorf(string, ...any) { r.failed = true }

func failingIter() store.TripleIterator {
	return func(yield func(term.Triple, error) bool) {
		yield(term.Triple{}, errors.New("backend down"))
	}
}

// count and collect fail the test on an iterator error; before they
// silently stopped, so a store that errored looked empty.
func TestHelpersFailOnIteratorError(t *testing.T) {
	r := &recorder{TB: t}
	if count(r, failingIter()); !r.failed {
		t.Error("count ignored an iterator error")
	}
	r = &recorder{TB: t}
	if collect(r, failingIter()); !r.failed {
		t.Error("collect ignored an iterator error")
	}
}
