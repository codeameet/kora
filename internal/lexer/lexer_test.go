package lexer

import (
	"testing"

	"kora/internal/diag"
)

func tokenKinds(tokens []Token) []Kind {
	kinds := make([]Kind, len(tokens))
	for i, tok := range tokens {
		kinds[i] = tok.Kind
	}
	return kinds
}

func assertKinds(t *testing.T, got []Token, want []Kind) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("token count mismatch:\n got (%d): %v\nwant (%d): %v", len(got), tokenKinds(got), len(want), want)
	}
	for i := range want {
		if got[i].Kind != want[i] {
			t.Fatalf("token[%d] kind mismatch: got %v (lexeme=%q), want %v", i, got[i].Kind, got[i].Lexeme, want[i])
		}
	}
}

func TestLexerKeywordsAndOperators(t *testing.T) {
	src := `fn let mut if else while for in break continue return and or not as true false
( ) { } , : -> .. = + - * / % == != < <= > >= ;
// line comment should be ignored
/* single line block comment */
/* outer /* nested */ still comment */
`
	var diags diag.Bag
	tokens := Tokenize("test.kora", src, &diags)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics: %+v", diags.All())
	}

	want := []Kind{
		Fn, Let, Mut, If, Else, While, For, In, Break, Continue, Return, And, Or, Not, As, True, False, Semi,
		LParen, RParen, LBrace, RBrace, Comma, Colon, Arrow, DotDot, Assign,
		Plus, Minus, Star, Slash, Percent, EqEq, BangEq, Lt, LtEq, Gt, GtEq, Semi,
		EOF,
	}
	assertKinds(t, tokens, want)

	if tokens[0].Kind.String() != "fn" {
		t.Fatalf("expected Fn.String() == %q, got %q", "fn", tokens[0].Kind.String())
	}
	if tokens[24].Lexeme != "->" {
		t.Fatalf("expected Arrow lexeme %q, got %q", "->", tokens[24].Lexeme)
	}
	if tokens[25].Lexeme != ".." {
		t.Fatalf("expected DotDot lexeme %q, got %q", "..", tokens[25].Lexeme)
	}

	// Unterminated block comment -> E1002
	var badDiags diag.Bag
	Tokenize("bad.kora", "let a = 1 /* outer /* nested */", &badDiags)
	if !badDiags.HasErrors() {
		t.Fatalf("expected E1002 diagnostic for unterminated block comment")
	}
	all := badDiags.All()
	if len(all) == 0 || all[0].Code != "E1002" {
		t.Fatalf("expected E1002, got %+v", all)
	}
	if all[0].Line != 1 || all[0].Col != 11 {
		t.Fatalf("expected E1002 at 1:11, got %d:%d", all[0].Line, all[0].Col)
	}
}

func TestLexerIntLiterals(t *testing.T) {
	src := "0 42 9223372036854775807 9223372036854775808 0..5"
	var diags diag.Bag
	tokens := Tokenize("ints.kora", src, &diags)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics: %+v", diags.All())
	}

	want := []Kind{Int, Int, Int, Int, Int, DotDot, Int, Semi, EOF}
	assertKinds(t, tokens, want)

	wantLexemes := []string{"0", "42", "9223372036854775807", "9223372036854775808", "0", "..", "5"}
	for i, w := range wantLexemes {
		if tokens[i].Lexeme != w {
			t.Fatalf("token[%d] lexeme: got %q, want %q", i, tokens[i].Lexeme, w)
		}
	}
}

func TestLexerFloatAndStringEscapes(t *testing.T) {
	src := `3.14 1e-5 2.5E+3 "hello \"world\" \\ \n\r\t\0!"`
	var diags diag.Bag
	tokens := Tokenize("lit.kora", src, &diags)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics: %+v", diags.All())
	}

	want := []Kind{Float, Float, Float, String, Semi, EOF}
	assertKinds(t, tokens, want)

	if tokens[0].Lexeme != "3.14" {
		t.Fatalf("got %q, want 3.14", tokens[0].Lexeme)
	}
	if tokens[1].Lexeme != "1e-5" {
		t.Fatalf("got %q, want 1e-5", tokens[1].Lexeme)
	}
	if tokens[2].Lexeme != "2.5E+3" {
		t.Fatalf("got %q, want 2.5E+3", tokens[2].Lexeme)
	}
	wantStr := "hello \"world\" \\ \n\r\t\x00!"
	if tokens[3].Lexeme != wantStr {
		t.Fatalf("string lexeme mismatch: got %q, want %q", tokens[3].Lexeme, wantStr)
	}

	// Invalid escape -> E1003
	var escDiags diag.Bag
	Tokenize("esc.kora", `"bad\x"`, &escDiags)
	if !escDiags.HasErrors() {
		t.Fatalf("expected E1003 for invalid escape")
	}
	if got := escDiags.All()[0].Code; got != "E1003" {
		t.Fatalf("expected E1003, got %s", got)
	}

	// Unterminated string -> E1001
	var untermDiags diag.Bag
	Tokenize("str.kora", `"unterminated`, &untermDiags)
	if !untermDiags.HasErrors() {
		t.Fatalf("expected E1001 for unterminated string")
	}
	if got := untermDiags.All()[0].Code; got != "E1001" {
		t.Fatalf("expected E1001, got %s", got)
	}
	// Unterminated string at newline -> E1001
	var nlDiags diag.Bag
	Tokenize("strnl.kora", "\"abc\ndef\"", &nlDiags)
	if !nlDiags.HasErrors() {
		t.Fatalf("expected E1001 for newline inside string")
	}
	if got := nlDiags.All()[0].Code; got != "E1001" {
		t.Fatalf("expected E1001, got %s", got)
	}
}

func TestLexerASI(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []Kind
	}{
		{
			name: "between statements",
			src:  "let x = 1\nlet y = 2",
			want: []Kind{Let, Ident, Assign, Int, Semi, Let, Ident, Assign, Int, Semi, EOF},
		},
		{
			name: "after return",
			src:  "return\n42",
			want: []Kind{Return, Semi, Int, Semi, EOF},
		},
		{
			name: "not after binary plus",
			src:  "a +\nb",
			want: []Kind{Ident, Plus, Ident, Semi, EOF},
		},
		{
			name: "not inside parens",
			src:  "(a\n+ b)",
			want: []Kind{LParen, Ident, Plus, Ident, RParen, Semi, EOF},
		},
		{
			name: "before unary minus",
			src:  "a\n-b",
			want: []Kind{Ident, Semi, Minus, Ident, Semi, EOF},
		},
		{
			name: "not after opening brace",
			src:  "fn main() {\n}",
			want: []Kind{Fn, Ident, LParen, RParen, LBrace, RBrace, Semi, EOF},
		},
		{
			name: "multiline block comment inserts semi",
			src:  "a /* line1\nline2 */ b",
			want: []Kind{Ident, Semi, Ident, Semi, EOF},
		},
		{
			name: "singleline block comment does not insert semi",
			src:  "a /* ok */ + b",
			want: []Kind{Ident, Plus, Ident, Semi, EOF},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var diags diag.Bag
			tokens := Tokenize("asi.kora", tc.src, &diags)
			if diags.HasErrors() {
				t.Fatalf("unexpected diagnostics: %+v", diags.All())
			}
			assertKinds(t, tokens, tc.want)
		})
	}
}

func TestLexerCRLFAndBOM(t *testing.T) {
	src := "\xef\xbb\xbflet x = 1\r\nlet y = 2\r\n"
	var diags diag.Bag
	tokens := Tokenize("bom.kora", src, &diags)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics: %+v", diags.All())
	}

	want := []Kind{Let, Ident, Assign, Int, Semi, Let, Ident, Assign, Int, Semi, EOF}
	assertKinds(t, tokens, want)

	// First token starts at line 1, col 1, raw byte offset 3 (right after 3-byte UTF-8 BOM).
	if tokens[0].Span.File != "bom.kora" || tokens[0].Span.Line != 1 || tokens[0].Span.Col != 1 {
		t.Fatalf("let x span mismatch: got %+v", tokens[0].Span)
	}
	if tokens[0].Span.Offset != 3 || tokens[0].Span.EndOffset != 6 {
		t.Fatalf("let x offsets mismatch: got %d..%d, want 3..6", tokens[0].Span.Offset, tokens[0].Span.EndOffset)
	}
	if src[tokens[0].Span.Offset:tokens[0].Span.EndOffset] != "let" {
		t.Fatalf("raw slice mismatch: %q", src[tokens[0].Span.Offset:tokens[0].Span.EndOffset])
	}

	// `let y` at line 2, col 1.
	letY := tokens[5]
	if letY.Span.Line != 2 || letY.Span.Col != 1 {
		t.Fatalf("let y span mismatch: got %+v, want line 2 col 1", letY.Span)
	}
	if src[letY.Span.Offset:letY.Span.EndOffset] != "let" {
		t.Fatalf("let y raw slice mismatch: %q", src[letY.Span.Offset:letY.Span.EndOffset])
	}

	// Verify lone \r also advances line numbers.
	var crDiags diag.Bag
	crTokens := Tokenize("cr.kora", "a\rb", &crDiags)
	if crDiags.HasErrors() {
		t.Fatalf("unexpected diagnostics: %+v", crDiags.All())
	}
	assertKinds(t, crTokens, []Kind{Ident, Semi, Ident, Semi, EOF})
	if crTokens[2].Span.Line != 2 || crTokens[2].Span.Col != 1 {
		t.Fatalf("expected b at line 2 col 1 after lone CR, got %+v", crTokens[2].Span)
	}
}
