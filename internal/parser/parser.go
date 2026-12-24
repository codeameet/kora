// Package parser implements a recursive-descent + Pratt parser for Kora v0.4.
package parser

import (
	"fmt"
	"path"
	"strconv"
	"strings"

	"kora/internal/ast"
	"kora/internal/diag"
	"kora/internal/lexer"
)

const (
	precLowest int = iota
	precRange      // '..' (only allowed in for-range and slice expressions)
	precOr         // or
	precAnd        // and
	precEq         // == !=
	precRel        // < <= > >=
	precBitOr      // |
	precBitXor     // ^
	precBitAnd     // &
	precShift      // << >>
	precAdd        // + -
	precMul        // * / %
	precAs         // as
	precUnary      // unary -, not, ~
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

func isTopLevelStart(k lexer.Kind) bool {
	return k == lexer.Import || k == lexer.Pub || k == lexer.Fn || k == lexer.Extern || k == lexer.At || k == lexer.Struct || k == lexer.Enum
}

func (p *parser) syncTopLevel() {
	for p.cur().Kind != lexer.EOF && !isTopLevelStart(p.cur().Kind) {
		p.advance()
	}
}

func (p *parser) syncStmt() {
	for {
		switch p.cur().Kind {
		case lexer.EOF, lexer.RBrace, lexer.Import, lexer.Pub, lexer.Fn, lexer.Extern, lexer.At, lexer.Struct, lexer.Enum:
			return
		case lexer.Semi:
			p.skipSemis()
			return
		default:
			p.advance()
		}
	}
}

func (p *parser) syncMember() {
	for p.cur().Kind != lexer.EOF && p.cur().Kind != lexer.Comma && p.cur().Kind != lexer.Semi && p.cur().Kind != lexer.RBrace {
		p.advance()
	}
	if p.cur().Kind == lexer.Comma {
		p.advance()
		p.skipSemis()
	} else if p.cur().Kind == lexer.Semi {
		p.skipSemis()
	}
}

func (p *parser) consumeMemberSeparator(itemDesc string) {
	switch p.cur().Kind {
	case lexer.Comma:
		p.advance()
		p.skipSemis()
	case lexer.Semi:
		p.skipSemis()
	case lexer.RBrace:
		return
	default:
		tok := p.cur()
		p.error(
			tok.Span,
			"E1102",
			fmt.Sprintf("expected ',' or newline after %s, got %s", itemDesc, tok.Kind.String()),
			"separate items with ',' or a newline",
		)
		p.syncMember()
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

func (p *parser) prevConsumedExplicitSemi(stmtStart int) bool {
	if p.pos <= stmtStart || p.pos > len(p.tokens) {
		return false
	}
	last := p.tokens[p.pos-1]
	return last.Kind == lexer.Semi && last.Lexeme == ";"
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

func isPostfixStart(k lexer.Kind) bool {
	return k == lexer.Dot || k == lexer.LBracket || k == lexer.LParen || k == lexer.Question
}

func isValidAssignTarget(e ast.Expr) bool {
	switch e.(type) {
	case *ast.IdentExpr, *ast.FieldExpr, *ast.IndexExpr:
		return true
	default:
		return false
	}
}

// --- Top-Level Declarations ---

func (p *parser) parseImportDecl() *ast.ImportDecl {
	impTok := p.advance() // consume 'import'
	pathTok, ok := p.expect(lexer.String, "E1102", "expected module path string after 'import'", "write imports as: import \"path/to/mod\"")
	if !ok {
		p.syncTopLevel()
		return nil
	}
	alias := path.Base(strings.ReplaceAll(pathTok.Lexeme, "\\", "/"))
	endSpan := pathTok.Span
	if p.cur().Kind == lexer.As {
		p.advance()
		aliasTok, aliasOK := p.expect(lexer.Ident, "E1102", "expected alias identifier after 'as'", "write imports as: import \"path/to/mod\" as alias")
		if aliasOK {
			alias = aliasTok.Lexeme
			endSpan = aliasTok.Span
		}
	}
	p.expectStmtEnd()
	return &ast.ImportDecl{
		Path:  pathTok.Lexeme,
		Alias: alias,
		Span:  mergeSpan(impTok.Span, endSpan),
	}
}

func (p *parser) parseProgram() *ast.Program {
	prog := &ast.Program{}
	seenNonImport := false
	for {
		p.skipSemis()
		if p.cur().Kind == lexer.EOF {
			return prog
		}

		if p.cur().Kind == lexer.Import {
			if seenNonImport {
				p.error(
					p.cur().Span,
					"E1102",
					"import declarations must appear at the top of the file before other declarations",
					"move 'import' statements to the top of the file",
				)
			}
			if imp := p.parseImportDecl(); imp != nil {
				prog.Imports = append(prog.Imports, imp)
			}
			continue
		}

		var attrs []ast.Attr
		var noHeap bool
		var isTest bool
		var attrSpan diag.Span
		if p.cur().Kind == lexer.At {
			attrs, noHeap, isTest, attrSpan = p.parseAttrs()
			p.skipSemis()
		}

		isPub := false
		var pubSpan diag.Span
		if p.cur().Kind == lexer.Pub {
			pubTok := p.advance()
			isPub = true
			pubSpan = pubTok.Span
		}

		seenNonImport = true

		switch p.cur().Kind {
		case lexer.Struct:
			if len(attrs) > 0 {
				p.error(
					attrs[0].Span,
					"E1102",
					fmt.Sprintf("attribute '@%s' is not allowed on 'struct' declarations", attrs[0].Name),
					"attributes are only supported on 'fn' and 'extern fn' declarations",
				)
			}
			if sd := p.parseStructDecl(); sd != nil {
				sd.Pub = isPub
				if isPub {
					sd.Span = mergeSpan(pubSpan, sd.Span)
				}
				prog.Structs = append(prog.Structs, sd)
			}
		case lexer.Enum:
			if len(attrs) > 0 {
				p.error(
					attrs[0].Span,
					"E1102",
					fmt.Sprintf("attribute '@%s' is not allowed on 'enum' declarations", attrs[0].Name),
					"attributes are only supported on 'fn' and 'extern fn' declarations",
				)
			}
			if ed := p.parseEnumDecl(); ed != nil {
				ed.Pub = isPub
				if isPub {
					ed.Span = mergeSpan(pubSpan, ed.Span)
				}
				prog.Enums = append(prog.Enums, ed)
			}
		case lexer.Extern:
			if isTest {
				p.error(
					attrs[0].Span,
					"E2020",
					"'@test' is only allowed on Kora 'fn' declarations",
					"remove '@test' from this 'extern fn' declaration",
				)
			}
			if ex := p.parseExternFuncDecl(attrs, noHeap, attrSpan); ex != nil {
				ex.Pub = isPub
				if isPub {
					ex.Span = mergeSpan(pubSpan, ex.Span)
				}
				prog.Externs = append(prog.Externs, ex)
			}
		case lexer.Fn:
			if fn := p.parseFuncDecl(attrs, noHeap, attrSpan); fn != nil {
				fn.Pub = isPub
				fn.IsTest = isTest
				for _, a := range attrs {
					if a.Name == "kernel" {
						fn.IsKernel = true
						fn.NoHeap = true
					}
				}
				if isPub {
					fn.Span = mergeSpan(pubSpan, fn.Span)
				}
				prog.Funcs = append(prog.Funcs, fn)
			}
		case lexer.EOF:
			if len(attrs) > 0 {
				p.error(
					attrs[len(attrs)-1].Span,
					"E1102",
					"expected 'fn' or 'extern fn' declaration after attribute",
					"place attributes immediately before a 'fn' or 'extern fn' declaration",
				)
			}
			return prog
		default:
			tok := p.cur()
			if len(attrs) > 0 {
				p.error(
					tok.Span,
					"E1102",
					fmt.Sprintf("expected 'fn' or 'extern fn' declaration after attribute, got %s", tok.Kind.String()),
					"place attributes immediately before a 'fn' or 'extern fn' declaration",
				)
			} else {
				p.error(
					tok.Span,
					"E1101",
					fmt.Sprintf("expected top-level 'import', 'fn', 'extern fn', 'struct', or 'enum' declaration, got %s", tok.Kind.String()),
					"move statements inside a 'fn' declaration",
				)
			}
			p.advance()
			p.syncTopLevel()
		}
	}
}

func (p *parser) parseAttrs() ([]ast.Attr, bool, bool, diag.Span) {
	var attrs []ast.Attr
	noHeap := false
	isTest := false
	isKernel := false
	var attrSpan diag.Span
	for p.cur().Kind == lexer.At {
		atTok := p.advance() // consume '@'
		nameTok, ok := p.expect(lexer.Ident, "E1102", "expected attribute name after '@'", "write attributes as '@no_heap', '@test', or '@kernel'")
		if !ok {
			p.skipSemis()
			continue
		}
		sp := mergeSpan(atTok.Span, nameTok.Span)
		attrs = append(attrs, ast.Attr{
			Name: nameTok.Lexeme,
			Span: sp,
		})
		switch nameTok.Lexeme {
		case "no_heap":
			if noHeap {
				p.error(
					sp,
					"E2020",
					"duplicate '@no_heap' attribute",
					"remove the redundant '@no_heap' attribute",
				)
			} else {
				noHeap = true
				attrSpan = sp
			}
		case "test":
			if isTest {
				p.error(
					sp,
					"E2020",
					"duplicate '@test' attribute",
					"remove the redundant '@test' attribute",
				)
			} else {
				isTest = true
				if attrSpan.Line == 0 {
					attrSpan = sp
				}
			}
		case "kernel":
			if isKernel {
				p.error(
					sp,
					"E2020",
					"duplicate '@kernel' attribute",
					"remove the redundant '@kernel' attribute",
				)
			} else {
				isKernel = true
				if attrSpan.Line == 0 {
					attrSpan = sp
				}
			}
		}
		p.skipSemis()
	}
	return attrs, noHeap, isTest, attrSpan
}

func (p *parser) parseStructDecl() *ast.StructDecl {
	kwTok := p.advance() // consume 'struct'

	nameTok, ok := p.expect(lexer.Ident, "E1102", "expected struct name after 'struct'", "provide an identifier for the struct name")
	if !ok {
		p.syncTopLevel()
		return nil
	}

	lbrace, ok := p.expectLBrace("struct header")
	if !ok {
		return nil
	}

	var fields []ast.StructField
	for {
		p.skipSemis()
		if p.cur().Kind == lexer.RBrace || p.cur().Kind == lexer.EOF {
			break
		}
		fieldNameTok, ok := p.expect(lexer.Ident, "E1102", "expected field name in struct declaration", "declare struct fields as 'name: Type'")
		if !ok {
			p.syncMember()
			continue
		}
		if _, ok := p.expect(lexer.Colon, "E1102", "expected ':' after struct field name", "declare struct fields as 'name: Type'"); !ok {
			p.syncMember()
			continue
		}
		fieldType := p.parseTypeExpr()
		endSpan := fieldNameTok.Span
		if fieldType != nil {
			endSpan = fieldType.NodeSpan()
		}
		fields = append(fields, ast.StructField{
			Name: fieldNameTok.Lexeme,
			Type: fieldType,
			Span: mergeSpan(fieldNameTok.Span, endSpan),
		})
		p.consumeMemberSeparator("struct field")
	}

	endTok, _ := p.expect(lexer.RBrace, "E1102", "expected '}' to close struct declaration", "add a closing '}'")
	endSpan := lbrace.Span
	if endTok.Span.EndOffset >= endSpan.EndOffset {
		endSpan = endTok.Span
	}
	return &ast.StructDecl{
		Name:   nameTok.Lexeme,
		Fields: fields,
		Span:   mergeSpan(kwTok.Span, endSpan),
	}
}

func (p *parser) parseEnumDecl() *ast.EnumDecl {
	kwTok := p.advance() // consume 'enum'

	nameTok, ok := p.expect(lexer.Ident, "E1102", "expected enum name after 'enum'", "provide an identifier for the enum name")
	if !ok {
		p.syncTopLevel()
		return nil
	}

	lbrace, ok := p.expectLBrace("enum header")
	if !ok {
		return nil
	}

	var variants []ast.EnumVariant
	for {
		p.skipSemis()
		if p.cur().Kind == lexer.RBrace || p.cur().Kind == lexer.EOF {
			break
		}
		varTok, ok := p.expect(lexer.Ident, "E1102", "expected variant name in enum declaration", "declare enum variants as 'Name' or 'Name(Type)'")
		if !ok {
			p.syncMember()
			continue
		}
		var payload ast.TypeExpr
		endSpan := varTok.Span
		if p.cur().Kind == lexer.LParen {
			p.advance() // consume '('
			if p.cur().Kind == lexer.RParen {
				p.error(
					p.cur().Span,
					"E1102",
					"enum variant payload cannot be empty",
					"omit '()' for a unit variant or provide a single payload type",
				)
				rp := p.advance()
				endSpan = rp.Span
			} else {
				payload = p.parseTypeExpr()
				if p.cur().Kind == lexer.Comma {
					p.error(
						p.cur().Span,
						"E1102",
						"enum variants support at most one payload type in v0.2",
						"wrap multiple fields in a struct type",
					)
					for p.cur().Kind != lexer.RParen && p.cur().Kind != lexer.EOF {
						p.advance()
					}
				}
				rp, ok := p.expect(lexer.RParen, "E1102", "expected ')' after enum variant payload type", "add a closing ')'")
				if ok {
					endSpan = rp.Span
				} else if payload != nil {
					endSpan = payload.NodeSpan()
				}
			}
		}
		variants = append(variants, ast.EnumVariant{
			Name:    varTok.Lexeme,
			Payload: payload,
			Span:    mergeSpan(varTok.Span, endSpan),
		})
		p.consumeMemberSeparator("enum variant")
	}

	endTok, _ := p.expect(lexer.RBrace, "E1102", "expected '}' to close enum declaration", "add a closing '}'")
	endSpan := lbrace.Span
	if endTok.Span.EndOffset >= endSpan.EndOffset {
		endSpan = endTok.Span
	}
	return &ast.EnumDecl{
		Name:     nameTok.Lexeme,
		Variants: variants,
		Span:     mergeSpan(kwTok.Span, endSpan),
	}
}

func (p *parser) parseFuncParams() ([]ast.Param, diag.Span, bool) {
	if _, ok := p.expect(lexer.LParen, "E1102", "expected '(' after function name", "add '()' after the function name"); !ok {
		return nil, diag.Span{}, false
	}

	var params []ast.Param
	if p.cur().Kind != lexer.RParen && p.cur().Kind != lexer.EOF {
		for {
			mode := ast.PassRead
			var startSpan diag.Span
			if p.cur().Kind == lexer.Mut || p.cur().Kind == lexer.Take {
				modTok := p.advance()
				startSpan = modTok.Span
				if modTok.Kind == lexer.Mut {
					mode = ast.PassMut
				} else {
					mode = ast.PassTake
				}
				if p.cur().Kind == lexer.Mut || p.cur().Kind == lexer.Take {
					dupTok := p.advance()
					p.error(
						mergeSpan(modTok.Span, dupTok.Span),
						"E1102",
						fmt.Sprintf("cannot combine parameter modifiers '%s' and '%s'", modTok.Kind.String(), dupTok.Kind.String()),
						"use at most one modifier: 'mut name: Type' or 'take name: Type'",
					)
					for p.cur().Kind == lexer.Mut || p.cur().Kind == lexer.Take {
						p.advance()
					}
				}
			}
			paramNameTok, ok := p.expect(lexer.Ident, "E1102", "expected parameter name", "declare parameters as 'name: Type', 'mut name: Type', or 'take name: Type'")
			if !ok {
				break
			}
			if mode == ast.PassRead {
				startSpan = paramNameTok.Span
			}
			if _, ok := p.expect(lexer.Colon, "E1102", "expected ':' after parameter name", "declare parameters as 'name: Type'"); !ok {
				break
			}
			paramType := p.parseTypeExpr()
			if paramType == nil {
				break
			}
			params = append(params, ast.Param{
				Name:    paramNameTok.Lexeme,
				Type:    paramType,
				Mode:    mode,
				Mutable: mode == ast.PassMut,
				Span:    mergeSpan(startSpan, paramType.NodeSpan()),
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

	rpTok, _ := p.expect(lexer.RParen, "E1102", "expected ')' after parameter list", "add a closing ')'")
	return params, rpTok.Span, true
}

func (p *parser) parseExternFuncDecl(attrs []ast.Attr, noHeap bool, attrSpan diag.Span) *ast.ExternFuncDecl {
	externTok := p.advance() // consume 'extern'
	startSpan := externTok.Span
	if len(attrs) > 0 {
		startSpan = attrs[0].Span
	}

	if _, ok := p.expect(lexer.Fn, "E1102", "expected 'fn' after 'extern'", "declare foreign functions as 'extern fn name(params...) -> RetType'"); !ok {
		p.syncTopLevel()
		return nil
	}

	nameTok, ok := p.expect(lexer.Ident, "E1102", "expected function name after 'extern fn'", "provide an identifier for the extern function name")
	if !ok {
		p.syncTopLevel()
		return nil
	}

	params, rpSpan, ok := p.parseFuncParams()
	if !ok {
		p.syncTopLevel()
		return nil
	}

	var retType ast.TypeExpr
	endSpan := rpSpan
	if p.cur().Kind == lexer.Arrow {
		p.advance()
		retType = p.parseTypeExpr()
		if retType != nil {
			endSpan = retType.NodeSpan()
		}
	}

	if p.cur().Kind == lexer.LBrace {
		p.error(
			p.cur().Span,
			"E1102",
			"extern function declaration cannot have a body",
			"remove the '{ ... }' body from the 'extern fn' declaration",
		)
		body := p.parseBlock()
		endSpan = body.Span
	} else {
		p.expectStmtEnd()
	}

	return &ast.ExternFuncDecl{
		Name:       nameTok.Lexeme,
		Params:     params,
		ReturnType: retType,
		Attrs:      attrs,
		NoHeap:     noHeap,
		AttrSpan:   attrSpan,
		Span:       mergeSpan(startSpan, endSpan),
	}
}

func (p *parser) parseFuncDecl(attrs []ast.Attr, noHeap bool, attrSpan diag.Span) *ast.FuncDecl {
	fnTok := p.advance() // consume 'fn'
	startSpan := fnTok.Span
	if len(attrs) > 0 {
		startSpan = attrs[0].Span
	}

	nameTok, ok := p.expect(lexer.Ident, "E1102", "expected function name after 'fn'", "provide an identifier for the function name")
	if !ok {
		p.syncTopLevel()
		return nil
	}

	params, _, ok := p.parseFuncParams()
	if !ok {
		p.syncTopLevel()
		return nil
	}

	var retType ast.TypeExpr
	if p.cur().Kind == lexer.Arrow {
		p.advance()
		retType = p.parseTypeExpr()
	}

	var requires []ast.Expr
	var ensures []ast.Expr
	for {
		if p.cur().Kind == lexer.Semi {
			next := p.peek(1)
			if next.Kind == lexer.Ident && (next.Lexeme == "requires" || next.Lexeme == "ensures") {
				p.advance()
			} else if next.Kind == lexer.LBrace {
				p.advance()
				break
			} else {
				break
			}
		}
		if p.cur().Kind == lexer.Ident && p.cur().Lexeme == "requires" {
			p.advance()
			if expr := p.parseExpr(precLowest, false, false); expr != nil {
				requires = append(requires, expr)
			}
			continue
		}
		if p.cur().Kind == lexer.Ident && p.cur().Lexeme == "ensures" {
			p.advance()
			if expr := p.parseExpr(precLowest, false, false); expr != nil {
				ensures = append(ensures, expr)
			}
			continue
		}
		break
	}

	var body *ast.BlockStmt
	if (len(requires) > 0 || len(ensures) > 0) && p.cur().Kind == lexer.LBrace {
		body = p.parseBlock()
	} else {
		body = p.expectBlock("function header")
	}
	return &ast.FuncDecl{
		Name:       nameTok.Lexeme,
		Params:     params,
		ReturnType: retType,
		Requires:   requires,
		Ensures:    ensures,
		Body:       body,
		Attrs:      attrs,
		NoHeap:     noHeap,
		AttrSpan:   attrSpan,
		Span:       mergeSpan(startSpan, body.Span),
	}
}

// --- Type Expressions ---

func (p *parser) parseTypeExpr() ast.TypeExpr {
	tok := p.cur()
	switch tok.Kind {
	case lexer.Ident:
		p.advance()
		if tok.Lexeme == "Task" && p.cur().Kind == lexer.Lt {
			p.advance() // consume '<'
			elemType := p.parseTypeExpr()
			endTok, ok := p.expect(lexer.Gt, "E1102", "expected '>' to close Task<T> type", "add a closing '>'")
			endSpan := tok.Span
			if ok {
				endSpan = endTok.Span
			} else if elemType != nil {
				endSpan = elemType.NodeSpan()
			}
			return &ast.TaskType{
				Elem: elemType,
				Span: mergeSpan(tok.Span, endSpan),
			}
		}
		if tok.Lexeme == "List" && p.cur().Kind == lexer.Lt {
			p.advance() // consume '<'
			elemType := p.parseTypeExpr()
			endTok, ok := p.expect(lexer.Gt, "E1102", "expected '>' to close List<T> type", "add a closing '>'")
			endSpan := tok.Span
			if ok {
				endSpan = endTok.Span
			} else if elemType != nil {
				endSpan = elemType.NodeSpan()
			}
			return &ast.ListType{
				Elem: elemType,
				Span: mergeSpan(tok.Span, endSpan),
			}
		}
		if tok.Lexeme == "Deque" && p.cur().Kind == lexer.Lt {
			p.advance() // consume '<'
			elemType := p.parseTypeExpr()
			endTok, ok := p.expect(lexer.Gt, "E1102", "expected '>' to close Deque<T> type", "add a closing '>'")
			endSpan := tok.Span
			if ok {
				endSpan = endTok.Span
			} else if elemType != nil {
				endSpan = elemType.NodeSpan()
			}
			return &ast.DequeType{
				Elem: elemType,
				Span: mergeSpan(tok.Span, endSpan),
			}
		}
		if tok.Lexeme == "Tensor" && p.cur().Kind == lexer.Lt {
			p.advance() // consume '<'
			elemType := p.parseTypeExpr()
			endTok, ok := p.expect(lexer.Gt, "E1102", "expected '>' to close Tensor<T> type", "add a closing '>'")
			endSpan := tok.Span
			if ok {
				endSpan = endTok.Span
			} else if elemType != nil {
				endSpan = elemType.NodeSpan()
			}
			return &ast.TensorType{
				Elem: elemType,
				Span: mergeSpan(tok.Span, endSpan),
			}
		}
		if tok.Lexeme == "Map" && p.cur().Kind == lexer.Lt {
			p.advance() // consume '<'
			keyType := p.parseTypeExpr()
			p.expect(lexer.Comma, "E1102", "expected ',' between Map<K, V> type arguments", "write 'Map<K, V>'")
			valType := p.parseTypeExpr()
			endTok, ok := p.expect(lexer.Gt, "E1102", "expected '>' to close Map<K, V> type", "add a closing '>'")
			endSpan := tok.Span
			if ok {
				endSpan = endTok.Span
			} else if valType != nil {
				endSpan = valType.NodeSpan()
			} else if keyType != nil {
				endSpan = keyType.NodeSpan()
			}
			return &ast.MapType{
				Key:  keyType,
				Val:  valType,
				Span: mergeSpan(tok.Span, endSpan),
			}
		}
		if tok.Lexeme == "Result" && p.cur().Kind == lexer.Lt {
			p.advance() // consume '<'
			okType := p.parseTypeExpr()
			p.expect(lexer.Comma, "E1102", "expected ',' between Result<T, E> type arguments", "write 'Result<T, E>'")
			errType := p.parseTypeExpr()
			endTok, ok := p.expect(lexer.Gt, "E1102", "expected '>' to close Result<T, E> type", "add a closing '>'")
			endSpan := tok.Span
			if ok {
				endSpan = endTok.Span
			} else if errType != nil {
				endSpan = errType.NodeSpan()
			} else if okType != nil {
				endSpan = okType.NodeSpan()
			}
			return &ast.ResultType{
				Ok:   okType,
				Err:  errType,
				Span: mergeSpan(tok.Span, endSpan),
			}
		}
		if p.cur().Kind == lexer.Dot && p.peek(1).Kind == lexer.Ident {
			p.advance() // consume '.'
			nameTok := p.advance()
			return &ast.NamedType{
				Module: tok.Lexeme,
				Name:   nameTok.Lexeme,
				Span:   mergeSpan(tok.Span, nameTok.Span),
			}
		}
		return &ast.NamedType{
			Name: tok.Lexeme,
			Span: tok.Span,
		}
	case lexer.LBracket:
		p.advance() // consume '['
		if p.cur().Kind == lexer.RBracket {
			p.advance() // consume ']'
			elem := p.parseTypeExpr()
			endSpan := tok.Span
			if elem != nil {
				endSpan = elem.NodeSpan()
			}
			return &ast.SliceType{
				Elem: elem,
				Span: mergeSpan(tok.Span, endSpan),
			}
		}
		elem := p.parseTypeExpr()
		p.expect(lexer.Semi, "E1102", "expected ';' before array length in '[T; N]'", "write array types as '[T; N]'")
		lenTok, lenOK := p.expect(lexer.Int, "E1102", "expected integer literal length in array type '[T; N]'", "provide a positive integer constant length")
		if lenOK && lenTok.Suffix != "" {
			p.error(
				lenTok.Span,
				"E1102",
				fmt.Sprintf("array length cannot have type suffix %q", lenTok.Suffix),
				"use an unsuffixed integer literal for array length",
			)
		}
		rbracket, _ := p.expect(lexer.RBracket, "E1102", "expected ']' to close array type '[T; N]'", "add a closing ']'")
		return &ast.ArrayType{
			Elem:   elem,
			LenRaw: lenTok.Lexeme,
			Span:   mergeSpan(tok.Span, rbracket.Span),
		}
	default:
		p.error(
			tok.Span,
			"E1102",
			fmt.Sprintf("expected type expression, got %s", tok.Kind.String()),
			"provide a type such as i32, f64, bool, str, [T; N], []T, List<T>, or Result<T, E>",
		)
		return nil
	}
}

// --- Blocks and Statements ---

func (p *parser) expectLBrace(headerName string) (lexer.Token, bool) {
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
		return p.advance(), true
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
		return p.advance(), true
	}

	tok := p.cur()
	p.error(
		tok.Span,
		"E1102",
		fmt.Sprintf("expected '{' to start %s body, got %s", headerName, tok.Kind.String()),
		"place '{' on the same line as the header",
	)
	return tok, false
}

func (p *parser) expectBlock(headerName string) *ast.BlockStmt {
	lbrace, ok := p.expectLBrace(headerName)
	if !ok {
		return &ast.BlockStmt{Span: lbrace.Span}
	}
	return p.parseBlockBody(lbrace)
}

func (p *parser) parseBlock() *ast.BlockStmt {
	lbrace := p.advance() // consume '{'
	return p.parseBlockBody(lbrace)
}

func (p *parser) parseBlockBody(lbrace lexer.Token) *ast.BlockStmt {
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

func (p *parser) parseMatchArmBlock() (*ast.BlockStmt, ast.Expr) {
	lbrace := p.advance() // consume '{'
	block := &ast.BlockStmt{Span: lbrace.Span}
	lastExplicitSemi := false

	for {
		p.skipSemis()
		if p.cur().Kind == lexer.RBrace || p.cur().Kind == lexer.EOF {
			break
		}
		stmtStart := p.pos
		if stmt := p.parseStmt(); stmt != nil {
			block.Stmts = append(block.Stmts, stmt)
			lastExplicitSemi = p.prevConsumedExplicitSemi(stmtStart)
		}
	}

	if p.cur().Kind == lexer.RBrace {
		rbrace := p.advance()
		block.Span = mergeSpan(lbrace.Span, rbrace.Span)
	} else {
		p.error(p.cur().Span, "E1102", "expected '}' to close match arm block", "add a closing '}'")
		block.Span = mergeSpan(lbrace.Span, p.cur().Span)
	}

	var tail ast.Expr
	if len(block.Stmts) > 0 && !lastExplicitSemi {
		if es, ok := block.Stmts[len(block.Stmts)-1].(*ast.ExprStmt); ok {
			tail = es.Value
			block.Stmts = block.Stmts[:len(block.Stmts)-1]
		}
	}
	return block, tail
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
	case lexer.Arena:
		return p.parseArenaStmt()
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
	default:
		return p.parseExprOrAssignStmt()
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

	var typeExpr ast.TypeExpr
	if p.cur().Kind == lexer.Colon {
		p.advance()
		typeExpr = p.parseTypeExpr()
	}

	if _, ok := p.expect(lexer.Assign, "E1102", "expected '=' in 'let' statement", "initialize the variable with '= <expr>'"); !ok {
		p.syncStmt()
		return nil
	}

	init := p.parseExpr(precLowest, false, true)
	span := letTok.Span
	if init != nil {
		span = mergeSpan(letTok.Span, init.NodeSpan())
	}
	p.expectStmtEnd()
	return &ast.LetStmt{
		Name:    nameTok.Lexeme,
		Type:    typeExpr,
		Mutable: mutable,
		Init:    init,
		Span:    span,
	}
}

func (p *parser) parseExprOrAssignStmt() ast.Stmt {
	expr := p.parseExpr(precLowest, false, true)
	if expr == nil {
		p.syncStmt()
		return nil
	}
	if p.cur().Kind == lexer.Assign {
		p.advance() // consume '='
		valid := isValidAssignTarget(expr)
		if !valid {
			p.error(
				expr.NodeSpan(),
				"E1106",
				"invalid assignment target",
				"assign to a variable, struct field, or array/slice element",
			)
		}
		val := p.parseExpr(precLowest, false, true)
		span := expr.NodeSpan()
		if val != nil {
			span = mergeSpan(expr.NodeSpan(), val.NodeSpan())
		}
		p.expectStmtEnd()
		if !valid {
			return nil
		}
		return &ast.AssignStmt{
			Target: expr,
			Value:  val,
			Span:   span,
		}
	}
	p.expectStmtEnd()
	return &ast.ExprStmt{
		Value: expr,
		Span:  expr.NodeSpan(),
	}
}

func (p *parser) parseIfStmt() *ast.IfStmt {
	ifTok := p.advance() // consume 'if'
	cond := p.parseExpr(precLowest, false, false)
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
	cond := p.parseExpr(precLowest, false, false)
	body := p.expectBlock("'while'")
	return &ast.WhileStmt{
		Cond: cond,
		Body: body,
		Span: mergeSpan(whileTok.Span, body.Span),
	}
}

func (p *parser) parseForStmt() *ast.ForStmt {
	forTok := p.advance() // consume 'for'

	var varTok lexer.Token
	if p.cur().Kind == lexer.Underscore {
		varTok = p.advance()
		varTok.Lexeme = "_"
	} else {
		var ok bool
		varTok, ok = p.expect(lexer.Ident, "E1102", "expected loop variable name or '_' after 'for'", "write 'for i in start..end { ... }'")
		if !ok {
			p.syncStmt()
			return nil
		}
	}

	if _, ok := p.expect(lexer.In, "E1102", "expected 'in' after loop variable", "write 'for i in start..end { ... }'"); !ok {
		p.syncStmt()
		return nil
	}

	startExpr := p.parseExpr(precLowest, true, false)
	if _, ok := p.expect(lexer.DotDot, "E1102", "expected '..' in 'for' range expression", "write 'for i in start..end { ... }'"); !ok {
		p.syncStmt()
		return nil
	}
	endExpr := p.parseExpr(precLowest, false, false)

	body := p.expectBlock("'for'")
	return &ast.ForStmt{
		Var:   varTok.Lexeme,
		Start: startExpr,
		End:   endExpr,
		Body:  body,
		Span:  mergeSpan(forTok.Span, body.Span),
	}
}

func (p *parser) parseArenaStmt() *ast.ArenaStmt {
	arenaTok := p.advance() // consume 'arena'
	pool := p.parseExpr(precLowest, false, false)
	body := p.expectBlock("'arena'")
	return &ast.ArenaStmt{
		Pool: pool,
		Body: body,
		Span: mergeSpan(arenaTok.Span, body.Span),
	}
}

func (p *parser) parseReturnStmt() *ast.ReturnStmt {
	retTok := p.advance() // consume 'return'
	if p.cur().Kind == lexer.Semi || p.cur().Kind == lexer.RBrace || p.cur().Kind == lexer.EOF {
		p.skipSemis()
		return &ast.ReturnStmt{Span: retTok.Span}
	}
	val := p.parseExpr(precLowest, false, true)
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
	case lexer.Pipe:
		return precBitOr
	case lexer.Caret:
		return precBitXor
	case lexer.Amp:
		return precBitAnd
	case lexer.Shl, lexer.Shr:
		return precShift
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

func (p *parser) curIsShr() bool {
	t0 := p.cur()
	if t0.Kind != lexer.Gt {
		return false
	}
	t1 := p.peek(1)
	return t1.Kind == lexer.Gt && t0.Span.EndOffset == t1.Span.Offset
}

func (p *parser) parseExpr(minPrec int, stopAtRange bool, allowStructLit bool) ast.Expr {
	left := p.parsePrefix(stopAtRange, allowStructLit)
	if left == nil {
		return nil
	}

	for {
		opTok := p.cur()
		isShr := p.curIsShr()
		opKind := opTok.Kind
		if isShr {
			opKind = lexer.Shr
		}
		prec := infixPrec(opKind, stopAtRange)
		if prec <= minPrec {
			break
		}

		if opKind == lexer.DotDot {
			p.advance() // consume '..'
			p.error(
				opTok.Span,
				"E1105",
				"'..' range syntax is only allowed in 'for' loops and slice expressions in v0.2",
				"use 'for i in start..end { ... }' or 'arr[start..end]'",
			)
			_ = p.parseExpr(prec, stopAtRange, allowStructLit)
			continue
		}

		if opKind == lexer.As {
			p.advance() // consume 'as'
			target := p.parseTypeExpr()
			span := mergeSpan(left.NodeSpan(), opTok.Span)
			if target != nil {
				span = mergeSpan(left.NodeSpan(), target.NodeSpan())
			}
			left = &ast.CastExpr{
				Value:  left,
				Target: target,
				Span:   span,
			}
			continue
		}

		if isShr {
			p.advance() // consume first '>'
			p.advance() // consume second '>'
		} else {
			p.advance() // consume binary operator
		}
		right := p.parseExpr(prec, stopAtRange, allowStructLit)
		if right == nil {
			return left
		}
		left = &ast.BinaryExpr{
			Op:    opKind,
			Left:  left,
			Right: right,
			Span:  mergeSpan(left.NodeSpan(), right.NodeSpan()),
		}
	}

	return left
}

func (p *parser) parsePrefix(stopAtRange bool, allowStructLit bool) ast.Expr {
	tok := p.cur()
	switch tok.Kind {
	case lexer.Minus:
		p.advance()
		// Fold unary '-' directly onto an immediate IntLit (unless followed by a
		// postfix operator) so INT64_MIN (-9223372036854775808) and INT8_MIN
		// (-128i8) preserve their raw digits and suffix without overflow.
		if p.cur().Kind == lexer.Int && !isPostfixStart(p.peek(1).Kind) {
			intTok := p.advance()
			return &ast.IntLit{
				Raw:     intTok.Lexeme,
				Negated: true,
				Suffix:  intTok.Suffix,
				Span:    mergeSpan(tok.Span, intTok.Span),
			}
		}
		operand := p.parseExpr(precUnary, stopAtRange, allowStructLit)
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
		operand := p.parseExpr(precUnary, stopAtRange, allowStructLit)
		if operand == nil {
			return nil
		}
		return &ast.UnaryExpr{
			Op:      lexer.Not,
			Operand: operand,
			Span:    mergeSpan(tok.Span, operand.NodeSpan()),
		}
	case lexer.Tilde:
		p.advance()
		operand := p.parseExpr(precUnary, stopAtRange, allowStructLit)
		if operand == nil {
			return nil
		}
		return &ast.UnaryExpr{
			Op:      lexer.Tilde,
			Operand: operand,
			Span:    mergeSpan(tok.Span, operand.NodeSpan()),
		}
	default:
		expr := p.parsePrimary(stopAtRange, allowStructLit)
		if expr == nil {
			return nil
		}
		return p.parsePostfix(expr)
	}
}

func (p *parser) parsePrimary(stopAtRange bool, allowStructLit bool) ast.Expr {
	tok := p.cur()
	switch tok.Kind {
	case lexer.Int:
		p.advance()
		return &ast.IntLit{
			Raw:     tok.Lexeme,
			Negated: false,
			Suffix:  tok.Suffix,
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
			Value:  val,
			Raw:    tok.Lexeme,
			Suffix: tok.Suffix,
			Span:   tok.Span,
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
		if tok.Lexeme == "List" && p.cur().Kind == lexer.Lt {
			return p.parseListNewExpr(tok)
		}
		if tok.Lexeme == "Deque" && p.cur().Kind == lexer.Lt {
			return p.parseDequeNewExpr(tok)
		}
		if tok.Lexeme == "Map" && p.cur().Kind == lexer.Lt {
			return p.parseMapNewExpr(tok)
		}
		if tok.Lexeme == "Tensor" && p.cur().Kind == lexer.Lt {
			return p.parseTensorNewExpr(tok)
		}
		if allowStructLit && p.cur().Kind == lexer.Dot && p.peek(1).Kind == lexer.Ident && p.peek(2).Kind == lexer.LBrace {
			p.advance() // consume '.'
			typeTok := p.advance()
			sl := p.parseStructLit(typeTok)
			sl.Module = tok.Lexeme
			sl.Span = mergeSpan(tok.Span, sl.Span)
			return sl
		}
		if allowStructLit && p.cur().Kind == lexer.LBrace {
			return p.parseStructLit(tok)
		}
		return &ast.IdentExpr{Name: tok.Lexeme, Span: tok.Span}
	case lexer.LBracket:
		return p.parseArrayLitOrRepeat()
	case lexer.Match:
		return p.parseMatchExpr()
	case lexer.Spawn:
		spawnTok := p.advance()
		expr := p.parseExpr(precUnary, false, true)
		call, ok := expr.(*ast.CallExpr)
		if !ok {
			p.error(spawnTok.Span, "E1102", "expected direct function call after 'spawn'", "write 'spawn worker(arg1, arg2)'")
			return nil
		}
		return &ast.SpawnExpr{
			Call: call,
			Span: mergeSpan(spawnTok.Span, call.Span),
		}
	case lexer.LParen:
		p.advance()
		expr := p.parseExpr(precLowest, false, true)
		p.expect(lexer.RParen, "E1102", "expected ')' after parenthesized expression", "add a closing ')'")
		return expr
	case lexer.DotDot:
		p.advance()
		p.error(
			tok.Span,
			"E1105",
			"'..' range syntax is only allowed in 'for' loops and slice expressions in v0.2",
			"use 'for i in start..end { ... }' or 'arr[start..end]'",
		)
		return p.parseExpr(precRange, stopAtRange, allowStructLit)
	default:
		p.error(
			tok.Span,
			"E1102",
			fmt.Sprintf("expected expression, got %s", tok.Kind.String()),
			"provide a valid expression",
		)
		if tok.Kind != lexer.EOF && tok.Kind != lexer.Semi && tok.Kind != lexer.LBrace && tok.Kind != lexer.RBrace && tok.Kind != lexer.RParen && tok.Kind != lexer.RBracket {
			p.advance()
		}
		return nil
	}
}

func (p *parser) parsePostfix(expr ast.Expr) ast.Expr {
	for {
		switch p.cur().Kind {
		case lexer.Dot:
			p.advance() // consume '.'
			nameTok, ok := p.expect(lexer.Ident, "E1102", "expected field or variant name after '.'", "provide an identifier after '.'")
			if !ok {
				return expr
			}
			if p.cur().Kind == lexer.LParen {
				args, endTok := p.parseArgList()
				expr = &ast.MemberCallExpr{
					Object: expr,
					Name:   nameTok.Lexeme,
					Args:   args,
					Span:   mergeSpan(expr.NodeSpan(), endTok.Span),
				}
			} else {
				expr = &ast.FieldExpr{
					Object: expr,
					Field:  nameTok.Lexeme,
					Span:   mergeSpan(expr.NodeSpan(), nameTok.Span),
				}
			}
		case lexer.LParen:
			args, endTok := p.parseArgList()
			if ident, ok := expr.(*ast.IdentExpr); ok {
				expr = &ast.CallExpr{
					Callee: ident.Name,
					Args:   args,
					Span:   mergeSpan(ident.Span, endTok.Span),
				}
			} else {
				p.error(
					expr.NodeSpan(),
					"E1102",
					"indirect function calls are not supported in v0.2",
					"call a named function or enum variant constructor directly",
				)
			}
		case lexer.LBracket:
			expr = p.parseIndexOrSlice(expr)
		case lexer.Question:
			qTok := p.advance()
			expr = &ast.TryExpr{
				Value: expr,
				Span:  mergeSpan(expr.NodeSpan(), qTok.Span),
			}
		default:
			return expr
		}
	}
}

func (p *parser) parseListNewExpr(listTok lexer.Token) ast.Expr {
	p.advance() // consume '<'
	elem := p.parseTypeExpr()
	gtTok, gtOK := p.expect(lexer.Gt, "E1102", "expected '>' to close List<T> constructor type", "write 'List<T>()'")
	endSpan := listTok.Span
	if gtOK {
		endSpan = gtTok.Span
	} else if elem != nil {
		endSpan = elem.NodeSpan()
	}
	if p.cur().Kind != lexer.LParen {
		tok := p.cur()
		p.error(
			tok.Span,
			"E1102",
			fmt.Sprintf("expected '()' after List<T> constructor, got %s", tok.Kind.String()),
			"write 'List<T>()' to construct an empty list",
		)
		return &ast.ListNewExpr{
			Elem: elem,
			Span: mergeSpan(listTok.Span, endSpan),
		}
	}
	args, rpTok := p.parseArgList()
	endSpan = rpTok.Span
	if len(args) > 0 {
		p.error(
			mergeSpan(args[0].NodeSpan(), args[len(args)-1].NodeSpan()),
			"E1102",
			"List<T>() constructor takes no arguments",
			"call 'List<T>()' with empty parentheses and append elements afterwards",
		)
	}
	return &ast.ListNewExpr{
		Elem: elem,
		Span: mergeSpan(listTok.Span, endSpan),
	}
}

func (p *parser) parseDequeNewExpr(tok lexer.Token) ast.Expr {
	p.advance() // consume '<'
	elem := p.parseTypeExpr()
	gtTok, gtOK := p.expect(lexer.Gt, "E1102", "expected '>' to close Deque<T> constructor type", "write 'Deque<T>()'")
	endSpan := tok.Span
	if gtOK {
		endSpan = gtTok.Span
	} else if elem != nil {
		endSpan = elem.NodeSpan()
	}
	if p.cur().Kind != lexer.LParen {
		p.error(p.cur().Span, "E1102", fmt.Sprintf("expected '()' after Deque<T> constructor, got %s", p.cur().Kind.String()), "write 'Deque<T>()' to construct an empty deque")
		return &ast.DequeNewExpr{Elem: elem, Span: mergeSpan(tok.Span, endSpan)}
	}
	args, rpTok := p.parseArgList()
	if len(args) > 0 {
		p.error(mergeSpan(args[0].NodeSpan(), args[len(args)-1].NodeSpan()), "E1102", "Deque<T>() constructor takes no arguments", "call 'Deque<T>()' with empty parentheses")
	}
	return &ast.DequeNewExpr{Elem: elem, Span: mergeSpan(tok.Span, rpTok.Span)}
}

func (p *parser) parseMapNewExpr(tok lexer.Token) ast.Expr {
	p.advance() // consume '<'
	key := p.parseTypeExpr()
	p.expect(lexer.Comma, "E1102", "expected ',' between Map<K, V> type arguments", "write 'Map<K, V>()'")
	val := p.parseTypeExpr()
	gtTok, gtOK := p.expect(lexer.Gt, "E1102", "expected '>' to close Map<K, V> constructor type", "write 'Map<K, V>()'")
	endSpan := tok.Span
	if gtOK {
		endSpan = gtTok.Span
	} else if val != nil {
		endSpan = val.NodeSpan()
	}
	if p.cur().Kind != lexer.LParen {
		p.error(p.cur().Span, "E1102", fmt.Sprintf("expected '()' after Map<K, V> constructor, got %s", p.cur().Kind.String()), "write 'Map<K, V>()' to construct an empty map")
		return &ast.MapNewExpr{Key: key, Val: val, Span: mergeSpan(tok.Span, endSpan)}
	}
	args, rpTok := p.parseArgList()
	if len(args) > 0 {
		p.error(mergeSpan(args[0].NodeSpan(), args[len(args)-1].NodeSpan()), "E1102", "Map<K, V>() constructor takes no arguments", "call 'Map<K, V>()' with empty parentheses")
	}
	return &ast.MapNewExpr{Key: key, Val: val, Span: mergeSpan(tok.Span, rpTok.Span)}
}

func (p *parser) parseTensorNewExpr(tok lexer.Token) ast.Expr {
	p.advance() // consume '<'
	elem := p.parseTypeExpr()
	gtTok, gtOK := p.expect(lexer.Gt, "E1102", "expected '>' to close Tensor<T> constructor type", "write 'Tensor<T>(rows, cols)'")
	endSpan := tok.Span
	if gtOK {
		endSpan = gtTok.Span
	} else if elem != nil {
		endSpan = elem.NodeSpan()
	}
	if p.cur().Kind != lexer.LParen {
		p.error(p.cur().Span, "E1102", fmt.Sprintf("expected '(rows, cols)' after Tensor<T> constructor, got %s", p.cur().Kind.String()), "write 'Tensor<T>(rows, cols)' to construct a zero-initialized tensor")
		return &ast.TensorNewExpr{Elem: elem, Span: mergeSpan(tok.Span, endSpan)}
	}
	args, rpTok := p.parseArgList()
	if len(args) != 2 {
		p.error(mergeSpan(tok.Span, rpTok.Span), "E1102", fmt.Sprintf("Tensor<T>(rows, cols) expects 2 arguments, got %d", len(args)), "pass rows and cols (use cols=1 for a 1D vector)")
	}
	var rows, cols ast.Expr
	if len(args) >= 1 {
		rows = args[0]
	}
	if len(args) >= 2 {
		cols = args[1]
	}
	return &ast.TensorNewExpr{Elem: elem, Rows: rows, Cols: cols, Span: mergeSpan(tok.Span, rpTok.Span)}
}

func (p *parser) parseArgList() ([]ast.Expr, lexer.Token) {
	p.advance() // consume '('
	var args []ast.Expr
	if p.cur().Kind != lexer.RParen && p.cur().Kind != lexer.EOF {
		for {
			arg := p.parseExpr(precLowest, false, true)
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
	return args, endTok
}

func (p *parser) parseIndexOrSlice(obj ast.Expr) ast.Expr {
	p.advance() // consume '['

	if p.cur().Kind == lexer.DotDot {
		ddTok := p.advance() // consume '..'
		if p.cur().Kind == lexer.RBracket {
			rbracket := p.advance()
			return &ast.SliceExpr{
				Object: obj,
				Span:   mergeSpan(obj.NodeSpan(), rbracket.Span),
			}
		}
		p.error(
			ddTok.Span,
			"E1102",
			"half-open slice '[..end]' is not supported in v0.2",
			"use '[start..end]' or '[..]'",
		)
		endExpr := p.parseExpr(precLowest, false, true)
		rbracket, _ := p.expect(lexer.RBracket, "E1102", "expected ']' after slice expression", "add a closing ']'")
		return &ast.SliceExpr{
			Object: obj,
			End:    endExpr,
			Span:   mergeSpan(obj.NodeSpan(), rbracket.Span),
		}
	}

	first := p.parseExpr(precLowest, true, true)
	if p.cur().Kind == lexer.DotDot {
		ddTok := p.advance() // consume '..'
		if p.cur().Kind == lexer.RBracket {
			rbracket := p.advance()
			p.error(
				ddTok.Span,
				"E1102",
				"half-open slice '[start..]' is not supported in v0.2",
				"use '[start..end]' or '[..]'",
			)
			return &ast.SliceExpr{
				Object: obj,
				Start:  first,
				Span:   mergeSpan(obj.NodeSpan(), rbracket.Span),
			}
		}
		second := p.parseExpr(precLowest, false, true)
		rbracket, _ := p.expect(lexer.RBracket, "E1102", "expected ']' after slice expression", "add a closing ']'")
		return &ast.SliceExpr{
			Object: obj,
			Start:  first,
			End:    second,
			Span:   mergeSpan(obj.NodeSpan(), rbracket.Span),
		}
	}

	rbracket, _ := p.expect(lexer.RBracket, "E1102", "expected ']' after index expression", "add a closing ']'")
	return &ast.IndexExpr{
		Object: obj,
		Index:  first,
		Span:   mergeSpan(obj.NodeSpan(), rbracket.Span),
	}
}

func (p *parser) parseArrayLitOrRepeat() ast.Expr {
	lbracket := p.advance() // consume '['

	if p.cur().Kind == lexer.RBracket {
		rbracket := p.advance()
		p.error(
			mergeSpan(lbracket.Span, rbracket.Span),
			"E1102",
			"empty array literal '[]' is not allowed",
			"provide at least one element '[e1, ...]' or use repeat syntax '[val; N]'",
		)
		return &ast.ArrayLit{
			Span: mergeSpan(lbracket.Span, rbracket.Span),
		}
	}

	first := p.parseExpr(precLowest, false, true)
	if p.cur().Kind == lexer.Semi {
		p.advance() // consume ';'
		countTok, countOK := p.expect(lexer.Int, "E1102", "expected integer repeat count after ';' in array literal", "write '[val; N]' with a positive integer literal N")
		if countOK && countTok.Suffix != "" {
			p.error(
				countTok.Span,
				"E1102",
				fmt.Sprintf("array repeat count cannot have type suffix %q", countTok.Suffix),
				"use an unsuffixed integer literal for the repeat count",
			)
		}
		rbracket, _ := p.expect(lexer.RBracket, "E1102", "expected ']' after array repeat literal", "add a closing ']'")
		return &ast.ArrayRepeatLit{
			Value:    first,
			CountRaw: countTok.Lexeme,
			Span:     mergeSpan(lbracket.Span, rbracket.Span),
		}
	}

	var elems []ast.Expr
	if first != nil {
		elems = append(elems, first)
	}
	for p.cur().Kind == lexer.Comma {
		p.advance()
		if p.cur().Kind == lexer.RBracket {
			break
		}
		elem := p.parseExpr(precLowest, false, true)
		if elem != nil {
			elems = append(elems, elem)
		}
	}
	rbracket, _ := p.expect(lexer.RBracket, "E1102", "expected ']' after array literal", "add a closing ']'")
	return &ast.ArrayLit{
		Elems: elems,
		Span:  mergeSpan(lbracket.Span, rbracket.Span),
	}
}

func (p *parser) parseStructLit(typeTok lexer.Token) *ast.StructLit {
	p.advance() // consume '{'
	var fields []ast.StructLitField
	for {
		p.skipSemis()
		if p.cur().Kind == lexer.RBrace || p.cur().Kind == lexer.EOF {
			break
		}
		fieldTok, ok := p.expect(lexer.Ident, "E1102", "expected field name in struct literal", "write struct literal fields as 'name: expr'")
		if !ok {
			p.syncMember()
			continue
		}
		if _, ok := p.expect(lexer.Colon, "E1102", "expected ':' after field name in struct literal", "write struct literal fields as 'name: expr'"); !ok {
			p.syncMember()
			continue
		}
		val := p.parseExpr(precLowest, false, true)
		endSpan := fieldTok.Span
		if val != nil {
			endSpan = val.NodeSpan()
		}
		fields = append(fields, ast.StructLitField{
			Name:  fieldTok.Lexeme,
			Value: val,
			Span:  mergeSpan(fieldTok.Span, endSpan),
		})
		p.consumeMemberSeparator("struct literal field")
	}
	rbrace, _ := p.expect(lexer.RBrace, "E1102", "expected '}' to close struct literal", "add a closing '}'")
	return &ast.StructLit{
		TypeName: typeTok.Lexeme,
		Fields:   fields,
		Span:     mergeSpan(typeTok.Span, rbrace.Span),
	}
}

// --- Match Expressions ---

func (p *parser) parseMatchExpr() *ast.MatchExpr {
	matchTok := p.advance() // consume 'match'
	subject := p.parseExpr(precLowest, false, false)

	lbrace, ok := p.expectLBrace("'match'")
	if !ok {
		return &ast.MatchExpr{
			Subject: subject,
			Span:    mergeSpan(matchTok.Span, lbrace.Span),
		}
	}

	var arms []ast.MatchArm
	for {
		p.skipSemis()
		if p.cur().Kind == lexer.RBrace || p.cur().Kind == lexer.EOF {
			break
		}
		pattern, patOK := p.parseMatchPattern()
		if !patOK {
			p.syncMember()
			continue
		}
		if _, ok := p.expect(lexer.FatArrow, "E1102", "expected '=>' after match pattern", "write match arms as 'pattern => expr'"); !ok {
			p.syncMember()
			continue
		}
		switch p.cur().Kind {
		case lexer.LBrace:
			block, tail := p.parseMatchArmBlock()
			arms = append(arms, ast.MatchArm{
				Pattern: pattern,
				Block:   block,
				Tail:    tail,
				Span:    mergeSpan(pattern.Span, block.Span),
			})
		case lexer.Return, lexer.Break, lexer.Continue:
			stmt := p.parseMatchArmControlStmt()
			block := &ast.BlockStmt{
				Stmts: []ast.Stmt{stmt},
				Span:  stmt.NodeSpan(),
			}
			arms = append(arms, ast.MatchArm{
				Pattern: pattern,
				Block:   block,
				Span:    mergeSpan(pattern.Span, block.Span),
			})
		default:
			val := p.parseExpr(precLowest, false, true)
			span := pattern.Span
			if val != nil {
				span = mergeSpan(pattern.Span, val.NodeSpan())
			}
			arms = append(arms, ast.MatchArm{
				Pattern: pattern,
				Value:   val,
				Span:    span,
			})
		}
		p.consumeMemberSeparator("match arm")
	}

	rbrace, _ := p.expect(lexer.RBrace, "E1102", "expected '}' to close match expression", "add a closing '}'")
	return &ast.MatchExpr{
		Subject: subject,
		Arms:    arms,
		Span:    mergeSpan(matchTok.Span, rbrace.Span),
	}
}

func (p *parser) parseMatchArmControlStmt() ast.Stmt {
	tok := p.advance()
	switch tok.Kind {
	case lexer.Break:
		return &ast.BreakStmt{Span: tok.Span}
	case lexer.Continue:
		return &ast.ContinueStmt{Span: tok.Span}
	case lexer.Return:
		if p.cur().Kind == lexer.Comma || p.cur().Kind == lexer.Semi || p.cur().Kind == lexer.RBrace || p.cur().Kind == lexer.EOF {
			return &ast.ReturnStmt{Span: tok.Span}
		}
		val := p.parseExpr(precLowest, false, true)
		span := tok.Span
		if val != nil {
			span = mergeSpan(tok.Span, val.NodeSpan())
		}
		return &ast.ReturnStmt{
			Value: val,
			Span:  span,
		}
	default:
		return nil
	}
}

func (p *parser) parseMatchPattern() (ast.MatchPattern, bool) {
	tok := p.cur()
	switch tok.Kind {
	case lexer.Underscore:
		p.advance()
		return ast.MatchPattern{
			Kind: ast.PatternWildcard,
			Span: tok.Span,
		}, true
	case lexer.True:
		p.advance()
		return ast.MatchPattern{
			Kind:    ast.PatternBool,
			BoolVal: true,
			Span:    tok.Span,
		}, true
	case lexer.False:
		p.advance()
		return ast.MatchPattern{
			Kind:    ast.PatternBool,
			BoolVal: false,
			Span:    tok.Span,
		}, true
	case lexer.Ident:
		if (tok.Lexeme == "Ok" || tok.Lexeme == "Err") && p.peek(1).Kind == lexer.LParen {
			p.advance() // consume 'Ok' or 'Err'
			kind := ast.PatternResultOk
			if tok.Lexeme == "Err" {
				kind = ast.PatternResultErr
			}
			binding, endSpan, ok := p.parsePatternBinding(tok.Lexeme)
			if !ok {
				return ast.MatchPattern{}, false
			}
			return ast.MatchPattern{
				Kind:    kind,
				Binding: binding,
				Span:    mergeSpan(tok.Span, endSpan),
			}, true
		}
		if p.peek(1).Kind == lexer.Dot {
			p.advance() // consume first ident (enum name or module alias)
			p.advance() // consume '.'
			secondTok, ok := p.expect(lexer.Ident, "E1102", "expected variant or enum name after '.' in match pattern", "write enum patterns as 'Enum.Variant', 'Enum.Variant(v)', or 'mod.Enum.Variant'")
			if !ok {
				return ast.MatchPattern{}, false
			}
			modName := ""
			enumName := tok.Lexeme
			varTok := secondTok
			if p.cur().Kind == lexer.Dot {
				p.advance() // consume second '.'
				vTok, vok := p.expect(lexer.Ident, "E1102", "expected variant name after '.' in match pattern", "write qualified enum patterns as 'mod.Enum.Variant' or 'mod.Enum.Variant(v)'")
				if !vok {
					return ast.MatchPattern{}, false
				}
				modName = tok.Lexeme
				enumName = secondTok.Lexeme
				varTok = vTok
			}
			binding := ""
			endSpan := varTok.Span
			if p.cur().Kind == lexer.LParen {
				var bindOK bool
				binding, endSpan, bindOK = p.parsePatternBinding(enumName + "." + varTok.Lexeme)
				if !bindOK {
					return ast.MatchPattern{}, false
				}
			}
			return ast.MatchPattern{
				Kind:     ast.PatternEnumVariant,
				Module:   modName,
				EnumName: enumName,
				Variant:  varTok.Lexeme,
				Binding:  binding,
				Span:     mergeSpan(tok.Span, endSpan),
			}, true
		}
		p.error(
			tok.Span,
			"E1102",
			fmt.Sprintf("invalid match pattern %q", tok.Lexeme),
			"use '_', 'true', 'false', 'Ok(v)', 'Err(e)', or 'Enum.Variant'",
		)
		return ast.MatchPattern{}, false
	default:
		p.error(
			tok.Span,
			"E1102",
			fmt.Sprintf("expected match pattern, got %s", tok.Kind.String()),
			"use '_', 'true', 'false', 'Ok(v)', 'Err(e)', or 'Enum.Variant'",
		)
		return ast.MatchPattern{}, false
	}
}

func (p *parser) parsePatternBinding(patName string) (string, diag.Span, bool) {
	p.advance() // consume '('
	binding := ""
	switch p.cur().Kind {
	case lexer.Ident:
		bindTok := p.advance()
		binding = bindTok.Lexeme
	case lexer.Underscore:
		p.advance()
	default:
		tok := p.cur()
		p.error(
			tok.Span,
			"E1102",
			fmt.Sprintf("expected binding name or '_' in pattern '%s(...)', got %s", patName, tok.Kind.String()),
			"provide a variable name or '_' inside the parentheses",
		)
		return "", tok.Span, false
	}
	if p.cur().Kind == lexer.Comma {
		p.error(
			p.cur().Span,
			"E1102",
			fmt.Sprintf("pattern '%s(...)' supports only a single binding in v0.2", patName),
			"bind a single variable name or '_'",
		)
		for p.cur().Kind != lexer.RParen && p.cur().Kind != lexer.EOF {
			p.advance()
		}
	}
	rp, ok := p.expect(lexer.RParen, "E1102", fmt.Sprintf("expected ')' to close pattern '%s(...)'", patName), "add a closing ')'")
	return binding, rp.Span, ok
}
