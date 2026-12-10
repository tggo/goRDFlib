package paths

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/term"
)

// Path is a SPARQL-style property path that can be evaluated against a graph.
// Ported from: rdflib.paths.Path
type Path interface {
	// Eval returns matching (subject, object) pairs. A path can also start at
	// a literal, see EvalFrom.
	Eval(ctx context.Context, g *graph.Graph, subj term.Subject, obj term.Term) store.TermPairIterator
	// eval is Eval with a stopper, which carries the context and records a
	// failure; see cancel.go. subj may be a literal: a triple cannot start at
	// one, but an inverse step or a zero-length path can.
	eval(st *stopper, g *graph.Graph, subj, obj term.Term) func(yield func(term.Term, term.Term) bool)
	pathString() string
}

// EvalFrom is p.Eval for a subj that may be a literal (nil: any term). No
// triple starts at a literal, but a path can: "x" ^ex:name ?s matches the
// triples ?s ex:name "x", and a zero-length path relates any term to itself
// (SPARQL 1.1 §18.4).
func EvalFrom(ctx context.Context, p Path, g *graph.Graph, subj, obj term.Term) store.TermPairIterator {
	return run(ctx, p, g, subj, obj)
}

// startsAtLiteral reports whether p may have pairs that start at a literal:
// when its first step can be an inverse one or have length zero. A false
// result lets a traversal skip the literals it meets.
func startsAtLiteral(p Path) bool {
	switch p := p.(type) {
	case URIRefPath, *NegatedPath:
		return false
	case *SequencePath:
		return len(p.Args) > 0 && startsAtLiteral(p.Args[0])
	case *AlternativePath:
		return slices.ContainsFunc(p.Args, startsAtLiteral)
	case *MulPath:
		return p.Zero || startsAtLiteral(p.Path)
	}
	return true
}

// --- InvPath: ^p ---
// Ported from: rdflib.paths.InvPath

type InvPath struct {
	Arg Path
}

func Inv(p Path) *InvPath {
	return &InvPath{Arg: p}
}

func (p *InvPath) pathString() string { return "^(" + p.Arg.pathString() + ")" }

func (p *InvPath) Eval(ctx context.Context, g *graph.Graph, subj term.Subject, obj term.Term) store.TermPairIterator {
	return run(ctx, p, g, subj, obj)
}

func (p *InvPath) eval(st *stopper, g *graph.Graph, subj, obj term.Term) func(yield func(term.Term, term.Term) bool) {
	return func(yield func(term.Term, term.Term) bool) {
		// Swap subject/object, evaluate inner, then swap back. obj may be a
		// literal; it must stay bound (see triples in cancel.go), or the
		// inner path would yield all its pairs.
		p.Arg.eval(st, g, obj, subj)(func(s, o term.Term) bool {
			return yield(o, s)
		})
	}
}

// --- SequencePath: p1/p2 ---
// Ported from: rdflib.paths.SequencePath

type SequencePath struct {
	Args []Path
}

func Sequence(paths ...Path) *SequencePath {
	return &SequencePath{Args: paths}
}

func (p *SequencePath) pathString() string {
	var sb strings.Builder
	for i, a := range p.Args {
		if i > 0 {
			sb.WriteByte('/')
		}
		sb.WriteString(a.pathString())
	}
	return sb.String()
}

func (p *SequencePath) Eval(ctx context.Context, g *graph.Graph, subj term.Subject, obj term.Term) store.TermPairIterator {
	return run(ctx, p, g, subj, obj)
}

func (p *SequencePath) eval(st *stopper, g *graph.Graph, subj, obj term.Term) func(yield func(term.Term, term.Term) bool) {
	return func(yield func(term.Term, term.Term) bool) {
		if len(p.Args) == 0 {
			return
		}
		if len(p.Args) == 1 {
			p.Args[0].eval(st, g, subj, obj)(yield)
			return
		}
		if subj == nil && obj != nil && p.backwardFrom(st, g, obj) {
			// Only the object is known: walk back from it, last step first.
			// Going forward would start from every subject of the first step
			// (?x rdf:type/rdfs:subClassOf* ex:C reads every rdf:type triple
			// of the graph) to keep the few that end at obj. Each (s, mid, o)
			// chain is found once either way, so the pairs are the same,
			// repetitions included.
			init := &SequencePath{Args: p.Args[:len(p.Args)-1]}
			p.Args[len(p.Args)-1].eval(st, g, nil, obj)(func(mid, o term.Term) bool {
				if st.stop() {
					return false
				}
				cont := true
				init.eval(st, g, nil, mid)(func(s, _ term.Term) bool {
					if !yield(s, o) {
						cont = false
						return false
					}
					return true
				})
				return cont && !st.halted()
			})
			return
		}
		// Evaluate first path, then chain remaining
		rest := &SequencePath{Args: p.Args[1:]}
		fromLiteral := startsAtLiteral(rest)
		p.Args[0].eval(st, g, subj, nil)(func(s1, mid term.Term) bool {
			if st.stop() {
				return false
			}
			if _, ok := mid.(term.Subject); !ok && !fromLiteral {
				return true
			}
			cont := true
			rest.eval(st, g, mid, obj)(func(_, o term.Term) bool {
				if !yield(s1, o) {
					cont = false
					return false
				}
				return true
			})
			return cont && !st.halted()
		})
	}
}

// backwardFrom reports whether a sequence with only its object bound is
// walked back from obj rather than forward from every subject of its first
// step. Backward is the default: the object is usually the selective end.
// The one case decided otherwise is a store that counts triples without
// visiting them (store.CardinalityStore) and a sequence whose first and last
// steps are both plain predicates: the forward walk starts from the first
// step's triples, the backward walk from the last step's triples into obj, and
// the smaller wins (?x ex:rare/ex:common ex:hub, with every ex:common triple
// pointing at ex:hub, stays forward). A store error is recorded on st, which
// then stops the walk.
func (p *SequencePath) backwardFrom(st *stopper, g *graph.Graph, obj term.Term) bool {
	cs, ok := g.Store().(store.CardinalityStore)
	if !ok {
		return true
	}
	first, ok := p.Args[0].(URIRefPath)
	if !ok {
		return true
	}
	last, ok := p.Args[len(p.Args)-1].(URIRefPath)
	if !ok {
		return true
	}
	fwd, err := cs.Cardinality(st.ctx, term.TriplePattern{Predicate: &first.URI}, g.Identifier())
	if errors.Is(err, store.ErrCardinalityUnknown) {
		return true
	}
	if err != nil {
		st.fail(err)
		return true
	}
	bwd, err := cs.Cardinality(st.ctx, term.TriplePattern{Predicate: &last.URI, Object: obj}, g.Identifier())
	if errors.Is(err, store.ErrCardinalityUnknown) {
		return true
	}
	if err != nil {
		st.fail(err)
		return true
	}
	return bwd <= fwd
}

// --- AlternativePath: p1|p2 ---
// Ported from: rdflib.paths.AlternativePath

type AlternativePath struct {
	Args []Path
}

func Alternative(paths ...Path) *AlternativePath {
	return &AlternativePath{Args: paths}
}

func (p *AlternativePath) pathString() string {
	var sb strings.Builder
	for i, a := range p.Args {
		if i > 0 {
			sb.WriteByte('|')
		}
		sb.WriteString(a.pathString())
	}
	return sb.String()
}

func (p *AlternativePath) Eval(ctx context.Context, g *graph.Graph, subj term.Subject, obj term.Term) store.TermPairIterator {
	return run(ctx, p, g, subj, obj)
}

func (p *AlternativePath) eval(st *stopper, g *graph.Graph, subj, obj term.Term) func(yield func(term.Term, term.Term) bool) {
	return func(yield func(term.Term, term.Term) bool) {
		for _, alt := range p.Args {
			cont := true
			alt.eval(st, g, subj, obj)(func(s, o term.Term) bool {
				if !yield(s, o) {
					cont = false
					return false
				}
				return true
			})
			if !cont || st.halted() {
				return
			}
		}
	}
}

// --- MulPath: p*, p+, p? ---
// Ported from: rdflib.paths.MulPath

type MulPath struct {
	Path Path
	Zero bool // include identity (zero-length)
	More bool // allow repetition (transitive closure)
}

// ZeroOrMore creates a p* path.
func ZeroOrMore(p Path) *MulPath {
	return &MulPath{Path: p, Zero: true, More: true}
}

// OneOrMore creates a p+ path.
func OneOrMore(p Path) *MulPath {
	return &MulPath{Path: p, Zero: false, More: true}
}

// ZeroOrOne creates a p? path.
func ZeroOrOne(p Path) *MulPath {
	return &MulPath{Path: p, Zero: true, More: false}
}

func (p *MulPath) pathString() string {
	mod := ""
	switch {
	case p.Zero && p.More:
		mod = "*"
	case !p.Zero && p.More:
		mod = "+"
	case p.Zero && !p.More:
		mod = "?"
	}
	return "(" + p.Path.pathString() + ")" + mod
}

// pairKey joins two TermKeys so that no two pairs share a key. A blank node
// label may contain any separator, so the first key is length-prefixed.
func pairKey(a, b string) string {
	return strconv.Itoa(len(a)) + ":" + a + b
}

func (p *MulPath) Eval(ctx context.Context, g *graph.Graph, subj term.Subject, obj term.Term) store.TermPairIterator {
	return run(ctx, p, g, subj, obj)
}

func (p *MulPath) eval(st *stopper, g *graph.Graph, subj, obj term.Term) func(yield func(term.Term, term.Term) bool) {
	return func(yield func(term.Term, term.Term) bool) {
		done := make(map[string]bool)

		emit := func(s, o term.Term) bool {
			if st.stop() {
				return false
			}
			k := pairKey(term.TermKey(s), term.TermKey(o))
			if done[k] {
				return true
			}
			done[k] = true
			return yield(s, o)
		}

		if subj != nil {
			// Forward evaluation from a known subject
			if p.Zero {
				if obj == nil || term.TermKey(subj) == term.TermKey(obj) {
					if !emit(subj, subj) {
						return
					}
				}
			}
			// A backend that can compute reachability itself answers the
			// transitive part in one round trip; otherwise traverse locally.
			if p.evalViaStore(st, g, subj, obj, emit) {
				return
			}
			seen := make(map[string]bool)
			p.fwdFrom(st, g, subj, subj, obj, startsAtLiteral(p.Path), seen, emit)
		} else if obj != nil {
			// Backward evaluation to a known object. The object may be a
			// literal — nothing can be traversed *from* a literal, but plenty
			// of paths end at one, so `?x <p>+ "lit"` is a legitimate query.
			if p.Zero {
				if !emit(obj, obj) {
					return
				}
			}
			if p.evalViaStore(st, g, nil, obj, emit) {
				return
			}
			seen := make(map[string]bool)
			p.bwdTo(st, g, obj, obj, seen, emit)
		} else {
			// No constraints: evaluate from all nodes
			nodes, err := g.AllNodes(st.ctx)
			if err != nil {
				st.fail(err)
				return
			}
			if p.Zero {
				for _, n := range nodes {
					if !emit(n, n) {
						return
					}
				}
			}
			fromLiteral := startsAtLiteral(p.Path)
			for _, n := range nodes {
				if st.stop() {
					return
				}
				if _, ok := n.(term.Subject); !ok && !fromLiteral {
					continue
				}
				seen := make(map[string]bool)
				if !p.fwdFrom(st, g, n, n, nil, fromLiteral, seen, emit) {
					return
				}
			}
		}
	}
}

// fwdFrom traverses forward from node, emitting (origin, reachable) pairs.
// The obj parameter is not passed to the inner path evaluation to avoid
// restricting the DFS frontier — all neighbors must be explored for correct
// transitive closure. Filtering by obj is done at the emit/done level.
// fromLiteral is startsAtLiteral(p.Path): without it the walk ends at a
// literal, which costs nothing but the pair.
//
// It returns false when the traversal must end: emit declined a pair, or st
// stopped. Every level of the recursion honours that, so a consumer that stops
// early is never called again.
func (p *MulPath) fwdFrom(st *stopper, g *graph.Graph, origin, node, obj term.Term, fromLiteral bool, seen map[string]bool, emit func(term.Term, term.Term) bool) bool {
	k := term.TermKey(node)
	if seen[k] {
		return true
	}
	seen[k] = true

	cont := true
	p.Path.eval(st, g, node, nil)(func(_, o term.Term) bool {
		if st.stop() {
			cont = false
			return false
		}
		// Only emit pairs that match the obj constraint (if any). A pair
		// that does not match is still recursed through.
		if (obj == nil || term.TermKey(o) == term.TermKey(obj)) && !emit(origin, o) {
			cont = false
			return false
		}
		if !p.More {
			return true
		}
		if _, ok := o.(term.Subject); !ok && !fromLiteral {
			return true
		}
		if !p.fwdFrom(st, g, origin, o, obj, fromLiteral, seen, emit) {
			cont = false
			return false
		}
		return true
	})
	return cont && !st.halted()
}

// bwdTo traverses backward from node, emitting (reachable, target) pairs.
// Its result means what fwdFrom's does.
func (p *MulPath) bwdTo(st *stopper, g *graph.Graph, node term.Term, target term.Term, seen map[string]bool, emit func(term.Term, term.Term) bool) bool {
	k := term.TermKey(node)
	if seen[k] {
		return true
	}
	seen[k] = true

	cont := true
	p.Path.eval(st, g, nil, node)(func(s, _ term.Term) bool {
		if !emit(s, target) {
			cont = false
			return false
		}
		if p.More && !p.bwdTo(st, g, s, target, seen, emit) {
			cont = false
			return false
		}
		return true
	})
	return cont && !st.halted()
}

// --- NegatedPath: !p ---
// Ported from: rdflib.paths.NegatedPath

type NegatedPath struct {
	Excluded []term.URIRef
}

func Negated(excluded ...term.URIRef) *NegatedPath {
	return &NegatedPath{Excluded: excluded}
}

func (p *NegatedPath) pathString() string {
	var sb strings.Builder
	sb.WriteString("!(")
	for i, u := range p.Excluded {
		if i > 0 {
			sb.WriteByte('|')
		}
		sb.WriteString(u.N3())
	}
	sb.WriteByte(')')
	return sb.String()
}

func (p *NegatedPath) Eval(ctx context.Context, g *graph.Graph, subj term.Subject, obj term.Term) store.TermPairIterator {
	return run(ctx, p, g, subj, obj)
}

func (p *NegatedPath) eval(st *stopper, g *graph.Graph, subj, obj term.Term) func(yield func(term.Term, term.Term) bool) {
	excluded := make(map[string]bool)
	for _, u := range p.Excluded {
		excluded[term.TermKey(u)] = true
	}

	return func(yield func(term.Term, term.Term) bool) {
		st.triples(g, subj, nil, obj, func(t term.Triple) bool {
			if !excluded[term.TermKey(t.Predicate)] {
				return yield(t.Subject, t.Object)
			}
			return true
		})
	}
}

// --- URIRefPath: wraps a single URIRef as a Path ---

// URIRefPath wraps a URIRef to implement the Path interface.
type URIRefPath struct {
	URI term.URIRef
}

func (p URIRefPath) pathString() string { return p.URI.N3() }

func (p URIRefPath) Eval(ctx context.Context, g *graph.Graph, subj term.Subject, obj term.Term) store.TermPairIterator {
	return run(ctx, p, g, subj, obj)
}

func (p URIRefPath) eval(st *stopper, g *graph.Graph, subj, obj term.Term) func(yield func(term.Term, term.Term) bool) {
	u := p.URI
	return func(yield func(term.Term, term.Term) bool) {
		st.triples(g, subj, &u, obj, func(t term.Triple) bool {
			return yield(t.Subject, t.Object)
		})
	}
}

// --- Path construction DSL ---

// AsPath converts a URIRef to a Path.
func AsPath(u term.URIRef) URIRefPath {
	return URIRefPath{URI: u}
}

// Slash creates a SequencePath: self / other.
func (p URIRefPath) Slash(other Path) *SequencePath {
	return Sequence(p, other)
}

// Or creates an AlternativePath: self | other.
func (p URIRefPath) Or(other Path) *AlternativePath {
	return Alternative(p, other)
}
