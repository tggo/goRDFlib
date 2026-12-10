package trig

import (
	"strings"
	"testing"

	rdflibgo "github.com/tggo/goRDFlib"
)

func grammarParses(t *testing.T, src string) int {
	t.Helper()
	g := rdflibgo.NewGraph()
	if err := Parse(t.Context(), g, strings.NewReader(src)); err != nil {
		t.Fatalf("rejected %q: %v", src, err)
	}
	n, _ := g.Len(t.Context())
	return n
}

func grammarRejects(t *testing.T, src string) {
	t.Helper()
	if err := Parse(t.Context(), rdflibgo.NewGraph(), strings.NewReader(src)); err == nil {
		t.Errorf("accepted %q", src)
	}
}

const gp = "@prefix : <http://example.org/> .\n"

// TestKeywordSpelledPrefixes: graph:, base:, prefix: and version: are
// ordinary prefix names (Turtle [139s] PNAME_NS), not directives.
func TestKeywordSpelledPrefixes(t *testing.T) {
	for _, kw := range []string{"graph", "base", "prefix", "version", "GRAPH", "Base"} {
		src := "@prefix " + kw + ": <http://example.org/> .\n" + kw + ":a " + kw + ":b " + kw + ":c ."
		if n := grammarParses(t, src); n != 1 {
			t.Errorf("%s: %d triples", kw, n)
		}
	}
}

// TestAInsideTripleTerms: the verb of a triple term / reified triple may be
// the keyword a (Turtle 1.2 [rtObject] verb).
func TestAInsideTripleTerms(t *testing.T) {
	grammarParses(t, gp+":x :q <<( :s a :T )>> .")
	grammarParses(t, gp+":x :q << :s a :T >> .")
	grammarParses(t, gp+"<< :s a :T >> :p :o .")
}

// TestBooleanEnds: a boolean ends at ']', a comment or '.'.
func TestBooleanEnds(t *testing.T) {
	if n := grammarParses(t, gp+":x :q [ :p true] ."); n != 2 {
		t.Errorf("[ :p true] gave %d triples", n)
	}
	grammarParses(t, gp+":x :q true#c\n.")
	grammarParses(t, gp+":x :q false.")
	grammarParses(t, gp+":x :q ( true false) .")
	// but a name that starts with true is still a name
	grammarRejects(t, gp+":x :q trueish .")
}

// TestStandaloneSubjects: only a [ ... ] property list or a << >> reified
// triple may stand alone before the '.'.
func TestStandaloneSubjects(t *testing.T) {
	grammarParses(t, gp+"<< :s :p :o ~ :r >> .")
	grammarParses(t, gp+"<< :s :p :o >> .")
	grammarParses(t, gp+"[ :p :o ] .")
	grammarRejects(t, gp+"_:b1 .")
	grammarRejects(t, gp+"[] .")
	grammarRejects(t, gp+":s .")
	grammarRejects(t, gp+"( :a ) .")
}

// TestLocalNameEscapes: only PN_LOCAL_ESC may follow a backslash.
func TestLocalNameEscapes(t *testing.T) {
	for _, esc := range []string{"_", "~", ".", "-", "!", "$", "&", "'", "(", ")", "*", "+", ",", ";", "=", "/", "?", "#", "@", "%"} {
		grammarParses(t, gp+":x :q :a\\"+esc+"b .")
	}
	for _, bad := range []string{"<", " ", "a", "u0041", "U00000041", "\"", "{", "x", ":"} {
		grammarRejects(t, gp+":x :q :a\\"+bad+"b .")
	}
}

// TestUnicodeEscapeAboveMax: \U00110000 is not a code point; it used to
// become U+FFFD silently.
func TestUnicodeEscapeAboveMax(t *testing.T) {
	grammarRejects(t, gp+`:x :q "a\U00110000b" .`)
	grammarRejects(t, gp+`:x :q <http://example.org/\U00110000> .`)
	grammarRejects(t, gp+`:x :q "a\UFFFFFFFFb" .`)
	grammarParses(t, gp+`:x :q "a\U0010FFFFb" .`)
}

// TestBlockGrammar: inside { } the same rules hold, and a statement may not
// run into the next one without a '.'.
func TestBlockGrammar(t *testing.T) {
	grammarParses(t, gp+"{ << :s :p :o ~ :r >> }")
	grammarParses(t, gp+"{ :x :q [ :p true] }")
	grammarParses(t, gp+"{ :x :q true.}")
	grammarParses(t, gp+"{ :x :q :y . :x :q :z }")
	grammarRejects(t, gp+"{ :s :p :o :s2 :p2 :o2 }")
	grammarRejects(t, gp+"{ :s :p :o :s2 }")
	grammarRejects(t, gp+"{ [] . }")
	grammarRejects(t, gp+"{ _:b1 . }")
	grammarRejects(t, gp+"{ [] }")
	grammarRejects(t, gp+"GRAPH :g { :x :q :a\\<b }")
}
