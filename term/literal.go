package term

import (
	"regexp"
	"strconv"
	"strings"
)

// Literal represents an RDF literal with a lexical form, optional language tag, and datatype.
// RDF 1.2 adds an optional base direction (ltr/rtl) for directional language-tagged strings.
// Ported from: rdflib.term.Literal
type Literal struct {
	lexical  string
	lang     string
	dir      string // "" | "ltr" | "rtl" (RDF 1.2 base direction)
	datatype URIRef
	// key is the cached TermKey ("L:" + N3), built once by NewLiteral. When
	// the lexical form needs no escaping, lexical is a substring of key, so a
	// large literal is held once, not once here and once per store key
	// (issue #53). The zero Literal has no key; TermKey computes it then.
	key string
}

func (l Literal) termType() string { return "Literal" }

// LiteralOption configures Literal construction.
type LiteralOption func(*Literal)

// langTagRegex validates BCP 47 / RFC 5646 language tags (simplified).
var langTagRegex = regexp.MustCompile(`^[a-zA-Z]{1,8}(-[a-zA-Z0-9]{1,8})*$`)

// ValidLanguageTag reports whether tag is a well-formed language tag in the
// simplified BCP 47 form this package accepts: a primary subtag of 1-8 letters
// followed by any number of "-" subtags of 1-8 letters or digits ("en",
// "en-GB", "zh-Hant-TW"). The comparison is case-insensitive. A base direction
// ("--ltr") is not part of the tag.
//
// Parsers should call it before WithLang and reject the input on false, since
// WithLang cannot report an error. The Turtle grammar's LANGTAG production is
// looser than BCP 47 (it has no length limit), which is how an input such as
// "x"@abcdefghi reaches a parser at all.
func ValidLanguageTag(tag string) bool {
	return langTagRegex.MatchString(tag)
}

// WithLang sets the language tag. The tag is normalized to lowercase.
//
// An invalid tag (see ValidLanguageTag) is ignored rather than stored, and the
// literal keeps the datatype it would have without the option — for a string
// value that is a plain xsd:string, so the tag silently disappears. This
// matches Python rdflib, and an option cannot return an error. Code that reads
// tags from untrusted input must check ValidLanguageTag first and report
// ErrInvalidLanguageTag itself.
func WithLang(lang string) LiteralOption {
	return func(l *Literal) {
		if lang != "" && !ValidLanguageTag(lang) {
			return // invalid tag, see doc comment
		}
		l.lang = strings.ToLower(lang)
	}
}

// WithDir sets the base direction for directional language-tagged strings (RDF 1.2).
// Valid values are "ltr" and "rtl". Other values are silently ignored, and so
// is a direction on a literal without a (valid) language tag.
func WithDir(dir string) LiteralOption {
	return func(l *Literal) {
		if dir == "ltr" || dir == "rtl" {
			l.dir = dir
		}
	}
}

// WithDatatype sets the datatype IRI.
func WithDatatype(dt URIRef) LiteralOption {
	return func(l *Literal) {
		l.datatype = dt
	}
}

// NewLiteral creates a new Literal from a Go value.
// Supported types: string, int, int64, float32, float64, bool.
// Options WithLang and WithDatatype can override the defaults.
// If WithLang is set, the datatype is forced to rdf:langString.
// Ported from: rdflib.term.Literal.__new__
func NewLiteral(value any, opts ...LiteralOption) Literal {
	lit := buildLiteral(value, opts)
	lit.key = literalKey(lit)
	lit.lexical = shareLexical(lit.key, lit.lexical)
	return lit
}

// NewTransientLiteral is NewLiteral without building the literal's TermKey,
// for a value that is usually tested or compared once and dropped, such as
// the result of a SPARQL string function inside a FILTER (issue #98). The
// literal is the same term as NewLiteral's: Equal, N3 and TermKey agree, but
// TermKey builds the key on every call instead of returning a cached one, so
// a literal that is stored, indexed or hashed repeatedly should come from
// NewLiteral. It is not comparable with == to a NewLiteral literal (the
// cached key is a field); compare terms with Equal or TermKey.
func NewTransientLiteral(value any, opts ...LiteralOption) Literal {
	return buildLiteral(value, opts)
}

// Keyed returns l with its TermKey cached, as NewLiteral builds it; l itself
// when it already has one. A store that keeps literals should keep keyed
// ones, since it reads their keys on every lookup.
func (l Literal) Keyed() Literal {
	if l.key != "" {
		return l
	}
	l.key = literalKey(l)
	l.lexical = shareLexical(l.key, l.lexical)
	return l
}

// buildLiteral is NewLiteral before the key.
func buildLiteral(value any, opts []LiteralOption) Literal {
	var lit Literal

	lit.lexical, lit.datatype = goToLexical(value)

	for _, opt := range opts {
		opt(&lit)
	}

	// Language-tagged literals: dir requires lang. A direction without a
	// language tag is not an RDF 1.2 literal (Concepts §3.3), so it is dropped
	// rather than kept on a term no format can write.
	if lit.lang != "" {
		if lit.dir != "" {
			lit.datatype = RDFDirLangString
		} else {
			lit.datatype = RDFLangString
		}
	} else {
		lit.dir = ""
	}
	return lit
}

// literalKey returns "L:" + l.N3() in a single allocation. NewLiteral runs it
// for every literal, including the ones SPARQL builds per row, so the
// concatenations in N3 were measurable. FuzzLiteralKey holds it to N3.
func literalKey(l Literal) string {
	if strings.Contains(l.lexical, "\n") {
		return "L:" + l.N3() // """…""" form: rare, not worth a second encoder
	}
	switch l.datatype {
	case XSDInteger, XSDDouble, XSDDecimal, XSDBoolean:
		return "L:" + l.N3() // may be shorthand; one concatenation either way
	}
	escape := strings.ContainsAny(l.lexical, "\\\"\r\t")
	size := 2 + 1 + len(l.lexical) + 1
	if escape {
		size += len(l.lexical) // upper bound: every byte escaped
	}
	dt := ""
	switch {
	case l.lang != "":
		size += 1 + len(l.lang)
		if l.dir != "" {
			size += 2 + len(l.dir)
		}
	case l.datatype != (URIRef{}) && l.datatype != XSDString:
		dt = l.datatype.Value()
		size += 4 + len(dt)
	}
	var b strings.Builder
	b.Grow(size)
	b.WriteString(`L:"`)
	if escape {
		literalEscaper.WriteString(&b, l.lexical)
	} else {
		b.WriteString(l.lexical)
	}
	b.WriteByte('"')
	switch {
	case l.lang != "":
		b.WriteByte('@')
		b.WriteString(l.lang)
		if l.dir != "" {
			b.WriteString("--")
			b.WriteString(l.dir)
		}
	case dt != "":
		b.WriteString("^^<")
		b.WriteString(dt)
		b.WriteByte('>')
	}
	return b.String()
}

// shareLexical returns lexical as a substring of key when the key holds it
// verbatim: unquoted shorthand at 2, "…" at 3. Otherwise the lexical form
// was escaped and lexical is returned as it is. A multi-line literal is
// always escaped (the """ form writes \n too), so it is held twice; sharing
// it would need a different key format, which is stored by Badger and SQLite.
func shareLexical(key, lexical string) string {
	for _, off := range [...]int{2, 3} {
		if end := off + len(lexical); end <= len(key) && key[off:end] == lexical {
			return key[off:end]
		}
	}
	return lexical
}

// Lexical returns the lexical form.
func (l Literal) Lexical() string { return l.lexical }

// Language returns the language tag (empty string if none).
func (l Literal) Language() string { return l.lang }

// Dir returns the base direction ("ltr", "rtl", or "" if none). RDF 1.2.
func (l Literal) Dir() string { return l.dir }

// Datatype returns the datatype URIRef.
func (l Literal) Datatype() URIRef { return l.datatype }

// Value converts the lexical form to a Go value based on datatype.
// Returns int64 for xsd:integer/int/long, float32 for xsd:float,
// float64 for xsd:double/decimal, bool for xsd:boolean, or the lexical string.
// Ported from: rdflib.term.Literal.toPython
func (l Literal) Value() any {
	switch l.datatype {
	case XSDInteger, XSDInt, XSDLong:
		if v, err := strconv.ParseInt(l.lexical, 10, 64); err == nil {
			return v
		}
	case XSDFloat:
		if v, err := strconv.ParseFloat(l.lexical, 32); err == nil {
			return float32(v)
		}
	case XSDDouble, XSDDecimal:
		if v, err := strconv.ParseFloat(l.lexical, 64); err == nil {
			return v
		}
	case XSDBoolean:
		if v, err := strconv.ParseBool(l.lexical); err == nil {
			return v
		}
	}
	return l.lexical
}

// String returns the lexical form of the literal.
func (l Literal) String() string {
	return l.lexical
}

// Equal returns true if other is a Literal with identical lexical form, language, direction, and datatype.
func (l Literal) Equal(other Term) bool {
	if o, ok := other.(Literal); ok {
		return l.lexical == o.lexical && l.lang == o.lang && l.dir == o.dir && l.datatype == o.datatype
	}
	return false
}

// N3 returns the N-Triples/N3 representation.
// Uses shorthand forms for xsd:integer, xsd:double, xsd:decimal, and xsd:boolean.
// Ported from: rdflib.term.Literal.n3
func (l Literal) N3(ns ...NamespaceManager) string {
	// Shortcut forms
	switch l.datatype {
	case XSDInteger:
		if _, err := strconv.ParseInt(l.lexical, 10, 64); err == nil {
			return l.lexical
		}
	case XSDDouble:
		if isTurtleDouble(l.lexical) {
			return l.lexical
		}
	case XSDDecimal:
		if isTurtleDecimal(l.lexical) {
			return l.lexical
		}
	case XSDBoolean:
		if l.lexical == "true" || l.lexical == "false" {
			return l.lexical
		}
	}

	// Quote the lexical value
	var quoted string
	if strings.Contains(l.lexical, "\n") {
		quoted = `"""` + escapeTripleQuotedLiteral(l.lexical) + `"""`
	} else {
		quoted = `"` + escapeLiteral(l.lexical) + `"`
	}

	if l.lang != "" {
		if l.dir != "" {
			return quoted + "@" + l.lang + "--" + l.dir
		}
		return quoted + "@" + l.lang
	}
	if l.datatype != (URIRef{}) && l.datatype != XSDString {
		return quoted + "^^" + l.datatype.N3()
	}
	return quoted
}

// ValueEqual performs value-space comparison: two literals are ValueEqual if
// they have the same datatype and denote the same XSD value. Integers and
// decimals are compared exactly, xsd:dateTime on the timeline (so "Z" equals
// "+00:00"), and an ill-typed literal is never equal to a well-typed one.
// See literal_value.go for the full rules.
// This differs from Equal (struct equality) which compares lexical forms exactly.
// Ported from: rdflib.term.Literal.eq
func (l Literal) ValueEqual(other Literal) bool {
	return l.valueEqual(other)
}

// Eq is an alias for ValueEqual.
//
// Deprecated: use ValueEqual for clarity.
func (l Literal) Eq(other Literal) bool {
	return l.valueEqual(other)
}

// literalEscaper is a package-level replacer for escaping literal strings.
var literalEscaper = strings.NewReplacer(
	`\`, `\\`,
	`"`, `\"`,
	"\n", `\n`,
	"\r", `\r`,
	"\t", `\t`,
)

func escapeLiteral(s string) string {
	return literalEscaper.Replace(s)
}

// tripleQuotedEscaper escapes for triple-quoted strings: only backslashes and
// sequences of 3+ consecutive quotes need escaping. Individual quotes are safe.
var tripleQuotedEscaper = strings.NewReplacer(
	`\`, `\\`,
	"\n", `\n`,
	"\r", `\r`,
	"\t", `\t`,
)

// escapeTripleQuotedLiteral escapes a string for use inside triple-quoted N3
// delimiters (""" ... """). Turtle 1.1 [24] STRING_LITERAL_LONG_QUOTE allows at
// most two raw quotes in a row, and only when a non-quote follows them, so two
// kinds of quote are escaped: the third of a run, and every quote of a run that
// reaches the end of the string. Without the second rule `say "hi"` was written
// as """say "hi"""" and the closing delimiter was read one quote too early.
func escapeTripleQuotedLiteral(s string) string {
	s = tripleQuotedEscaper.Replace(s)
	// Quotes from trailing onwards touch the closing delimiter.
	trailing := len(strings.TrimRight(s, `"`))
	var b strings.Builder
	b.Grow(len(s) + 4)
	consecutiveQuotes := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '"' {
			consecutiveQuotes = 0
			b.WriteByte(c)
			continue
		}
		consecutiveQuotes++
		if consecutiveQuotes == 3 || i >= trailing {
			// An escaped quote is an ECHAR, not a raw quote, so the run
			// starts over after it.
			b.WriteString(`\"`)
			consecutiveQuotes = 0
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}
