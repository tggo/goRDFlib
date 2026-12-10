package sparql

// Switches for the evaluation shortcuts that must never change an answer:
// merging a join of BGPs, splitting a BGP into disjoint groups, substituting
// the left row into the right side of a pre-bound join, probing property
// paths when ordering a BGP, evaluating the right side of a join once or
// with the left row substituted (joinSide), evaluating a pre-bound GRAPH
// pattern with the pre-bound values in the graphs they select
// (evalGraphPatternPreBound), bucketing the rows of a join, OPTIONAL or
// MINUS side evaluated once (rowIndex), and skipping the named graphs a
// GRAPH pattern's required triples are missing from (graphProbe), and joining a
// GRAPH ?g side evaluated once when substituting rows would cost more
// (graphJoin), string function results without a cached key
// (newStringLiteral), BGP rows built in a reused map (borrowedRow), built-in arguments
// on a stack (argSlots), and asking a store which graphs hold a match
// (graphProbe.indexFor). Tests turn them off
// to compare an optimised evaluation with the plain one
// (TestOptimisationsDoNotChangeAnswers); nothing else writes them, so they are
// read without synchronisation and must only be changed by a test that runs
// none in parallel.
var (
	// offDefaultGraphName makes a constant GRAPH <default graph IRI> an
	// ordinary, absent, named graph (default_graph_name.go).
	offDefaultGraphName  bool
	offMergeJoinedBGPs   bool
	offBGPComponents     bool
	offPreBoundJoinSubst bool
	offPathProbes        bool
	offJoinRightSide     bool
	offGraphPreBound     bool
	offRowIndex          bool
	offGraphProbe        bool
	offGraphJoinOnce     bool
	// offTransientLiterals makes string functions build keyed literals
	// (newStringLiteral) instead of transient ones.
	offTransientLiterals bool
	// offBorrowedRows gives every BGP row its own map and materializes the
	// rows under a FILTER (borrowed_row.go).
	offBorrowedRows bool
	// offArgSlots allocates every built-in call's argument slice
	// (arg_slots.go).
	offArgSlots bool
	// offGraphIndex makes graphProbe look graphs up one by one instead of
	// asking a store.GraphIndexStore which graphs hold a match.
	offGraphIndex bool
	// offOwnedRows builds kept BGP rows in the working map and copies them
	// (levelRow).
	offOwnedRows bool
	// offBNodeScope makes BNODE(label) name one blank node for the whole
	// query, as it did before a label was scoped to a solution.
	offBNodeScope bool
	// offPreBoundAssignJoin makes BIND, a projection expression and GROUP BY
	// (expr AS ?v) overwrite an initial binding of ?v instead of joining with
	// it (fitsInitialBinding).
	offPreBoundAssignJoin bool
)

// ownedRowHook, when set, is called for every BGP row built in its own map
// for a consumer that keeps it (levelRow).
var ownedRowHook func()

// graphIndexHook, when set, is called for every probe pattern a
// store.GraphIndexStore answered (graphProbe.indexFor).
var graphIndexHook func()

// graphIndexDeclinedHook is called for every probe pattern the store's
// index declined (too many matches), so a test can prove both happen.
var graphIndexDeclinedHook func()

// argSlotsHook, when set, is called for every built-in call whose
// arguments go into the evaluation's argument stack (argSlots).
var argSlotsHook func()

// borrowedRowHook, when set, is called for every BGP row built in a reused
// working map (borrowedRow).
var borrowedRowHook func()

// transientLiteralHook, when set, is called for every string function
// result built without a cached key (newStringLiteral).
var transientLiteralHook func()

// graphJoinOnceHook, when set, is called when a GRAPH ?g join side switches
// from substituting rows to being evaluated once (graph_join.go).
var graphJoinOnceHook func()

// rowIndexHook, when set, is called for every lookup of a row in a rowIndex
// bucket, so a test can prove the joins it compares are hash joins.
var rowIndexHook func()

// graphProbeHook, when set, is called for every named graph a graphProbe
// skips, so a test can prove the GRAPH patterns it compares skip some.
var graphProbeHook func()

// graphPreBoundHook, when set, is called for every GRAPH pattern evaluated on
// the pre-bound path (evalGraphPatternPreBound), so a test can prove the
// queries it compares take that path. Like the hooks below, it is nil
// otherwise, and only a test that runs none in parallel may set it.
var graphPreBoundHook func()

// pathProbeHook, when set, is called for every path probe the BGP planner
// runs. Tests use it to prove the probes they compare actually happen; it is
// nil otherwise, and like the switches above only a test that runs none in
// parallel may set it.
var pathProbeHook func()

// joinRightSideHook, when set, is called for every join whose right side is
// evaluated once or with the left row substituted instead of in full per row
// (joinSide). Like pathProbeHook, it is nil otherwise, and only a test that
// runs none in parallel may set it.
var joinRightSideHook func()

// optionalRightSideHook is joinRightSideHook for the right side of an
// OPTIONAL (optionalSide), so a test can prove OPTIONALs take that path too,
// with and without initial bindings.
var optionalRightSideHook func(preBound bool)

// probeFloor is bgpProbeFloor, a variable so a test can run the same queries
// with no probing allowance (0), the default, and an unlimited one: the budget
// only decides which plan runs, never the answer (probeAllowance).
var probeFloor = bgpProbeFloor
