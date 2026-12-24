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

func TestLexerV02KeywordsOperatorsAndUnderscore(t *testing.T) {
	src := "struct enum match => ? [ ] . .. = == _ _foo __ cmd.torque a[1..3]"
	var diags diag.Bag
	tokens := Tokenize("v02.kora", src, &diags)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics: %+v", diags.All())
	}

	want := []Kind{
		Struct, Enum, Match, FatArrow, Question, LBracket, RBracket, Dot, DotDot,
		Assign, EqEq,
		Underscore, Ident, Ident,
		Ident, Dot, Ident,
		Ident, LBracket, Int, DotDot, Int, RBracket,
		Semi, EOF,
	}
	assertKinds(t, tokens, want)

	if tokens[0].Kind.String() != "struct" || tokens[1].Kind.String() != "enum" || tokens[2].Kind.String() != "match" {
		t.Fatalf("unexpected keyword String() values: %q %q %q", tokens[0].Kind, tokens[1].Kind, tokens[2].Kind)
	}
	if tokens[3].Lexeme != "=>" || tokens[3].Kind.String() != "=>" {
		t.Fatalf("unexpected FatArrow: %+v", tokens[3])
	}
	if tokens[4].Lexeme != "?" || tokens[5].Lexeme != "[" || tokens[6].Lexeme != "]" || tokens[7].Lexeme != "." {
		t.Fatalf("unexpected punctuation lexemes: %+v %+v %+v %+v", tokens[4], tokens[5], tokens[6], tokens[7])
	}
	if tokens[11].Lexeme != "_" || tokens[12].Lexeme != "_foo" || tokens[13].Lexeme != "__" {
		t.Fatalf("unexpected underscore/ident lexemes: %+v %+v %+v", tokens[11], tokens[12], tokens[13])
	}
	if tokens[14].Lexeme != "cmd" || tokens[15].Lexeme != "." || tokens[16].Lexeme != "torque" {
		t.Fatalf("unexpected field access tokens: %+v %+v %+v", tokens[14], tokens[15], tokens[16])
	}
}

func TestLexerNumericSuffixes(t *testing.T) {
	validSrc := "1i8 2i16 3i32 4i64 5u8 6u16 7u32 8u64 0f32 0f64 1.5f32 2.5f64 1.5e+2f32 1e5 1e-5 0..5"
	var diags diag.Bag
	tokens := Tokenize("suffix.kora", validSrc, &diags)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics: %+v", diags.All())
	}

	type wantTok struct {
		kind   Kind
		lexeme string
		suffix string
	}
	wants := []wantTok{
		{Int, "1", "i8"},
		{Int, "2", "i16"},
		{Int, "3", "i32"},
		{Int, "4", "i64"},
		{Int, "5", "u8"},
		{Int, "6", "u16"},
		{Int, "7", "u32"},
		{Int, "8", "u64"},
		{Int, "0", "f32"},
		{Int, "0", "f64"},
		{Float, "1.5", "f32"},
		{Float, "2.5", "f64"},
		{Float, "1.5e+2", "f32"},
		{Float, "1e5", ""},
		{Float, "1e-5", ""},
		{Int, "0", ""},
		{DotDot, "..", ""},
		{Int, "5", ""},
		{Semi, "", ""},
		{EOF, "", ""},
	}
	if len(tokens) != len(wants) {
		t.Fatalf("token count mismatch: got %d, want %d (%v)", len(tokens), len(wants), tokenKinds(tokens))
	}
	for i, w := range wants {
		if tokens[i].Kind != w.kind || tokens[i].Lexeme != w.lexeme || tokens[i].Suffix != w.suffix {
			t.Fatalf("token[%d]: got {Kind:%v Lexeme:%q Suffix:%q}, want {Kind:%v Lexeme:%q Suffix:%q}",
				i, tokens[i].Kind, tokens[i].Lexeme, tokens[i].Suffix, w.kind, w.lexeme, w.suffix)
		}
	}

	invalidCases := []struct {
		name string
		src  string
	}{
		{"unknown int suffix", "42foo"},
		{"unknown float suffix", "1.5bar"},
		{"int suffix on float", "1.5u8"},
		{"bad exponent with suffix", "1ef32"},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			var badDiags diag.Bag
			Tokenize("bad_suffix.kora", tc.src, &badDiags)
			all := badDiags.All()
			if len(all) == 0 || all[0].Code != "E1005" {
				t.Fatalf("expected E1005 for %q, got %+v", tc.src, all)
			}
			if all[0].Suggestion == "" {
				t.Fatalf("expected non-empty suggestion for E1005 on %q", tc.src)
			}
		})
	}
}

func TestLexerV02ASIAndBrackets(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []Kind
	}{
		{
			name: "after rbracket",
			src:  "a[0]\nb",
			want: []Kind{Ident, LBracket, Int, RBracket, Semi, Ident, Semi, EOF},
		},
		{
			name: "after question",
			src:  "f()?\nb",
			want: []Kind{Ident, LParen, RParen, Question, Semi, Ident, Semi, EOF},
		},
		{
			name: "after underscore",
			src:  "_\nb",
			want: []Kind{Underscore, Semi, Ident, Semi, EOF},
		},
		{
			name: "not after dot",
			src:  "cmd.\ntorque",
			want: []Kind{Ident, Dot, Ident, Semi, EOF},
		},
		{
			name: "not after fat arrow",
			src:  "Ok(x) =>\nx",
			want: []Kind{Ident, LParen, Ident, RParen, FatArrow, Ident, Semi, EOF},
		},
		{
			name: "multiline bracket literal suppresses ASI",
			src:  "let xs = [\n1,\n2,\n3\n]\nlet y = 4",
			want: []Kind{
				Let, Ident, Assign, LBracket,
				Int, Comma, Int, Comma, Int,
				RBracket, Semi,
				Let, Ident, Assign, Int, Semi,
				EOF,
			},
		},
		{
			name: "multiline block comment inside brackets suppresses ASI",
			src:  "[1 /* a\nb */ , 2]",
			want: []Kind{LBracket, Int, Comma, Int, RBracket, Semi, EOF},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var diags diag.Bag
			tokens := Tokenize("asi_v02.kora", tc.src, &diags)
			if diags.HasErrors() {
				t.Fatalf("unexpected diagnostics: %+v", diags.All())
			}
			assertKinds(t, tokens, tc.want)
		})
	}
}

func TestLexerV03KeywordsAndNoASI(t *testing.T) {
	src := "take arena\ntake\narena\nList<List<int>>"
	var diags diag.Bag
	tokens := Tokenize("v03.kora", src, &diags)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics: %+v", diags.All())
	}

	want := []Kind{
		Take, Arena,
		Take,
		Arena,
		Ident, Lt, Ident, Lt, Ident, Gt, Gt,
		EOF,
	}
	assertKinds(t, tokens, want)

	if tokens[0].Kind.String() != "take" || tokens[1].Kind.String() != "arena" {
		t.Fatalf("unexpected keyword String() values: %q %q", tokens[0].Kind, tokens[1].Kind)
	}
	if Take.triggersASI() || Arena.triggersASI() {
		t.Fatalf("expected neither take nor arena to trigger ASI")
	}
	if tokens[9].Kind != Gt || tokens[10].Kind != Gt {
		t.Fatalf("expected two distinct Gt tokens for '>>', got %v and %v", tokens[9].Kind, tokens[10].Kind)
	}
}

func TestLexerV04TokensAndNoASI(t *testing.T) {
	src := "& | ^ ~ << >> @ extern\n&\n|\n^\n~\n<<\n@\nextern\na <= b"
	var diags diag.Bag
	tokens := Tokenize("v04.kora", src, &diags)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics: %+v", diags.All())
	}

	want := []Kind{
		Amp, Pipe, Caret, Tilde, Shl, Gt, Gt, At, Extern,
		Amp, Pipe, Caret, Tilde, Shl, At, Extern,
		Ident, LtEq, Ident, Semi, EOF,
	}
	assertKinds(t, tokens, want)

	if tokens[0].Kind.String() != "&" || tokens[1].Kind.String() != "|" || tokens[2].Kind.String() != "^" ||
		tokens[3].Kind.String() != "~" || tokens[4].Kind.String() != "<<" || Shr.String() != ">>" ||
		tokens[7].Kind.String() != "@" || tokens[8].Kind.String() != "extern" {
		t.Fatalf("unexpected String() values on v0.4 tokens")
	}
	for _, k := range []Kind{Amp, Pipe, Caret, Tilde, Shl, Shr, At, Extern} {
		if k.triggersASI() {
			t.Fatalf("expected %v not to trigger ASI", k)
		}
	}
	if tokens[5].Kind != Gt || tokens[6].Kind != Gt {
		t.Fatalf("expected '>>' to lex as two Gt tokens, got %v and %v", tokens[5].Kind, tokens[6].Kind)
	}
	if tokens[5].Span.EndOffset != tokens[6].Span.Offset {
		t.Fatalf("expected adjacent '>>' spans, got %+v and %+v", tokens[5].Span, tokens[6].Span)
	}
}

func TestLexerV04IntBasesAndUnderscores(t *testing.T) {
	validSrc := "0xFF 0X1a_2B 0x1f32 0b1010_0101 010 1_000_000 0xFFu8 0b1010_0101u8 1_000i32 0..5 0xFF.foo"
	var diags diag.Bag
	tokens := Tokenize("bases.kora", validSrc, &diags)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics: %+v", diags.All())
	}

	type wantTok struct {
		kind   Kind
		lexeme string
		suffix string
	}
	wants := []wantTok{
		{Int, "0xFF", ""},
		{Int, "0X1a_2B", ""},
		{Int, "0x1f32", ""},
		{Int, "0b1010_0101", ""},
		{Int, "010", ""},
		{Int, "1_000_000", ""},
		{Int, "0xFF", "u8"},
		{Int, "0b1010_0101", "u8"},
		{Int, "1_000", "i32"},
		{Int, "0", ""},
		{DotDot, "..", ""},
		{Int, "5", ""},
		{Int, "0xFF", ""},
		{Dot, ".", ""},
		{Ident, "foo", ""},
		{Semi, "", ""},
		{EOF, "", ""},
	}
	if len(tokens) != len(wants) {
		t.Fatalf("token count mismatch: got %d, want %d (%v)", len(tokens), len(wants), tokenKinds(tokens))
	}
	for i, w := range wants {
		if tokens[i].Kind != w.kind || tokens[i].Lexeme != w.lexeme || tokens[i].Suffix != w.suffix {
			t.Fatalf("token[%d]: got {Kind:%v Lexeme:%q Suffix:%q}, want {Kind:%v Lexeme:%q Suffix:%q}",
				i, tokens[i].Kind, tokens[i].Lexeme, tokens[i].Suffix, w.kind, w.lexeme, w.suffix)
		}
	}

	// Ensure hex/bin dot is NOT consumed as a float literal.
	for _, s := range []string{"0x1.5", "0b1.0"} {
		var d diag.Bag
		toks := Tokenize("dot.kora", s, &d)
		if d.HasErrors() {
			t.Fatalf("unexpected lexer error for %q: %+v", s, d.All())
		}
		if len(toks) < 3 || toks[0].Kind != Int || toks[1].Kind != Dot || toks[2].Kind != Int {
			t.Fatalf("expected %q to lex as Int Dot Int, got %v", s, tokenKinds(toks))
		}
	}

	invalidCases := []struct {
		name string
		src  string
	}{
		{"empty hex", "0x"},
		{"empty bin", "0b"},
		{"invalid bin digit", "0b2"},
		{"invalid bin trailing digit", "0b102"},
		{"invalid hex digits", "0xGG"},
		{"invalid hex trailing digits", "0x1GG"},
		{"float f32 suffix on bin", "0b1f32"},
		{"float f64 suffix on bin", "0b1f64"},
		{"trailing underscore hex", "0xFF_"},
		{"trailing underscore bin", "0b10_"},
		{"underscore before hex suffix", "0x10_u8"},
		{"empty hex with underscore", "0x_"},
		{"empty bin with underscore", "0b_"},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			var badDiags diag.Bag
			Tokenize("bad_base.kora", tc.src, &badDiags)
			all := badDiags.All()
			if len(all) == 0 || all[0].Code != "E1005" {
				t.Fatalf("expected E1005 for %q, got %+v", tc.src, all)
			}
			if all[0].Suggestion == "" {
				t.Fatalf("expected non-empty suggestion for E1005 on %q", tc.src)
			}
		})
	}
}

func TestLexerMalformedUnderscoreSeparators(t *testing.T) {
	for _, src := range []string{"0b10_2", "1_", "1__000", "0xFF_"} {
		var diags diag.Bag
		_ = Tokenize("test.kora", src, &diags)
		if !diags.HasErrors() {
			t.Errorf("expected E1005 error for %q, got none", src)
			continue
		}
		if diags.All()[0].Code != "E1005" {
			t.Errorf("expected E1005 for %q, got %s", src, diags.All()[0].Code)
		}
	}
}
