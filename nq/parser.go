package nq

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/internal/bnodes"
	"github.com/tggo/goRDFlib/internal/iricache"
	"github.com/tggo/goRDFlib/internal/ntsyntax"
	"github.com/tggo/goRDFlib/internal/stream"
)

// ErrLineTooLong is reported (wrapped, with the line number) when a line exceeds
// the parser's byte cap. Detect it with errors.Is and retry with
// WithUnboundedLines (or a larger WithMaxLineLength). Re-exported from the
// internal line reader so callers outside the module can match against it.
var ErrLineTooLong = ntsyntax.ErrLineTooLong

// Serialize refuses terms N-Quads cannot express; these are the errors it
// wraps (shared with the N-Triples writer).
var (
	// ErrRelativeIRI: N-Quads requires absolute IRIs.
	ErrRelativeIRI = ntsyntax.ErrRelativeIRI
	// ErrInvalidUTF8: a literal or IRI is not valid UTF-8.
	ErrInvalidUTF8 = ntsyntax.ErrInvalidUTF8
	// ErrInvalidIRI: an IRI contains a character IRIREF does not allow.
	ErrInvalidIRI = ntsyntax.ErrInvalidIRI

	// ErrInvalidBNodeLabel: a blank node label outside BLANK_NODE_LABEL.
	ErrInvalidBNodeLabel = ntsyntax.ErrInvalidBNodeLabel
	// ErrInvalidLiteral: a malformed language tag or direction, or
	// rdf:langString without a language tag.
	ErrInvalidLiteral = ntsyntax.ErrInvalidLiteral
	// ErrInvalidPosition: a literal or triple term as subject or graph name.
	ErrInvalidPosition = ntsyntax.ErrInvalidPosition
	// ErrNestingTooDeep: triple terms nested more than ntsyntax.MaxTripleTermDepth
	// (1000) levels; the parser refuses the line.
	ErrNestingTooDeep = ntsyntax.ErrNestingTooDeep
)

// QuadHandler is called for each parsed quad. The graph term may be nil for triples
// without an explicit graph context.
type QuadHandler func(s rdflibgo.Subject, p rdflibgo.URIRef, o rdflibgo.Term, graph rdflibgo.Term)

// StreamHandler is the callback used by ParseStream. Returning a non-nil error
// aborts the parse and is propagated to the caller of ParseStream. The graph
// term is nil for triples without an explicit graph context.
type StreamHandler func(s rdflibgo.Subject, p rdflibgo.URIRef, o rdflibgo.Term, graph rdflibgo.Term) error

// Parse parses N-Quads format RDF into the given graph.
// Graph context is preserved and passed to the optional QuadHandler if configured via WithQuadHandler.
// When no QuadHandler is set, all triples are added to the given graph regardless of graph context.
// A store failure while adding a triple stops the parse and is returned
// (wrapped, with the line number); it is never passed to WithErrorHandler,
// which sees malformed lines only.
func Parse(ctx context.Context, g *rdflibgo.Graph, r io.Reader, opts ...Option) error {
	quadHandler := func(s rdflibgo.Subject, p rdflibgo.URIRef, o rdflibgo.Term, graph rdflibgo.Term) error {
		return g.Add(ctx, s, p, o)
	}
	return parseLines(ctx, r, opts, quadHandler, true)
}

// ParseStream parses N-Quads format RDF and dispatches each parsed quad to the
// handler without populating any graph. Use this for streaming large inputs
// (e.g. converting an N-Quads dump to another format on the fly) where holding
// the full graph in memory is not feasible. Returning an error from the handler
// aborts the parse.
func ParseStream(r io.Reader, h StreamHandler, opts ...Option) error {
	return ParseStreamContext(context.Background(), r, h, opts...)
}

// ParseStreamContext is ParseStream that also stops, with an error matching
// ctx.Err(), once ctx is done. Memory stays bounded by the longest line.
func ParseStreamContext(ctx context.Context, r io.Reader, h StreamHandler, opts ...Option) error {
	if h == nil {
		return fmt.Errorf("nq.ParseStream: handler must not be nil")
	}
	return parseLines(ctx, r, opts, h, false)
}

// parseLines is the shared scanner loop used by Parse and ParseStream.
// dispatchQuadHandler controls whether cfg.quadHandler (set via WithQuadHandler)
// is also invoked: Parse honors it for back-compat, ParseStream uses only `h`.
func parseLines(ctx context.Context, r io.Reader, opts []Option, h StreamHandler, dispatchQuadHandler bool) error {
	stop := stream.New(ctx)
	if err := stop.Poll(); err != nil {
		return err
	}
	var cfg config
	for _, o := range opts {
		o(&cfg)
	}
	scope := bnodes.New(cfg.preserveBlankNodeIDs)
	iris := iricache.New()
	// A handler error (a failing store, or the caller's callback) aborts the
	// parse: it says nothing about the line, so the error handler must not see
	// it and offer a retry.
	var hErr error
	userH := h
	h = func(s rdflibgo.Subject, p rdflibgo.URIRef, o rdflibgo.Term, graph rdflibgo.Term) error {
		hErr = userH(s, p, o, graph)
		return hErr
	}
	nextLine := ntsyntax.NewLineReader(r, cfg.maxLineLen, cfg.unbounded)
	lineNum := 0
	for {
		raw, err := nextLine()
		if err == io.EOF {
			break
		}
		if err != nil {
			if errors.Is(err, ntsyntax.ErrLineTooLong) {
				return fmt.Errorf("line %d: %w", lineNum+1, err)
			}
			return err
		}
		if err := stop.Tick(); err != nil {
			return fmt.Errorf("line %d: %w", lineNum+1, err)
		}
		lineNum++
		line := strings.TrimSpace(raw)
		if line == "" || line[0] == '#' {
			continue
		}
		if err := parseNQLine(line, lineNum, h, cfg.quadHandler, dispatchQuadHandler, cfg.provenance, scope, iris); err != nil {
			if hErr != nil {
				return err
			}
			if cfg.errorHandler == nil {
				return err
			}
			fixedLine, retry := cfg.errorHandler(lineNum, line, err)
			if retry {
				if err2 := parseNQLine(fixedLine, lineNum, h, cfg.quadHandler, dispatchQuadHandler, cfg.provenance, scope, iris); err2 != nil {
					return fmt.Errorf("line %d: retry failed: %w", lineNum, err2)
				}
			}
		}
	}
	return nil
}

func parseNQLine(line string, lineNum int, h StreamHandler, qh QuadHandler, dispatchQuadHandler bool, prov ProvenanceHandler, scope bnodes.Scope, iris *iricache.Cache) error {
	// RDF 1.2 N-Quads: a VERSION announcement is a line of its own.
	if isVer, err := ntsyntax.VersionLine(line); isVer {
		if err != nil {
			return fmt.Errorf("line %d: %w", lineNum, err)
		}
		return nil
	}
	p := &ntsyntax.LineParser{Line: line, Pos: 0, LineNum: lineNum, BlankNodes: scope, IRIs: iris}

	subj, err := p.ReadSubject()
	if err != nil {
		return err
	}
	p.SkipSpaces()

	pred, err := p.ReadPredicate()
	if err != nil {
		return err
	}
	p.SkipSpaces()

	obj, err := p.ReadObject()
	if err != nil {
		return err
	}
	p.SkipSpaces()

	// Optional 4th element: graph context
	graphCtx, err := p.ReadGraphLabel()
	if err != nil {
		return err
	}
	p.SkipSpaces()

	if !p.Expect('.') {
		return fmt.Errorf("line %d: expected '.'", lineNum)
	}
	if !p.AtEnd() {
		return fmt.Errorf("line %d: unexpected %q after '.'; only white space or a comment may follow a statement", lineNum, p.Line[p.Pos:])
	}

	if dispatchQuadHandler && qh != nil {
		qh(subj, pred, obj, graphCtx)
	}
	if err := h(subj, pred, obj, graphCtx); err != nil {
		return fmt.Errorf("line %d: %w", lineNum, err)
	}
	if prov != nil {
		prov(subj, pred, obj, graphCtx, lineNum)
	}
	return nil
}
