package trig

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/graph"
	iriref "github.com/tggo/goRDFlib/internal/iri"
	"github.com/tggo/goRDFlib/store"
	"github.com/tggo/goRDFlib/term"
)

// Serialize writes the graph in TriG format (single graph, no wrapping block).
// A store error, or a done ctx, is returned with nothing written.
func Serialize(ctx context.Context, g *rdflibgo.Graph, w io.Writer, opts ...Option) error {
	ds := graph.NewDataset()
	defG := ds.DefaultContext()
	for t, err := range g.Triples(ctx, nil, nil, nil) {
		if err != nil {
			return fmt.Errorf("trig: reading triples: %w", err)
		}
		if err := defG.Add(ctx, t.Subject, t.Predicate, t.Object); err != nil {
			return fmt.Errorf("trig: %w", err)
		}
	}
	for b, err := range g.Namespaces(ctx) {
		if err != nil {
			return fmt.Errorf("trig: reading namespaces: %w", err)
		}
		if err := ds.Bind(ctx, b.Prefix, b.Namespace); err != nil {
			return fmt.Errorf("trig: %w", err)
		}
	}
	return SerializeDataset(ctx, ds, w, opts...)
}

// SerializeDataset writes the dataset in TriG format.
//
// Everything is read from the stores, and the document rendered, before the
// first byte reaches w: a store error (or a done ctx) is returned with nothing
// written, so a failure never leaves a document that looks complete.
func SerializeDataset(ctx context.Context, ds *graph.Dataset, w io.Writer, opts ...Option) error {
	cfg := &config{}
	for _, opt := range opts {
		opt(cfg)
	}

	// Rendered here and written at the end; see the doc comment.
	bw := new(bytes.Buffer)

	// Collect all used prefixes across all graphs
	usedNS := make(map[string]rdflibgo.URIRef)
	var allGraphs []*graph.Graph
	triples := make(map[*graph.Graph][]rdflibgo.Triple)
	defaultCtx := ds.DefaultContext()

	var nss []store.NamespaceBinding
	for b, err := range ds.Namespaces(ctx) {
		if err != nil {
			return fmt.Errorf("trig: reading namespaces: %w", err)
		}
		nss = append(nss, b)
	}

	var badIRI error
	checkIRIs := func(t rdflibgo.Term) {
		if badIRI == nil {
			badIRI = checkTermIRIs(t)
		}
	}
	if cfg.base != "" && !term.ValidIRI(cfg.base) {
		return invalidIRIError(cfg.base)
	}
	usage := newBNodeUsage()
	for g := range ds.Graphs() {
		allGraphs = append(allGraphs, g)
		checkIRIs(g.Identifier())
		gk := g.Identifier().N3()
		if b, ok := g.Identifier().(rdflibgo.BNode); ok && g.Identifier() != defaultCtx.Identifier() {
			usage.pinned[b.N3()] = true
		}
		for t, err := range g.Triples(ctx, nil, nil, nil) {
			if err != nil {
				return fmt.Errorf("trig: reading triples: %w", err)
			}
			triples[g] = append(triples[g], t)
			usage.add(gk, t)
			trackNSForTerm(t.Subject, nss, usedNS)
			trackNSForTerm(t.Predicate, nss, usedNS)
			trackNSForTerm(t.Object, nss, usedNS)
			checkIRIs(t.Subject)
			checkIRIs(t.Predicate)
			checkIRIs(t.Object)
		}
	}
	for _, ns := range usedNS {
		checkIRIs(ns)
	}
	if badIRI != nil {
		return badIRI
	}

	// @base
	if cfg.base != "" {
		fmt.Fprintf(bw, "@base <%s> .\n", cfg.base)
	}

	// @prefix declarations
	var prefixes []string
	for p := range usedNS {
		prefixes = append(prefixes, p)
	}
	slices.Sort(prefixes)
	for _, p := range prefixes {
		fmt.Fprintf(bw, "@prefix %s: <%s> .\n", p, usedNS[p].Value())
	}
	if len(prefixes) > 0 || cfg.base != "" {
		fmt.Fprintln(bw)
	}

	// Sort graphs: default first, then named graphs sorted by identifier
	slices.SortFunc(allGraphs, func(a, b *graph.Graph) int {
		aID := a.Identifier()
		bID := b.Identifier()
		aIsDefault := aID == defaultCtx.Identifier()
		bIsDefault := bID == defaultCtx.Identifier()
		if aIsDefault && !bIsDefault {
			return -1
		}
		if !aIsDefault && bIsDefault {
			return 1
		}
		return strings.Compare(aID.N3(), bID.N3())
	})

	first := true
	for _, g := range allGraphs {
		if len(triples[g]) == 0 {
			continue
		}

		isDefault := g.Identifier() == defaultCtx.Identifier()

		if !first {
			fmt.Fprintln(bw)
		}
		first = false

		ts := newTrigState(g, usedNS, cfg.base, usage)
		ts.preprocess(triples[g])
		ts.orderSubjects()

		if isDefault {
			// Default graph: emit triples in { } block
			fmt.Fprintln(bw, "{")
		} else {
			// Named graph
			fmt.Fprintf(bw, "%s {\n", trigLabel(g.Identifier(), usedNS, cfg.base))
		}
		if err := ts.writeIndented(bw, "    "); err != nil {
			return err
		}
		fmt.Fprintln(bw, "}")
	}

	_, err := w.Write(bw.Bytes())
	return err
}

// bnodeUsage is what the serializer knows about blank nodes across the whole
// dataset. A blank node label is scoped to the TriG document, not to a graph
// block, so one node may occur in several graphs. Counting references per
// graph made such a node look unreferenced in a graph that only used it as a
// subject: it was written as [] there, or inlined as [ ... ] in the graph
// holding its one reference, and the link between the graphs was lost.
type bnodeUsage struct {
	// refs counts object occurrences over all graphs.
	refs map[string]int
	// pinned marks blank nodes that must keep their label everywhere: those
	// that occur in more than one graph, name a graph, or occur inside a
	// triple term.
	pinned map[string]bool
	// graphOf is the graph a blank node was first seen in.
	graphOf map[string]string
}

func newBNodeUsage() *bnodeUsage {
	return &bnodeUsage{
		refs:    make(map[string]int),
		pinned:  make(map[string]bool),
		graphOf: make(map[string]string),
	}
}

func (u *bnodeUsage) add(graphKey string, t rdflibgo.Triple) {
	u.refs[t.Object.N3()]++
	u.seen(graphKey, t.Subject)
	u.seen(graphKey, t.Object)
	if tt, ok := t.Object.(rdflibgo.TripleTerm); ok {
		pinTripleTermBNodes(tt, u.pinned)
	}
}

// seen pins a blank node the second time it turns up in a different graph.
func (u *bnodeUsage) seen(graphKey string, t rdflibgo.Term) {
	b, ok := t.(rdflibgo.BNode)
	if !ok {
		return
	}
	k := b.N3()
	if first, ok := u.graphOf[k]; !ok {
		u.graphOf[k] = graphKey
	} else if first != graphKey {
		u.pinned[k] = true
	}
}

// checkTermIRIs returns an error for the first IRI in t (including a literal's
// datatype and the parts of a triple term) that no TriG IRIREF can hold. The
// grammar excludes #x00-#x20 and <>"{}|^`\ and a \u escape of one of them is
// rejected too, so writing it would produce a document that does not parse.
func checkTermIRIs(t rdflibgo.Term) error {
	switch v := t.(type) {
	case rdflibgo.URIRef:
		if !term.ValidIRI(v.Value()) {
			return invalidIRIError(v.Value())
		}
	case rdflibgo.Literal:
		if dt := v.Datatype().Value(); !term.ValidIRI(dt) {
			return invalidIRIError(dt)
		}
	case rdflibgo.TripleTerm:
		for _, part := range []rdflibgo.Term{v.Subject(), v.Predicate(), v.Object()} {
			if err := checkTermIRIs(part); err != nil {
				return err
			}
		}
	}
	return nil
}

func invalidIRIError(uri string) error {
	return fmt.Errorf("trig: cannot serialize IRI %q: %w: TriG IRIs cannot contain spaces, control characters or <>\"{}|^`\\, not even escaped; percent-encode them", uri, rdflibgo.ErrInvalidIRI)
}

func trigLabel(t rdflibgo.Term, usedNS map[string]rdflibgo.URIRef, base string) string {
	if u, ok := t.(rdflibgo.URIRef); ok {
		return qnameOrFull(u, usedNS, base)
	}
	return t.N3()
}

// trigState holds serialization state for a single graph.
type trigState struct {
	g      *graph.Graph
	usedNS map[string]rdflibgo.URIRef
	base   string // IRIs that resolve against it are written relative to it

	spoMap     map[string]map[string][]rdflibgo.Term
	subjects   []rdflibgo.Subject
	refs       map[string]int  // dataset-wide, shared, read-only
	listCells  map[string]bool // see serializer_lists.go
	pinned     map[string]bool // dataset-wide, shared, read-only; see bnodeUsage
	serialized map[string]bool
	subjectMap map[string]rdflibgo.Subject

	firstKey, restKey, nilKey string

	// depth is the current inline nesting depth; see maxNestDepth.
	depth int
	// nodes whose inline form was suppressed by maxNestDepth; they are
	// emitted as statements of their own so no triple is lost.
	deferred    []string
	deferredSet map[string]bool
}

// maxNestDepth bounds how deeply blank nodes and collections are nested
// inline, as the Turtle serializer's default does. Inline nesting is
// recursive, and without a bound a long chain of blank nodes (2,000,000 links,
// rdflib #1424) overflowed the goroutine stack, which Go cannot recover from.
// Beyond the limit a blank node is written as its label and its own statement
// follows at the top level of the graph block.
const maxNestDepth = 64

func newTrigState(g *graph.Graph, usedNS map[string]rdflibgo.URIRef, base string, usage *bnodeUsage) *trigState {
	return &trigState{
		g:           g,
		usedNS:      usedNS,
		base:        base,
		spoMap:      make(map[string]map[string][]rdflibgo.Term),
		refs:        usage.refs,
		listCells:   make(map[string]bool),
		pinned:      usage.pinned,
		serialized:  make(map[string]bool),
		subjectMap:  make(map[string]rdflibgo.Subject),
		deferredSet: make(map[string]bool),
		firstKey:    rdflibgo.RDF.First.N3(),
		restKey:     rdflibgo.RDF.Rest.N3(),
		nilKey:      rdflibgo.RDF.Nil.N3(),
	}
}

func (ts *trigState) preprocess(triples []rdflibgo.Triple) {
	for _, t := range triples {
		sk := t.Subject.N3()
		pk := t.Predicate.N3()

		if ts.spoMap[sk] == nil {
			ts.spoMap[sk] = make(map[string][]rdflibgo.Term)
		}
		ts.subjectMap[sk] = t.Subject
		ts.spoMap[sk][pk] = append(ts.spoMap[sk][pk], t.Object)
	}
	ts.detectLists()
}

func (ts *trigState) orderSubjects() {
	typeKey := rdflibgo.RDF.Type.N3()
	classKey := rdflibgo.RDFS.Class.N3()

	var topSubjects []rdflibgo.Subject
	var bnodeSubjects []rdflibgo.Subject
	var otherSubjects []rdflibgo.Subject

	for sk := range ts.spoMap {
		// List cells are written by their single reference.
		if ts.listCells[sk] {
			continue
		}
		subj := ts.subjectMap[sk]
		if subj == nil {
			continue
		}
		if preds, ok := ts.spoMap[sk]; ok {
			if objs, ok := preds[typeKey]; ok {
				for _, o := range objs {
					if o.N3() == classKey {
						topSubjects = append(topSubjects, subj)
						goto next
					}
				}
			}
		}
		if _, isBNode := subj.(rdflibgo.BNode); isBNode {
			bnodeSubjects = append(bnodeSubjects, subj)
		} else {
			otherSubjects = append(otherSubjects, subj)
		}
	next:
	}

	sortSubjects := func(ss []rdflibgo.Subject) {
		slices.SortFunc(ss, func(a, b rdflibgo.Subject) int {
			return strings.Compare(a.N3(), b.N3())
		})
	}
	sortSubjects(topSubjects)
	sortSubjects(otherSubjects)
	slices.SortFunc(bnodeSubjects, func(a, b rdflibgo.Subject) int {
		ra, rb := ts.refs[a.N3()], ts.refs[b.N3()]
		if ra != rb {
			return ra - rb
		}
		return strings.Compare(a.N3(), b.N3())
	})

	ts.subjects = append(ts.subjects, topSubjects...)
	ts.subjects = append(ts.subjects, otherSubjects...)
	ts.subjects = append(ts.subjects, bnodeSubjects...)
}

func (ts *trigState) writeIndented(w io.Writer, indent string) error {
	// A blank line separates consecutive statements.
	wrote := false
	writeOne := func(sk string) error {
		if ts.serialized[sk] {
			return nil
		}
		if wrote {
			if _, err := io.WriteString(w, "\n"); err != nil {
				return err
			}
		}
		wrote = true
		return ts.writeSubject(w, ts.subjectMap[sk], indent)
	}
	// Nodes that hit the nesting limit are written after the statement that
	// referenced them. The queue can grow while it is drained; it terminates
	// because each entry is a distinct subject and is marked serialized.
	next := 0
	drainDeferred := func() error {
		for ; next < len(ts.deferred); next++ {
			if err := writeOne(ts.deferred[next]); err != nil {
				return err
			}
		}
		return nil
	}

	for _, subj := range ts.subjects {
		if err := writeOne(subj.N3()); err != nil {
			return err
		}
		if err := drainDeferred(); err != nil {
			return err
		}
	}

	// Whatever is still unwritten is only reachable from inside itself: a
	// list cell whose single reference comes from within its own collection
	// (a cycle through rdf:first). Emit it as a labelled statement so no
	// triple is lost.
	var rest []string
	for sk := range ts.spoMap {
		if !ts.serialized[sk] {
			rest = append(rest, sk)
		}
	}
	slices.Sort(rest)
	for _, sk := range rest {
		if err := writeOne(sk); err != nil {
			return err
		}
		if err := drainDeferred(); err != nil {
			return err
		}
	}
	return nil
}

// deferNode queues a blank node that was written as a label at the nesting
// limit, so that its own statement is still emitted.
func (ts *trigState) deferNode(bk string) {
	if ts.serialized[bk] || ts.deferredSet[bk] || len(ts.spoMap[bk]) == 0 {
		return
	}
	ts.deferredSet[bk] = true
	ts.deferred = append(ts.deferred, bk)
}

func (ts *trigState) writeSubject(w io.Writer, subj rdflibgo.Subject, indent string) error {
	sk := subj.N3()
	ts.serialized[sk] = true

	if _, isBNode := subj.(rdflibgo.BNode); isBNode && ts.refs[sk] == 0 && !ts.pinned[sk] {
		fmt.Fprintf(w, "%s[]", indent)
		return ts.writePredicates(w, sk, indent)
	}

	label := ts.label(subj)
	fmt.Fprintf(w, "%s%s", indent, label)
	return ts.writePredicates(w, sk, indent)
}

func (ts *trigState) writePredicates(w io.Writer, sk string, indent string) error {
	preds := ts.spoMap[sk]
	if len(preds) == 0 {
		_, err := fmt.Fprintln(w, " .")
		return err
	}

	sortedPreds := ts.sortPredicates(preds)

	for i, pk := range sortedPreds {
		objs := preds[pk]
		predLabel := ts.predLabel(pk)

		if i == 0 {
			fmt.Fprintf(w, " %s", predLabel)
		} else {
			fmt.Fprintf(w, " ;\n%s    %s", indent, predLabel)
		}

		slices.SortFunc(objs, func(a, b rdflibgo.Term) int {
			return rdflibgo.CompareTerm(a, b)
		})

		for j, obj := range objs {
			if j > 0 {
				fmt.Fprintf(w, ",")
			}
			objStr, err := ts.objectStr(obj)
			if err != nil {
				return err
			}
			fmt.Fprintf(w, " %s", objStr)
		}
	}

	_, err := fmt.Fprintln(w, " .")
	return err
}

func (ts *trigState) sortPredicates(preds map[string][]rdflibgo.Term) []string {
	typeKey := rdflibgo.RDF.Type.N3()
	labelKey := rdflibgo.RDFS.Label.N3()

	var ordered []string
	var rest []string

	for pk := range preds {
		switch pk {
		case typeKey, labelKey:
		default:
			rest = append(rest, pk)
		}
	}
	slices.Sort(rest)
	if _, ok := preds[typeKey]; ok {
		ordered = append(ordered, typeKey)
	}
	if _, ok := preds[labelKey]; ok {
		ordered = append(ordered, labelKey)
	}
	ordered = append(ordered, rest...)
	return ordered
}

func (ts *trigState) label(t rdflibgo.Term) string {
	if u, ok := t.(rdflibgo.URIRef); ok {
		return qnameOrFull(u, ts.usedNS, ts.base)
	}
	return t.N3()
}

func (ts *trigState) predLabel(pk string) string {
	if pk == rdflibgo.RDF.Type.N3() {
		return "a"
	}
	uri := strings.TrimPrefix(strings.TrimSuffix(pk, ">"), "<")
	u := rdflibgo.NewURIRefUnsafe(uri)
	return qnameOrFull(u, ts.usedNS, ts.base)
}

func (ts *trigState) objectStr(t rdflibgo.Term) (string, error) {
	switch v := t.(type) {
	case rdflibgo.URIRef:
		return qnameOrFull(v, ts.usedNS, ts.base), nil
	case rdflibgo.BNode:
		bk := v.N3()
		if ts.serialized[bk] {
			return v.N3(), nil
		}
		if ts.depth >= maxNestDepth {
			ts.deferNode(bk)
			return v.N3(), nil
		}
		if ts.listCells[bk] && ts.canWriteList(bk) {
			return ts.listStr(v)
		}
		if ts.refs[bk] <= 1 && !ts.pinned[bk] {
			if preds := ts.spoMap[bk]; len(preds) > 0 {
				return ts.inlineBNode(v)
			}
		}
		return v.N3(), nil
	case rdflibgo.Literal:
		return ts.literalStr(v), nil
	case rdflibgo.TripleTerm:
		return ts.tripleTermStr(v)
	default:
		return t.N3(), nil
	}
}

func (ts *trigState) literalStr(l rdflibgo.Literal) string {
	n3 := l.N3()
	if !strings.HasPrefix(n3, "\"") {
		return n3
	}
	if l.Language() == "" && l.Datatype() != (rdflibgo.URIRef{}) && l.Datatype() != rdflibgo.XSDString {
		dtN3 := l.Datatype().N3()
		dtQName := qnameOrFull(l.Datatype(), ts.usedNS, ts.base)
		if dtQName != dtN3 {
			return replaceDatatypeSuffix(n3, dtN3, dtQName)
		}
	}
	return n3
}

// tripleTermStr serializes a TripleTerm as <<( s p o )>>. A blank node inside
// it is always written as its label: RDF 1.2 TriG ttObject does not allow
// [ ... ] or a collection, and an inline form would also cut the node off from
// its other occurrences.
func (ts *trigState) tripleTermStr(tt rdflibgo.TripleTerm) (string, error) {
	s := ts.label(tt.Subject())
	pred := qnameOrFull(tt.Predicate(), ts.usedNS, ts.base)
	var o string
	switch v := tt.Object().(type) {
	case rdflibgo.BNode:
		o = v.N3()
	case rdflibgo.TripleTerm:
		var err error
		if o, err = ts.tripleTermStr(v); err != nil {
			return "", err
		}
	default:
		var err error
		if o, err = ts.objectStr(v); err != nil {
			return "", err
		}
	}
	return "<<( " + s + " " + pred + " " + o + " )>>", nil
}

func (ts *trigState) listStr(head rdflibgo.BNode) (string, error) {
	ts.depth++
	defer func() { ts.depth-- }()
	var items []string
	restKey := rdflibgo.RDF.Rest.N3()
	firstKey := rdflibgo.RDF.First.N3()
	nilKey := rdflibgo.RDF.Nil.N3()

	node := head.N3()
	for node != nilKey {
		ts.serialized[node] = true
		firsts := ts.spoMap[node][firstKey]
		if len(firsts) > 0 {
			str, err := ts.objectStr(firsts[0])
			if err != nil {
				return "", err
			}
			items = append(items, str)
		}
		rests := ts.spoMap[node][restKey]
		if len(rests) == 0 {
			break
		}
		node = rests[0].N3()
	}
	return "( " + strings.Join(items, " ") + " )", nil
}

func (ts *trigState) inlineBNode(b rdflibgo.BNode) (string, error) {
	sk := b.N3()
	ts.serialized[sk] = true
	ts.depth++
	defer func() { ts.depth-- }()
	preds := ts.spoMap[sk]

	sortedPreds := ts.sortPredicates(preds)
	var parts []string

	for _, pk := range sortedPreds {
		objs := preds[pk]
		predLabel := ts.predLabel(pk)

		slices.SortFunc(objs, func(a, b rdflibgo.Term) int {
			return rdflibgo.CompareTerm(a, b)
		})

		var objStrs []string
		for _, obj := range objs {
			str, err := ts.objectStr(obj)
			if err != nil {
				return "", err
			}
			objStrs = append(objStrs, str)
		}
		parts = append(parts, predLabel+" "+strings.Join(objStrs, ", "))
	}

	return "[ " + strings.Join(parts, " ; ") + " ]", nil
}

// qnameOrFull returns a prefixed name if possible, otherwise an IRIREF, written
// relative to base when a relative reference resolves back to exactly u.
func qnameOrFull(u rdflibgo.URIRef, usedNS map[string]rdflibgo.URIRef, base string) string {
	uri := u.Value()
	bestPrefix := ""
	bestNS := ""

	for p, ns := range usedNS {
		nsStr := ns.Value()
		if strings.HasPrefix(uri, nsStr) && len(uri) > len(nsStr) {
			if len(nsStr) > len(bestNS) {
				bestPrefix = p
				bestNS = nsStr
			}
		}
	}
	if bestNS != "" {
		local := uri[len(bestNS):]
		if isValidLocalName(local) {
			return bestPrefix + ":" + local
		}
	}
	if base != "" {
		if ref, ok := iriref.Relativize(base, u.Value()); ok {
			return "<" + ref + ">"
		}
	}
	return u.N3()
}

func trackNSForTerm(t rdflibgo.Term, nss []store.NamespaceBinding, usedNS map[string]rdflibgo.URIRef) {
	if tt, ok := t.(rdflibgo.TripleTerm); ok {
		trackNSForTerm(tt.Subject(), nss, usedNS)
		trackNSForTerm(tt.Predicate(), nss, usedNS)
		trackNSForTerm(tt.Object(), nss, usedNS)
		return
	}
	u, ok := t.(rdflibgo.URIRef)
	if !ok {
		return
	}
	uri := u.Value()
	for _, b := range nss {
		nsStr := b.Namespace.Value()
		if strings.HasPrefix(uri, nsStr) && len(uri) > len(nsStr) && isValidPrefixName(b.Prefix) {
			usedNS[b.Prefix] = b.Namespace
		}
	}
}

func isValidPrefixName(s string) bool {
	if s == "" {
		return true
	}
	runes := []rune(s)
	if !isPNCharsBase(runes[0]) {
		return false
	}
	for i := 1; i < len(runes); i++ {
		c := runes[i]
		if isPNCharsBase(c) || c == '_' || c == '-' || c == '\u00B7' ||
			unicode.IsDigit(c) ||
			(c >= '\u0300' && c <= '\u036F') || (c >= '\u203F' && c <= '\u2040') ||
			c == '.' {
			continue
		}
		return false
	}
	if runes[len(runes)-1] == '.' {
		return false
	}
	return true
}

func isValidLocalName(s string) bool {
	if s == "" {
		return false
	}
	runes := []rune(s)
	if !isPNCharsU(runes[0]) && !unicode.IsDigit(runes[0]) && runes[0] != ':' {
		return false
	}
	for i := 1; i < len(runes); i++ {
		c := runes[i]
		if isPNCharsBase(c) || c == '_' || c == '-' || c == '\u00B7' ||
			(c >= '\u0300' && c <= '\u036F') || (c >= '\u203F' && c <= '\u2040') ||
			unicode.IsDigit(c) || c == ':' || c == '.' {
			continue
		}
		return false
	}
	if runes[len(runes)-1] == '.' {
		return false
	}
	return true
}

// replaceDatatypeSuffix swaps the trailing "^^<datatype>" of a literal's N3
// form for its prefixed name. It must touch the suffix only: a lexical form
// may itself contain the text "^^<datatype>", and replacing the first
// occurrence rewrote the string's content.
func replaceDatatypeSuffix(n3, dtN3, dtQName string) string {
	if !strings.HasSuffix(n3, "^^"+dtN3) {
		return n3
	}
	return n3[:len(n3)-len(dtN3)] + dtQName
}
