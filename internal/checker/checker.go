// Package checker performs semantic analysis and strict type checking for Kora v0.1.
package checker

import (
	"fmt"
	"math"
	"strconv"

	"kora/internal/ast"
	"kora/internal/diag"
	"kora/internal/lexer"
	"kora/internal/types"
)

// FuncSig describes a resolved top-level function signature.
type FuncSig struct {
	Name   string
	Params []types.Kind
	Return types.Kind
	Span   diag.Span
}

// Info holds resolved type information produced by Check.
// VarTypes maps *ast.Param, *ast.LetStmt, and *ast.ForStmt nodes to their types.
type Info struct {
	ExprTypes map[ast.Expr]types.Kind
	VarTypes  map[ast.Node]types.Kind
	Funcs     map[string]*FuncSig
}

type binding struct {
	name    string
	typ     types.Kind
	mutable bool
	node    ast.Node
	span    diag.Span
}

type scope struct {
	parent *scope
	vars   map[string]binding
}

func newScope(parent *scope) *scope {
	return &scope{
		parent: parent,
		vars:   make(map[string]binding),
	}
}

func (s *scope) lookup(name string) (binding, bool) {
	for cur := s; cur != nil; cur = cur.parent {
		if b, ok := cur.vars[name]; ok {
			return b, true
		}
	}
	return binding{}, false
}

type funcEntry struct {
	decl *ast.FuncDecl
	sig  *FuncSig
}

type checker struct {
	diags     *diag.Bag
	info      *Info
	scope     *scope
	curFunc   *FuncSig
	loopDepth int
}

// Check type-checks prog using a two-pass semantic check and records diagnostics in diags.
func Check(prog *ast.Program, diags *diag.Bag) *Info {
	info := &Info{
		ExprTypes: make(map[ast.Expr]types.Kind),
		VarTypes:  make(map[ast.Node]types.Kind),
		Funcs:     make(map[string]*FuncSig),
	}
	if prog == nil {
		return info
	}
	c := &checker{
		diags: diags,
		info:  info,
	}

	// Pass 1: collect top-level function signatures and validate main.
	entries := c.collectFuncs(prog)
	c.checkMain(prog)

	// Pass 2: check function bodies.
	for _, entry := range entries {
		c.checkFunc(entry.decl, entry.sig)
	}

	return info
}

func (c *checker) error(span diag.Span, code, msg, suggestion string) {
	if c.diags != nil {
		c.diags.Add(span, code, msg, suggestion)
	}
}

func isBuiltin(name string) bool {
	return name == "print" || name == "println"
}

func (c *checker) collectFuncs(prog *ast.Program) []funcEntry {
	entries := make([]funcEntry, 0, len(prog.Funcs))
	for _, fn := range prog.Funcs {
		if fn == nil {
			continue
		}
		if isBuiltin(fn.Name) {
			c.error(
				fn.Span,
				"E2002",
				fmt.Sprintf("cannot redefine builtin function '%s'", fn.Name),
				fmt.Sprintf("rename function '%s' to a non-builtin identifier", fn.Name),
			)
			continue
		}
		if _, exists := c.info.Funcs[fn.Name]; exists {
			c.error(
				fn.Span,
				"E2002",
				fmt.Sprintf("duplicate function declaration '%s'", fn.Name),
				fmt.Sprintf("rename or remove the duplicate definition of '%s'", fn.Name),
			)
			continue
		}

		paramTypes := make([]types.Kind, len(fn.Params))
		for i := range fn.Params {
			p := &fn.Params[i]
			k, ok := types.Lookup(p.TypeName)
			if !ok {
				c.error(
					p.Span,
					"E2003",
					fmt.Sprintf("unknown parameter type '%s'", p.TypeName),
					"use one of: i64, f64, bool, str",
				)
				paramTypes[i] = types.Unknown
			} else if k == types.Void {
				c.error(
					p.Span,
					"E2003",
					fmt.Sprintf("parameter '%s' cannot have type 'void'", p.Name),
					"use a value type: i64, f64, bool, or str",
				)
				paramTypes[i] = types.Unknown
			} else {
				paramTypes[i] = k
			}
			c.info.VarTypes[p] = paramTypes[i]
		}

		retType := types.Void
		if fn.ReturnType != "" {
			k, ok := types.Lookup(fn.ReturnType)
			if !ok {
				c.error(
					fn.Span,
					"E2003",
					fmt.Sprintf("unknown return type '%s'", fn.ReturnType),
					"use one of: i64, f64, bool, str, void",
				)
				retType = types.Unknown
			} else {
				retType = k
			}
		}

		sig := &FuncSig{
			Name:   fn.Name,
			Params: paramTypes,
			Return: retType,
			Span:   fn.Span,
		}
		c.info.Funcs[fn.Name] = sig
		entries = append(entries, funcEntry{decl: fn, sig: sig})
	}
	return entries
}

func (c *checker) checkMain(prog *ast.Program) {
	mainSig, ok := c.info.Funcs["main"]
	if !ok {
		span := diag.Span{Line: 1, Col: 1}
		if len(prog.Funcs) > 0 && prog.Funcs[0] != nil {
			span.File = prog.Funcs[0].Span.File
		}
		c.error(
			span,
			"E2011",
			"missing entry-point function 'main'",
			"define 'fn main() { ... }'",
		)
		return
	}
	if len(mainSig.Params) != 0 {
		c.error(
			mainSig.Span,
			"E2011",
			"function 'main' must not declare parameters",
			"change signature to 'fn main()'",
		)
	}
	if mainSig.Return != types.Void && mainSig.Return != types.Unknown {
		c.error(
			mainSig.Span,
			"E2011",
			fmt.Sprintf("function 'main' must have void return type, got '%s'", mainSig.Return.String()),
			"remove the return type annotation or use '-> void'",
		)
	}
}

func (c *checker) checkFunc(fn *ast.FuncDecl, sig *FuncSig) {
	prevFunc := c.curFunc
	prevScope := c.scope
	prevLoop := c.loopDepth

	c.curFunc = sig
	c.loopDepth = 0
	fnScope := newScope(nil)
	c.scope = fnScope

	for i := range fn.Params {
		p := &fn.Params[i]
		if _, dup := fnScope.vars[p.Name]; dup {
			c.error(
				p.Span,
				"E2002",
				fmt.Sprintf("duplicate parameter '%s' in function '%s'", p.Name, fn.Name),
				fmt.Sprintf("rename the duplicate parameter '%s'", p.Name),
			)
			continue
		}
		fnScope.vars[p.Name] = binding{
			name:    p.Name,
			typ:     sig.Params[i],
			mutable: false,
			node:    p,
			span:    p.Span,
		}
	}

	bodyReturns := false
	if fn.Body != nil {
		bodyReturns = c.checkBlock(fn.Body)
	}

	if sig.Return != types.Void && sig.Return != types.Unknown && !bodyReturns {
		c.error(
			fn.Span,
			"E2006",
			fmt.Sprintf("missing return statement in function '%s' returning '%s'", fn.Name, sig.Return.String()),
			fmt.Sprintf("ensure every control-flow path returns a '%s' value", sig.Return.String()),
		)
	}

	c.curFunc = prevFunc
	c.scope = prevScope
	c.loopDepth = prevLoop
}

func (c *checker) checkBlock(block *ast.BlockStmt) bool {
	if block == nil {
		return false
	}
	prev := c.scope
	c.scope = newScope(prev)
	defer func() { c.scope = prev }()
	return c.checkStmts(block.Stmts)
}

func (c *checker) checkStmts(stmts []ast.Stmt) bool {
	returns := false
	for _, stmt := range stmts {
		if c.checkStmt(stmt) {
			returns = true
		}
	}
	return returns
}

func (c *checker) checkStmt(stmt ast.Stmt) bool {
	if stmt == nil {
		return false
	}
	switch s := stmt.(type) {
	case *ast.BlockStmt:
		return c.checkBlock(s)

	case *ast.LetStmt:
		initType := c.checkExpr(s.Init)
		varType := types.Unknown
		if s.TypeName != "" {
			annotType, ok := types.Lookup(s.TypeName)
			if !ok {
				c.error(
					s.Span,
					"E2003",
					fmt.Sprintf("unknown variable type '%s'", s.TypeName),
					"use one of: i64, f64, bool, str",
				)
			} else if annotType == types.Void {
				c.error(
					s.Span,
					"E2003",
					fmt.Sprintf("variable '%s' cannot have type 'void'", s.Name),
					"use a value type: i64, f64, bool, or str",
				)
			} else {
				varType = annotType
				if initType != types.Unknown && initType != varType {
					c.error(
						s.Span,
						"E2004",
						fmt.Sprintf("cannot initialize variable '%s' of type '%s' with '%s'", s.Name, varType.String(), initType.String()),
						expectedMismatchSuggestion(varType, initType),
					)
				}
			}
		} else {
			if initType == types.Void {
				c.error(
					s.Span,
					"E2004",
					fmt.Sprintf("cannot bind 'void' expression to variable '%s'", s.Name),
					"call a function that returns a value",
				)
			} else {
				varType = initType
			}
		}
		if _, dup := c.scope.vars[s.Name]; dup {
			c.error(
				s.Span,
				"E2002",
				fmt.Sprintf("duplicate variable '%s' in the same scope", s.Name),
				fmt.Sprintf("choose a different name or shadow '%s' in an inner block", s.Name),
			)
		}
		c.scope.vars[s.Name] = binding{
			name:    s.Name,
			typ:     varType,
			mutable: s.Mutable,
			node:    s,
			span:    s.Span,
		}
		c.info.VarTypes[s] = varType
		return false

	case *ast.AssignStmt:
		valType := c.checkExpr(s.Value)
		b, ok := c.scope.lookup(s.Name)
		if !ok {
			c.error(
				s.Span,
				"E2001",
				fmt.Sprintf("undefined variable '%s'", s.Name),
				fmt.Sprintf("declare '%s' with 'let mut %s = ...' before assigning", s.Name, s.Name),
			)
			return false
		}
		if !b.mutable {
			suggestion := fmt.Sprintf("declare '%s' with 'let mut' if mutation is intended", s.Name)
			switch b.node.(type) {
			case *ast.ForStmt:
				suggestion = "for-loop variables are immutable; copy it to a 'let mut' variable instead"
			case *ast.Param:
				suggestion = "function parameters are immutable; copy it to a 'let mut' local variable instead"
			}
			c.error(
				s.Span,
				"E2008",
				fmt.Sprintf("cannot assign to immutable variable '%s'", s.Name),
				suggestion,
			)
		}
		if b.typ != types.Unknown && valType != types.Unknown && b.typ != valType {
			c.error(
				s.Span,
				"E2004",
				fmt.Sprintf("cannot assign '%s' value to variable '%s' of type '%s'", valType.String(), s.Name, b.typ.String()),
				expectedMismatchSuggestion(b.typ, valType),
			)
		}
		return false

	case *ast.IfStmt:
		condType := c.checkExpr(s.Cond)
		if condType != types.Unknown && condType != types.Bool {
			c.error(
				s.Cond.NodeSpan(),
				"E2004",
				fmt.Sprintf("if condition must be 'bool', got '%s'", condType.String()),
				"use a boolean expression or comparison",
			)
		}
		thenRet := c.checkBlock(s.Then)
		elseRet := false
		if s.Else != nil {
			elseRet = c.checkStmt(s.Else)
		}
		return s.Else != nil && thenRet && elseRet

	case *ast.WhileStmt:
		condType := c.checkExpr(s.Cond)
		if condType != types.Unknown && condType != types.Bool {
			c.error(
				s.Cond.NodeSpan(),
				"E2004",
				fmt.Sprintf("while condition must be 'bool', got '%s'", condType.String()),
				"use a boolean expression or comparison",
			)
		}
		c.loopDepth++
		c.checkBlock(s.Body)
		c.loopDepth--
		return false

	case *ast.ForStmt:
		startType := c.checkExpr(s.Start)
		if startType != types.Unknown && startType != types.I64 {
			c.error(
				s.Start.NodeSpan(),
				"E2004",
				fmt.Sprintf("for-loop start bound must be 'i64', got '%s'", startType.String()),
				expectedMismatchSuggestion(types.I64, startType),
			)
		}
		endType := c.checkExpr(s.End)
		if endType != types.Unknown && endType != types.I64 {
			c.error(
				s.End.NodeSpan(),
				"E2004",
				fmt.Sprintf("for-loop end bound must be 'i64', got '%s'", endType.String()),
				expectedMismatchSuggestion(types.I64, endType),
			)
		}
		prev := c.scope
		loopScope := newScope(prev)
		loopScope.vars[s.Var] = binding{
			name:    s.Var,
			typ:     types.I64,
			mutable: false,
			node:    s,
			span:    s.Span,
		}
		c.info.VarTypes[s] = types.I64
		c.scope = loopScope
		c.loopDepth++
		if s.Body != nil {
			c.checkStmts(s.Body.Stmts)
		}
		c.loopDepth--
		c.scope = prev
		return false

	case *ast.ReturnStmt:
		if s.Value == nil {
			if c.curFunc.Return != types.Void && c.curFunc.Return != types.Unknown {
				c.error(
					s.Span,
					"E2004",
					fmt.Sprintf("expected return value of type '%s'", c.curFunc.Return.String()),
					fmt.Sprintf("return a value of type '%s'", c.curFunc.Return.String()),
				)
			}
			return true
		}
		valType := c.checkExpr(s.Value)
		if c.curFunc.Return == types.Void {
			c.error(
				s.Span,
				"E2004",
				"void function cannot return a value",
				"use a bare 'return' or add a return type to the function signature",
			)
		} else if c.curFunc.Return != types.Unknown && valType != types.Unknown && valType != c.curFunc.Return {
			c.error(
				s.Span,
				"E2004",
				fmt.Sprintf("return type mismatch: expected '%s', got '%s'", c.curFunc.Return.String(), valType.String()),
				expectedMismatchSuggestion(c.curFunc.Return, valType),
			)
		}
		return true

	case *ast.BreakStmt:
		if c.loopDepth == 0 {
			c.error(s.Span, "E2007", "'break' statement outside loop", "move 'break' inside a 'while' or 'for' loop")
		}
		return false

	case *ast.ContinueStmt:
		if c.loopDepth == 0 {
			c.error(s.Span, "E2007", "'continue' statement outside loop", "move 'continue' inside a 'while' or 'for' loop")
		}
		return false

	case *ast.ExprStmt:
		c.checkExpr(s.Value)
		return false

	default:
		return false
	}
}

func (c *checker) checkExpr(expr ast.Expr) types.Kind {
	if expr == nil {
		return types.Unknown
	}
	typ := c.inferExpr(expr)
	c.info.ExprTypes[expr] = typ
	return typ
}

func (c *checker) inferExpr(expr ast.Expr) types.Kind {
	switch e := expr.(type) {
	case *ast.IntLit:
		maxMag := uint64(math.MaxInt64)
		if e.Negated {
			maxMag = uint64(math.MaxInt64) + 1
		}
		val, err := strconv.ParseUint(e.Raw, 10, 64)
		if err != nil || val > maxMag {
			c.error(
				e.Span,
				"E2009",
				"integer literal out of i64 range",
				"use a value between -9223372036854775808 and 9223372036854775807",
			)
			return types.Unknown
		}
		return types.I64

	case *ast.FloatLit:
		return types.F64

	case *ast.BoolLit:
		return types.Bool

	case *ast.StringLit:
		return types.Str

	case *ast.IdentExpr:
		b, ok := c.scope.lookup(e.Name)
		if !ok {
			c.error(
				e.Span,
				"E2001",
				fmt.Sprintf("undefined variable '%s'", e.Name),
				fmt.Sprintf("declare '%s' with 'let' before using it", e.Name),
			)
			return types.Unknown
		}
		return b.typ

	case *ast.UnaryExpr:
		opType := c.checkExpr(e.Operand)
		if opType == types.Unknown {
			return types.Unknown
		}
		switch e.Op {
		case lexer.Minus:
			if opType == types.I64 || opType == types.F64 {
				return opType
			}
			c.error(
				e.Span,
				"E2004",
				fmt.Sprintf("unary '-' requires 'i64' or 'f64', got '%s'", opType.String()),
				"apply unary '-' only to numeric values",
			)
			return types.Unknown
		case lexer.Not:
			if opType == types.Bool {
				return types.Bool
			}
			c.error(
				e.Span,
				"E2004",
				fmt.Sprintf("unary 'not' requires 'bool', got '%s'", opType.String()),
				"apply 'not' only to boolean expressions",
			)
			return types.Unknown
		default:
			return types.Unknown
		}

	case *ast.BinaryExpr:
		lt := c.checkExpr(e.Left)
		rt := c.checkExpr(e.Right)
		if lt == types.Unknown || rt == types.Unknown {
			return types.Unknown
		}
		return c.checkBinary(e, lt, rt)

	case *ast.CastExpr:
		srcType := c.checkExpr(e.Value)
		if e.TargetType == "" {
			return types.Unknown
		}
		dstType, ok := types.Lookup(e.TargetType)
		if !ok {
			c.error(
				e.Span,
				"E2003",
				fmt.Sprintf("unknown cast target type '%s'", e.TargetType),
				"use 'i64' or 'f64'",
			)
			return types.Unknown
		}
		if dstType == types.Void {
			c.error(
				e.Span,
				"E2003",
				"cannot cast expression to 'void'",
				"cast numeric values to 'i64' or 'f64'",
			)
			return types.Unknown
		}
		if srcType == types.Unknown {
			return dstType
		}
		if (srcType == types.I64 || srcType == types.F64) && (dstType == types.I64 || dstType == types.F64) {
			return dstType
		}
		c.error(
			e.Span,
			"E2005",
			fmt.Sprintf("cannot cast '%s' to '%s'", srcType.String(), dstType.String()),
			"only numeric casts between 'i64' and 'f64' are supported in v0.1",
		)
		return types.Unknown

	case *ast.CallExpr:
		argTypes := make([]types.Kind, len(e.Args))
		for i, arg := range e.Args {
			argTypes[i] = c.checkExpr(arg)
		}
		if isBuiltin(e.Callee) {
			if len(e.Args) != 1 {
				c.error(
					e.Span,
					"E2010",
					fmt.Sprintf("builtin '%s' expects exactly 1 argument, got %d", e.Callee, len(e.Args)),
					fmt.Sprintf("call '%s(expr)' with a single i64, f64, bool, or str argument", e.Callee),
				)
				return types.Void
			}
			if argTypes[0] == types.Void {
				c.error(
					e.Args[0].NodeSpan(),
					"E2004",
					fmt.Sprintf("builtin '%s' cannot accept a 'void' argument", e.Callee),
					"pass an i64, f64, bool, or str expression",
				)
			}
			return types.Void
		}

		sig, ok := c.info.Funcs[e.Callee]
		if !ok {
			c.error(
				e.Span,
				"E2001",
				fmt.Sprintf("undefined function '%s'", e.Callee),
				fmt.Sprintf("define 'fn %s(...)' before calling it", e.Callee),
			)
			return types.Unknown
		}
		if len(e.Args) != len(sig.Params) {
			c.error(
				e.Span,
				"E2010",
				fmt.Sprintf("function '%s' expects %d argument(s), got %d", e.Callee, len(sig.Params), len(e.Args)),
				fmt.Sprintf("pass exactly %d argument(s) to '%s'", len(sig.Params), e.Callee),
			)
			return sig.Return
		}
		for i, paramType := range sig.Params {
			if paramType != types.Unknown && argTypes[i] != types.Unknown && argTypes[i] != paramType {
				c.error(
					e.Args[i].NodeSpan(),
					"E2004",
					fmt.Sprintf("argument %d of '%s': expected '%s', got '%s'", i+1, e.Callee, paramType.String(), argTypes[i].String()),
					expectedMismatchSuggestion(paramType, argTypes[i]),
				)
			}
		}
		return sig.Return

	default:
		return types.Unknown
	}
}

func (c *checker) checkBinary(e *ast.BinaryExpr, lt, rt types.Kind) types.Kind {
	switch e.Op {
	case lexer.Plus, lexer.Minus, lexer.Star, lexer.Slash, lexer.Percent:
		if lt != rt {
			c.error(
				e.Span,
				"E2004",
				fmt.Sprintf("mismatched operand types for '%s': '%s' and '%s'", e.Op.String(), lt.String(), rt.String()),
				numericMismatchSuggestion(lt, rt),
			)
			return types.Unknown
		}
		if e.Op == lexer.Percent {
			if lt != types.I64 {
				c.error(
					e.Span,
					"E2012",
					fmt.Sprintf("operator '%%' is only supported for 'i64', got '%s'", lt.String()),
					"use 'i64' operands for modulo",
				)
				return types.Unknown
			}
			return types.I64
		}
		if lt == types.I64 || lt == types.F64 {
			return lt
		}
		suggestion := fmt.Sprintf("operator '%s' requires 'i64' or 'f64' operands", e.Op.String())
		if lt == types.Str {
			suggestion = "strings only support '==' and '!=' in v0.1"
		}
		c.error(
			e.Span,
			"E2012",
			fmt.Sprintf("operator '%s' is not supported for type '%s'", e.Op.String(), lt.String()),
			suggestion,
		)
		return types.Unknown

	case lexer.EqEq, lexer.BangEq:
		if lt != rt {
			c.error(
				e.Span,
				"E2004",
				fmt.Sprintf("mismatched operand types for '%s': '%s' and '%s'", e.Op.String(), lt.String(), rt.String()),
				numericMismatchSuggestion(lt, rt),
			)
			return types.Unknown
		}
		if lt == types.Void {
			c.error(
				e.Span,
				"E2004",
				fmt.Sprintf("cannot compare 'void' values with '%s'", e.Op.String()),
				"compare values of type i64, f64, bool, or str",
			)
			return types.Unknown
		}
		return types.Bool

	case lexer.Lt, lexer.LtEq, lexer.Gt, lexer.GtEq:
		if lt != rt {
			c.error(
				e.Span,
				"E2004",
				fmt.Sprintf("mismatched operand types for '%s': '%s' and '%s'", e.Op.String(), lt.String(), rt.String()),
				numericMismatchSuggestion(lt, rt),
			)
			return types.Unknown
		}
		if lt == types.I64 || lt == types.F64 {
			return types.Bool
		}
		suggestion := fmt.Sprintf("operator '%s' requires 'i64' or 'f64' operands", e.Op.String())
		if lt == types.Str {
			suggestion = "strings only support '==' and '!=' in v0.1"
		}
		c.error(
			e.Span,
			"E2012",
			fmt.Sprintf("operator '%s' is not supported for type '%s'", e.Op.String(), lt.String()),
			suggestion,
		)
		return types.Unknown

	case lexer.And, lexer.Or:
		if lt != types.Bool || rt != types.Bool {
			c.error(
				e.Span,
				"E2004",
				fmt.Sprintf("operator '%s' requires 'bool' operands, got '%s' and '%s'", e.Op.String(), lt.String(), rt.String()),
				"use boolean expressions with 'and' / 'or'",
			)
			return types.Unknown
		}
		return types.Bool

	default:
		return types.Unknown
	}
}

func numericMismatchSuggestion(left, right types.Kind) string {
	if (left == types.I64 && right == types.F64) || (left == types.F64 && right == types.I64) {
		return "convert operands explicitly with 'as f64' or 'as i64'"
	}
	return "ensure both operands have the same type"
}

func expectedMismatchSuggestion(expected, actual types.Kind) string {
	if expected == types.F64 && actual == types.I64 {
		return "convert explicitly with 'as f64'"
	}
	if expected == types.I64 && actual == types.F64 {
		return "convert explicitly with 'as i64'"
	}
	return fmt.Sprintf("provide a value of type '%s'", expected.String())
}
