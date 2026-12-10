package sparql

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/internal/iri"
)

func (p *sparqlParser) resolveTermValue(s string) rdflibgo.Term {
	if s == "" {
		return rdflibgo.NewLiteral("")
	}
	// Triple term: <<( s p o )>>
	if strings.HasPrefix(s, "<<( ") && strings.HasSuffix(s, " )>>") {
		inner := s[4 : len(s)-4]
		parts := splitTripleTermParts(inner)
		if len(parts) == 3 {
			st := p.resolveTermValue(parts[0])
			pt := p.resolveTermValue(parts[1])
			ot := p.resolveTermValue(parts[2])
			if st == nil || pt == nil || ot == nil {
				return nil
			}
			// Validate: subject must not be a TripleTerm or Literal
			if _, ok := st.(rdflibgo.TripleTerm); ok {
				p.tripleTermError = fmt.Errorf("sparql parse error: triple term in subject position of triple term")
				return nil
			}
			if _, ok := st.(rdflibgo.Literal); ok {
				p.tripleTermError = fmt.Errorf("sparql parse error: literal in subject position of triple term")
				return nil
			}
			subj, ok := st.(rdflibgo.Subject)
			if !ok {
				return nil
			}
			pred, ok := pt.(rdflibgo.URIRef)
			if !ok {
				return nil
			}
			return rdflibgo.NewTripleTerm(subj, pred, ot)
		}
		return nil
	}
	if strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">") {
		return rdflibgo.NewURIRefUnsafe(p.resolveRef(s[1 : len(s)-1]))
	}
	if strings.HasPrefix(s, "_:") {
		label := s[2:]
		return rdflibgo.NewBNode(label)
	}
	if strings.HasPrefix(s, "\"") || strings.HasPrefix(s, "'") {
		lit := parseLiteralWithPrefixes(s, p.prefixes)
		if dt := lit.Datatype().Value(); lit.Language() == "" {
			if r := p.resolveRef(dt); r != dt {
				return rdflibgo.NewLiteral(lit.Lexical(), rdflibgo.WithDatatype(rdflibgo.NewURIRefUnsafe(r)))
			}
		}
		return lit
	}
	if s == "true" {
		return rdflibgo.NewLiteral(true)
	}
	if s == "false" {
		return rdflibgo.NewLiteral(false)
	}
	// Numeric
	if len(s) > 0 && (s[0] >= '0' && s[0] <= '9' || s[0] == '+' || s[0] == '-') {
		if strings.ContainsAny(s, "eE") {
			return rdflibgo.NewLiteral(s, rdflibgo.WithDatatype(rdflibgo.XSDDouble))
		}
		if strings.Contains(s, ".") {
			return rdflibgo.NewLiteral(s, rdflibgo.WithDatatype(rdflibgo.XSDDecimal))
		}
		return rdflibgo.NewLiteral(s, rdflibgo.WithDatatype(rdflibgo.XSDInteger))
	}
	// Prefixed name
	if idx := strings.Index(s, ":"); idx >= 0 {
		prefix := s[:idx]
		local := s[idx+1:]
		// Unescape PN_LOCAL_ESC (backslash escapes) and percent encoding
		local = unescapePNLocal(local)
		if ns, ok := p.prefixes[prefix]; ok {
			return rdflibgo.NewURIRefUnsafe(ns + local)
		}
	}
	return rdflibgo.NewLiteral(s)
}

// parseLiteralWithPrefixes parses a literal token whose datatype may be a
// prefixed name ("a"^^xsd:string), resolving it against prefixes. The "^^" is
// looked for after the closing quote, so a "^^" inside the lexical form is
// not mistaken for the datatype separator.
func parseLiteralWithPrefixes(s string, prefixes map[string]string) rdflibgo.Literal {
	quote := s[0]
	long := len(s) >= 6 && s[1] == quote && s[2] == quote
	end := closingQuoteIndex(s, quote, long)
	if end >= 0 {
		after := end + 1
		if long {
			after = end + 3
		}
		if rest := s[after:]; strings.HasPrefix(rest, "^^") && !strings.HasPrefix(rest, "^^<") {
			if prefix, local, ok := strings.Cut(rest[2:], ":"); ok {
				if ns, ok := prefixes[prefix]; ok {
					lit := parseLiteralString(s[:after])
					return rdflibgo.NewLiteral(lit.Lexical(), rdflibgo.WithDatatype(rdflibgo.NewURIRefUnsafe(ns+unescapePNLocal(local))))
				}
			}
		}
	}
	lit := parseLiteralString(s)
	// A relative datatype IRI is resolved against the query's BASE, which
	// reaches evaluation through prefixes (resolveIRI).
	if dt := lit.Datatype().Value(); lit.Language() == "" {
		if r := resolveIRI(dt, prefixes); r != dt {
			return rdflibgo.NewLiteral(lit.Lexical(), rdflibgo.WithDatatype(rdflibgo.NewURIRefUnsafe(r)))
		}
	}
	return lit
}

func parseLiteralString(s string) rdflibgo.Literal {
	// Simplified literal parsing from N3 form
	quote := s[0]
	long := len(s) >= 6 && s[1] == quote && s[2] == quote

	// The closing delimiter has to be found with the escapes taken into
	// account. Searching for the first bare quote instead truncated every
	// literal that contained one: `"he said \"hi\""` ended at the quote inside
	// \" and came back as `he said \`.
	lexEnd := closingQuoteIndex(s, quote, long)
	if lexEnd < 0 {
		return rdflibgo.NewLiteral(s)
	}

	var lexical string
	if long {
		lexical = s[3:lexEnd]
	} else {
		lexical = s[1:lexEnd]
	}
	lexical = unescapeSPARQLString(lexical)

	rest := s[lexEnd+1:]
	if long {
		rest = s[lexEnd+3:]
	}

	var opts []rdflibgo.LiteralOption
	if strings.HasPrefix(rest, "@") {
		langDir := rest[1:]
		if idx := strings.Index(langDir, "--"); idx >= 0 {
			// Directional language tag: lang--dir (e.g., "en--ltr")
			opts = append(opts, rdflibgo.WithLang(langDir[:idx]))
			opts = append(opts, rdflibgo.WithDir(langDir[idx+2:]))
		} else {
			opts = append(opts, rdflibgo.WithLang(langDir))
		}
	} else if strings.HasPrefix(rest, "^^") {
		dt := rest[2:]
		if strings.HasPrefix(dt, "<") && strings.HasSuffix(dt, ">") {
			// The token is raw: the datatype IRI may carry codepoint escapes.
			// A malformed one was reported when the token was read.
			iriText, err := decodeIRIRef(dt[1 : len(dt)-1])
			if err != nil {
				iriText = dt[1 : len(dt)-1]
			}
			opts = append(opts, rdflibgo.WithDatatype(rdflibgo.NewURIRefUnsafe(iriText)))
		}
	}
	return rdflibgo.NewLiteral(lexical, opts...)
}

// closingQuoteIndex returns the index in s of the delimiter that closes the
// string literal starting at s[0], or -1 if the literal is unterminated.
//
// A backslash escapes the next byte, so `\"` and `\\` never close the literal.
// For a long literal the delimiter is three quotes, and the same escape rule
// applies to each of them.
func closingQuoteIndex(s string, quote byte, long bool) int {
	i := 1
	if long {
		i = 3
	}
	for i < len(s) {
		if s[i] == '\\' {
			i += 2
			continue
		}
		if s[i] == quote {
			if !long {
				return i
			}
			if i+2 < len(s) && s[i+1] == quote && s[i+2] == quote {
				return i
			}
		}
		i++
	}
	return -1
}

// unescapeSPARQLString decodes the escapes of a string literal's content in
// one left-to-right pass: an ECHAR of SPARQL 1.1 grammar [160] (\t \b \n \r
// \f \" \' \\) or a codepoint escape (\uHHHH, \UHHHHHHHH). The character a
// codepoint escape produces is data: it never starts or ends an escape or the
// literal (SPARQL 1.2 §19.2, tests codepoint-esc-08 and -09), which is why the
// decoding cannot be a separate pass over the whole query. The content has
// been checked by validateStringEscapes; a malformed escape is kept as written.
func unescapeSPARQLString(s string) string {
	if strings.IndexByte(s, '\\') < 0 {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			sb.WriteByte(s[i])
			continue
		}
		switch c := s[i+1]; c {
		case 't':
			sb.WriteByte('\t')
		case 'b':
			sb.WriteByte('\b')
		case 'n':
			sb.WriteByte('\n')
		case 'r':
			sb.WriteByte('\r')
		case 'f':
			sb.WriteByte('\f')
		case '"', '\'', '\\':
			sb.WriteByte(c)
		case 'u', 'U':
			if r, n, ok := codepointEscape(s[i:]); ok {
				sb.WriteRune(r)
				i += n - 1
				continue
			}
			sb.WriteByte('\\')
			continue
		default:
			sb.WriteByte('\\')
			continue
		}
		i++
	}
	return sb.String()
}

// codepointEscape decodes a \uHHHH or \UHHHHHHHH escape at the start of s. It
// returns the rune and the escape's length in bytes. A surrogate is not a
// character (it cannot be written in UTF-8) and is reported as not ok, as is
// a truncated or non-hex escape or a value beyond U+10FFFF.
func codepointEscape(s string) (rune, int, bool) {
	if len(s) < 2 || s[0] != '\\' {
		return 0, 0, false
	}
	n := 4
	if s[1] == 'U' {
		n = 8
	} else if s[1] != 'u' {
		return 0, 0, false
	}
	if len(s) < 2+n {
		return 0, 0, false
	}
	cp, err := strconv.ParseUint(s[2:2+n], 16, 32)
	if err != nil || cp > unicode.MaxRune || (cp >= 0xD800 && cp <= 0xDFFF) {
		return 0, 0, false
	}
	return rune(cp), 2 + n, true
}

// decodeIRIRef decodes the codepoint escapes of an IRIREF's content (SPARQL
// 1.2 §19.2: escapes are recognised inside IRIREF and string literals only).
// A malformed escape, a surrogate, or a character IRIREF does not allow
// (grammar [139]: controls, space, <>"{}|^` and backslash) after decoding is
// an error.
func decodeIRIRef(s string) (string, error) {
	if strings.IndexByte(s, '\\') < 0 {
		return s, nil
	}
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			sb.WriteByte(s[i])
			continue
		}
		r, n, ok := codepointEscape(s[i:])
		if !ok {
			return "", fmt.Errorf("invalid escape in IRI: only \\uHHHH and \\UHHHHHHHH (not a surrogate) are allowed, got %q", s[i:min(i+10, len(s))])
		}
		if r <= 0x20 || strings.ContainsRune("<>\"{}|^`\\", r) {
			return "", fmt.Errorf("escape %q in IRI decodes to U+%04X, which an IRI may not contain", s[i:i+n], r)
		}
		sb.WriteRune(r)
		i += n - 1
	}
	return sb.String(), nil
}

// validateLangDir checks that a directional language tag (lang--dir) has a valid direction.
func validateLangDir(s string) error {
	if s == "" || (s[0] != '"' && s[0] != '\'') {
		return nil
	}
	// The tag follows the closing quote. Finding the quote with
	// closingQuoteIndex, as validateStringEscapes does, keeps an "@" or a
	// quote inside a long literal ("""a " b @c--bad""") out of the tag.
	quote := s[0]
	long := len(s) >= 6 && s[1] == quote && s[2] == quote
	end := closingQuoteIndex(s, quote, long)
	if end < 0 {
		return nil // unterminated: reported by the caller
	}
	rest := s[end+1:]
	if long {
		rest = s[end+3:]
	}
	if rest == "" || rest[0] != '@' {
		return nil
	}
	atIdx := 0
	s = rest
	langDir := s[atIdx+1:]
	if idx := strings.Index(langDir, "--"); idx >= 0 {
		dir := strings.ToLower(langDir[idx+2:])
		if dir != "ltr" && dir != "rtl" {
			return fmt.Errorf("invalid base direction %q in language tag (must be ltr or rtl)", langDir[idx+2:])
		}
	}
	return nil
}

// validateStringEscapes checks the escape sequences of a string literal token.
// Every escape must be an ECHAR (grammar [160]) or a complete codepoint escape
// (\uHHHH, \UHHHHHHHH) that is not a surrogate. The escapes are decoded
// afterwards, by unescapeSPARQLString.
func validateStringEscapes(s string) error {
	if s == "" {
		return nil
	}
	quote := s[0]
	long := len(s) >= 6 && s[1] == quote && s[2] == quote
	end := closingQuoteIndex(s, quote, long)
	if end < 0 {
		return nil // unterminated: reported by the caller
	}
	content := s[1:end]
	if long {
		content = s[3:end]
	}
	for i := 0; i < len(content); i++ {
		if content[i] != '\\' {
			continue
		}
		if i+1 >= len(content) {
			return fmt.Errorf("incomplete escape sequence at end of string literal")
		}
		switch next := content[i+1]; next {
		case 't', 'b', 'n', 'r', 'f', '\\', '"', '\'':
			i++
		case 'u', 'U':
			n := 4
			if next == 'U' {
				n = 8
			}
			hex := content[i+2 : min(i+2+n, len(content))]
			cp, err := strconv.ParseUint(hex, 16, 32)
			if len(hex) != n || err != nil {
				return fmt.Errorf("invalid \\%c escape %q in string literal", next, content[i:i+2+len(hex)])
			}
			if cp >= 0xD800 && cp <= 0xDFFF {
				return fmt.Errorf("invalid unicode surrogate U+%04X in string literal", cp)
			}
			i += 1 + n
		default:
			return fmt.Errorf("invalid escape sequence \\%c in string literal", next)
		}
	}
	return nil
}

func (p *sparqlParser) skipWS() {
	for p.pos < len(p.input) {
		ch := p.input[p.pos]
		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
			p.pos++
		} else if ch == '#' {
			for p.pos < len(p.input) && p.input[p.pos] != '\n' {
				p.pos++
			}
		} else {
			break
		}
	}
}

func (p *sparqlParser) expect(ch byte) bool {
	if p.pos < len(p.input) && p.input[p.pos] == ch {
		p.pos++
		return true
	}
	return false
}

func (p *sparqlParser) startsWith(s string) bool {
	return strings.HasPrefix(p.input[p.pos:], s)
}

func (p *sparqlParser) matchKeywordCI(kw string) bool {
	if p.pos+len(kw) > len(p.input) {
		return false
	}
	if !strings.EqualFold(p.input[p.pos:p.pos+len(kw)], kw) {
		return false
	}
	after := p.pos + len(kw)
	if after < len(p.input) && isNameByte(p.input[after]) {
		return false
	}
	return true
}

func (p *sparqlParser) isKeyword() bool {
	for _, kw := range []string{"ORDER", "LIMIT", "OFFSET", "GROUP", "HAVING", "VALUES"} {
		if p.matchKeywordCI(kw) {
			return true
		}
	}
	return false
}

func (p *sparqlParser) errorf(format string, args ...any) error {
	return fmt.Errorf("sparql parse error at pos %d: %s", p.pos, fmt.Sprintf(format, args...))
}

// isNameByte reports whether c can be part of a name. A byte of a multi-byte
// UTF-8 sequence counts: the parser reads names byte by byte, and the runes
// they form are checked against PN_CHARS_BASE/PN_CHARS by validPNRunes.
func isNameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c >= 0x80
}

// validPNRunes reports whether every non-ASCII rune of a name is allowed by
// PN_CHARS_BASE or PN_CHARS (SPARQL 1.1 grammar [164]-[167]).
func validPNRunes(s string) bool {
	for _, r := range s {
		if r < 0x80 {
			continue
		}
		switch {
		case r >= 0xC0 && r <= 0xD6, r >= 0xD8 && r <= 0xF6, r >= 0xF8 && r <= 0x2FF,
			r >= 0x370 && r <= 0x37D, r >= 0x37F && r <= 0x1FFF, r >= 0x200C && r <= 0x200D,
			r >= 0x2070 && r <= 0x218F, r >= 0x2C00 && r <= 0x2FEF, r >= 0x3001 && r <= 0xD7FF,
			r >= 0xF900 && r <= 0xFDCF, r >= 0xFDF0 && r <= 0xFFFD, r >= 0x10000 && r <= 0xEFFFF,
			r == 0xB7, r >= 0x300 && r <= 0x36F, r >= 0x203F && r <= 0x2040:
		default:
			return false
		}
	}
	return true
}

// parseVersion parses a VERSION directive. Accepts single-quoted or double-quoted strings.
// Triple-quoted strings are rejected.
func (p *sparqlParser) parseVersion() error {
	p.pos += 7 // skip "VERSION"
	p.skipWS()
	if p.pos >= len(p.input) {
		return p.errorf("expected version string after VERSION")
	}
	ch := p.input[p.pos]
	if ch != '"' && ch != '\'' {
		return p.errorf("expected quoted string after VERSION, got %c", ch)
	}
	// Reject triple-quoted strings
	if p.pos+2 < len(p.input) && p.input[p.pos+1] == ch && p.input[p.pos+2] == ch {
		return p.errorf("triple-quoted strings not allowed in VERSION")
	}
	p.pos++ // skip opening quote
	for p.pos < len(p.input) && p.input[p.pos] != ch {
		p.pos++
	}
	if p.pos < len(p.input) {
		p.pos++ // skip closing quote
	}
	return nil
}

// datasetIRI turns the token of a FROM [NAMED] clause into the IRI to record
// on ParsedQuery.DatasetClause: a prefixed name is expanded, and a relative
// IRI is resolved against the query's own BASE when it declares one. A token
// that is neither (an undeclared prefix, a variable) is kept as written (only a variable now: an undeclared prefix is a parse error), so
// that a caller sees what the query said instead of nothing.
// resolveRef resolves an IRI reference written in the query against its BASE
// by RFC 3986 §5.2 (internal/iri), as resolveIRI does at evaluation. An
// absolute reference, or any reference without a BASE, is returned as written.
func (p *sparqlParser) resolveRef(ref string) string {
	if p.base == "" || iri.IsAbsolute(ref) {
		return ref
	}
	return iri.Resolve(p.base, ref)
}

func (p *sparqlParser) datasetIRI(tok, base string) string {
	s := tok
	if t := p.resolveTermValue(tok); t != nil {
		if u, ok := t.(rdflibgo.URIRef); ok {
			s = u.Value()
		}
	}
	if base != "" && !iri.IsAbsolute(s) {
		return iri.Resolve(base, s)
	}
	return s
}
