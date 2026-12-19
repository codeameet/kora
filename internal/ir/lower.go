package ir

import (
	"fmt"
	"math"
	"strconv"

	"kora/internal/ast"
	"kora/internal/checker"
	"kora/internal/diag"
	"kora/internal/lexer"
	"kora/internal/types"
)

// Lower translates a type-checked AST program into a typed IR Module.
func Lower(prog *ast.Program, info *checker.Info) *Module {
	mod := &Module{}
	if prog == nil || info == nil {
		return mod
	}
	mod.Registry = info.Registry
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

func (l *lowerer) tryLookup(name string) (TempID, bool) {
	for i := len(l.scopes) - 1; i >= 0; i-- {
		if id, ok := l.scopes[i][name]; ok {
			return id, true
		}
	}
	return 0, false
}

func (l *lowerer) hasLocal(name string) bool {
	_, ok := l.tryLookup(name)
	return ok
}

func (l *lowerer) lookup(name string) TempID {
	if id, ok := l.tryLookup(name); ok {
		return id
	}
	panic(fmt.Sprintf("ir: unbound variable %q during lowering", name))
}

func (l *lowerer) allocID() TempID {
	l.nextID++
	return l.nextID
}

func (l *lowerer) newTemp(typ *types.Type) TempID {
	id := l.allocID()
	l.fn.Locals = append(l.fn.Locals, Local{
		ID:      id,
		Type:    typ,
		Mutable: true,
	})
	return id
}

func (l *lowerer) newLocal(name string, typ *types.Type, mutable bool) TempID {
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
	retType := types.TypeVoid
	sig, hasSig := l.info.Funcs[decl.Name]
	if hasSig && sig.Return != nil {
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

	// Parameter scope (distinct from body scope so shadowing a parameter creates a new TempID).
	l.pushScope()
	for i := range decl.Params {
		p := &decl.Params[i]
		pType := l.info.VarTypes[p]
		mode := PassRead
		if hasSig && i < len(sig.ParamModes) && sig.ParamModes[i] {
			mode = PassMut
		}
		id := l.allocID()
		fn.Params = append(fn.Params, Param{
			ID:   id,
			Name: p.Name,
			Type: pType,
			Mode: mode,
		})
		l.bind(p.Name, id)
	}

	if decl.Body != nil {
		fn.Body = l.lowerBlock(decl.Body)
	} else {
		fn.Body = &Block{Span: decl.Span}
	}

	l.popScope()
	l.fn = nil
	return fn
}

func (l *lowerer) lowerBlock(b *ast.BlockStmt) *Block {
	blk, _ := l.lowerBlockFlow(b)
	return blk
}

func (l *lowerer) lowerBlockFlow(b *ast.BlockStmt) (*Block, bool) {
	if b == nil {
		return &Block{}, false
	}
	out := &Block{Span: b.Span}
	l.pushScope()
	diverged := false
	for _, stmt := range b.Stmts {
		if l.lowerStmt(out, stmt) {
			diverged = true
			break
		}
	}
	l.popScope()
	return out, diverged
}

func (l *lowerer) lowerStmt(out *Block, stmt ast.Stmt) bool {
	if stmt == nil {
		return false
	}
	switch s := stmt.(type) {
	case *ast.BlockStmt:
		blk, div := l.lowerBlockFlow(s)
		l.emit(out, blk)
		return div

	case *ast.LetStmt:
		varType := l.info.VarTypes[s]
		initT := l.lowerMaybeCoercedExpr(out, s.Init, varType)
		if initT == 0 || varType == nil || varType.Kind == types.Never || varType.Kind == types.Void || varType.Kind == types.Unknown {
			// Initializer diverged (e.g. Never match); stop lowering unreachable statements in this block.
			return true
		}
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
		return false

	case *ast.AssignStmt:
		place := l.lowerPlace(out, s.Target)
		valT := l.lowerExpr(out, s.Value)
		if valT == 0 {
			return true
		}
		if len(place.Steps) == 0 {
			valType := l.info.ExprTypes[s.Value]
			if valType == nil || valType.Kind == types.Unknown {
				valType = l.info.ExprTypes[s.Target]
			}
			l.emit(out, &AssignStmt{
				Target: place.Root,
				Value: Value{
					Op:   OpCopy,
					Type: valType,
					Left: valT,
				},
				Span: s.Span,
			})
			return false
		}
		l.emit(out, &AssignPlaceStmt{
			Target: place,
			Value:  valT,
			Span:   s.Span,
		})
		return false

	case *ast.IfStmt:
		condT := l.lowerExpr(out, s.Cond)
		if condT == 0 {
			return true
		}
		thenBlock, thenDiv := l.lowerBlockFlow(s.Then)
		var elseBlock *Block
		elseDiv := false
		if s.Else != nil {
			switch e := s.Else.(type) {
			case *ast.BlockStmt:
				elseBlock, elseDiv = l.lowerBlockFlow(e)
			case *ast.IfStmt:
				elseBlock = &Block{Span: e.Span}
				elseDiv = l.lowerStmt(elseBlock, e)
			default:
				elseBlock = &Block{Span: s.Else.NodeSpan()}
				elseDiv = l.lowerStmt(elseBlock, e)
			}
		}
		l.emit(out, &IfStmt{
			Cond: condT,
			Then: thenBlock,
			Else: elseBlock,
			Span: s.Span,
		})
		return s.Else != nil && thenDiv && elseDiv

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
		return false

	case *ast.ForStmt:
		l.lowerFor(out, s)
		return false

	case *ast.BreakStmt:
		l.emit(out, &BreakStmt{Span: s.Span})
		return true

	case *ast.ContinueStmt:
		l.emit(out, &ContinueStmt{Span: s.Span})
		return true

	case *ast.ReturnStmt:
		if s.Value == nil {
			l.emit(out, &ReturnStmt{HasValue: false, Span: s.Span})
			return true
		}
		valT := l.lowerExpr(out, s.Value)
		if valT == 0 {
			return true
		}
		l.emit(out, &ReturnStmt{HasValue: true, Value: valT, Span: s.Span})
		return true

	case *ast.ExprStmt:
		if call, ok := s.Value.(*ast.CallExpr); ok && call.Callee != "Ok" && call.Callee != "Err" {
			val := l.lowerCallValue(out, call)
			l.emit(out, &CallStmt{Value: val, Span: s.Span})
			return false
		}
		t := l.lowerExpr(out, s.Value)
		et := l.info.ExprTypes[s.Value]
		return et != nil && et.Kind == types.Never && t == 0
	}
	return false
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

	condT := l.newTemp(types.TypeBool)
	l.emit(out, &AssignStmt{
		Target: condT,
		Value: Value{
			Op:    OpLt,
			Type:  types.TypeBool,
			Left:  startT,
			Right: endT,
		},
		Span: span,
	})

	thenBlock := &Block{Span: span}

	firstT := l.newTemp(types.TypeBool)
	l.emit(thenBlock, &AssignStmt{
		Target: firstT,
		Value: Value{
			Op:      OpConstBool,
			Type:    types.TypeBool,
			BoolVal: true,
		},
		Span: span,
	})

	trueT := l.newTemp(types.TypeBool)
	l.emit(thenBlock, &AssignStmt{
		Target: trueT,
		Value: Value{
			Op:      OpConstBool,
			Type:    types.TypeBool,
			BoolVal: true,
		},
		Span: span,
	})

	loopVarType := l.info.VarTypes[s]
	if loopVarType == nil || loopVarType.Kind == types.Unknown {
		loopVarType = types.TypeI64
	}
	iT := l.newLocal(s.Var, loopVarType, false)

	headerThen := &Block{Span: span}
	l.emit(headerThen, &AssignStmt{
		Target: firstT,
		Value: Value{
			Op:      OpConstBool,
			Type:    types.TypeBool,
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
	oneT := l.newTemp(types.TypeI64)
	l.emit(headerElse, &AssignStmt{
		Target: oneT,
		Value: Value{
			Op:     OpConstInt,
			Type:   types.TypeI64,
			IntVal: 1,
		},
		Span: span,
	})
	lastT := l.newTemp(types.TypeI64)
	l.emit(headerElse, &AssignStmt{
		Target: lastT,
		Value: Value{
			Op:    OpSub,
			Type:  types.TypeI64,
			Left:  endT,
			Right: oneT,
		},
		Span: span,
	})
	doneT := l.newTemp(types.TypeBool)
	l.emit(headerElse, &AssignStmt{
		Target: doneT,
		Value: Value{
			Op:    OpEq,
			Type:  types.TypeBool,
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
	nextT := l.newTemp(types.TypeI64)
	l.emit(headerElse, &AssignStmt{
		Target: nextT,
		Value: Value{
			Op:    OpAdd,
			Type:  types.TypeI64,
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
			if l.lowerStmt(whileBody, stmt) {
				break
			}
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

func (l *lowerer) lowerMaybeCoercedExpr(out *Block, expr ast.Expr, targetType *types.Type) TempID {
	if l.info.SliceAutoCoerce[expr] {
		sliceType := targetType
		if sliceType == nil || sliceType.Kind != types.Slice {
			if arrType := l.info.ExprTypes[expr]; arrType != nil && arrType.Kind == types.Array {
				sliceType = types.NewSlice(arrType.Elem)
			}
		}
		return l.lowerSliceFromArrayExpr(out, expr, sliceType, nil, nil, expr.NodeSpan())
	}
	return l.lowerExpr(out, expr)
}

func (l *lowerer) lowerSliceFromArrayExpr(out *Block, arrExpr ast.Expr, sliceType *types.Type, startExpr, endExpr ast.Expr, span diag.Span) TempID {
	place := l.lowerArrayPlace(out, arrExpr)
	val := Value{
		Op:       OpSliceFromArr,
		Type:     sliceType,
		HasPlace: true,
		SrcPlace: place,
	}
	if len(place.Steps) == 0 {
		val.Left = place.Root
	}
	if startExpr != nil && endExpr != nil {
		startT := l.lowerExpr(out, startExpr)
		endT := l.lowerExpr(out, endExpr)
		val.HasBounds = true
		val.Args = []TempID{startT, endT}
	}
	t := l.newTemp(sliceType)
	l.emit(out, &AssignStmt{
		Target: t,
		Value:  val,
		Span:   span,
	})
	return t
}

func (l *lowerer) lowerArrayPlace(out *Block, expr ast.Expr) Place {
	if _, isRvalue := l.info.RvalueSliceTemps[expr]; isRvalue {
		tmpT := l.lowerExpr(out, expr)
		return Place{Root: tmpT}
	}
	if p, ok := l.tryLowerPlace(out, expr); ok {
		return p
	}
	tmpT := l.lowerExpr(out, expr)
	return Place{Root: tmpT}
}

func (l *lowerer) lowerPlace(out *Block, expr ast.Expr) Place {
	if p, ok := l.tryLowerPlace(out, expr); ok {
		return p
	}
	panic(fmt.Sprintf("ir: non-addressable target %T during lowering", expr))
}

func (l *lowerer) tryLowerPlace(out *Block, expr ast.Expr) (Place, bool) {
	switch e := expr.(type) {
	case *ast.IdentExpr:
		id, ok := l.tryLookup(e.Name)
		if !ok {
			return Place{}, false
		}
		return Place{Root: id}, true

	case *ast.FieldExpr:
		if _, isEnum := l.isEnumRef(e.Object); isEnum {
			return Place{}, false
		}
		objType := l.info.ExprTypes[e.Object]
		if objType == nil || objType.Kind != types.Struct {
			return Place{}, false
		}
		base, ok := l.tryLowerPlace(out, e.Object)
		if !ok {
			return Place{}, false
		}
		base.Steps = append(base.Steps, PlaceStep{
			Kind:  StepField,
			Field: e.Field,
		})
		return base, true

	case *ast.IndexExpr:
		base, ok := l.tryLowerPlace(out, e.Object)
		if !ok {
			return Place{}, false
		}
		idxT := l.lowerExpr(out, e.Index)
		base.Steps = append(base.Steps, PlaceStep{
			Kind:  StepIndex,
			Index: idxT,
		})
		return base, true

	default:
		return Place{}, false
	}
}

func (l *lowerer) isEnumRef(obj ast.Expr) (*types.EnumDef, bool) {
	ident, ok := obj.(*ast.IdentExpr)
	if !ok {
		return nil, false
	}
	if l.hasLocal(ident.Name) {
		return nil, false
	}
	return l.info.Registry.LookupEnum(ident.Name)
}

func (l *lowerer) lowerExpr(out *Block, expr ast.Expr) TempID {
	typ := l.info.ExprTypes[expr]
	switch e := expr.(type) {
	case *ast.IntLit:
		return l.lowerIntLit(out, e, typ)

	case *ast.FloatLit:
		if typ == nil || typ.Kind == types.Unknown {
			typ = types.TypeF64
		}
		t := l.newTemp(typ)
		l.emit(out, &AssignStmt{
			Target: t,
			Value: Value{
				Op:       OpConstFloat,
				Type:     typ,
				FloatVal: e.Value,
			},
			Span: e.Span,
		})
		return t

	case *ast.BoolLit:
		t := l.newTemp(types.TypeBool)
		l.emit(out, &AssignStmt{
			Target: t,
			Value: Value{
				Op:      OpConstBool,
				Type:    types.TypeBool,
				BoolVal: e.Value,
			},
			Span: e.Span,
		})
		return t

	case *ast.StringLit:
		t := l.newTemp(types.TypeStr)
		l.emit(out, &AssignStmt{
			Target: t,
			Value: Value{
				Op:     OpConstStr,
				Type:   types.TypeStr,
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
		if val.Type == nil || val.Type.Kind == types.Void {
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

	case *ast.StructLit:
		fieldNames := make([]string, len(e.Fields))
		args := make([]TempID, len(e.Fields))
		for i, f := range e.Fields {
			fieldNames[i] = f.Name
			args[i] = l.lowerExpr(out, f.Value)
		}
		t := l.newTemp(typ)
		l.emit(out, &AssignStmt{
			Target: t,
			Value: Value{
				Op:         OpStructLit,
				Type:       typ,
				FieldNames: fieldNames,
				Args:       args,
			},
			Span: e.Span,
		})
		return t

	case *ast.FieldExpr:
		if enumDef, isEnum := l.isEnumRef(e.Object); isEnum {
			v, ok := enumDef.Variant(e.Field)
			if !ok {
				panic(fmt.Sprintf("ir: unknown enum variant %s.%s", enumDef.Name, e.Field))
			}
			t := l.newTemp(typ)
			l.emit(out, &AssignStmt{
				Target: t,
				Value: Value{
					Op:         OpEnumLit,
					Type:       typ,
					Tag:        v.Tag,
					HasPayload: false,
				},
				Span: e.Span,
			})
			return t
		}
		objT := l.lowerExpr(out, e.Object)
		objType := l.info.ExprTypes[e.Object]
		if objType != nil && (objType.Kind == types.Array || objType.Kind == types.Slice) && e.Field == "len" {
			t := l.newTemp(types.TypeI64)
			l.emit(out, &AssignStmt{
				Target: t,
				Value: Value{
					Op:   OpLen,
					Type: types.TypeI64,
					Left: objT,
				},
				Span: e.Span,
			})
			return t
		}
		t := l.newTemp(typ)
		l.emit(out, &AssignStmt{
			Target: t,
			Value: Value{
				Op:        OpFieldGet,
				Type:      typ,
				Left:      objT,
				FieldName: e.Field,
			},
			Span: e.Span,
		})
		return t

	case *ast.MemberCallExpr:
		enumDef, isEnum := l.isEnumRef(e.Object)
		if !isEnum {
			panic(fmt.Sprintf("ir: unsupported non-enum member call %q", e.Name))
		}
		v, ok := enumDef.Variant(e.Name)
		if !ok {
			panic(fmt.Sprintf("ir: unknown enum variant %s.%s", enumDef.Name, e.Name))
		}
		if len(e.Args) != 1 {
			panic(fmt.Sprintf("ir: enum variant %s.%s expects 1 payload arg, got %d", enumDef.Name, e.Name, len(e.Args)))
		}
		payloadT := l.lowerExpr(out, e.Args[0])
		t := l.newTemp(typ)
		l.emit(out, &AssignStmt{
			Target: t,
			Value: Value{
				Op:         OpEnumLit,
				Type:       typ,
				Tag:        v.Tag,
				HasPayload: true,
				Left:       payloadT,
			},
			Span: e.Span,
		})
		return t

	case *ast.ArrayLit:
		args := make([]TempID, len(e.Elems))
		for i, elem := range e.Elems {
			args[i] = l.lowerExpr(out, elem)
		}
		t := l.newTemp(typ)
		l.emit(out, &AssignStmt{
			Target: t,
			Value: Value{
				Op:   OpArrayLit,
				Type: typ,
				Args: args,
			},
			Span: e.Span,
		})
		return t

	case *ast.ArrayRepeatLit:
		valT := l.lowerExpr(out, e.Value)
		var count int64
		if typ != nil && typ.Kind == types.Array {
			count = int64(typ.Len)
		} else {
			n, err := strconv.ParseInt(e.CountRaw, 10, 64)
			if err != nil {
				panic(fmt.Sprintf("ir: invalid array repeat count %q: %v", e.CountRaw, err))
			}
			count = n
		}
		t := l.newTemp(typ)
		l.emit(out, &AssignStmt{
			Target: t,
			Value: Value{
				Op:     OpArrayRepeat,
				Type:   typ,
				Left:   valT,
				IntVal: count,
			},
			Span: e.Span,
		})
		return t

	case *ast.IndexExpr:
		objT := l.lowerExpr(out, e.Object)
		idxT := l.lowerExpr(out, e.Index)
		t := l.newTemp(typ)
		l.emit(out, &AssignStmt{
			Target: t,
			Value: Value{
				Op:    OpIndexGet,
				Type:  typ,
				Left:  objT,
				Right: idxT,
			},
			Span: e.Span,
		})
		return t

	case *ast.SliceExpr:
		return l.lowerSliceExpr(out, e, typ)

	case *ast.TryExpr:
		return l.lowerTryExpr(out, e)

	case *ast.MatchExpr:
		return l.lowerMatch(out, e)

	default:
		panic(fmt.Sprintf("ir: unsupported expression node %T", expr))
	}
}

func (l *lowerer) lowerIntLit(out *Block, e *ast.IntLit, typ *types.Type) TempID {
	if typ == nil || typ.Kind == types.Unknown {
		typ = types.TypeI64
	}
	if typ.IsFloat() || e.Suffix == "f32" || e.Suffix == "f64" {
		raw := e.Raw
		if e.Negated {
			raw = "-" + raw
		}
		bitSize := 64
		if typ.Kind == types.F32 || e.Suffix == "f32" {
			bitSize = 32
			if typ.Kind != types.F32 {
				typ = types.TypeF32
			}
		}
		fv, err := strconv.ParseFloat(raw, bitSize)
		if err != nil {
			panic(fmt.Sprintf("ir: invalid float-suffixed int literal %q: %v", raw, err))
		}
		t := l.newTemp(typ)
		l.emit(out, &AssignStmt{
			Target: t,
			Value: Value{
				Op:       OpConstFloat,
				Type:     typ,
				FloatVal: fv,
			},
			Span: e.Span,
		})
		return t
	}
	if typ.IsUnsignedInt() {
		u, err := strconv.ParseUint(e.Raw, 10, 64)
		if err != nil {
			panic(fmt.Sprintf("ir: invalid unsigned int literal %q: %v", e.Raw, err))
		}
		t := l.newTemp(typ)
		l.emit(out, &AssignStmt{
			Target: t,
			Value: Value{
				Op:      OpConstInt,
				Type:    typ,
				UintVal: u,
			},
			Span: e.Span,
		})
		return t
	}
	val := parseIntLit(e)
	t := l.newTemp(typ)
	l.emit(out, &AssignStmt{
		Target: t,
		Value: Value{
			Op:     OpConstInt,
			Type:   typ,
			IntVal: val,
		},
		Span: e.Span,
	})
	return t
}

func (l *lowerer) lowerSliceExpr(out *Block, e *ast.SliceExpr, sliceType *types.Type) TempID {
	objType := l.info.ExprTypes[e.Object]
	if objType != nil && objType.Kind == types.Array {
		return l.lowerSliceFromArrayExpr(out, e.Object, sliceType, e.Start, e.End, e.Span)
	}
	sliceT := l.lowerExpr(out, e.Object)
	val := Value{
		Op:   OpSliceFromSlice,
		Type: sliceType,
		Left: sliceT,
	}
	if e.Start != nil && e.End != nil {
		startT := l.lowerExpr(out, e.Start)
		endT := l.lowerExpr(out, e.End)
		val.HasBounds = true
		val.Args = []TempID{startT, endT}
	}
	t := l.newTemp(sliceType)
	l.emit(out, &AssignStmt{
		Target: t,
		Value:  val,
		Span:   e.Span,
	})
	return t
}

func (l *lowerer) lowerTryExpr(out *Block, e *ast.TryExpr) TempID {
	resT := l.lowerExpr(out, e.Value)
	resType := l.info.ExprTypes[e.Value]
	fnRetType := l.fn.Return

	tagT := l.newTemp(types.TypeI32)
	l.emit(out, &AssignStmt{
		Target: tagT,
		Value: Value{
			Op:   OpTag,
			Type: types.TypeI32,
			Left: resT,
		},
		Span: e.Span,
	})

	errTagT := l.newTemp(types.TypeI32)
	l.emit(out, &AssignStmt{
		Target: errTagT,
		Value: Value{
			Op:     OpConstInt,
			Type:   types.TypeI32,
			IntVal: 1,
		},
		Span: e.Span,
	})

	isErrT := l.newTemp(types.TypeBool)
	l.emit(out, &AssignStmt{
		Target: isErrT,
		Value: Value{
			Op:    OpEq,
			Type:  types.TypeBool,
			Left:  tagT,
			Right: errTagT,
		},
		Span: e.Span,
	})

	thenBlock := &Block{Span: e.Span}
	errPayloadT := l.newTemp(resType.Err)
	l.emit(thenBlock, &AssignStmt{
		Target: errPayloadT,
		Value: Value{
			Op:   OpPayload,
			Type: resType.Err,
			Left: resT,
			Tag:  1,
		},
		Span: e.Span,
	})
	errResT := l.newTemp(fnRetType)
	l.emit(thenBlock, &AssignStmt{
		Target: errResT,
		Value: Value{
			Op:   OpResultErr,
			Type: fnRetType,
			Left: errPayloadT,
		},
		Span: e.Span,
	})
	l.emit(thenBlock, &ReturnStmt{
		HasValue: true,
		Value:    errResT,
		Span:     e.Span,
	})

	l.emit(out, &IfStmt{
		Cond: isErrT,
		Then: thenBlock,
		Span: e.Span,
	})

	okT := l.newTemp(resType.Ok)
	l.emit(out, &AssignStmt{
		Target: okT,
		Value: Value{
			Op:   OpPayload,
			Type: resType.Ok,
			Left: resT,
			Tag:  0,
		},
		Span: e.Span,
	})
	return okT
}

func (l *lowerer) lowerMatch(out *Block, m *ast.MatchExpr) TempID {
	isValue := l.info.MatchArmValues[m]
	matchType := l.info.ExprTypes[m]
	hasRes := isValue && matchType != nil &&
		matchType.Kind != types.Never &&
		matchType.Kind != types.Void &&
		matchType.Kind != types.Unknown

	var resT TempID
	if hasRes {
		resT = l.newTemp(matchType)
	}

	subjT := l.lowerExpr(out, m.Subject)
	subjType := l.info.ExprTypes[m.Subject]

	var tagT TempID
	if subjType != nil && (subjType.Kind == types.Enum || subjType.Kind == types.Result) {
		tagT = l.newTemp(types.TypeI32)
		l.emit(out, &AssignStmt{
			Target: tagT,
			Value: Value{
				Op:   OpTag,
				Type: types.TypeI32,
				Left: subjT,
			},
			Span: m.Span,
		})
	}

	curBlock := out
	for i := range m.Arms {
		arm := &m.Arms[i]
		isUnconditional := arm.Pattern.Kind == ast.PatternWildcard || i == len(m.Arms)-1
		if isUnconditional {
			l.lowerMatchArmInto(curBlock, arm, subjT, hasRes, resT, matchType)
			break
		}

		condT := l.lowerMatchCond(curBlock, arm.Pattern, subjT, tagT)
		thenBlock := &Block{Span: arm.Span}
		l.lowerMatchArmInto(thenBlock, arm, subjT, hasRes, resT, matchType)
		elseBlock := &Block{Span: m.Span}
		l.emit(curBlock, &IfStmt{
			Cond: condT,
			Then: thenBlock,
			Else: elseBlock,
			Span: arm.Span,
		})
		curBlock = elseBlock
	}

	return resT
}

func (l *lowerer) lowerMatchCond(out *Block, pat ast.MatchPattern, subjT, tagT TempID) TempID {
	switch pat.Kind {
	case ast.PatternEnumVariant:
		enumDef, ok := l.info.Registry.LookupEnum(pat.EnumName)
		if !ok {
			panic(fmt.Sprintf("ir: unknown enum %q in match pattern", pat.EnumName))
		}
		v, ok := enumDef.Variant(pat.Variant)
		if !ok {
			panic(fmt.Sprintf("ir: unknown enum variant %s.%s in match pattern", pat.EnumName, pat.Variant))
		}
		return l.emitTagEq(out, tagT, v.Tag, pat.Span)

	case ast.PatternResultOk:
		return l.emitTagEq(out, tagT, 0, pat.Span)

	case ast.PatternResultErr:
		return l.emitTagEq(out, tagT, 1, pat.Span)

	case ast.PatternBool:
		boolT := l.newTemp(types.TypeBool)
		l.emit(out, &AssignStmt{
			Target: boolT,
			Value: Value{
				Op:      OpConstBool,
				Type:    types.TypeBool,
				BoolVal: pat.BoolVal,
			},
			Span: pat.Span,
		})
		condT := l.newTemp(types.TypeBool)
		l.emit(out, &AssignStmt{
			Target: condT,
			Value: Value{
				Op:    OpEq,
				Type:  types.TypeBool,
				Left:  subjT,
				Right: boolT,
			},
			Span: pat.Span,
		})
		return condT

	default:
		panic(fmt.Sprintf("ir: unexpected match pattern kind %v", pat.Kind))
	}
}

func (l *lowerer) emitTagEq(out *Block, tagT TempID, tag int32, span diag.Span) TempID {
	constT := l.newTemp(types.TypeI32)
	l.emit(out, &AssignStmt{
		Target: constT,
		Value: Value{
			Op:     OpConstInt,
			Type:   types.TypeI32,
			IntVal: int64(tag),
		},
		Span: span,
	})
	condT := l.newTemp(types.TypeBool)
	l.emit(out, &AssignStmt{
		Target: condT,
		Value: Value{
			Op:    OpEq,
			Type:  types.TypeBool,
			Left:  tagT,
			Right: constT,
		},
		Span: span,
	})
	return condT
}

func (l *lowerer) lowerMatchArmInto(armBlock *Block, arm *ast.MatchArm, subjT TempID, hasRes bool, resT TempID, matchType *types.Type) {
	l.pushScope()
	if arm.Pattern.Binding != "" {
		bindType := l.info.VarTypes[arm]
		var tag int32
		switch arm.Pattern.Kind {
		case ast.PatternResultOk:
			tag = 0
		case ast.PatternResultErr:
			tag = 1
		case ast.PatternEnumVariant:
			enumDef, ok := l.info.Registry.LookupEnum(arm.Pattern.EnumName)
			if !ok {
				panic(fmt.Sprintf("ir: unknown enum %q in match binding", arm.Pattern.EnumName))
			}
			v, ok := enumDef.Variant(arm.Pattern.Variant)
			if !ok {
				panic(fmt.Sprintf("ir: unknown variant %s.%s in match binding", arm.Pattern.EnumName, arm.Pattern.Variant))
			}
			tag = v.Tag
		default:
			panic(fmt.Sprintf("ir: unexpected binding on pattern kind %v", arm.Pattern.Kind))
		}
		bindID := l.newLocal(arm.Pattern.Binding, bindType, false)
		l.bind(arm.Pattern.Binding, bindID)
		l.emit(armBlock, &AssignStmt{
			Target: bindID,
			Value: Value{
				Op:   OpPayload,
				Type: bindType,
				Left: subjT,
				Tag:  tag,
			},
			Span: arm.Pattern.Span,
		})
	}

	if arm.Block != nil {
		diverged := false
		for _, stmt := range arm.Block.Stmts {
			if l.lowerStmt(armBlock, stmt) {
				diverged = true
				break
			}
		}
		if !diverged && arm.Tail != nil {
			tailT := l.lowerExpr(armBlock, arm.Tail)
			tailType := l.info.ExprTypes[arm.Tail]
			if hasRes && tailT != 0 && tailType != nil && tailType.Kind != types.Never && tailType.Kind != types.Void {
				l.emit(armBlock, &AssignStmt{
					Target: resT,
					Value: Value{
						Op:   OpCopy,
						Type: matchType,
						Left: tailT,
					},
					Span: arm.Span,
				})
			}
		}
	} else if arm.Value != nil {
		valT := l.lowerExpr(armBlock, arm.Value)
		valType := l.info.ExprTypes[arm.Value]
		if hasRes && valT != 0 && valType != nil && valType.Kind != types.Never && valType.Kind != types.Void {
			l.emit(armBlock, &AssignStmt{
				Target: resT,
				Value: Value{
					Op:   OpCopy,
					Type: matchType,
					Left: valT,
				},
				Span: arm.Span,
			})
		}
	}
	l.popScope()
}

func (l *lowerer) lowerShortCircuitAnd(out *Block, e *ast.BinaryExpr) TempID {
	lhsT := l.lowerExpr(out, e.Left)
	resT := l.newTemp(types.TypeBool)

	thenBlock := &Block{Span: e.Right.NodeSpan()}
	rhsT := l.lowerExpr(thenBlock, e.Right)
	l.emit(thenBlock, &AssignStmt{
		Target: resT,
		Value: Value{
			Op:   OpCopy,
			Type: types.TypeBool,
			Left: rhsT,
		},
		Span: e.Span,
	})

	elseBlock := &Block{Span: e.Span}
	l.emit(elseBlock, &AssignStmt{
		Target: resT,
		Value: Value{
			Op:      OpConstBool,
			Type:    types.TypeBool,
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
	resT := l.newTemp(types.TypeBool)

	thenBlock := &Block{Span: e.Span}
	l.emit(thenBlock, &AssignStmt{
		Target: resT,
		Value: Value{
			Op:      OpConstBool,
			Type:    types.TypeBool,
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
			Type: types.TypeBool,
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
	retType := l.info.ExprTypes[e]
	switch e.Callee {
	case "Ok":
		valT := l.lowerExpr(out, e.Args[0])
		return Value{
			Op:   OpResultOk,
			Type: retType,
			Left: valT,
		}
	case "Err":
		valT := l.lowerExpr(out, e.Args[0])
		return Value{
			Op:   OpResultErr,
			Type: retType,
			Left: valT,
		}
	case "print", "println":
		args := make([]TempID, len(e.Args))
		for i, arg := range e.Args {
			args[i] = l.lowerExpr(out, arg)
		}
		op := OpPrint
		if e.Callee == "println" {
			op = OpPrintln
		}
		return Value{
			Op:     op,
			Type:   types.TypeVoid,
			Callee: e.Callee,
			Args:   args,
		}
	}

	sig := l.info.Funcs[e.Callee]
	args := make([]TempID, len(e.Args))
	for i, arg := range e.Args {
		var paramType *types.Type
		if sig != nil && i < len(sig.Params) {
			paramType = sig.Params[i]
		}
		args[i] = l.lowerMaybeCoercedExpr(out, arg, paramType)
	}
	return Value{
		Op:     OpCall,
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
