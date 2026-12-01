package paths

import (
	"context"
	"errors"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/term"
)

// stopCheckInterval is how many traversal steps pass between two polls of the
// context. Polling on every step costs a channel select per triple; a step is
// a few hundred nanoseconds, so 1024 steps keep the reaction to a cancellation
// well under a millisecond.
const stopCheckInterval = 1024

// stopper carries a traversal's context and its first failure: the context's
// error once it is done, or an error from the store. The internal eval
// functions yield plain (subject, object) pairs and have no error result, so
// failure travels as state: once stop reports true it keeps doing so, and
// every level of a nested traversal unwinds without polling again. Eval
// reports the error at the end.
//
// A stopper is not safe for concurrent use; one traversal runs on one
// goroutine.
type stopper struct {
	ctx  context.Context
	done <-chan struct{}
	n    uint32
	err  error
	// reach caches Reachable answers for this traversal, or for the
	// evaluation the context belongs to (WithReachabilityCache).
	reach *reachCache
	// steps counts traversal steps against maxSteps (WithStepLimit; 0: no
	// limit).
	steps, maxSteps int
	// used, when set, is where the steps are also added as they are taken
	// (WithStepsUsed).
	used *int
}

func newStopper(ctx context.Context) *stopper {
	return &stopper{ctx: ctx, done: ctx.Done(), reach: reachCacheIn(ctx), maxSteps: stepLimitIn(ctx), used: stepsUsedIn(ctx)}
}

// ErrStepLimit is the failure of a traversal that took more steps than
// WithStepLimit allows.
var ErrStepLimit = errors.New("paths: traversal step limit reached")

type stepLimitKey struct{}

// WithStepLimit returns a context under which a path evaluation stops with
// ErrStepLimit after n traversal steps (n <= 0: no limit). A step is one
// triple read or one node visited, so the limit bounds the work of an
// evaluation, not the pairs it yields: a walk that reaches nothing it is asked
// for still ends. It is meant for estimates, such as the SPARQL planner
// probing a path, that must cost a bounded amount whatever the data.
//
// A Reachable call pushed down to the store is one step: its cost is the
// store's, and its answer is cached for the rest of the evaluation when
// WithReachabilityCache is in force.
func WithStepLimit(ctx context.Context, n int) context.Context {
	return context.WithValue(ctx, stepLimitKey{}, max(n, 0))
}

func stepLimitIn(ctx context.Context) int {
	n, _ := ctx.Value(stepLimitKey{}).(int)
	return n
}

type stepsUsedKey struct{}

// WithStepsUsed returns a context under which every traversal step of a path
// evaluation is also added to *used, so a caller that runs bounded estimates
// can charge what each one cost, including a walk that yielded no pair. The
// counter is written by the evaluating goroutine only: it is not safe for
// concurrent use.
func WithStepsUsed(ctx context.Context, used *int) context.Context {
	return context.WithValue(ctx, stepsUsedKey{}, used)
}

func stepsUsedIn(ctx context.Context) *int {
	used, _ := ctx.Value(stepsUsedKey{}).(*int)
	return used
}

// stop counts one traversal step and reports whether the traversal must end.
func (s *stopper) stop() bool {
	if s.err != nil {
		return true
	}
	if s.used != nil {
		*s.used++
	}
	if s.maxSteps > 0 {
		s.steps++
		if s.steps > s.maxSteps {
			s.err = ErrStepLimit
			return true
		}
	}
	if s.done == nil {
		return false
	}
	s.n++
	if s.n%stopCheckInterval != 0 {
		return false
	}
	return s.poll()
}

// halted reports whether the traversal has already been stopped, without
// counting a step.
func (s *stopper) halted() bool { return s.err != nil }

// poll checks the context now.
func (s *stopper) poll() bool {
	if s.err != nil {
		return true
	}
	if s.done == nil {
		return false
	}
	select {
	case <-s.done:
		s.err = s.ctx.Err()
	default:
	}
	return s.err != nil
}

// fail records err as the traversal's failure, keeping the first one.
func (s *stopper) fail(err error) {
	if s.err == nil {
		s.err = err
	}
}

// triples yields the matching triples to yield, and records a store error on
// the stopper. A literal subj matches none. It must not become a nil Subject:
// that would match any.
func (s *stopper) triples(g *graph.Graph, subj term.Term, p *term.URIRef, obj term.Term, yield func(term.Triple) bool) {
	var from term.Subject
	if subj != nil {
		var ok bool
		if from, ok = subj.(term.Subject); !ok {
			return
		}
	}
	for t, err := range g.Triples(s.ctx, from, p, obj) {
		if err != nil {
			s.fail(err)
			return
		}
		if s.stop() || !yield(t) {
			return
		}
	}
}

// run evaluates p with ctx and turns the traversal into a TermPairIterator:
// the pairs, then the failure, if any, as a final (zero, err) pair. The
// context is polled every stopCheckInterval steps, including steps that emit
// nothing, such as a repetition walking a long chain towards an object that is
// not on it.
func run(ctx context.Context, p Path, g *graph.Graph, subj, obj term.Term) store.TermPairIterator {
	return func(yield func(store.TermPair, error) bool) {
		st := newStopper(ctx)
		if st.poll() {
			yield(store.TermPair{}, st.err)
			return
		}
		stopped := false
		p.eval(st, g, subj, obj)(func(s, o term.Term) bool {
			if !yield(store.TermPair{First: s, Second: o}, nil) {
				stopped = true
				return false
			}
			return true
		})
		if !stopped && st.err != nil {
			yield(store.TermPair{}, st.err)
		}
	}
}

// isContextErr reports whether err is a context's error, which a store
// returns when it was asked with a done context.
func isContextErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
