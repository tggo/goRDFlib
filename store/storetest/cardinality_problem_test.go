package storetest

import (
	"errors"
	"fmt"
	"testing"

	"github.com/tggo/goRDFlib/store"
)

// A declined count passes, a wrong number fails, and so does an unexpected
// error even when the number happens to be right.
func TestCardinalityProblem(t *testing.T) {
	wrapped := fmt.Errorf("layer: %w", store.ErrCardinalityUnknown)
	for _, tc := range []struct {
		got  int
		err  error
		want int
		ok   bool
	}{
		{3, nil, 3, true},
		{0, store.ErrCardinalityUnknown, 3, true},
		{0, wrapped, 3, true},
		{2, nil, 3, false},
		{0, errors.New("connection reset"), 0, false},
		{3, errors.New("connection reset"), 3, false},
	} {
		if p := cardinalityProblem(tc.got, tc.err, tc.want); (p == "") != tc.ok {
			t.Errorf("(%d, %v) against %d: problem %q", tc.got, tc.err, tc.want, p)
		}
	}
}
