package shacl

// PathKind distinguishes the different SHACL property path types.
type PathKind int

const (
	// PathPredicate is a simple predicate path.
	PathPredicate PathKind = iota
	// PathInverse is sh:inversePath.
	PathInverse
	// PathSequence is a sequence path (RDF list).
	PathSequence
	// PathAlternative is sh:alternativePath.
	PathAlternative
	// PathZeroOrMore is sh:zeroOrMorePath.
	PathZeroOrMore
	// PathOneOrMore is sh:oneOrMorePath.
	PathOneOrMore
	// PathZeroOrOne is sh:zeroOrOnePath.
	PathZeroOrOne
)

// String returns a human-readable name for the path kind.
func (k PathKind) String() string {
	switch k {
	case PathPredicate:
		return "predicate"
	case PathInverse:
		return "inverse"
	case PathSequence:
		return "sequence"
	case PathAlternative:
		return "alternative"
	case PathZeroOrMore:
		return "zeroOrMore"
	case PathOneOrMore:
		return "oneOrMore"
	case PathZeroOrOne:
		return "zeroOrOne"
	}
	return "unknown"
}

// PropertyPath represents a parsed SHACL property path.
type PropertyPath struct {
	Kind     PathKind
	Pred     Term            // for PathPredicate
	Sub      *PropertyPath   // for PathInverse, PathZeroOrMore, PathOneOrMore, PathZeroOrOne
	Elements []*PropertyPath // for PathSequence, PathAlternative
	Node     Term            // original RDF node (for complex path result reporting)
}

// parsePath parses the path at node. A path that reaches itself through blank
// nodes (`_:p sh:inversePath _:p`) is ill-formed and has no finite meaning:
// it parses as a bare predicate that matches nothing, and illFormedShapes
// reports it. Recursing into it would overflow the stack, which is fatal.
func parsePath(g *Graph, node Term) *PropertyPath {
	if illFormedStructure(g, node, !node.IsIRI()) {
		return &PropertyPath{Kind: PathPredicate, Pred: node, Node: node}
	}
	return parsePathAt(g, node)
}

// blankCycle reports whether node reaches itself through blank-node objects.
// IRIs end the walk: a reference through an IRI is resolved at evaluation
// time and bounded there (maxCustomDepth, the recursion guard).
//
// It also follows an IRI that heads an RDF list (has rdf:first), as exprCycle
// does: sh:alternativePath takes a list whose head may be an IRI, and the
// list's items are parsed as paths again, so `_:p sh:alternativePath ex:l`
// with `ex:l rdf:first _:p` is as unbounded as a blank cycle. A path that is
// itself an IRI is a plain predicate and never a cycle.
func blankCycle(g *Graph, node Term) bool {
	if node.IsIRI() {
		return false
	}
	return cycleThrough(g, node, pathNodeFollow(g))
}

// blankTooLarge is blankCycle for the size bound, maxStructureSize.
func blankTooLarge(g *Graph, node Term) bool {
	if node.IsIRI() {
		return false
	}
	return tooLarge(g, node, pathNodeFollow(g))
}

// illFormedStructure is cycleThrough or tooLarge over path and expression
// nodes in one walk; walk is false for a node that needs none.
func illFormedStructure(g *Graph, node Term, walk bool) bool {
	if !walk {
		return false
	}
	cycle, size := walkStructure(g, node, pathNodeFollow(g))
	return cycle || size > maxStructureSize
}

func pathNodeFollow(g *Graph) func(Term) bool {
	first := IRI(RDFFirst)
	return func(n Term) bool {
		return n.IsBlank() || (n.IsIRI() && g.Has(&n, &first, nil))
	}
}

// exprCycle is blankCycle for a node expression: an IRI that heads an RDF
// list (it has rdf:first) is expanded too, because parseNodeExprAt parses it
// as a list, so `ex:a rdf:first ex:a` is as unbounded as a blank cycle.
// Other IRIs are constants and end the walk.
func exprCycle(g *Graph, node Term) bool {
	return cycleThrough(g, node, pathNodeFollow(g))
}

// exprTooLarge is exprCycle for the size bound, maxStructureSize.
func exprTooLarge(g *Graph, node Term) bool {
	return tooLarge(g, node, pathNodeFollow(g))
}

// maxStructureSize bounds the tree a path or node expression expands to,
// counted in RDF nodes and triples with every shared sub-graph counted once per
// use. The parsers do not share what the graph shares: a blank node used by two
// parents is parsed twice, and a chain of n such diamonds (24 of them are under
// 1 KB of Turtle) expands to 2^n nodes, which exhausts memory in the parser and
// then again in every evaluation. A path or expression over the bound is
// ill-formed, like one that contains itself. No hand-written shape comes near
// it: the bound is the whole expanded tree, not the depth.
const maxStructureSize = 50_000

// cycleThrough reports whether node reaches itself by objects for which
// follow is true.
func cycleThrough(g *Graph, node Term, follow func(Term) bool) bool {
	cycle, _ := walkStructure(g, node, follow)
	return cycle
}

// tooLarge reports whether the tree node expands to over objects for which
// follow is true has more than maxStructureSize nodes.
func tooLarge(g *Graph, node Term, follow func(Term) bool) bool {
	cycle, size := walkStructure(g, node, follow)
	return !cycle && size > maxStructureSize
}

// walkStructure walks the graph below node over the objects for which follow is
// true. It reports whether the walk returns to a node it is inside of, and the
// size of the tree the node expands to (saturating just above
// maxStructureSize). The size of a shared sub-graph is computed once, so the
// walk is linear in the graph however large the tree is. When the size is over
// the bound the walk stops, and a cycle further on may go unseen: either way
// the structure is ill-formed.
func walkStructure(g *Graph, node Term, follow func(Term) bool) (cycle bool, size int) {
	const (
		onStack = 1
		done    = 2
	)
	state := map[string]int{}
	sizes := map[string]int{}
	var visit func(n Term) (bool, int)
	visit = func(n Term) (bool, int) {
		if !follow(n) {
			return false, 1
		}
		k := n.String()
		switch state[k] {
		case onStack:
			return true, 0
		case done:
			return false, sizes[k]
		}
		state[k] = onStack
		total := 1
		for _, t := range g.All(&n, nil, nil) {
			c, sz := visit(t.Object)
			if c {
				return true, 0
			}
			total += sz
			if total > maxStructureSize {
				return false, maxStructureSize + 1 // saturated: the caller stops
			}
		}
		state[k] = done
		sizes[k] = total
		return false, total
	}
	return visit(node)
}

func parsePathAt(g *Graph, node Term) *PropertyPath {
	if node.IsIRI() {
		return &PropertyPath{Kind: PathPredicate, Pred: node, Node: node}
	}

	// Check for sequence path first (RDF list: node has rdf:first)
	firstPred := IRI(RDFFirst)
	if g.Has(&node, &firstPred, nil) {
		items := g.RDFList(node)
		if len(items) > 0 {
			paths := make([]*PropertyPath, len(items))
			for i, item := range items {
				paths[i] = parsePathAt(g, item)
			}
			return &PropertyPath{Kind: PathSequence, Elements: paths, Node: node}
		}
	}

	if inv := g.Objects(node, IRI(SH+"inversePath")); len(inv) > 0 {
		return &PropertyPath{Kind: PathInverse, Sub: parsePathAt(g, inv[0]), Node: node}
	}

	if alt := g.Objects(node, IRI(SH+"alternativePath")); len(alt) > 0 {
		items := g.RDFList(alt[0])
		paths := make([]*PropertyPath, len(items))
		for i, item := range items {
			paths[i] = parsePathAt(g, item)
		}
		return &PropertyPath{Kind: PathAlternative, Elements: paths, Node: node}
	}

	if zom := g.Objects(node, IRI(SH+"zeroOrMorePath")); len(zom) > 0 {
		return &PropertyPath{Kind: PathZeroOrMore, Sub: parsePathAt(g, zom[0]), Node: node}
	}

	if oom := g.Objects(node, IRI(SH+"oneOrMorePath")); len(oom) > 0 {
		return &PropertyPath{Kind: PathOneOrMore, Sub: parsePathAt(g, oom[0]), Node: node}
	}

	if zoo := g.Objects(node, IRI(SH+"zeroOrOnePath")); len(zoo) > 0 {
		return &PropertyPath{Kind: PathZeroOrOne, Sub: parsePathAt(g, zoo[0]), Node: node}
	}

	// Fallback: treat as predicate
	return &PropertyPath{Kind: PathPredicate, Pred: node, Node: node}
}

// evalPath evaluates a property path starting from a focus node, returning all reachable values.
func evalPath(g *Graph, path *PropertyPath, focus Term) []Term {
	if path == nil {
		return nil
	}
	switch path.Kind {
	case PathPredicate:
		return g.Objects(focus, path.Pred)
	case PathInverse:
		return evalInversePath(g, path.Sub, focus)
	case PathSequence:
		return evalSequencePath(g, path.Elements, focus)
	case PathAlternative:
		return evalAlternativePath(g, path.Elements, focus)
	case PathZeroOrMore:
		return transitiveClose(g, path.Sub, focus, true)
	case PathOneOrMore:
		return transitiveClose(g, path.Sub, focus, false)
	case PathZeroOrOne:
		return evalZeroOrOnePath(g, path.Sub, focus)
	}
	return nil
}

func evalInversePath(g *Graph, sub *PropertyPath, focus Term) []Term {
	if sub.Kind == PathPredicate {
		return g.Subjects(sub.Pred, focus)
	}
	// General inverse: find all nodes that can reach focus via sub.
	// Collect all unique nodes (subjects and objects) as candidates.
	candidates := make(map[string]Term)
	for _, t := range g.Triples() {
		candidates[t.Subject.TermKey()] = t.Subject
		candidates[t.Object.TermKey()] = t.Object
	}
	// The focus node itself is a candidate even when no triple mentions it:
	// under a zero-or-more path it reaches itself.
	candidates[focus.TermKey()] = focus
	var result []Term
	seen := make(map[string]bool)
	for _, node := range candidates {
		vals := evalPath(g, sub, node)
		for _, v := range vals {
			key := node.TermKey()
			if v.Equal(focus) && !seen[key] {
				seen[key] = true
				result = append(result, node)
			}
		}
	}
	return result
}

func evalSequencePath(g *Graph, elements []*PropertyPath, focus Term) []Term {
	current := []Term{focus}
	for _, elem := range elements {
		var next []Term
		seen := make(map[string]bool)
		for _, node := range current {
			for _, v := range evalPath(g, elem, node) {
				key := v.TermKey()
				if !seen[key] {
					seen[key] = true
					next = append(next, v)
				}
			}
		}
		current = next
	}
	return current
}

func evalAlternativePath(g *Graph, elements []*PropertyPath, focus Term) []Term {
	var result []Term
	seen := make(map[string]bool)
	for _, elem := range elements {
		for _, v := range evalPath(g, elem, focus) {
			key := v.TermKey()
			if !seen[key] {
				seen[key] = true
				result = append(result, v)
			}
		}
	}
	return result
}

// transitiveClose performs BFS over a path. If includeSelf is true, the focus node
// is included in the result (zero-or-more). Otherwise only nodes reachable via one
// or more steps are included (one-or-more).
func transitiveClose(g *Graph, sub *PropertyPath, focus Term, includeSelf bool) []Term {
	visited := make(map[string]bool)
	var result []Term
	var queue []Term

	if includeSelf {
		visited[focus.TermKey()] = true
		result = append(result, focus)
		queue = append(queue, focus)
	} else {
		// Seed with first step only. The focus is not pre-marked: a self-loop
		// or a cycle back to it reaches it in one or more steps, so it belongs
		// in the result.
		for _, v := range evalPath(g, sub, focus) {
			key := v.TermKey()
			if !visited[key] {
				visited[key] = true
				result = append(result, v)
				queue = append(queue, v)
			}
		}
	}

	for len(queue) > 0 {
		node := queue[0]
		queue = queue[1:]
		for _, v := range evalPath(g, sub, node) {
			key := v.TermKey()
			if !visited[key] {
				visited[key] = true
				result = append(result, v)
				queue = append(queue, v)
			}
		}
	}
	return result
}

func evalZeroOrOnePath(g *Graph, sub *PropertyPath, focus Term) []Term {
	result := []Term{focus}
	seen := map[string]bool{focus.TermKey(): true}
	for _, v := range evalPath(g, sub, focus) {
		key := v.TermKey()
		if !seen[key] {
			seen[key] = true
			result = append(result, v)
		}
	}
	return result
}

// pathToTerm returns the RDF term representing this path (for result reporting).
func pathToTerm(p *PropertyPath) Term {
	if p == nil {
		return Term{}
	}
	if p.Kind == PathPredicate {
		return p.Pred
	}
	return p.Node
}
