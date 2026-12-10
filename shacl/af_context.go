package shacl

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
)

// afContext holds everything the SHACL-AF layer needs while it runs: the two
// graphs, the caller's options, and the functions declared by the shapes graph.
//
// It is not safe for concurrent use — applying rules mutates the data graph.
type afContext struct {
	dataGraph   *Graph
	shapesGraph *Graph
	cfg         *config
	funcs       map[string]*shaclFunction

	// ctx is the context rules run with; nil means context.Background. SHACL
	// functions do not use it: they run with the context of the query that
	// calls them.
	ctx context.Context

	// afTargets holds the sh:target definitions of the shapes graph, resolved
	// once and keyed by shape. Shapes are re-parsed on every rule round, so
	// resolving there would repeat the work and re-report the same error.
	afTargets map[string][]Target

	// loadErrs holds the first problem of each function and target that could
	// not be loaded, and the error of each function whose query does not parse.
	// Loading continues past them so that one malformed declaration does not
	// disable everything else.
	loadErrs []error

	// runErr is the first query evaluation failure of the rule pass, including
	// inside a SHACL function, which the engine would otherwise turn into an
	// unbound value. The pass returns it; validation runs keep theirs on the
	// recursion guard, because this context outlives a run.
	runMu  sync.Mutex
	runErr error
}

// fail records err as the failure of the run if it is a query evaluation
// error; see recursionGuard.fail.
func (ctx *afContext) fail(err error) {
	if errors.Is(err, ErrQueryFailed) {
		ctx.abort(err)
	}
}

// abort records err unconditionally as the failure of the rule pass, which
// then stops. Used for store errors that are not query evaluations (a write).
func (ctx *afContext) abort(err error) {
	if ctx == nil || err == nil {
		return
	}
	ctx.runMu.Lock()
	if ctx.runErr == nil {
		ctx.runErr = err
	}
	ctx.runMu.Unlock()
}

func (ctx *afContext) failure() error {
	if ctx == nil {
		return nil
	}
	ctx.runMu.Lock()
	defer ctx.runMu.Unlock()
	return ctx.runErr
}

// newAFContext reads the AF declarations out of the shapes graph.
//
// It returns an error only for a problem that leaves nothing usable; a single
// malformed function or target is recorded in loadErrs.
func newAFContext(dataGraph, shapesGraph *Graph, c *config) (*afContext, error) {
	if dataGraph == nil || shapesGraph == nil {
		return nil, ErrAdvancedFeatures
	}
	ctx := &afContext{dataGraph: dataGraph, shapesGraph: shapesGraph, cfg: c}
	funcs, funcErrs := loadFunctions(shapesGraph)
	ctx.funcs = funcs

	targets, targetErrs := ctx.loadAFTargets()
	ctx.afTargets = targets

	ctx.loadErrs = slices.Concat(sortErrors(funcErrs), sortErrors(targetErrs))
	return ctx, nil
}

// sortErrors sorts errs by message, in place, and returns it. A store can
// return declarations in any order; sorting makes the order of the errors the
// same when their messages are the same. It does not fix the messages: they
// can name blank nodes, and a declaration with several problems gives the
// first one found.
func sortErrors(errs []error) []error {
	slices.SortFunc(errs, func(a, b error) int { return strings.Compare(a.Error(), b.Error()) })
	return errs
}

// evalCtx builds a validation context over the current state of the data graph.
//
// It is rebuilt rather than cached because rules add triples: a rule that
// infers an rdf:type changes which nodes a later rule's sh:targetClass selects,
// and a stale class index would hide that.
//
// The AF targets are attached here as well, so that a rule and a constraint on
// the same shape resolve the same focus nodes.
func (ctx *afContext) evalCtx() *evalContext {
	shapes := parseShapes(ctx.shapesGraph)
	addAFTargets(ctx, shapes)
	return &evalContext{
		dataGraph:   ctx.dataGraph,
		shapesGraph: ctx.shapesGraph,
		shapesMap:   shapes,
		cfg:         ctx.cfg,
		af:          ctx,
		guard:       &recursionGuard{ctx: ctx.ctx, cfg: ctx.cfg},
	}
}
