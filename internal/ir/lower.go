package ir

import (
	"fmt"
	"math"
	"strconv"

	"kora/internal/ast"
	"kora/internal/checker"
	"kora/internal/lexer"
	"kora/internal/types"
)

// Lower translates a type-checked AST program into a typed IR Module.
func Lower(prog *ast.Program, info *checker.Info) *Module {
	mod := &Module{}
	if prog == nil || info == nil {
		return mod
	}
	l := &lowerer{info: info}
	mod.Funcs = make([]*Function, 0, len(prog.Funcs))
	for _, fn := range prog.Funcs {
		if fn == nil {
			continue
		}
		mod.Funcs = append(mod.Funcs, l.lowerFunc(fn))
	}
	return mod
}

type lowerer struct {
	info   *checker.Info
	fn     *Function
	nextID TempID
	scopes []map[string]TempID
}

func (l *lowerer) pushScope() {
	l.scopes = append(l.scopes, make(map[string]TempID))
}

func (l *lowerer) popScope() {
	l.scopes = l.scopes[:len(l.scopes)-1]
}

func (l *lowerer) bind(name string, id TempID) {
	l.scopes[len(l.scopes)-1][name] = id
}

func (l *lowerer) lookup(name string) TempID {
	for i := len(l.scopes) - 1; i >= 0; i-- {
		if id, ok := l.scopes[i][name]; ok {
			return id
		}
	}
	panic(fmt.Sprintf("ir: unbound variable %q during lowering", name))
}

func (l *lowerer) allocID() TempID {
	l.nextID++
	return l.nextID
}

func (l *lowerer) newTemp(typ types.Kind) TempID {
	id := l.allocID()
	l.fn.Locals = append(l.fn.Locals, Local{
		ID:      id,
		Type:    typ,
		Mutable: true,
	})
	return id
}

func (l *lowerer) newLocal(name string, typ types.Kind, mutable bool) TempID {
	id := l.allocID()
	l.fn.Locals = append(l.fn.Locals, Local{
		ID:      id,
		Name:    name,
		Type:    typ,
		Mutable: mutable,
	})
	return id
}

func (l *lowerer) emit(block *Block, stmt Stmt) {
	block.Stmts = append(block.Stmts, stmt)
}

func (l *lowerer) lowerFunc(decl *ast.FuncDecl) *Function {
	retType := types.Void
	if sig, ok := l.info.Funcs[decl.Name]; ok {
		retType = sig.Return
	}
	fn := &Function{
		Name:   decl.Name,
		Params: make([]Param, 0, len(decl.Params)),
		Return: retType,
		Span:   decl.Span,
	}
	l.fn = fn
	l.nextID = 0
	l.scopes = nil
	l.pushScope()

	for i := range decl.Params {
		p := &decl.Params[i]
		pType := l.info.VarTypes[p]
		id := l.allocID()
		fn.Params = append(fn.Params, Param{
			ID:   id,
			Name: p.Name,
			Type: pType,
			Mode: PassRead,
		})
		l.bind(p.Name, id)
	}

	if decl.Body != nil {
		body := &Block{Span: decl.Body.Span}
		for _, stmt := range decl.Body.Stmts {
			l.lowerStmt(body, stmt)
		}
		fn.Body = body
	} else {
		fn.Body = &Block{Span: decl.Span}
	}

	l.popScope()
	l.fn = nil
	return fn
}

func (l *lowerer) lowerBlock(b *ast.BlockStmt) *Block {
	if b == nil {
		return &Block{}
	}
	out := &Block{Span: b.Span}
	l.pushScope()
	for _, stmt := range b.Stmts {
		l.lowerStmt(out, stmt)
	}
	l.popScope()
	return out
}

func (l *lowerer) lowerStmt(out *Block, stmt ast.Stmt) {
	if stmt == nil {
		return
	}
	switch s := stmt.(type) {
	case *ast.BlockStmt:
		l.emit(out, l.lowerBlock(s))

	case *ast.LetStmt:
		initT := l.lowerExpr(out, s.Init)
		varType := l.info.VarTypes[s]
		localID := l.newLocal(s.Name, varType, s.Mutable)
		l.bind(s.Name, localID)
		l.emit(out, &AssignStmt{
			Target: localID,
			Value: Value{
				Op:   OpCopy,
				Type: varType,
				Left: initT,
			},
			Span: s.Span,
		})

	case *ast.AssignStmt:
		valT := l.lowerExpr(out, s.Value)
		valType := l.info.ExprTypes[s.Value]
		targetID := l.lookup(s.Name)
		l.emit(out, &AssignStmt{
			Target: targetID,
			Value: Value{
				Op:   OpCopy,
				Type: valType,
				Left: valT,
			},
			Span: s.Span,
		})

	case *ast.IfStmt:
		condT := l.lowerExpr(out, s.Cond)
		thenBlock := l.lowerBlock(s.Then)
		var elseBlock *Block
		if s.Else != nil {
			switch e := s.Else.(type) {
			case *ast.BlockStmt:
				elseBlock = l.lowerBlock(e)
			case *ast.IfStmt:
				elseBlock = &Block{Span: e.Span}
				l.lowerStmt(elseBlock, e)
			default:
				elseBlock = &Block{Span: s.Else.NodeSpan()}
				l.lowerStmt(elseBlock, e)
			}
		}
		l.emit(out, &IfStmt{
			Cond: condT,
			Then: thenBlock,
			Else: elseBlock,
			Span: s.Span,
		})

	case *ast.WhileStmt:
		condBlock := &Block{Span: s.Cond.NodeSpan()}
		condT := l.lowerExpr(condBlock, s.Cond)
		body := l.lowerBlock(s.Body)
		l.emit(out, &WhileStmt{
			CondBlock: condBlock,
			Cond:      condT,
			Body:      body,
			Span:      s.Span,
		})

	case *ast.ForStmt:
		l.lowerFor(out, s)

	case *ast.BreakStmt:
		l.emit(out, &BreakStmt{Span: s.Span})

	case *ast.ContinueStmt:
		l.emit(out, &ContinueStmt{Span: s.Span})

	case *ast.ReturnStmt:
		if s.Value == nil {
			l.emit(out, &ReturnStmt{HasValue: false, Span: s.Span})
			return
		}
		valT := l.lowerExpr(out, s.Value)
		l.emit(out, &ReturnStmt{HasValue: true, Value: valT, Span: s.Span})

	case *ast.ExprStmt:
		if call, ok := s.Value.(*ast.CallExpr); ok {
			val := l.lowerCallValue(out, call)
			l.emit(out, &CallStmt{Value: val, Span: s.Span})
			return
		}
		_ = l.lowerExpr(out, s.Value)
	}
}

// lowerFor lowers `for i in start..end { body }` into:
//
//	startT = <start>
//	endT = <end>
//	condT = startT < endT
//	if condT {
//	    firstT = true
//	    trueT = true
//	    while trueT {
//	        if firstT {
//	            firstT = false
//	            iT = startT
//	        } else {
//	            oneT = 1
//	            lastT = endT - oneT
//	            doneT = iT == lastT
//	            if doneT { break }
//	            nextT = iT + oneT
//	            iT = nextT
//	        }
//	        <body>
//	    }
//	}
//
// This guarantees start and end are evaluated exactly once, zero iterations
// run when start >= end, continue inside body always advances i, and
// INT64_MIN..INT64_MAX never overflows.
func (l *lowerer) lowerFor(out *Block, s *ast.ForStmt) {
	span := s.Span
	startT := l.lowerExpr(out, s.Start)
	endT := l.lowerExpr(out, s.End)

	condT := l.newTemp(types.Bool)
	l.emit(out, &AssignStmt{
		Target: condT,
		Value: Value{
			Op:    OpLt,
			Type:  types.Bool,
			Left:  startT,
			Right: endT,
		},
		Span: span,
	})

	thenBlock := &Block{Span: span}

	firstT := l.newTemp(types.Bool)
	l.emit(thenBlock, &AssignStmt{
		Target: firstT,
		Value: Value{
			Op:      OpConstBool,
			Type:    types.Bool,
			BoolVal: true,
		},
		Span: span,
	})

	trueT := l.newTemp(types.Bool)
	l.emit(thenBlock, &AssignStmt{
		Target: trueT,
		Value: Value{
			Op:      OpConstBool,
			Type:    types.Bool,
			BoolVal: true,
		},
		Span: span,
	})

	loopVarType := l.info.VarTypes[s]
	if loopVarType == types.Unknown {
		loopVarType = types.I64
	}
	iT := l.newLocal(s.Var, loopVarType, false)

	headerThen := &Block{Span: span}
	l.emit(headerThen, &AssignStmt{
		Target: firstT,
		Value: Value{
			Op:      OpConstBool,
			Type:    types.Bool,
			BoolVal: false,
		},
		Span: span,
	})
	l.emit(headerThen, &AssignStmt{
		Target: iT,
		Value: Value{
			Op:   OpCopy,
			Type: loopVarType,
			Left: startT,
		},
		Span: span,
	})

	headerElse := &Block{Span: span}
	oneT := l.newTemp(types.I64)
	l.emit(headerElse, &AssignStmt{
		Target: oneT,
		Value: Value{
			Op:     OpConstInt,
			Type:   types.I64,
			IntVal: 1,
		},
		Span: span,
	})
	lastT := l.newTemp(types.I64)
	l.emit(headerElse, &AssignStmt{
		Target: lastT,
		Value: Value{
			Op:    OpSub,
			Type:  types.I64,
			Left:  endT,
			Right: oneT,
		},
		Span: span,
	})
	doneT := l.newTemp(types.Bool)
	l.emit(headerElse, &AssignStmt{
		Target: doneT,
		Value: Value{
			Op:    OpEq,
			Type:  types.Bool,
			Left:  iT,
			Right: lastT,
		},
		Span: span,
	})
	breakBlock := &Block{
		Stmts: []Stmt{&BreakStmt{Span: span}},
		Span:  span,
	}
	l.emit(headerElse, &IfStmt{
		Cond: doneT,
		Then: breakBlock,
		Span: span,
	})
	nextT := l.newTemp(types.I64)
	l.emit(headerElse, &AssignStmt{
		Target: nextT,
		Value: Value{
			Op:    OpAdd,
			Type:  types.I64,
			Left:  iT,
			Right: oneT,
		},
		Span: span,
	})
	l.emit(headerElse, &AssignStmt{
		Target: iT,
		Value: Value{
			Op:   OpCopy,
			Type: loopVarType,
			Left: nextT,
		},
		Span: span,
	})

	whileBody := &Block{Span: span}
	l.emit(whileBody, &IfStmt{
		Cond: firstT,
		Then: headerThen,
		Else: headerElse,
		Span: span,
	})

	l.pushScope()
	l.bind(s.Var, iT)
	if s.Body != nil {
		for _, stmt := range s.Body.Stmts {
			l.lowerStmt(whileBody, stmt)
		}
	}
	l.popScope()

	l.emit(thenBlock, &WhileStmt{
		CondBlock: &Block{Span: span},
		Cond:      trueT,
		Body:      whileBody,
		Span:      span,
	})

	l.emit(out, &IfStmt{
		Cond: condT,
		Then: thenBlock,
		Span: span,
	})
}

func (l *lowerer) lowerExpr(out *Block, expr ast.Expr) TempID {
	typ := l.info.ExprTypes[expr]
	switch e := expr.(type) {
	case *ast.IntLit:
		val := parseIntLit(e)
		t := l.newTemp(types.I64)
		l.emit(out, &AssignStmt{
			Target: t,
			Value: Value{
				Op:     OpConstInt,
				Type:   types.I64,
				IntVal: val,
			},
			Span: e.Span,
		})
		return t

	case *ast.FloatLit:
		t := l.newTemp(types.F64)
		l.emit(out, &AssignStmt{
			Target: t,
			Value: Value{
				Op:       OpConstFloat,
				Type:     types.F64,
				FloatVal: e.Value,
			},
			Span: e.Span,
		})
		return t

	case *ast.BoolLit:
		t := l.newTemp(types.Bool)
		l.emit(out, &AssignStmt{
			Target: t,
			Value: Value{
				Op:      OpConstBool,
				Type:    types.Bool,
				BoolVal: e.Value,
			},
			Span: e.Span,
		})
		return t

	case *ast.StringLit:
		t := l.newTemp(types.Str)
		l.emit(out, &AssignStmt{
			Target: t,
			Value: Value{
				Op:     OpConstStr,
				Type:   types.Str,
				StrVal: e.Value,
			},
			Span: e.Span,
		})
		return t

	case *ast.IdentExpr:
		return l.lookup(e.Name)

	case *ast.UnaryExpr:
		operandT := l.lowerExpr(out, e.Operand)
		var op Op
		switch e.Op {
		case lexer.Minus:
			op = OpNeg
		case lexer.Not:
			op = OpNot
		default:
			panic(fmt.Sprintf("ir: unsupported unary op %v", e.Op))
		}
		t := l.newTemp(typ)
		l.emit(out, &AssignStmt{
			Target: t,
			Value: Value{
				Op:   op,
				Type: typ,
				Left: operandT,
			},
			Span: e.Span,
		})
		return t

	case *ast.BinaryExpr:
		if e.Op == lexer.And {
			return l.lowerShortCircuitAnd(out, e)
		}
		if e.Op == lexer.Or {
			return l.lowerShortCircuitOr(out, e)
		}
		leftT := l.lowerExpr(out, e.Left)
		rightT := l.lowerExpr(out, e.Right)
		op := binaryOp(e.Op)
		t := l.newTemp(typ)
		l.emit(out, &AssignStmt{
			Target: t,
			Value: Value{
				Op:    op,
				Type:  typ,
				Left:  leftT,
				Right: rightT,
			},
			Span: e.Span,
		})
		return t

	case *ast.CastExpr:
		valT := l.lowerExpr(out, e.Value)
		srcType := l.info.ExprTypes[e.Value]
		t := l.newTemp(typ)
		l.emit(out, &AssignStmt{
			Target: t,
			Value: Value{
				Op:      OpCast,
				Type:    typ,
				SrcType: srcType,
				Left:    valT,
			},
			Span: e.Span,
		})
		return t

	case *ast.CallExpr:
		val := l.lowerCallValue(out, e)
		if val.Type == types.Void {
			l.emit(out, &CallStmt{Value: val, Span: e.Span})
			return 0
		}
		t := l.newTemp(val.Type)
		l.emit(out, &AssignStmt{
			Target: t,
			Value:  val,
			Span:   e.Span,
		})
		return t

	default:
		panic(fmt.Sprintf("ir: unsupported expression node %T", expr))
	}
}

func (l *lowerer) lowerShortCircuitAnd(out *Block, e *ast.BinaryExpr) TempID {
	lhsT := l.lowerExpr(out, e.Left)
	resT := l.newTemp(types.Bool)

	thenBlock := &Block{Span: e.Right.NodeSpan()}
	rhsT := l.lowerExpr(thenBlock, e.Right)
	l.emit(thenBlock, &AssignStmt{
		Target: resT,
		Value: Value{
			Op:   OpCopy,
			Type: types.Bool,
			Left: rhsT,
		},
		Span: e.Span,
	})

	elseBlock := &Block{Span: e.Span}
	l.emit(elseBlock, &AssignStmt{
		Target: resT,
		Value: Value{
			Op:      OpConstBool,
			Type:    types.Bool,
			BoolVal: false,
		},
		Span: e.Span,
	})

	l.emit(out, &IfStmt{
		Cond: lhsT,
		Then: thenBlock,
		Else: elseBlock,
		Span: e.Span,
	})
	return resT
}

func (l *lowerer) lowerShortCircuitOr(out *Block, e *ast.BinaryExpr) TempID {
	lhsT := l.lowerExpr(out, e.Left)
	resT := l.newTemp(types.Bool)

	thenBlock := &Block{Span: e.Span}
	l.emit(thenBlock, &AssignStmt{
		Target: resT,
		Value: Value{
			Op:      OpConstBool,
			Type:    types.Bool,
			BoolVal: true,
		},
		Span: e.Span,
	})

	elseBlock := &Block{Span: e.Right.NodeSpan()}
	rhsT := l.lowerExpr(elseBlock, e.Right)
	l.emit(elseBlock, &AssignStmt{
		Target: resT,
		Value: Value{
			Op:   OpCopy,
			Type: types.Bool,
			Left: rhsT,
		},
		Span: e.Span,
	})

	l.emit(out, &IfStmt{
		Cond: lhsT,
		Then: thenBlock,
		Else: elseBlock,
		Span: e.Span,
	})
	return resT
}

func (l *lowerer) lowerCallValue(out *Block, e *ast.CallExpr) Value {
	args := make([]TempID, len(e.Args))
	for i, arg := range e.Args {
		args[i] = l.lowerExpr(out, arg)
	}
	retType := l.info.ExprTypes[e]
	op := OpCall
	switch e.Callee {
	case "print":
		op = OpPrint
		retType = types.Void
	case "println":
		op = OpPrintln
		retType = types.Void
	}
	return Value{
		Op:     op,
		Type:   retType,
		Callee: e.Callee,
		Args:   args,
	}
}

func parseIntLit(e *ast.IntLit) int64 {
	u, err := strconv.ParseUint(e.Raw, 10, 64)
	if err != nil {
		panic(fmt.Sprintf("ir: invalid int literal %q: %v", e.Raw, err))
	}
	if e.Negated {
		if u == uint64(math.MaxInt64)+1 {
			return math.MinInt64
		}
		return -int64(u)
	}
	return int64(u)
}

func binaryOp(op lexer.Kind) Op {
	switch op {
	case lexer.Plus:
		return OpAdd
	case lexer.Minus:
		return OpSub
	case lexer.Star:
		return OpMul
	case lexer.Slash:
		return OpDiv
	case lexer.Percent:
		return OpMod
	case lexer.EqEq:
		return OpEq
	case lexer.BangEq:
		return OpNe
	case lexer.Lt:
		return OpLt
	case lexer.LtEq:
		return OpLe
	case lexer.Gt:
		return OpGt
	case lexer.GtEq:
		return OpGe
	default:
		panic(fmt.Sprintf("ir: unsupported binary op %v", op))
	}
}
