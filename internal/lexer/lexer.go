package lexer

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"kora/internal/diag"
)

const utf8BOM = "\xef\xbb\xbf"

type lexer struct {
	file         string
	src          string
	diags        *diag.Bag
	pos          int
	line         int
	col          int
	parenDepth   int
	bracketDepth int
	insertSemi   bool
	tokens       []Token
}

// Tokenize scans Kora source code into a slice of tokens ending with EOF.
//
// A leading UTF-8 BOM (EF BB BF) is skipped with line/col starting at 1:1 on
// the first byte after the BOM; Token.Span byte offsets (Offset, EndOffset)
// always remain exact byte indices into the raw src string.
//
// Go-style ASI inserts a synthetic Semi token on newline (or inside a
// multi-line block comment) whenever the previous token can end a statement
// and parenDepth == 0 && bracketDepth == 0. A trailing synthetic Semi is also
// emitted before EOF when insertSemi && parenDepth == 0 && bracketDepth == 0
// so parsers do not require a final newline.
func Tokenize(file string, src string, diags *diag.Bag) []Token {
	l := &lexer{
		file:  file,
		src:   src,
		diags: diags,
		line:  1,
		col:   1,
	}
	if strings.HasPrefix(src, utf8BOM) {
		l.pos = len(utf8BOM)
	}
	l.scanAll()
	return l.tokens
}

func (l *lexer) addError(span diag.Span, code, msg, suggestion string) {
	if l.diags != nil {
		l.diags.Add(span, code, msg, suggestion)
	}
}

func (l *lexer) makeSpan(startLine, startCol, startOffset, endOffset int) diag.Span {
	return diag.Span{
		File:      l.file,
		Line:      startLine,
		Col:       startCol,
		Offset:    startOffset,
		EndOffset: endOffset,
	}
}

func (l *lexer) emit(kind Kind, lexeme string, span diag.Span) {
	l.tokens = append(l.tokens, Token{Kind: kind, Lexeme: lexeme, Span: span})
	l.insertSemi = kind.triggersASI()
}

func (l *lexer) emitWithSuffix(kind Kind, lexeme, suffix string, span diag.Span) {
	l.tokens = append(l.tokens, Token{Kind: kind, Lexeme: lexeme, Suffix: suffix, Span: span})
	l.insertSemi = kind.triggersASI()
}

func (l *lexer) emitSemi(lexeme string, span diag.Span) {
	l.tokens = append(l.tokens, Token{Kind: Semi, Lexeme: lexeme, Span: span})
	l.insertSemi = false
}

func (l *lexer) peek(offset int) byte {
	idx := l.pos + offset
	if idx < 0 || idx >= len(l.src) {
		return 0
	}
	return l.src[idx]
}

func (l *lexer) consumeNewline() diag.Span {
	startLine, startCol, startOffset := l.line, l.col, l.pos
	if l.src[l.pos] == '\r' && l.peek(1) == '\n' {
		l.pos += 2
	} else {
		l.pos++
	}
	l.line++
	l.col = 1
	return l.makeSpan(startLine, startCol, startOffset, l.pos)
}

func (l *lexer) advanceRune() (rune, int) {
	r, size := utf8.DecodeRuneInString(l.src[l.pos:])
	l.pos += size
	l.col++
	return r, size
}

func (l *lexer) scanAll() {
	for l.pos < len(l.src) {
		ch := l.src[l.pos]

		// Horizontal whitespace.
		if ch == ' ' || ch == '\t' {
			l.pos++
			l.col++
			continue
		}

		// Line endings (\r\n, \n, or lone \r) trigger ASI when eligible.
		if ch == '\n' || ch == '\r' {
			nlSpan := l.consumeNewline()
			if l.insertSemi && l.parenDepth == 0 && l.bracketDepth == 0 {
				l.emitSemi("\n", nlSpan)
			}
			continue
		}

		// Comments.
		if ch == '/' && l.peek(1) == '/' {
			l.skipLineComment()
			continue
		}
		if ch == '/' && l.peek(1) == '*' {
			l.skipBlockComment()
			continue
		}

		// Identifiers and keywords.
		if isIdentStart(ch) {
			l.scanIdent()
			continue
		}

		// Numbers (integers and floats).
		if isDigit(ch) {
			l.scanNumber()
			continue
		}

		// String literals.
		if ch == '"' {
			l.scanString()
			continue
		}

		// Punctuation and operators.
		l.scanPunct()
	}

	if l.insertSemi && l.parenDepth == 0 && l.bracketDepth == 0 {
		eofSpan := l.makeSpan(l.line, l.col, l.pos, l.pos)
		l.emitSemi("", eofSpan)
	}
	eofSpan := l.makeSpan(l.line, l.col, l.pos, l.pos)
	l.tokens = append(l.tokens, Token{Kind: EOF, Lexeme: "", Span: eofSpan})
}

func (l *lexer) skipLineComment() {
	l.pos += 2
	l.col += 2
	for l.pos < len(l.src) {
		ch := l.src[l.pos]
		if ch == '\n' || ch == '\r' {
			return
		}
		l.advanceRune()
	}
}

func (l *lexer) skipBlockComment() {
	startLine, startCol, startOffset := l.line, l.col, l.pos
	l.pos += 2
	l.col += 2
	depth := 1
	sawNewline := false
	var nlSpan diag.Span

	for l.pos < len(l.src) && depth > 0 {
		ch := l.src[l.pos]
		if ch == '\n' || ch == '\r' {
			s := l.consumeNewline()
			if !sawNewline {
				sawNewline = true
				nlSpan = s
			}
			continue
		}
		if ch == '/' && l.peek(1) == '*' {
			depth++
			l.pos += 2
			l.col += 2
			continue
		}
		if ch == '*' && l.peek(1) == '/' {
			depth--
			l.pos += 2
			l.col += 2
			continue
		}
		l.advanceRune()
	}

	if depth > 0 {
		span := l.makeSpan(startLine, startCol, startOffset, l.pos)
		l.addError(span, "E1002", "unterminated block comment", "add a closing '*/' to match the opening '/*'")
		return
	}

	if sawNewline && l.insertSemi && l.parenDepth == 0 && l.bracketDepth == 0 {
		l.emitSemi("\n", nlSpan)
	}
}

func (l *lexer) scanIdent() {
	startLine, startCol, startOffset := l.line, l.col, l.pos
	for l.pos < len(l.src) && isIdentPart(l.src[l.pos]) {
		l.pos++
		l.col++
	}
	lexeme := l.src[startOffset:l.pos]
	span := l.makeSpan(startLine, startCol, startOffset, l.pos)
	l.emit(lookupIdent(lexeme), lexeme, span)
}

func (l *lexer) scanNumber() {
	startLine, startCol, startOffset := l.line, l.col, l.pos
	if l.src[l.pos] == '0' && (l.peek(1) == 'x' || l.peek(1) == 'X') {
		l.scanPrefixedInt(startLine, startCol, startOffset, 16)
		return
	}
	if l.src[l.pos] == '0' && (l.peek(1) == 'b' || l.peek(1) == 'B') {
		l.scanPrefixedInt(startLine, startCol, startOffset, 2)
		return
	}

	for l.pos < len(l.src) && (isDigit(l.src[l.pos]) || (l.src[l.pos] == '_' && isDigit(l.peek(1)))) {
		l.pos++
		l.col++
	}
	if l.pos < len(l.src) && l.src[l.pos] == '_' {
		for l.pos < len(l.src) && (isDigit(l.src[l.pos]) || l.src[l.pos] == '_') {
			l.pos++
			l.col++
		}
		lexeme := l.src[startOffset:l.pos]
		span := l.makeSpan(startLine, startCol, startOffset, l.pos)
		l.addError(
			span,
			"E1005",
			fmt.Sprintf("invalid underscore separator in integer literal %q", lexeme),
			"place single '_' separators only between digits",
		)
		l.emitWithSuffix(Int, lexeme, "", span)
		return
	}

	kind := Int

	// Only consume '.' as a decimal point when NOT followed by another '.'
	// (so '0..5' lexes as Int("0"), DotDot(".."), Int("5")) and followed by a digit.
	if l.pos < len(l.src) && l.src[l.pos] == '.' && l.peek(1) != '.' && isDigit(l.peek(1)) {
		kind = Float
		l.pos++
		l.col++
		for l.pos < len(l.src) && isDigit(l.src[l.pos]) {
			l.pos++
			l.col++
		}
	}

	// Optional exponent: [eE][+-]?[0-9]+
	if l.pos < len(l.src) && (l.src[l.pos] == 'e' || l.src[l.pos] == 'E') {
		expOff := 1
		if l.peek(expOff) == '+' || l.peek(expOff) == '-' {
			expOff++
		}
		if isDigit(l.peek(expOff)) {
			kind = Float
			l.pos += expOff
			l.col += expOff
			for l.pos < len(l.src) && isDigit(l.src[l.pos]) {
				l.pos++
				l.col++
			}
		}
	}

	lexeme := l.src[startOffset:l.pos]
	suffix := ""
	if l.pos < len(l.src) && isIdentStart(l.src[l.pos]) {
		sufLine, sufCol, sufOffset := l.line, l.col, l.pos
		for l.pos < len(l.src) && isIdentPart(l.src[l.pos]) {
			l.pos++
			l.col++
		}
		cand := l.src[sufOffset:l.pos]
		valid := isFloatSuffix(cand) || (kind == Int && isIntSuffix(cand))
		if valid {
			suffix = cand
		} else {
			sufSpan := l.makeSpan(sufLine, sufCol, sufOffset, l.pos)
			if kind == Float && isIntSuffix(cand) {
				l.addError(
					sufSpan,
					"E1005",
					fmt.Sprintf("invalid numeric literal suffix %q on float literal", cand),
					"float literals only support 'f32' or 'f64' suffixes",
				)
			} else {
				l.addError(
					sufSpan,
					"E1005",
					fmt.Sprintf("invalid numeric literal suffix %q", cand),
					"supported suffixes are i8, i16, i32, i64, u8, u16, u32, u64, f32, and f64",
				)
			}
		}
	}
	span := l.makeSpan(startLine, startCol, startOffset, l.pos)
	l.emitWithSuffix(kind, lexeme, suffix, span)
}

func (l *lexer) scanPrefixedInt(startLine, startCol, startOffset, base int) {
	baseName := "hexadecimal"
	digitDesc := "hex digits 0-9, a-f, A-F"
	if base == 2 {
		baseName = "binary"
		digitDesc = "binary digits 0-1"
	}

	// Consume "0x"/"0X" or "0b"/"0B".
	l.pos += 2
	l.col += 2

	hasDigit := false
	for l.pos < len(l.src) {
		ch := l.src[l.pos]
		if isBaseDigit(ch, base) {
			hasDigit = true
			l.pos++
			l.col++
			continue
		}
		if hasDigit && ch == '_' && isBaseDigit(l.peek(1), base) {
			l.pos++
			l.col++
			continue
		}
		break
	}

	badDigits := false
	if l.pos < len(l.src) && ((base == 2 && isDigit(l.src[l.pos])) || l.src[l.pos] == '_') {
		badDigits = true
		for l.pos < len(l.src) && (isDigit(l.src[l.pos]) || l.src[l.pos] == '_') {
			l.pos++
			l.col++
		}
	}

	if !hasDigit || badDigits {
		for l.pos < len(l.src) && isIdentPart(l.src[l.pos]) {
			l.pos++
			l.col++
		}
		lexeme := l.src[startOffset:l.pos]
		span := l.makeSpan(startLine, startCol, startOffset, l.pos)
		l.addError(
			span,
			"E1005",
			fmt.Sprintf("invalid %s integer literal %q", baseName, lexeme),
			fmt.Sprintf("follow the prefix with one or more %s", digitDesc),
		)
		l.emitWithSuffix(Int, lexeme, "", span)
		return
	}

	lexeme := l.src[startOffset:l.pos]
	suffix := ""
	if l.pos < len(l.src) && isIdentStart(l.src[l.pos]) {
		sufLine, sufCol, sufOffset := l.line, l.col, l.pos
		for l.pos < len(l.src) && isIdentPart(l.src[l.pos]) {
			l.pos++
			l.col++
		}
		cand := l.src[sufOffset:l.pos]
		if isIntSuffix(cand) {
			suffix = cand
		} else {
			sufSpan := l.makeSpan(sufLine, sufCol, sufOffset, l.pos)
			if isFloatSuffix(cand) {
				l.addError(
					sufSpan,
					"E1005",
					fmt.Sprintf("invalid numeric literal suffix %q on %s integer literal", cand, baseName),
					"hexadecimal and binary literals only support integer suffixes i8..i64 and u8..u64",
				)
			} else {
				l.addError(
					sufSpan,
					"E1005",
					fmt.Sprintf("invalid numeric literal suffix %q", cand),
					"supported integer suffixes are i8, i16, i32, i64, u8, u16, u32, and u64",
				)
			}
		}
	}

	span := l.makeSpan(startLine, startCol, startOffset, l.pos)
	l.emitWithSuffix(Int, lexeme, suffix, span)
}

func (l *lexer) scanString() {
	startLine, startCol, startOffset := l.line, l.col, l.pos
	l.pos++
	l.col++

	var buf strings.Builder
	for {
		if l.pos >= len(l.src) {
			span := l.makeSpan(startLine, startCol, startOffset, l.pos)
			l.addError(span, "E1001", "unterminated string literal", "add a closing '\"'")
			l.emit(Illegal, buf.String(), span)
			return
		}
		ch := l.src[l.pos]
		if ch == '\n' || ch == '\r' {
			span := l.makeSpan(startLine, startCol, startOffset, l.pos)
			l.addError(span, "E1001", "unterminated string literal", "add a closing '\"' before the end of the line")
			l.emit(Illegal, buf.String(), span)
			return
		}
		if ch == '"' {
			l.pos++
			l.col++
			span := l.makeSpan(startLine, startCol, startOffset, l.pos)
			l.emit(String, buf.String(), span)
			return
		}
		if ch == '\\' {
			escLine, escCol, escOffset := l.line, l.col, l.pos
			l.pos++
			l.col++
			if l.pos >= len(l.src) || l.src[l.pos] == '\n' || l.src[l.pos] == '\r' {
				span := l.makeSpan(startLine, startCol, startOffset, l.pos)
				l.addError(span, "E1001", "unterminated string literal", "add a closing '\"'")
				l.emit(Illegal, buf.String(), span)
				return
			}
			esc := l.src[l.pos]
			l.pos++
			l.col++
			switch esc {
			case '"':
				buf.WriteByte('"')
			case '\\':
				buf.WriteByte('\\')
			case 'n':
				buf.WriteByte('\n')
			case 'r':
				buf.WriteByte('\r')
			case 't':
				buf.WriteByte('\t')
			case '0':
				buf.WriteByte(0)
			default:
				escSpan := l.makeSpan(escLine, escCol, escOffset, l.pos)
				l.addError(
					escSpan,
					"E1003",
					fmt.Sprintf("invalid escape sequence '\\%c'", esc),
					`supported escapes are \", \\, \n, \r, \t, and \0`,
				)
			}
			continue
		}
		if ch < utf8.RuneSelf {
			buf.WriteByte(ch)
			l.pos++
			l.col++
		} else {
			rStart := l.pos
			_, size := l.advanceRune()
			buf.WriteString(l.src[rStart : rStart+size])
		}
	}
}

func (l *lexer) scanPunct() {
	startLine, startCol, startOffset := l.line, l.col, l.pos
	ch := l.src[l.pos]

	switch ch {
	case '(':
		l.pos++
		l.col++
		l.parenDepth++
		l.emit(LParen, "(", l.makeSpan(startLine, startCol, startOffset, l.pos))
	case ')':
		l.pos++
		l.col++
		if l.parenDepth > 0 {
			l.parenDepth--
		}
		l.emit(RParen, ")", l.makeSpan(startLine, startCol, startOffset, l.pos))
	case '{':
		l.pos++
		l.col++
		l.emit(LBrace, "{", l.makeSpan(startLine, startCol, startOffset, l.pos))
	case '}':
		l.pos++
		l.col++
		l.emit(RBrace, "}", l.makeSpan(startLine, startCol, startOffset, l.pos))
	case '[':
		l.pos++
		l.col++
		l.bracketDepth++
		l.emit(LBracket, "[", l.makeSpan(startLine, startCol, startOffset, l.pos))
	case ']':
		l.pos++
		l.col++
		if l.bracketDepth > 0 {
			l.bracketDepth--
		}
		l.emit(RBracket, "]", l.makeSpan(startLine, startCol, startOffset, l.pos))
	case '?':
		l.pos++
		l.col++
		l.emit(Question, "?", l.makeSpan(startLine, startCol, startOffset, l.pos))
	case ',':
		l.pos++
		l.col++
		l.emit(Comma, ",", l.makeSpan(startLine, startCol, startOffset, l.pos))
	case ':':
		l.pos++
		l.col++
		l.emit(Colon, ":", l.makeSpan(startLine, startCol, startOffset, l.pos))
	case ';':
		l.pos++
		l.col++
		l.emitSemi(";", l.makeSpan(startLine, startCol, startOffset, l.pos))
	case '+':
		l.pos++
		l.col++
		l.emit(Plus, "+", l.makeSpan(startLine, startCol, startOffset, l.pos))
	case '-':
		if l.peek(1) == '>' {
			l.pos += 2
			l.col += 2
			l.emit(Arrow, "->", l.makeSpan(startLine, startCol, startOffset, l.pos))
		} else {
			l.pos++
			l.col++
			l.emit(Minus, "-", l.makeSpan(startLine, startCol, startOffset, l.pos))
		}
	case '*':
		l.pos++
		l.col++
		l.emit(Star, "*", l.makeSpan(startLine, startCol, startOffset, l.pos))
	case '/':
		l.pos++
		l.col++
		l.emit(Slash, "/", l.makeSpan(startLine, startCol, startOffset, l.pos))
	case '%':
		l.pos++
		l.col++
		l.emit(Percent, "%", l.makeSpan(startLine, startCol, startOffset, l.pos))
	case '=':
		if l.peek(1) == '=' {
			l.pos += 2
			l.col += 2
			l.emit(EqEq, "==", l.makeSpan(startLine, startCol, startOffset, l.pos))
		} else if l.peek(1) == '>' {
			l.pos += 2
			l.col += 2
			l.emit(FatArrow, "=>", l.makeSpan(startLine, startCol, startOffset, l.pos))
		} else {
			l.pos++
			l.col++
			l.emit(Assign, "=", l.makeSpan(startLine, startCol, startOffset, l.pos))
		}
	case '!':
		if l.peek(1) == '=' {
			l.pos += 2
			l.col += 2
			l.emit(BangEq, "!=", l.makeSpan(startLine, startCol, startOffset, l.pos))
		} else {
			l.pos++
			l.col++
			span := l.makeSpan(startLine, startCol, startOffset, l.pos)
			l.addError(span, "E1004", "unexpected character '!'", "use 'not' for boolean negation or '!=' for inequality")
			l.emit(Illegal, "!", span)
		}
	case '<':
		if l.peek(1) == '=' {
			l.pos += 2
			l.col += 2
			l.emit(LtEq, "<=", l.makeSpan(startLine, startCol, startOffset, l.pos))
		} else if l.peek(1) == '<' {
			l.pos += 2
			l.col += 2
			l.emit(Shl, "<<", l.makeSpan(startLine, startCol, startOffset, l.pos))
		} else {
			l.pos++
			l.col++
			l.emit(Lt, "<", l.makeSpan(startLine, startCol, startOffset, l.pos))
		}
	case '>':
		if l.peek(1) == '=' {
			l.pos += 2
			l.col += 2
			l.emit(GtEq, ">=", l.makeSpan(startLine, startCol, startOffset, l.pos))
		} else {
			l.pos++
			l.col++
			l.emit(Gt, ">", l.makeSpan(startLine, startCol, startOffset, l.pos))
		}
	case '&':
		l.pos++
		l.col++
		l.emit(Amp, "&", l.makeSpan(startLine, startCol, startOffset, l.pos))
	case '|':
		l.pos++
		l.col++
		l.emit(Pipe, "|", l.makeSpan(startLine, startCol, startOffset, l.pos))
	case '^':
		l.pos++
		l.col++
		l.emit(Caret, "^", l.makeSpan(startLine, startCol, startOffset, l.pos))
	case '~':
		l.pos++
		l.col++
		l.emit(Tilde, "~", l.makeSpan(startLine, startCol, startOffset, l.pos))
	case '@':
		l.pos++
		l.col++
		l.emit(At, "@", l.makeSpan(startLine, startCol, startOffset, l.pos))
	case '.':
		if l.peek(1) == '.' {
			l.pos += 2
			l.col += 2
			l.emit(DotDot, "..", l.makeSpan(startLine, startCol, startOffset, l.pos))
		} else {
			l.pos++
			l.col++
			l.emit(Dot, ".", l.makeSpan(startLine, startCol, startOffset, l.pos))
		}
	default:
		r, size := l.advanceRune()
		lexeme := l.src[startOffset : startOffset+size]
		span := l.makeSpan(startLine, startCol, startOffset, l.pos)
		l.addError(span, "E1004", fmt.Sprintf("unexpected character %q", r), "remove or replace this character")
		l.emit(Illegal, lexeme, span)
	}
}

func isIdentStart(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_'
}

func isIdentPart(ch byte) bool {
	return isIdentStart(ch) || isDigit(ch)
}

func isDigit(ch byte) bool {
	return ch >= '0' && ch <= '9'
}

func isHexDigit(ch byte) bool {
	return isDigit(ch) || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')
}

func isBaseDigit(ch byte, base int) bool {
	if base == 16 {
		return isHexDigit(ch)
	}
	return ch == '0' || ch == '1'
}

func isIntSuffix(s string) bool {
	switch s {
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64":
		return true
	default:
		return false
	}
}

func isFloatSuffix(s string) bool {
	return s == "f32" || s == "f64"
}
