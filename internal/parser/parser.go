// Package parser implements a recursive-descent + Pratt parser for Kora v0.1.
package parser

import (
	"fmt"
	"strconv"

	"kora/internal/ast"
	"kora/internal/diag"
	"kora/internal/lexer"
)

const (
	precLowest int = iota
	precRange      // '..' (invalid outside for-range; used for clean error recovery)
	precOr         // or
	precAnd        // and
	precEq         // == !=
	precRel        // < <= > >=
	precAdd        // + -
	precMul        // * / %
	precAs         // as
	precUnary      // unary -, not
)

type parser struct {
	tokens  []lexer.Token
	pos     int
	prevTok lexer.Token
	hasPrev bool
	diags   *diag.Bag
}

// Parse lexes and parses a Kora source file into an *ast.Program, recording
// any syntax diagnostics in diags.
func Parse(file string, src string, diags *diag.Bag) *ast.Program {
	tokens := lexer.Tokenize(file, src, diags)
	p := &parser{
		tokens: tokens,
		diags:  diags,
	}
	return p.parseProgram()
}

func (p *parser) cur() lexer.Token {
	if p.pos >= len(p.tokens) {
		if len(p.tokens) == 0 {
			return lexer.Token{Kind: lexer.EOF}
		}
		return p.tokens[len(p.tokens)-1]
	}
	return p.tokens[p.pos]
}

func (p *parser) peek(offset int) lexer.Token {
	idx := p.pos + offset
	if idx < 0 || idx >= len(p.tokens) {
		if len(p.tokens) == 0 {
			return lexer.Token{Kind: lexer.EOF}
		}
		return p.tokens[len(p.tokens)-1]
	}
	return p.tokens[idx]
}

func (p *parser) advance() lexer.Token {
	tok := p.cur()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	if tok.Kind != lexer.Semi {
		p.prevTok = tok
		p.hasPrev = true
	}
	return tok
}

func (p *parser) error(span diag.Span, code, msg, suggestion string) {
	if p.diags != nil {
		p.diags.Add(span, code, msg, suggestion)
	}
}

func (p *parser) expect(kind lexer.Kind, code, msg, suggestion string) (lexer.Token, bool) {
	tok := p.cur()
	if tok.Kind == kind {
		return p.advance(), true
	}
	p.error(tok.Span, code, msg, suggestion)
	return tok, false
}

func (p *parser) skipSemis() {
	for p.cur().Kind == lexer.Semi {
		p.advance()
	}
}

func (p *parser) syncTopLevel() {
	for p.cur().Kind != lexer.EOF && p.cur().Kind != lexer.Fn {
		p.advance()
	}
}

func (p *parser) syncStmt() {
	for {
		switch p.cur().Kind {
		case lexer.EOF, lexer.RBrace, lexer.Fn:
			return
		case lexer.Semi:
			p.skipSemis()
			return
		default:
			p.advance()
		}
	}
}

func (p *parser) expectStmtEnd() {
	switch p.cur().Kind {
	case lexer.Semi:
		p.skipSemis()
	case lexer.RBrace, lexer.EOF:
		return
	default:
		tok := p.cur()
		p.error(
			tok.Span,
			"E1102",
			fmt.Sprintf("expected newline or ';' after statement, got %s", tok.Kind.String()),
			"add a newline or ';' between statements",
		)
		p.syncStmt()
	}
}

func mergeSpan(start, end diag.Span) diag.Span {
	out := start
	if end.EndOffset > out.EndOffset {
		out.EndOffset = end.EndOffset
	}
	if out.File == "" {
		out.File = end.File
	}
	return out
}

func (p *parser) parseProgram() *ast.Program {
	prog := &ast.Program{}
	for {
		p.skipSemis()
		if p.cur().Kind == lexer.EOF {
			break
		}
		if p.cur().Kind == lexer.Fn {
			if fn := p.parseFuncDecl(); fn != nil {
				prog.Funcs = append(prog.Funcs, fn)
			}
			continue
		}
		tok := p.cur()
		p.error(
			tok.Span,
			"E1101",
			fmt.Sprintf("expected top-level 'fn' declaration, got %s", tok.Kind.String()),
			"move statements inside a 'fn' declaration",
		)
		p.advance()
		p.syncTopLevel()
	}
	return prog
}

func (p *parser) parseFuncDecl() *ast.FuncDecl {
	fnTok := p.advance() // consume 'fn'

	nameTok, ok := p.expect(lexer.Ident, "E1102", "expected function name after 'fn'", "provide an identifier for the function name")
	if !ok {
		p.syncTopLevel()
		return nil
	}

	if _, ok := p.expect(lexer.LParen, "E1102", "expected '(' after function name", "add '()' after the function name"); !ok {
		p.syncTopLevel()
		return nil
	}

	var params []ast.Param
	if p.cur().Kind != lexer.RParen && p.cur().Kind != lexer.EOF {
		for {
			paramNameTok, ok := p.expect(lexer.Ident, "E1102", "expected parameter name", "declare parameters as 'name: type'")
			if !ok {
				break
			}
			if _, ok := p.expect(lexer.Colon, "E1102", "expected ':' after parameter name", "declare parameters as 'name: type'"); !ok {
				break
			}
			paramTypeTok, ok := p.expect(lexer.Ident, "E1102", "expected parameter type", "provide a type name such as i64, f64, bool, or str")
			if !ok {
				break
			}
			params = append(params, ast.Param{
				Name:     paramNameTok.Lexeme,
				TypeName: paramTypeTok.Lexeme,
				Span:     mergeSpan(paramNameTok.Span, paramTypeTok.Span),
			})
			if p.cur().Kind == lexer.Comma {
				p.advance()
				if p.cur().Kind == lexer.RParen {
					break
				}
				continue
			}
			break
		}
	}

	p.expect(lexer.RParen, "E1102", "expected ')' after parameter list", "add a closing ')'")

	retType := ""
	if p.cur().Kind == lexer.Arrow {
		p.advance()
		retTok, ok := p.expect(lexer.Ident, "E1102", "expected return type after '->'", "provide a return type such as i64, f64, bool, str, or void")
		if ok {
			retType = retTok.Lexeme
		}
	}

	body := p.expectBlock("function header")
	return &ast.FuncDecl{
		Name:       nameTok.Lexeme,
		Params:     params,
		ReturnType: retType,
		Body:       body,
		Span:       mergeSpan(fnTok.Span, body.Span),
	}
}

func (p *parser) expectBlock(headerName string) *ast.BlockStmt {
	// Case 1: ASI inserted a Semi (or explicit ';') before '{'.
	if p.cur().Kind == lexer.Semi && p.peek(1).Kind == lexer.LBrace {
		braceTok := p.peek(1)
		p.error(
			braceTok.Span,
			"E1103",
			fmt.Sprintf("opening '{' must be on the same line as %s", headerName),
			"place '{' on the same line as the header",
		)
		p.skipSemis()
		return p.parseBlock()
	}

	// Case 2: No Semi (e.g., after 'else'), but '{' is still on a subsequent line.
	if p.cur().Kind == lexer.LBrace {
		if p.hasPrev && p.cur().Span.Line > p.prevTok.Span.Line {
			p.error(
				p.cur().Span,
				"E1103",
				fmt.Sprintf("opening '{' must be on the same line as %s", headerName),
				"place '{' on the same line as the header",
			)
		}
		return p.parseBlock()
	}

	tok := p.cur()
	p.error(
		tok.Span,
		"E1102",
		fmt.Sprintf("expected '{' to start %s body, got %s", headerName, tok.Kind.String()),
		"place '{' on the same line as the header",
	)
	return &ast.BlockStmt{Span: tok.Span}
}

func (p *parser) parseBlock() *ast.BlockStmt {
	lbrace := p.advance() // consume '{'
	block := &ast.BlockStmt{Span: lbrace.Span}

	for {
		p.skipSemis()
		if p.cur().Kind == lexer.RBrace || p.cur().Kind == lexer.EOF {
			break
		}
		if stmt := p.parseStmt(); stmt != nil {
			block.Stmts = append(block.Stmts, stmt)
		}
	}

	if p.cur().Kind == lexer.RBrace {
		rbrace := p.advance()
		block.Span = mergeSpan(lbrace.Span, rbrace.Span)
	} else {
		p.error(p.cur().Span, "E1102", "expected '}' to close block", "add a closing '}'")
		block.Span = mergeSpan(lbrace.Span, p.cur().Span)
	}
	return block
}

func (p *parser) parseStmt() ast.Stmt {
	switch p.cur().Kind {
	case lexer.LBrace:
		return p.parseBlock()
	case lexer.Let:
		return p.parseLetStmt()
	case lexer.If:
		return p.parseIfStmt()
	case lexer.While:
		return p.parseWhileStmt()
	case lexer.For:
		return p.parseForStmt()
	case lexer.Return:
		return p.parseReturnStmt()
	case lexer.Break:
		tok := p.advance()
		p.expectStmtEnd()
		return &ast.BreakStmt{Span: tok.Span}
	case lexer.Continue:
		tok := p.advance()
		p.expectStmtEnd()
		return &ast.ContinueStmt{Span: tok.Span}
	case lexer.Else:
		tok := p.advance()
		p.error(
			tok.Span,
			"E1102",
			"unexpected 'else' without matching 'if'",
			"place 'else' on the same line as the closing '}' of the 'if' block",
		)
		if p.cur().Kind == lexer.If {
			_ = p.parseIfStmt()
		} else if p.cur().Kind == lexer.LBrace {
			_ = p.parseBlock()
		}
		return nil
	case lexer.Ident:
		if p.peek(1).Kind == lexer.Assign {
			return p.parseAssignStmt()
		}
		return p.parseExprStmt()
	default:
		return p.parseExprStmt()
	}
}

func (p *parser) parseLetStmt() *ast.LetStmt {
	letTok := p.advance() // consume 'let'

	mutable := false
	if p.cur().Kind == lexer.Mut {
		mutable = true
		p.advance()
	}

	nameTok, ok := p.expect(lexer.Ident, "E1102", "expected variable name in 'let' statement", "write 'let name = value'")
	if !ok {
		p.syncStmt()
		return nil
	}

	typeName := ""
	if p.cur().Kind == lexer.Colon {
		p.advance()
		typeTok, ok := p.expect(lexer.Ident, "E1102", "expected type name after ':'", "provide a type name such as i64, f64, bool, or str")
		if ok {
			typeName = typeTok.Lexeme
		}
	}

	if _, ok := p.expect(lexer.Assign, "E1102", "expected '=' in 'let' statement", "initialize the variable with '= <expr>'"); !ok {
		p.syncStmt()
		return nil
	}

	init := p.parseExpr(precLowest, false)
	span := letTok.Span
	if init != nil {
		span = mergeSpan(letTok.Span, init.NodeSpan())
	}
	p.expectStmtEnd()
	return &ast.LetStmt{
		Name:     nameTok.Lexeme,
		TypeName: typeName,
		Mutable:  mutable,
		Init:     init,
		Span:     span,
	}
}

func (p *parser) parseAssignStmt() *ast.AssignStmt {
	nameTok := p.advance() // consume ident
	p.advance()            // consume '='

	val := p.parseExpr(precLowest, false)
	span := nameTok.Span
	if val != nil {
		span = mergeSpan(nameTok.Span, val.NodeSpan())
	}
	p.expectStmtEnd()
	return &ast.AssignStmt{
		Name:  nameTok.Lexeme,
		Value: val,
		Span:  span,
	}
}

func (p *parser) parseIfStmt() *ast.IfStmt {
	ifTok := p.advance() // consume 'if'
	cond := p.parseExpr(precLowest, false)
	thenBlock := p.expectBlock("'if'")

	stmt := &ast.IfStmt{
		Cond: cond,
		Then: thenBlock,
		Span: mergeSpan(ifTok.Span, thenBlock.Span),
	}

	if p.cur().Kind == lexer.Else {
		p.advance() // consume 'else'
		if p.cur().Kind == lexer.If {
			elseIf := p.parseIfStmt()
			stmt.Else = elseIf
			stmt.Span = mergeSpan(ifTok.Span, elseIf.Span)
		} else {
			elseBlock := p.expectBlock("'else'")
			stmt.Else = elseBlock
			stmt.Span = mergeSpan(ifTok.Span, elseBlock.Span)
		}
	}

	return stmt
}

func (p *parser) parseWhileStmt() *ast.WhileStmt {
	whileTok := p.advance() // consume 'while'
	cond := p.parseExpr(precLowest, false)
	body := p.expectBlock("'while'")
	return &ast.WhileStmt{
		Cond: cond,
		Body: body,
		Span: mergeSpan(whileTok.Span, body.Span),
	}
}

func (p *parser) parseForStmt() *ast.ForStmt {
	forTok := p.advance() // consume 'for'

	varTok, ok := p.expect(lexer.Ident, "E1102", "expected loop variable name after 'for'", "write 'for i in start..end { ... }'")
	if !ok {
		p.syncStmt()
		return nil
	}

	if _, ok := p.expect(lexer.In, "E1102", "expected 'in' after loop variable", "write 'for i in start..end { ... }'"); !ok {
		p.syncStmt()
		return nil
	}

	startExpr := p.parseExpr(precLowest, true)
	if _, ok := p.expect(lexer.DotDot, "E1102", "expected '..' in 'for' range expression", "write 'for i in start..end { ... }'"); !ok {
		p.syncStmt()
		return nil
	}
	endExpr := p.parseExpr(precLowest, false)

	body := p.expectBlock("'for'")
	return &ast.ForStmt{
		Var:   varTok.Lexeme,
		Start: startExpr,
		End:   endExpr,
		Body:  body,
		Span:  mergeSpan(forTok.Span, body.Span),
	}
}

func (p *parser) parseReturnStmt() *ast.ReturnStmt {
	retTok := p.advance() // consume 'return'
	if p.cur().Kind == lexer.Semi || p.cur().Kind == lexer.RBrace || p.cur().Kind == lexer.EOF {
		p.skipSemis()
		return &ast.ReturnStmt{Span: retTok.Span}
	}
	val := p.parseExpr(precLowest, false)
	span := retTok.Span
	if val != nil {
		span = mergeSpan(retTok.Span, val.NodeSpan())
	}
	p.expectStmtEnd()
	return &ast.ReturnStmt{
		Value: val,
		Span:  span,
	}
}

func (p *parser) parseExprStmt() *ast.ExprStmt {
	val := p.parseExpr(precLowest, false)
	if val == nil {
		p.syncStmt()
		return nil
	}
	p.expectStmtEnd()
	return &ast.ExprStmt{
		Value: val,
		Span:  val.NodeSpan(),
	}
}

// --- Pratt Expression Parser ---

func infixPrec(kind lexer.Kind, stopAtRange bool) int {
	switch kind {
	case lexer.DotDot:
		if stopAtRange {
			return precLowest
		}
		return precRange
	case lexer.Or:
		return precOr
	case lexer.And:
		return precAnd
	case lexer.EqEq, lexer.BangEq:
		return precEq
	case lexer.Lt, lexer.LtEq, lexer.Gt, lexer.GtEq:
		return precRel
	case lexer.Plus, lexer.Minus:
		return precAdd
	case lexer.Star, lexer.Slash, lexer.Percent:
		return precMul
	case lexer.As:
		return precAs
	default:
		return precLowest
	}
}

func (p *parser) parseExpr(minPrec int, stopAtRange bool) ast.Expr {
	left := p.parsePrefix(stopAtRange)
	if left == nil {
		return nil
	}

	for {
		opTok := p.cur()
		prec := infixPrec(opTok.Kind, stopAtRange)
		if prec <= minPrec {
			break
		}

		if opTok.Kind == lexer.DotDot {
			p.advance() // consume '..'
			p.error(
				opTok.Span,
				"E1105",
				"'..' range syntax is only allowed in 'for' loops in v0.1",
				"use 'for i in start..end { ... }'",
			)
			_ = p.parseExpr(prec, stopAtRange)
			continue
		}

		if opTok.Kind == lexer.As {
			p.advance() // consume 'as'
			typeTok, ok := p.expect(lexer.Ident, "E1102", "expected type name after 'as'", "provide a target type such as i64, f64, or bool")
			if !ok {
				left = &ast.CastExpr{
					Value: left,
					Span:  mergeSpan(left.NodeSpan(), opTok.Span),
				}
				continue
			}
			left = &ast.CastExpr{
				Value:      left,
				TargetType: typeTok.Lexeme,
				Span:       mergeSpan(left.NodeSpan(), typeTok.Span),
			}
			continue
		}

		p.advance() // consume binary operator
		right := p.parseExpr(prec, stopAtRange)
		if right == nil {
			return left
		}
		left = &ast.BinaryExpr{
			Op:    opTok.Kind,
			Left:  left,
			Right: right,
			Span:  mergeSpan(left.NodeSpan(), right.NodeSpan()),
		}
	}

	return left
}

func (p *parser) parsePrefix(stopAtRange bool) ast.Expr {
	tok := p.cur()
	switch tok.Kind {
	case lexer.Int:
		p.advance()
		return &ast.IntLit{
			Raw:     tok.Lexeme,
			Negated: false,
			Span:    tok.Span,
		}
	case lexer.Float:
		p.advance()
		val, err := strconv.ParseFloat(tok.Lexeme, 64)
		if err != nil {
			p.error(
				tok.Span,
				"E1104",
				fmt.Sprintf("invalid float literal %q: %v", tok.Lexeme, err),
				"check the floating-point literal syntax",
			)
		}
		return &ast.FloatLit{
			Value: val,
			Raw:   tok.Lexeme,
			Span:  tok.Span,
		}
	case lexer.True:
		p.advance()
		return &ast.BoolLit{Value: true, Span: tok.Span}
	case lexer.False:
		p.advance()
		return &ast.BoolLit{Value: false, Span: tok.Span}
	case lexer.String:
		p.advance()
		return &ast.StringLit{Value: tok.Lexeme, Span: tok.Span}
	case lexer.Ident:
		p.advance()
		if p.cur().Kind == lexer.LParen {
			return p.parseCallArgs(tok)
		}
		return &ast.IdentExpr{Name: tok.Lexeme, Span: tok.Span}
	case lexer.Minus:
		p.advance()
		// Only fold unary '-' directly onto an immediate non-negated IntLit token
		// so INT64_MIN (-9223372036854775808) preserves its raw digits without overflow.
		if p.cur().Kind == lexer.Int {
			intTok := p.advance()
			return &ast.IntLit{
				Raw:     intTok.Lexeme,
				Negated: true,
				Span:    mergeSpan(tok.Span, intTok.Span),
			}
		}
		operand := p.parseExpr(precUnary, stopAtRange)
		if operand == nil {
			return nil
		}
		return &ast.UnaryExpr{
			Op:      lexer.Minus,
			Operand: operand,
			Span:    mergeSpan(tok.Span, operand.NodeSpan()),
		}
	case lexer.Not:
		p.advance()
		operand := p.parseExpr(precUnary, stopAtRange)
		if operand == nil {
			return nil
		}
		return &ast.UnaryExpr{
			Op:      lexer.Not,
			Operand: operand,
			Span:    mergeSpan(tok.Span, operand.NodeSpan()),
		}
	case lexer.LParen:
		p.advance()
		expr := p.parseExpr(precLowest, false)
		p.expect(lexer.RParen, "E1102", "expected ')' after parenthesized expression", "add a closing ')'")
		return expr
	case lexer.DotDot:
		p.advance()
		p.error(
			tok.Span,
			"E1105",
			"'..' range syntax is only allowed in 'for' loops in v0.1",
			"use 'for i in start..end { ... }'",
		)
		return p.parseExpr(precRange, stopAtRange)
	default:
		p.error(
			tok.Span,
			"E1102",
			fmt.Sprintf("expected expression, got %s", tok.Kind.String()),
			"provide a valid expression",
		)
		if tok.Kind != lexer.EOF && tok.Kind != lexer.Semi && tok.Kind != lexer.LBrace && tok.Kind != lexer.RBrace && tok.Kind != lexer.RParen {
			p.advance()
		}
		return nil
	}
}

func (p *parser) parseCallArgs(calleeTok lexer.Token) *ast.CallExpr {
	p.advance() // consume '('
	var args []ast.Expr
	if p.cur().Kind != lexer.RParen && p.cur().Kind != lexer.EOF {
		for {
			arg := p.parseExpr(precLowest, false)
			if arg != nil {
				args = append(args, arg)
			}
			if p.cur().Kind == lexer.Comma {
				p.advance()
				if p.cur().Kind == lexer.RParen {
					break
				}
				continue
			}
			break
		}
	}
	endTok, _ := p.expect(lexer.RParen, "E1102", "expected ')' after argument list", "add a closing ')'")
	return &ast.CallExpr{
		Callee: calleeTok.Lexeme,
		Args:   args,
		Span:   mergeSpan(calleeTok.Span, endTok.Span),
	}
}
