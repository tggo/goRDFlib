package shacl

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// MinLengthConstraint implements sh:minLength.
type MinLengthConstraint struct{ MinLength int }

// MaxLengthConstraint implements sh:maxLength.
type MaxLengthConstraint struct{ MaxLength int }

func (c *MinLengthConstraint) ComponentIRI() string {
	return SH + "MinLengthConstraintComponent"
}
func (c *MaxLengthConstraint) ComponentIRI() string {
	return SH + "MaxLengthConstraintComponent"
}

func stringLen(t Term) (int, bool) {
	if t.IsIRI() {
		return utf8.RuneCountInString(t.Value()), true
	}
	if t.IsBlank() {
		return 0, false // blank nodes have no defined string length
	}
	return utf8.RuneCountInString(t.Value()), true
}

func (c *MinLengthConstraint) Evaluate(ctx *evalContext, shape *Shape, focusNode Term, valueNodes []Term) []ValidationResult {
	var results []ValidationResult
	for _, vn := range valueNodes {
		l, ok := stringLen(vn)
		if !ok || l < c.MinLength {
			results = append(results, makeResult(shape, focusNode, vn, c.ComponentIRI()))
		}
	}
	return results
}

func (c *MaxLengthConstraint) Evaluate(ctx *evalContext, shape *Shape, focusNode Term, valueNodes []Term) []ValidationResult {
	var results []ValidationResult
	for _, vn := range valueNodes {
		l, ok := stringLen(vn)
		if !ok || l > c.MaxLength {
			results = append(results, makeResult(shape, focusNode, vn, c.ComponentIRI()))
		}
	}
	return results
}

// PatternConstraint implements sh:pattern.
// The regex is compiled once at construction time.
type PatternConstraint struct {
	Pattern string
	Flags   string
	re      *regexp.Regexp
}

// NewPatternConstraint creates a PatternConstraint with a pre-compiled regex.
// Returns nil if the pattern is invalid.
func NewPatternConstraint(pattern, flags string) *PatternConstraint {
	re, err := compilePattern(pattern, flags)
	if err != nil {
		return nil
	}
	return &PatternConstraint{Pattern: pattern, Flags: flags, re: re}
}

// compilePattern compiles a sh:pattern with its sh:flags. The flags are the
// SPARQL REGEX ones: s, m, i and x. Go has no x, so it is applied here by
// dropping unescaped whitespace outside character classes (XPath 3.1
// §5.6.1.1). Any other flag is an error, not silently ignored.
func compilePattern(pattern, flags string) (*regexp.Regexp, error) {
	goFlags := ""
	for _, f := range flags {
		switch f {
		case 's', 'm', 'i':
			goFlags += string(f)
		case 'x':
			pattern = stripPatternSpace(pattern)
		default:
			return nil, fmt.Errorf("unsupported regex flag %q (use s, m, i or x)", f)
		}
	}
	if goFlags != "" {
		pattern = "(?" + goFlags + ")" + pattern
	}
	return regexp.Compile(pattern)
}

func stripPatternSpace(p string) string {
	var b strings.Builder
	inClass := false
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch {
		case c == '\\' && i+1 < len(p):
			b.WriteByte(c)
			i++
			b.WriteByte(p[i])
			continue
		case c == '[':
			inClass = true
		case c == ']':
			inClass = false
		case !inClass && (c == ' ' || c == '\t' || c == '\n' || c == '\r'):
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

func (c *PatternConstraint) ComponentIRI() string {
	return SH + "PatternConstraintComponent"
}

func (c *PatternConstraint) Evaluate(ctx *evalContext, shape *Shape, focusNode Term, valueNodes []Term) []ValidationResult {
	var results []ValidationResult
	for _, vn := range valueNodes {
		// A blank node has no string value (SHACL §4.3.3), so it never matches.
		if vn.IsBlank() || !c.re.MatchString(vn.Value()) {
			results = append(results, makeResult(shape, focusNode, vn, c.ComponentIRI()))
		}
	}
	return results
}

// LanguageInConstraint implements sh:languageIn.
type LanguageInConstraint struct {
	Languages []string
}

func (c *LanguageInConstraint) ComponentIRI() string {
	return SH + "LanguageInConstraintComponent"
}

func (c *LanguageInConstraint) Evaluate(ctx *evalContext, shape *Shape, focusNode Term, valueNodes []Term) []ValidationResult {
	var results []ValidationResult
	for _, vn := range valueNodes {
		if !vn.IsLiteral() || !matchesLanguage(vn.Language(), c.Languages) {
			results = append(results, makeResult(shape, focusNode, vn, c.ComponentIRI()))
		}
	}
	return results
}

func matchesLanguage(lang string, allowed []string) bool {
	if lang == "" {
		return false
	}
	for _, a := range allowed {
		if langMatches(lang, a) {
			return true
		}
	}
	return false
}

// langMatches is SPARQL langMatches (RFC 4647 basic filtering, as SHACL
// §4.2.1 defines sh:languageIn): case-insensitive, "*" matches any non-empty
// tag, and a range matches itself and any tag that extends it after a "-".
// The caller has already rejected an empty tag.
func langMatches(lang, tag string) bool {
	if tag == "*" {
		return lang != ""
	}
	if strings.EqualFold(lang, tag) {
		return true
	}
	return len(lang) > len(tag) && strings.EqualFold(lang[:len(tag)], tag) && lang[len(tag)] == '-'
}

// UniqueLangConstraint implements sh:uniqueLang.
type UniqueLangConstraint struct {
	UniqueLang bool
}

func (c *UniqueLangConstraint) ComponentIRI() string {
	return SH + "UniqueLangConstraintComponent"
}

func (c *UniqueLangConstraint) Evaluate(ctx *evalContext, shape *Shape, focusNode Term, valueNodes []Term) []ValidationResult {
	if !c.UniqueLang {
		return nil
	}
	var results []ValidationResult
	langCount := make(map[string]int)
	for _, vn := range valueNodes {
		if !vn.IsLiteral() {
			continue
		}
		lang := vn.Language()
		if lang == "" {
			continue
		}
		langCount[lang]++
	}
	for _, count := range langCount {
		if count > 1 {
			// No sh:value for uniqueLang violations
			results = append(results, makeResult(shape, focusNode, Term{}, c.ComponentIRI()))
		}
	}
	return results
}
