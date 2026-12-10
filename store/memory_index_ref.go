package store

import "github.com/tggo/goRDFlib/term"

// eachRef is each, yielding the index's own copies of the triples. QuadStore
// needs them: a graph's membership is a set of these pointers. It is a copy
// of each rather than each wrapping it, because each is MemoryStore's hot
// path and a closure per triple cost 25% there. Keep the two switches alike.
func (x *tripleIndex) eachRef(pattern term.TriplePattern, yield func(*term.Triple) bool) bool {
	sk := term.OptTermKey(pattern.Subject)
	pk := term.OptPredKey(pattern.Predicate)
	ok := term.OptTermKey(pattern.Object)
	switch {
	case sk != "" && pk != "" && ok != "":
		if t, exists := x.spo.lookup(sk, pk, ok); exists {
			return yield(t)
		}
		return true
	case sk != "" && pk != "":
		return eachNodeRef(x.spo.pair(sk, pk), yield)
	case pk != "" && ok != "":
		return eachNodeRef(x.pos.pair(pk, ok), yield)
	case sk != "" && ok != "":
		return eachNodeRef(x.osp.pair(ok, sk), yield)
	case sk != "":
		return eachTopRef(x.spo.m[sk], yield)
	case pk != "":
		return eachTopRef(x.pos.m[pk], yield)
	case ok != "":
		return eachTopRef(x.osp.m[ok], yield)
	default:
		for _, e := range x.spo.m {
			if !eachTopRef(e, yield) {
				return false
			}
		}
		return true
	}
}

func eachNodeRef(n node, yield func(*term.Triple) bool) bool {
	if n.one != nil {
		return yield(n.one)
	}
	if n.many == nil {
		return true
	}
	// Plain loops, as in eachNode: the iterator closure is measurable here.
	l := n.many
	if l.m != nil {
		for _, t := range l.m {
			if !yield(t) {
				return false
			}
		}
		return true
	}
	sl := l.s // one read: the lock may be released between yields
	for i := range sl {
		if !yield(sl[i].v) {
			return false
		}
	}
	return true
}

func eachTopRef(e top, yield func(*term.Triple) bool) bool {
	if e.one != nil {
		return yield(e.one)
	}
	if e.many == nil {
		return true
	}
	for n := range e.many.values() {
		if !eachNodeRef(n, yield) {
			return false
		}
	}
	return true
}
