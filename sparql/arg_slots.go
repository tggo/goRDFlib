package sparql

import rdflibgo "github.com/tggo/goRDFlib"

// argSlots returns n slots for the arguments of one built-in function call
// and the stack depth to give them back at with releaseArgs (issue #98). They come from a stack on
// the evaluation context instead of a new slice per call. A nested call
// (LCASE(STR(?o))) takes slots above its caller's; if that grows the stack,
// the caller keeps the old array, which stays valid. The slots are valid
// until releaseArgs: a built-in must not keep its argument slice. (A
// release closure would itself be an allocation per call.)
//
// offArgSlots (and a nil ec) allocate a slice per call, as before.
func (ec *evalCtx) argSlots(n int) ([]rdflibgo.Term, int) {
	if ec == nil || offArgSlots {
		return make([]rdflibgo.Term, n), -1
	}
	if argSlotsHook != nil {
		argSlotsHook()
	}
	base := len(ec.args)
	if cap(ec.args)-base < n {
		grown := make([]rdflibgo.Term, base, 2*cap(ec.args)+n)
		copy(grown, ec.args)
		ec.args = grown
	}
	ec.args = ec.args[:base+n]
	return ec.args[base : base+n : base+n], base
}

// releaseArgs gives back the slots argSlots returned with base (-1: none).
func (ec *evalCtx) releaseArgs(vals []rdflibgo.Term, base int) {
	if base < 0 {
		return
	}
	clear(vals) // do not keep the terms alive
	ec.args = ec.args[:base]
}
