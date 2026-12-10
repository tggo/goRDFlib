package rdfxml

import (
	"errors"
	"fmt"
)

// DefaultMaxParseDepth is how many node and property elements may be open at
// once. See WithMaxParseDepth.
const DefaultMaxParseDepth = 10000

// ErrNestingTooDeep is reported (wrapped, with line and column) when the input
// nests deeper than the parser's depth limit. Detect it with errors.Is and
// raise the limit with WithMaxParseDepth if the document is trusted and
// genuinely nests that deeply.
var ErrNestingTooDeep = errors.New("rdfxml: nesting too deep")

// WithMaxParseDepth bounds how many node and property elements may be open at
// once (a node element inside a property element counts two levels). The
// default is DefaultMaxParseDepth; values <= 0 select it.
//
// The parser is recursive, so without a bound a document such as
// <ex:p rdf:parseType="Resource"> repeated a million times exhausts the
// goroutine stack, which Go reports as a fatal error that takes the whole
// process down. Past the limit the parse fails with ErrNestingTooDeep.
func WithMaxParseDepth(depth int) Option {
	return func(c *config) { c.maxParseDepth = depth }
}

// enter records one more open element and fails once the limit is passed.
// A call that returns nil must be paired with leave.
func (p *rdfxmlParser) enter() error {
	limit := p.maxDepth
	if limit <= 0 {
		limit = DefaultMaxParseDepth
	}
	if p.depth >= limit {
		line, col := 0, 0
		if p.dec != nil {
			line, col = p.dec.InputPos()
		}
		return fmt.Errorf("rdf/xml: line %d, column %d: %w: more than %d nested levels; raise the limit with WithMaxParseDepth", line, col, ErrNestingTooDeep, limit)
	}
	p.depth++
	return nil
}

func (p *rdfxmlParser) leave() { p.depth-- }
