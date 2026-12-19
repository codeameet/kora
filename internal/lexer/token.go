// Package lexer tokenizes Kora source code with Go-style automatic semicolon insertion (ASI).
package lexer

import "kora/internal/diag"

// Kind identifies the category of a lexical token.
type Kind int

const (
	EOF Kind = iota
	Illegal

	Ident
	Int
	Float
	String

	// Semi represents either an explicit ';' or a synthetic ASI-inserted terminator.
	Semi

	LParen
	RParen
	LBrace
	RBrace

	Comma
	Colon
	Arrow
	DotDot
	Assign

	Plus
	Minus
	Star
	Slash
	Percent

	EqEq
	BangEq
	Lt
	LtEq
	Gt
	GtEq

	// Keywords.
	Fn
	Let
	Mut
	If
	Else
	While
	For
	In
	Break
	Continue
	Return
	And
	Or
	Not
	As
	True
	False
)

var kindNames = [...]string{
	EOF:      "EOF",
	Illegal:  "ILLEGAL",
	Ident:    "ident",
	Int:      "int",
	Float:    "float",
	String:   "string",
	Semi:     ";",
	LParen:   "(",
	RParen:   ")",
	LBrace:   "{",
	RBrace:   "}",
	Comma:    ",",
	Colon:    ":",
	Arrow:    "->",
	DotDot:   "..",
	Assign:   "=",
	Plus:     "+",
	Minus:    "-",
	Star:     "*",
	Slash:    "/",
	Percent:  "%",
	EqEq:     "==",
	BangEq:   "!=",
	Lt:       "<",
	LtEq:     "<=",
	Gt:       ">",
	GtEq:     ">=",
	Fn:       "fn",
	Let:      "let",
	Mut:      "mut",
	If:       "if",
	Else:     "else",
	While:    "while",
	For:      "for",
	In:       "in",
	Break:    "break",
	Continue: "continue",
	Return:   "return",
	And:      "and",
	Or:       "or",
	Not:      "not",
	As:       "as",
	True:     "true",
	False:    "false",
}

// String returns a human-readable representation of the token kind.
func (k Kind) String() string {
	if int(k) >= 0 && int(k) < len(kindNames) {
		return kindNames[k]
	}
	return "UNKNOWN"
}

// Token is a single lexical unit produced by Tokenize.
//
// Lexeme conventions:
//   - For String tokens, Lexeme holds the decoded UTF-8 string bytes without
//     outer quotes, including literal '\x00' bytes for '\0' escapes.
//   - For Int tokens, Lexeme holds the raw digit slice so values like
//     9223372036854775808 are preserved for unary negation (-9223372036854775808).
//   - For Semi tokens, Lexeme is ";" for an explicit semicolon, "\n" for a
//     newline-triggered ASI terminator, and "" for an EOF-triggered ASI terminator.
type Token struct {
	Kind   Kind
	Lexeme string
	Span   diag.Span
}

var keywords = map[string]Kind{
	"fn":       Fn,
	"let":      Let,
	"mut":      Mut,
	"if":       If,
	"else":     Else,
	"while":    While,
	"for":      For,
	"in":       In,
	"break":    Break,
	"continue": Continue,
	"return":   Return,
	"and":      And,
	"or":       Or,
	"not":      Not,
	"as":       As,
	"true":     True,
	"false":    False,
}

func lookupIdent(ident string) Kind {
	if kind, ok := keywords[ident]; ok {
		return kind
	}
	return Ident
}

func (k Kind) triggersASI() bool {
	switch k {
	case Ident, Int, Float, String, True, False, Return, Break, Continue, RParen, RBrace:
		return true
	default:
		return false
	}
}
