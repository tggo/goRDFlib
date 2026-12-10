package shacl

import (
	"context"
	"errors"
	"fmt"
)

// The work budget of a run.
//
// The structure bounds (maxStructureSize, maxGuardDepth, maxFunctionDepth)
// each limit one shape of hostile input. None of them limits the product of
// two: a DAG of `sh:and ( ex:S ex:S )` is 24 levels deep and 2^24 visits wide,
// a function whose body calls itself twice under COALESCE is 32 deep and 2^32
// calls wide, a `flatMap ( 1 2 )` nested 22 times emits 2^23 terms. Each is
// under 1 KB of Turtle and each stays inside every depth bound.
//
// So every unit of guarded work spends from one counter on the recursionGuard,
// which every context of a run shares: a visit of a shape on a node, a step of
// a node expression and each term it emits, a function call, a step of a path.
// A run that has spent the budget fails closed (see spend) instead of running
// until the machine gives out.

// ErrWorkLimit is reported through WithErrorHandler when a run spends more
// than its work budget (see maxWork). The run does not conform: every shape
// visit after that point is a violation, every node expression and function
// call fails, and the report carries a violation with the component
// urn:x-rdflib:shacl#WorkLimitConstraintComponent.
var ErrWorkLimit = errors.New("shacl: the validation run exceeded its work limit")

// workComponent is the SourceConstraintComponent of the violation a run that
// spent its budget gets. Like depthComponent it is the library's, not the
// shapes graph's.
const workComponent = "urn:x-rdflib:shacl#WorkLimitConstraintComponent"

// workBase is a variable only so the hostile tests, each alone in a child
// process (runHostile), can run against a smaller budget under -race. Nothing
// else writes it.
var workBase = 1 << 24

const (
	// workChunk is how many units are charged before the guard looks at the
	// budget and the context again: the common spend is one decrement.
	workChunk = 1024

	// workBase is the budget of a run before the size of the data is added,
	// and workPerTriple what each triple of the data graph adds. A visit of a
	// shape on a node costs about a microsecond and the spend of the
	// steps below it is a few units, so the base is some seconds of work and
	// the per-triple part lets a large data graph pay for its own focus nodes.
	// The shapes graph adds nothing, which is the point: the hostile input is
	// the one that must not be able to raise its own limit.
	workPerTriple = 64

	// Costs, in units. A term a node expression emits is held in memory, so
	// it costs more than a step. A function call runs a body, often a query.
	termCost = 8

	// A function call runs a body, usually a query, and a query is a few
	// microseconds at the least: about 100 and 20 visits' worth.
	callCost  = 96
	queryCost = 24
)

// setWorkLimit sizes the budget of a run over data: workBase plus
// workPerTriple for each of its triples.
func (g *recursionGuard) setWorkLimit(data *Graph) {
	units := workBase
	if data != nil {
		units += workPerTriple * data.Len()
	}
	g.workChunks = units/workChunk + 1
}

// spend charges n (> 0) units of work and reports whether the run may go on.
// It is false once the budget is spent or the run's context is done, and then
// stays false: nothing a caller does with the failure (COALESCE turning it
// into an unbound value, sh:not turning a violation into a pass) can make the
// next spend succeed, so the run ends in time proportional to the depth of
// its stack and not to the size of the tree it was walking. A nil guard has no
// budget.
//
// The hot path is one subtraction and one comparison. Every workChunk units
// the slow path looks at the budget and at the context, which is how
// cancellation reaches the loops that call no store.
func (g *recursionGuard) spend(n int) bool {
	if g == nil {
		return true
	}
	g.credit -= n
	if g.credit >= 0 {
		return true
	}
	return g.refill()
}

// refill is the slow path of spend. g.credit is negative when it is called;
// a stopped guard keeps it negative so that every spend comes back here.
func (g *recursionGuard) refill() bool {
	if g.stopErr != nil {
		g.credit = -1
		return false
	}
	limit := g.workChunks
	if limit == 0 {
		limit = workBase/workChunk + 1
	}
	for g.credit < 0 { // one spend can be many chunks (a long list of terms)
		g.chunks++
		g.credit += workChunk
	}
	if g.chunks > limit {
		g.workSpent = true
		g.stopErr = fmt.Errorf("%w: more than %d units of work, which a shapes graph that expands a shape, expression or path into many copies of itself spends", ErrWorkLimit, limit*workChunk)
		if g.cfg != nil {
			g.cfg.report(g.stopErr) // once: the next spend returns at the top
		}
	} else if err := stopped(g.ctx); err != nil {
		g.stopErr = err
	}
	if g.stopErr != nil {
		g.credit = -1
		return false
	}
	return true
}

// workFailure is the error of a run that has stopped, for the places that
// return one (a node expression, a function call). It wraps ErrWorkLimit or
// the cancellation error.
func (g *recursionGuard) workFailure() error {
	if g == nil || g.stopErr == nil {
		return ErrWorkLimit
	}
	return g.stopErr
}

// workExhausted reports whether the run spent its budget, as opposed to being
// cancelled; a cancelled run returns its error and no report.
func (g *recursionGuard) workExhausted() bool { return g != nil && g.workSpent }

// workViolation is the violation that stands in for the results of a shape that
// cannot be visited because the run has stopped. As with tooDeep, assuming
// conformance would turn a shapes graph that cannot be evaluated into a
// conforming report.
func (ctx *evalContext) workViolation(s *Shape, node Term) []ValidationResult {
	return []ValidationResult{makeResult(s, node, node, workComponent)}
}

// withWorkViolation adds to results the violation of a run that spent its
// budget, unless a shape visit already produced one. The visits that were cut
// short are not the only place a budget can run out: a path, an expression or
// a function inside a constraint that then reads as "no value" leaves no
// result behind, and under sh:not no result is a pass.
func withWorkViolation(results []ValidationResult, g *recursionGuard) []ValidationResult {
	if !g.workExhausted() {
		return results
	}
	for _, r := range results {
		if r.SourceConstraintComponent.Value() == workComponent {
			return results
		}
	}
	return append(results, ValidationResult{
		SourceConstraintComponent: IRI(workComponent),
		ResultSeverity:            SHViolation,
		ResultMessages:            []Term{Literal("the validation run exceeded its work limit and was stopped", "", "")},
	})
}

// newGuard is the guard of a run over data, with its budget.
func newGuard(goctx context.Context, cfg *config, data *Graph) *recursionGuard {
	g := &recursionGuard{ctx: goctx, cfg: cfg}
	g.setWorkLimit(data)
	return g
}
