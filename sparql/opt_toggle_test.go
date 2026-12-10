package sparql

// setOpts turns the optimisations (opt_toggle.go) on or off together.
func setOpts(off bool) {
	offMergeJoinedBGPs, offBGPComponents, offPreBoundJoinSubst, offPathProbes, offJoinRightSide, offGraphPreBound, offRowIndex, offGraphProbe, offGraphJoinOnce, offTransientLiterals, offBorrowedRows, offArgSlots, offGraphIndex, offOwnedRows = off, off, off, off, off, off, off, off, off, off, off, off, off, off
}
