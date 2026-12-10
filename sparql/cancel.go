package sparql

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/paths"
)

// Cancellation.
//
// QueryContext, EvalQueryContext, UpdateContext and EvalUpdateContext stop
// evaluating once their context is done. The evaluator does not return errors
// from its inner functions, so cancellation travels as state instead: every
// evaluation carries an *evalCtx, hot loops call its stop method, and once stop
// has reported true every loop above it unwinds with whatever it has. The
// public entry point then discards that partial result and returns the
// context's error.
//
// Polling a context is a channel select. stop does it once every
// cancelCheckInterval calls, and not at all for a context that can never be
// done (context.Background, which the functions without a context use), so the
// check costs a counter increment per row where it is enabled and a nil
// comparison where it is not.

// ErrQueryCancelled is returned, wrapped together with the context's own
// error, when a query or update stops because its context is done. Both
// errors.Is(err, ErrQueryCancelled) and errors.Is(err, context.Canceled) (or
// context.DeadlineExceeded) hold for such an error.
var ErrQueryCancelled = errors.New("sparql: evaluation stopped because the context is done")

// cancelCheckInterval is how many stop calls pass between two polls of the
// context. A row costs at least a few hundred nanoseconds, so 1024 rows keep
// the reaction to a cancellation around a millisecond.
const cancelCheckInterval = 1024

// evalCtx is the cancellation state of one query or update evaluation. A nil
// *evalCtx never stops; internal callers and tests that have no context pass
// nil.
//
// It is not safe for concurrent use: one evaluation runs on one goroutine.
type evalCtx struct {
	ctx context.Context
	// defaultName is the graph a constant GRAPH <store.DefaultGraphIRI> reads,
	// nil when the dataset excludes the default graph (default_graph_name.go).
	defaultName *rdflibgo.Graph
	// args is the stack built-in function arguments are evaluated into
	// (argSlots).
	args []rdflibgo.Term
	// ownRows is set while a BGP yields to a consumer that keeps every row
	// (collectBGPSolutions): the last pattern then builds each row in its
	// own map instead of the working map (levelRow).
	ownRows bool
	// done is ctx.Done(), nil when ctx can never be done.
	done <-chan struct{}
	// n counts calls to stop. It is the evaluation's work so far, for
	// probeAllowance, so it counts whether or not the context can end.
	n int
	// err is the context's error once stop has reported true. It is sticky.
	err error
	// budget is the WithMaxSolutions bound (0: none) and built the solutions
	// counted against it so far; see produced.
	budget, built int
	// pre holds the caller's initial bindings. They are constants substituted
	// into the query (SHACL §5.3.1 pre-binding), so an expression anywhere —
	// inside EXISTS, GRAPH, the right side of OPTIONAL, a subquery — sees one
	// that its own row does not bind. Rows reach those places without the
	// pre-bound values, so the lookup falls back to this instead.
	pre map[string]rdflibgo.Term
	// substitute is ParsedQuery.PreBindSubqueries of the query evaluated.
	substitute bool
	// merged remembers, for the joins evaluated so far, the pattern
	// mergeJoinedBGPs made of each: a join is evaluated once per row of an
	// enclosing pattern, and its merge must not be rebuilt every time. Keyed
	// by the query's own join, which is never modified.
	merged map[*JoinPattern]Pattern
	// rights remembers what a pre-bound join knows about its right side
	// (rightSideOf), by the query's own pattern.
	rights map[Pattern]*rightSide
	// probeSteps counts the traversal steps the BGP planner's property-path
	// probes have taken in this evaluation (probeAllowance).
	probeSteps int
	// start is the evaluation's start time as NOW() reports it, fixed by the
	// first evalQuery (startTime, adoptStartTime).
	start string
	// bnodes are the blank nodes BNODE(label) made for the solution being
	// evaluated (nextSolution, bnodeFor).
	bnodes map[string]rdflibgo.BNode
}

// nextSolution starts a new solution for BNODE: a label names one blank node
// within a solution and a different one in every other (SPARQL 1.1 §17.4.2.9).
// Call it before the expressions of each row are evaluated.
func (e *evalCtx) nextSolution() {
	if e != nil && e.bnodes != nil {
		clear(e.bnodes)
	}
}

// bnodeFor is BNODE(label): the blank node the current solution has for label.
// Without an evaluation, or with offBNodeScope, the node is named by the label
// alone, so every solution shares it.
func (e *evalCtx) bnodeFor(label string) rdflibgo.BNode {
	if e == nil || offBNodeScope {
		return rdflibgo.NewBNode("bnode_" + label)
	}
	if b, ok := e.bnodes[label]; ok {
		return b
	}
	if e.bnodes == nil {
		e.bnodes = make(map[string]rdflibgo.BNode)
	}
	b := rdflibgo.NewBNode("")
	e.bnodes[label] = b
	return b
}

// startClock is the clock NOW() starts from; tests replace it.
var startClock = time.Now

// startTime returns the evaluation's start time, taking it on first use. A nil
// evalCtx, which only tests use, has no evaluation to share it with.
func (e *evalCtx) startTime() string {
	if e == nil {
		return startClock().UTC().Format("2006-01-02T15:04:05Z")
	}
	if e.start == "" {
		e.start = startClock().UTC().Format("2006-01-02T15:04:05Z")
	}
	return e.start
}

// adoptStartTime makes ts the evaluation's start time unless it has one: a
// caller that presets the time on the query fixes it for the sub-SELECTs too.
func (e *evalCtx) adoptStartTime(ts string) {
	if e != nil && e.start == "" {
		e.start = ts
	}
}

func newEvalCtx(ctx context.Context) *evalCtx {
	if ctx == nil {
		ctx = context.Background()
	}
	return &evalCtx{ctx: ctx, done: ctx.Done(), budget: maxSolutionsFrom(ctx)}
}

// stop counts one unit of work and reports whether evaluation must end.
func (e *evalCtx) stop() bool {
	if e == nil {
		return false
	}
	if e.err != nil {
		return true
	}
	e.n++
	if e.done == nil {
		return false
	}
	if e.n%cancelCheckInterval != 0 {
		return false
	}
	return e.poll()
}

// poll checks the context now, without counting.
func (e *evalCtx) poll() bool {
	if e == nil {
		return false
	}
	if e.err != nil {
		return true
	}
	if e.done == nil {
		return false
	}
	select {
	case <-e.done:
		e.err = e.ctx.Err()
		return true
	default:
		return false
	}
}

// cancellable reports whether the context can ever be done.
func (e *evalCtx) cancellable() bool { return e != nil && e.done != nil }

// fail records a store error as the reason evaluation stops. The evaluator
// has no error results, so a store error travels like a cancellation: every
// loop unwinds through stop, and the entry point returns it. Before v0.9 a
// store could not report one, and a failed read looked like "no match"
// (issue #52). A nil evalCtx, which only tests use, drops it.
func (e *evalCtx) fail(err error) {
	if e != nil && e.err == nil && err != nil {
		e.err = err
	}
}

// failure returns the error a public entry point reports, or nil when
// evaluation was not stopped. A context that ended the evaluation, directly
// or through a store that refused it, is reported as ErrQueryCancelled.
func (e *evalCtx) failure() error {
	if e == nil || e.err == nil {
		return nil
	}
	if e.ctx.Err() != nil && (errors.Is(e.err, context.Canceled) || errors.Is(e.err, context.DeadlineExceeded)) {
		return fmt.Errorf("%w: %w", ErrQueryCancelled, e.err)
	}
	return e.err
}

// sortAborted is the panic value sortSolutions uses to leave slices.SortFunc,
// which has no other way to stop early.
type sortAborted struct{}

// sortSolutions sorts solutions with cmp, and gives up when ec stops. Without
// that, ORDER BY over a large result would keep evaluating its expressions for
// n·log n comparisons after the cancellation. The order of an aborted sort is
// unspecified; the caller discards the result.
func sortSolutions(ec *evalCtx, solutions []map[string]rdflibgo.Term, cmp func(a, b map[string]rdflibgo.Term) int) {
	if !ec.cancellable() {
		slices.SortFunc(solutions, cmp)
		return
	}
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(sortAborted); !ok {
				panic(r)
			}
		}
	}()
	slices.SortFunc(solutions, func(a, b map[string]rdflibgo.Term) int {
		if ec.stop() {
			panic(sortAborted{})
		}
		return cmp(a, b)
	})
}

// EvalQueryContext evaluates a parsed SPARQL query against a graph, and stops
// once ctx is done.
//
// A stopped evaluation returns a nil *Result and an error that matches
// ErrQueryCancelled and ctx.Err() under errors.Is. An evaluation that finished
// before it noticed the cancellation returns its complete result. The context
// is polled every few hundred to few thousand units of work (rows, triples
// matched, path steps, sort comparisons), so a cancellation is noticed within
// about a millisecond of CPU time. Two things are not interrupted: a single
// call into a store (for example a transitive path pushed down to a
// store.ReachabilityStore, or a COUNT pushed down to a store.QueryableStore),
// and a single call to an extension function registered without a context
// (Function; a ContextFunction receives ctx).
//
// Every store call the evaluation makes carries ctx: a tracing span, a
// deadline, credentials. A store error ends the evaluation and is returned as
// its error; there is no partial result.
//
// Like EvalQuery, it never mutates q.
func EvalQueryContext(ctx context.Context, g *rdflibgo.Graph, q *ParsedQuery, initBindings map[string]rdflibgo.Term) (*Result, error) {
	ec := newEvalCtx(ctx)
	if len(initBindings) > 0 {
		ec.pre = initBindings
		ec.substitute = q.PreBindSubqueries
	}
	// A query only reads, so every property path in it can share the answers
	// of a ReachabilityStore: one round trip per distinct start node, not per
	// row (tggo/rdflibgo-mongostore#3).
	ec.ctx = paths.WithReachabilityCache(ec.ctx)
	if ec.poll() {
		return nil, ec.failure()
	}
	g, q, release, serr := snapshotQueryGraphs(ec.ctx, g, q)
	if serr != nil {
		ec.fail(serr)
		return nil, ec.failure()
	}
	defer release()
	// After snapshotting, never before: a FROM clause merges the graphs it
	// names, and that read must go through the store's read snapshot like
	// every other read the query makes.
	restricted := len(q.DatasetClause) > 0
	g, q, derr := applyDatasetClause(ec, g, q)
	if derr != nil {
		return nil, derr
	}
	if !restricted {
		ec.setDefaultGraphName(g)
	}
	res, err := evalQuery(ec, g, q, initBindings)
	if ferr := ec.failure(); ferr != nil {
		return nil, ferr
	}
	return res, err
}

// context returns the evaluation's context, Background for a nil evalCtx.
func (e *evalCtx) context() context.Context {
	if e == nil {
		return context.Background()
	}
	return e.ctx
}
