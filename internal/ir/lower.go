package ir

import (
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"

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
	mod.UsesAlloc = info.UsesAlloc
	mod.UsesThreads = info.UsesThreads
	mod.UsesArgs = info.UsesArgs
	mod.UsesStdlib = info.UsesStdlib
	mod.Freestanding = info.Freestanding
	mod.Externs = make([]*ExternFunc, 0, len(prog.Externs))
	for _, ext := range prog.Externs {
		if ext == nil {
			continue
		}
		ef := &ExternFunc{
			Name:   ext.Name,
			Return: types.TypeVoid,
			NoHeap: ext.NoHeap,
			Span:   ext.Span,
		}
		if sig, ok := info.Externs[ext.Name]; ok && sig != nil {
			if len(sig.Params) > 0 {
				ef.Params = append([]*types.Type(nil), sig.Params...)
			}
			if sig.Return != nil {
				ef.Return = sig.Return
			}
			ef.NoHeap = sig.NoHeap
		}
		mod.Externs = append(mod.Externs, ef)
	}
	l := &lowerer{
		info:        info,
		arenaScopes: make(map[*ast.ArenaStmt]*arenaScopeInfo),
	}
	mod.Funcs = make([]*Function, 0, len(prog.Funcs))
	for _, fn := range prog.Funcs {
		if fn == nil {
			continue
		}
		mod.Funcs = append(mod.Funcs, l.lowerFunc(fn))
	}
	return mod
}

type arenaScopeInfo struct {
	pool      Place
	watermark TempID
}

type irScope struct {
	bindings        map[string]TempID
	ownedLocals     []TempID
	isLoopBoundary  bool
	arenaPool       *arenaScopeInfo
	stmtTempBuckets [][]TempID
}

type lowerer struct {
	info        *checker.Info
	fn          *Function
	nextID      TempID
	scopes      []*irScope
	tempTypes   map[TempID]*types.Type
	paramModes  map[TempID]PassMode
	arenaScopes map[*ast.ArenaStmt]*arenaScopeInfo
	curEnsures  []ast.Expr
}

func (l *lowerer) isOwning(t *types.Type) bool {
	return l.info != nil && l.info.Registry != nil && l.info.Registry.IsOwning(t)
}

func (l *lowerer) pushScope() {
	l.scopes = append(l.scopes, &irScope{
		bindings: make(map[string]TempID),
	})
}

func (l *lowerer) popScope() {
	l.scopes = l.scopes[:len(l.scopes)-1]
}

func (l *lowerer) topScope() *irScope {
	return l.scopes[len(l.scopes)-1]
}

func (l *lowerer) pushStmtTemps() {
	s := l.topScope()
	s.stmtTempBuckets = append(s.stmtTempBuckets, nil)
}

func (l *lowerer) discardStmtTemps() {
	s := l.topScope()
	if len(s.stmtTempBuckets) > 0 {
		s.stmtTempBuckets = s.stmtTempBuckets[:len(s.stmtTempBuckets)-1]
	}
}

func (l *lowerer) flushStmtTemps(out *Block, span diag.Span) {
	s := l.topScope()
	if len(s.stmtTempBuckets) == 0 {
		return
	}
	bucket := s.stmtTempBuckets[len(s.stmtTempBuckets)-1]
	s.stmtTempBuckets = s.stmtTempBuckets[:len(s.stmtTempBuckets)-1]
	for i := len(bucket) - 1; i >= 0; i-- {
		id := bucket[i]
		l.emit(out, &DropStmt{
			Target: id,
			Type:   l.tempTypes[id],
			Span:   span,
		})
	}
}

func (l *lowerer) trackStmtTemp(id TempID) {
	if id == 0 || !l.isOwning(l.tempTypes[id]) {
		return
	}
	s := l.topScope()
	if len(s.stmtTempBuckets) == 0 {
		s.stmtTempBuckets = append(s.stmtTempBuckets, []TempID{id})
		return
	}
	idx := len(s.stmtTempBuckets) - 1
	s.stmtTempBuckets[idx] = append(s.stmtTempBuckets[idx], id)
}

func (l *lowerer) removeFromTopStmtBucket(id TempID) bool {
	if id == 0 || len(l.scopes) == 0 {
		return false
	}
	s := l.topScope()
	if len(s.stmtTempBuckets) == 0 {
		return false
	}
	idx := len(s.stmtTempBuckets) - 1
	bucket := s.stmtTempBuckets[idx]
	for i := len(bucket) - 1; i >= 0; i-- {
		if bucket[i] == id {
			s.stmtTempBuckets[idx] = append(bucket[:i], bucket[i+1:]...)
			return true
		}
	}
	return false
}

func (l *lowerer) promoteStmtTempToScope(id TempID) {
	if id == 0 || !l.isOwning(l.tempTypes[id]) {
		return
	}
	if l.removeFromTopStmtBucket(id) {
		l.topScope().ownedLocals = append(l.topScope().ownedLocals, id)
	}
}

func (l *lowerer) trackOwnedLocal(id TempID) {
	if id == 0 || !l.isOwning(l.tempTypes[id]) {
		return
	}
	l.topScope().ownedLocals = append(l.topScope().ownedLocals, id)
}

func (l *lowerer) emitScopeLocalDrops(out *Block, span diag.Span) {
	s := l.topScope()
	for i := len(s.ownedLocals) - 1; i >= 0; i-- {
		id := s.ownedLocals[i]
		l.emit(out, &DropStmt{
			Target: id,
			Type:   l.tempTypes[id],
			Span:   span,
		})
	}
}

// emitDropsForExit emits DropStmt for all live owning temporaries and locals
// (in reverse declaration order, skipping exclude) and ArenaRestoreStmt for
// every exited arena scope. When stopAtLoop is true (break/continue), it stops
// after cleaning up the innermost loop body scope.
func (l *lowerer) emitDropsForExit(out *Block, stopAtLoop bool, exclude TempID, span diag.Span) {
	for i := len(l.scopes) - 1; i >= 0; i-- {
		s := l.scopes[i]
		for b := len(s.stmtTempBuckets) - 1; b >= 0; b-- {
			bucket := s.stmtTempBuckets[b]
			for t := len(bucket) - 1; t >= 0; t-- {
				id := bucket[t]
				if id == exclude {
					continue
				}
				l.emit(out, &DropStmt{
					Target: id,
					Type:   l.tempTypes[id],
					Span:   span,
				})
			}
		}
		for k := len(s.ownedLocals) - 1; k >= 0; k-- {
			id := s.ownedLocals[k]
			if id == exclude {
				continue
			}
			l.emit(out, &DropStmt{
				Target: id,
				Type:   l.tempTypes[id],
				Span:   span,
			})
		}
		if s.arenaPool != nil {
			l.emit(out, &ArenaRestoreStmt{
				Pool:      s.arenaPool.pool,
				Watermark: s.arenaPool.watermark,
				Span:      span,
			})
		}
		if stopAtLoop && s.isLoopBoundary {
			break
		}
	}
}

func (l *lowerer) emitMarkDead(out *Block, ids []TempID, span diag.Span) {
	for _, id := range ids {
		if id == 0 {
			continue
		}
		l.emit(out, &MarkDeadStmt{
			Target: id,
			Span:   span,
		})
		l.removeFromTopStmtBucket(id)
	}
}

func (l *lowerer) bind(name string, id TempID) {
	l.topScope().bindings[name] = id
}

func (l *lowerer) tryLookup(name string) (TempID, bool) {
	for i := len(l.scopes) - 1; i >= 0; i-- {
		if id, ok := l.scopes[i].bindings[name]; ok {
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
	l.tempTypes[id] = typ
	l.fn.Locals = append(l.fn.Locals, Local{
		ID:      id,
		Type:    typ,
		Mutable: true,
		Owning:  l.isOwning(typ),
	})
	return id
}

func (l *lowerer) newStmtTemp(typ *types.Type) TempID {
	id := l.newTemp(typ)
	l.trackStmtTemp(id)
	return id
}

func (l *lowerer) newLocal(name string, typ *types.Type, mutable bool) TempID {
	id := l.allocID()
	l.tempTypes[id] = typ
	l.fn.Locals = append(l.fn.Locals, Local{
		ID:      id,
		Name:    name,
		Type:    typ,
		Mutable: mutable,
		Owning:  l.isOwning(typ),
	})
	return id
}

func (l *lowerer) moveOrCopyInto(out *Block, target, src TempID, typ *types.Type, span diag.Span) {
	op := OpCopy
	if l.isOwning(typ) {
		op = OpMove
	}
	l.emit(out, &AssignStmt{
		Target: target,
		Value: Value{
			Op:   op,
			Type: typ,
			Left: src,
		},
		Span: span,
	})
	if op == OpMove {
		l.removeFromTopStmtBucket(src)
	}
}

func (l *lowerer) emit(block *Block, stmt Stmt) {
	block.Stmts = append(block.Stmts, stmt)
}

func mapPassMode(m ast.PassMode) PassMode {
	switch m {
	case ast.PassMut:
		return PassMut
	case ast.PassTake:
		return PassTake
	default:
		return PassRead
	}
}

func (l *lowerer) isMutNonSliceParam(id TempID) bool {
	mode, isParam := l.paramModes[id]
	if !isParam || mode != PassMut {
		return false
	}
	t := l.tempTypes[id]
	return t != nil && t.Kind != types.Slice
}

func (l *lowerer) lowerFunc(decl *ast.FuncDecl) *Function {
	retType := types.TypeVoid
	sig, hasSig := l.info.Funcs[decl.Name]
	if hasSig && sig.Return != nil {
		retType = sig.Return
	}
	fn := &Function{
		Name:        decl.Name,
		Params:      make([]Param, 0, len(decl.Params)),
		Return:      retType,
		NoHeap:      decl.NoHeap || decl.IsKernel,
		IsKernel:    decl.IsKernel,
		NumRequires: len(decl.Requires),
		NumEnsures:  len(decl.Ensures),
		Span:        decl.Span,
	}
	l.fn = fn
	l.nextID = 0
	l.scopes = nil
	l.tempTypes = make(map[TempID]*types.Type)
	l.paramModes = make(map[TempID]PassMode)
	l.arenaScopes = make(map[*ast.ArenaStmt]*arenaScopeInfo)
	l.curEnsures = decl.Ensures

	// Parameter scope (distinct from body scope so shadowing a parameter creates a new TempID).
	l.pushScope()
	for i := range decl.Params {
		p := &decl.Params[i]
		pType := l.info.VarTypes[p]
		mode := PassRead
		if hasSig && i < len(sig.ParamModes) {
			mode = mapPassMode(sig.ParamModes[i])
		}
		id := l.allocID()
		l.tempTypes[id] = pType
		l.paramModes[id] = mode
		fn.Params = append(fn.Params, Param{
			ID:   id,
			Name: p.Name,
			Type: pType,
			Mode: mode,
		})
		l.bind(p.Name, id)
		// Only PassTake parameters are owned by the callee and dropped on exit.
		if mode == PassTake && l.isOwning(pType) {
			l.trackOwnedLocal(id)
		}
	}

	if decl.Body != nil {
		var bodyDiverged bool
		fn.Body, bodyDiverged = l.lowerBlockFlow(decl.Body)
		if len(decl.Requires) > 0 {
			reqBlk := &Block{Span: decl.Span}
			for _, req := range decl.Requires {
				cond := l.lowerExpr(reqBlk, req)
				l.emit(reqBlk, &ContractStmt{
					Kind: "requires",
					Cond: cond,
					Msg:  fmt.Sprintf("requires contract violated in '%s'", decl.Name),
					Span: req.NodeSpan(),
				})
			}
			fn.Body.Stmts = append(reqBlk.Stmts, fn.Body.Stmts...)
		}
		if !bodyDiverged {
			l.emitEnsures(fn.Body, false, 0, decl.Span)
			l.emitScopeLocalDrops(fn.Body, decl.Span)
		}
	} else {
		fn.Body = &Block{Span: decl.Span}
		l.emitScopeLocalDrops(fn.Body, decl.Span)
	}

	l.popScope()
	l.curEnsures = nil
	l.fn = nil
	return fn
}

func (l *lowerer) emitEnsures(out *Block, hasVal bool, valT TempID, span diag.Span) {
	if len(l.curEnsures) == 0 {
		return
	}
	l.pushScope()
	if hasVal && valT != 0 {
		l.bind("result", valT)
	}
	for _, ens := range l.curEnsures {
		cond := l.lowerExpr(out, ens)
		l.emit(out, &ContractStmt{
			Kind: "ensures",
			Cond: cond,
			Msg:  fmt.Sprintf("ensures contract violated in '%s'", l.fn.Name),
			Span: ens.NodeSpan(),
		})
	}
	l.popScope()
}

func (l *lowerer) lowerBlock(b *ast.BlockStmt) *Block {
	blk, _ := l.lowerBlockFlow(b)
	return blk
}

func (l *lowerer) lowerBlockFlow(b *ast.BlockStmt) (*Block, bool) {
	return l.lowerBlockFlowOpts(b, false)
}

func (l *lowerer) lowerBlockFlowOpts(b *ast.BlockStmt, isLoopBoundary bool) (*Block, bool) {
	if b == nil {
		return &Block{}, false
	}
	out := &Block{Span: b.Span}
	l.pushScope()
	if isLoopBoundary {
		l.topScope().isLoopBoundary = true
	}
	diverged := false
	for _, stmt := range b.Stmts {
		if l.lowerStmt(out, stmt) {
			diverged = true
			break
		}
	}
	if !diverged {
		l.emitScopeLocalDrops(out, b.Span)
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

	case *ast.ArenaStmt:
		l.pushStmtTemps()
		poolPlace := l.lowerPlace(out, s.Pool)
		l.flushStmtTemps(out, s.Span)

		wmT := l.newTemp(types.TypeU64)
		info := &arenaScopeInfo{
			pool:      poolPlace,
			watermark: wmT,
		}
		body := &Block{Span: s.Span}
		if s.Body != nil {
			body.Span = s.Body.Span
		}

		l.arenaScopes[s] = info
		l.pushScope()
		l.topScope().arenaPool = info
		diverged := false
		if s.Body != nil {
			for _, inner := range s.Body.Stmts {
				if l.lowerStmt(body, inner) {
					diverged = true
					break
				}
			}
		}
		if !diverged {
			l.emitScopeLocalDrops(body, s.Span)
		}
		l.popScope()
		delete(l.arenaScopes, s)

		l.emit(out, &ArenaScopeStmt{
			Pool:      poolPlace,
			Watermark: wmT,
			Body:      body,
			Span:      s.Span,
		})
		return diverged

	case *ast.LetStmt:
		varType := l.info.VarTypes[s]
		promoteBacking := varType != nil && varType.Kind == types.Slice
		l.pushStmtTemps()
		initT := l.lowerMaybeCoercedExpr(out, s.Init, varType, promoteBacking)
		if initT == 0 || varType == nil || varType.Kind == types.Never || varType.Kind == types.Void || varType.Kind == types.Unknown {
			// Initializer diverged (e.g. Never match); stop lowering unreachable statements in this block.
			l.discardStmtTemps()
			return true
		}
		localID := l.newLocal(s.Name, varType, s.Mutable)
		l.bind(s.Name, localID)
		l.moveOrCopyInto(out, localID, initT, varType, s.Span)
		if l.isOwning(varType) {
			l.trackOwnedLocal(localID)
		}
		l.flushStmtTemps(out, s.Span)
		return false

	case *ast.AssignStmt:
		l.pushStmtTemps()
		place := l.lowerPlace(out, s.Target)
		valT := l.lowerExpr(out, s.Value)
		if valT == 0 {
			l.discardStmtTemps()
			return true
		}
		valType := l.info.ExprTypes[s.Value]
		if valType == nil || valType.Kind == types.Unknown {
			valType = l.info.ExprTypes[s.Target]
		}
		owningVal := l.isOwning(valType)
		if len(place.Steps) == 0 {
			if l.isMutNonSliceParam(place.Root) {
				if owningVal {
					l.emit(out, &DropPlaceStmt{
						Target: place,
						Type:   valType,
						Span:   s.Span,
					})
				}
				l.emit(out, &AssignPlaceStmt{
					Target: place,
					Value:  valT,
					Span:   s.Span,
				})
				if owningVal {
					l.emitMarkDead(out, []TempID{valT}, s.Span)
				}
				l.flushStmtTemps(out, s.Span)
				return false
			}
			if owningVal {
				if valT == place.Root {
					l.flushStmtTemps(out, s.Span)
					return false
				}
				l.emit(out, &DropStmt{
					Target: place.Root,
					Type:   valType,
					Span:   s.Span,
				})
			}
			l.moveOrCopyInto(out, place.Root, valT, valType, s.Span)
			l.flushStmtTemps(out, s.Span)
			return false
		}
		if owningVal {
			l.emit(out, &DropPlaceStmt{
				Target: place,
				Type:   valType,
				Span:   s.Span,
			})
		}
		l.emit(out, &AssignPlaceStmt{
			Target: place,
			Value:  valT,
			Span:   s.Span,
		})
		if owningVal {
			l.emitMarkDead(out, []TempID{valT}, s.Span)
		}
		l.flushStmtTemps(out, s.Span)
		return false

	case *ast.IfStmt:
		l.pushStmtTemps()
		condT := l.lowerExpr(out, s.Cond)
		if condT == 0 {
			l.discardStmtTemps()
			return true
		}
		l.flushStmtTemps(out, s.Cond.NodeSpan())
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
		l.pushStmtTemps()
		condT := l.lowerExpr(condBlock, s.Cond)
		if condT != 0 {
			l.flushStmtTemps(condBlock, s.Cond.NodeSpan())
		} else {
			l.discardStmtTemps()
		}
		body, _ := l.lowerBlockFlowOpts(s.Body, true)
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
		l.emitDropsForExit(out, true, 0, s.Span)
		l.emit(out, &BreakStmt{Span: s.Span})
		return true

	case *ast.ContinueStmt:
		l.emitDropsForExit(out, true, 0, s.Span)
		l.emit(out, &ContinueStmt{Span: s.Span})
		return true

	case *ast.ReturnStmt:
		if s.Value == nil {
			l.emitEnsures(out, false, 0, s.Span)
			l.emitDropsForExit(out, false, 0, s.Span)
			l.emit(out, &ReturnStmt{HasValue: false, Span: s.Span})
			return true
		}
		l.pushStmtTemps()
		valT := l.lowerExpr(out, s.Value)
		if valT == 0 {
			l.discardStmtTemps()
			return true
		}
		l.emitEnsures(out, true, valT, s.Span)
		l.emitDropsForExit(out, false, valT, s.Span)
		l.discardStmtTemps()
		l.emit(out, &ReturnStmt{HasValue: true, Value: valT, Span: s.Span})
		return true

	case *ast.ExprStmt:
		l.pushStmtTemps()
		if call, ok := s.Value.(*ast.CallExpr); ok && call.Callee != "Ok" && call.Callee != "Err" {
			retType := l.info.ExprTypes[call]
			if l.isOwning(retType) {
				// Capture owning return values (e.g. discarded pop(xs)) in a stmt temp so they are dropped.
				l.lowerExpr(out, call)
				l.flushStmtTemps(out, s.Span)
				return false
			}
			val, postDead := l.lowerCallValue(out, call)
			l.emit(out, &CallStmt{Value: val, Span: s.Span})
			l.emitMarkDead(out, postDead, s.Span)
			l.flushStmtTemps(out, s.Span)
			return false
		}
		t := l.lowerExpr(out, s.Value)
		et := l.info.ExprTypes[s.Value]
		if et != nil && et.Kind == types.Never && t == 0 {
			l.discardStmtTemps()
			return true
		}
		l.flushStmtTemps(out, s.Span)
		return false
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
	l.pushStmtTemps()
	startT := l.lowerExpr(out, s.Start)
	endT := l.lowerExpr(out, s.End)
	l.flushStmtTemps(out, span)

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
	l.topScope().isLoopBoundary = true
	l.bind(s.Var, iT)
	diverged := false
	if s.Body != nil {
		for _, stmt := range s.Body.Stmts {
			if l.lowerStmt(whileBody, stmt) {
				diverged = true
				break
			}
		}
	}
	if !diverged {
		l.emitScopeLocalDrops(whileBody, span)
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

func (l *lowerer) lowerMaybeCoercedExpr(out *Block, expr ast.Expr, targetType *types.Type, promoteBacking bool) TempID {
	if l.info.SliceAutoCoerce[expr] {
		srcType := l.info.ExprTypes[expr]
		sliceType := targetType
		if srcType != nil && srcType.Kind == types.List {
			if sliceType == nil || sliceType.Kind != types.Slice {
				sliceType = types.NewSlice(srcType.Elem)
			}
			return l.lowerSliceFromListExpr(out, expr, sliceType, nil, nil, expr.NodeSpan(), promoteBacking)
		}
		if sliceType == nil || sliceType.Kind != types.Slice {
			if srcType != nil && srcType.Kind == types.Array {
				sliceType = types.NewSlice(srcType.Elem)
			}
		}
		return l.lowerSliceFromArrayExpr(out, expr, sliceType, nil, nil, expr.NodeSpan(), promoteBacking)
	}
	if promoteBacking {
		if se, ok := expr.(*ast.SliceExpr); ok {
			return l.lowerSliceExpr(out, se, targetType, true)
		}
	}
	return l.lowerExpr(out, expr)
}

func (l *lowerer) lowerSliceFromArrayExpr(out *Block, arrExpr ast.Expr, sliceType *types.Type, startExpr, endExpr ast.Expr, span diag.Span, promoteBacking bool) TempID {
	place := l.lowerMaterializedPlace(out, arrExpr, promoteBacking)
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

func (l *lowerer) lowerSliceFromListExpr(out *Block, listExpr ast.Expr, sliceType *types.Type, startExpr, endExpr ast.Expr, span diag.Span, promoteBacking bool) TempID {
	place := l.lowerMaterializedPlace(out, listExpr, promoteBacking)
	val := Value{
		Op:       OpSliceFromList,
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

func (l *lowerer) lowerStringView(out *Block, expr ast.Expr) TempID {
	val := Value{
		Op:   OpStringView,
		Type: types.TypeStr,
	}
	if p, ok := l.tryLowerPlace(out, expr); ok {
		val.HasPlace = true
		val.SrcPlace = p
	} else {
		strT := l.lowerExpr(out, expr)
		val.Left = strT
	}
	t := l.newTemp(types.TypeStr)
	l.emit(out, &AssignStmt{
		Target: t,
		Value:  val,
		Span:   expr.NodeSpan(),
	})
	return t
}

// lowerMaterializedPlace lowers an expression to a Place, materializing any
// non-addressable rvalue root (such as make_holder() in make_holder().xs or
// [make_list()] in [make_list()][0]) into a temporary without shallow-copying
// owning fields/elements. When promoteBacking is true, an owning materialized
// root temporary is promoted from statement temps to the enclosing scope so
// borrowed slices remain valid until scope exit.
func (l *lowerer) lowerMaterializedPlace(out *Block, expr ast.Expr, promoteBacking bool) Place {
	if p, ok := l.tryLowerPlace(out, expr); ok {
		return p
	}
	switch e := expr.(type) {
	case *ast.FieldExpr:
		if _, isEnum := l.isEnumRef(e.Object); !isEnum {
			objType := l.info.ExprTypes[e.Object]
			if objType != nil && objType.Kind == types.Struct {
				base := l.lowerMaterializedPlace(out, e.Object, promoteBacking)
				base.Steps = append(base.Steps, PlaceStep{
					Kind:  StepField,
					Field: e.Field,
				})
				return base
			}
		}
	case *ast.IndexExpr:
		base := l.lowerMaterializedPlace(out, e.Object, promoteBacking)
		idxT := l.lowerExpr(out, e.Index)
		base.Steps = append(base.Steps, PlaceStep{
			Kind:  StepIndex,
			Index: idxT,
		})
		return base
	}
	tmpT := l.lowerExpr(out, expr)
	if promoteBacking && l.isOwning(l.tempTypes[tmpT]) {
		l.promoteStmtTempToScope(tmpT)
	}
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

func (l *lowerer) arenaOriginPlace(expr ast.Expr) (Place, bool) {
	if l.info == nil || l.info.ArenaOrigins == nil {
		return Place{}, false
	}
	origin, ok := l.info.ArenaOrigins[expr]
	if !ok || origin == nil {
		return Place{}, false
	}
	info, ok := l.arenaScopes[origin]
	if !ok || info == nil {
		return Place{}, false
	}
	return info.pool, true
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
		case lexer.Tilde:
			op = OpBitNot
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

	case *ast.SpawnExpr:
		args := make([]TempID, len(e.Call.Args))
		for i, a := range e.Call.Args {
			args[i] = l.lowerExpr(out, a)
		}
		t := l.newStmtTemp(typ)
		l.emit(out, &AssignStmt{
			Target: t,
			Value: Value{
				Op:     OpSpawn,
				Type:   typ,
				Callee: e.Call.Callee,
				Args:   args,
			},
			Span: e.Span,
		})
		return t

	case *ast.TensorNewExpr:
		rowsT := l.lowerExpr(out, e.Rows)
		colsT := l.lowerExpr(out, e.Cols)
		val := Value{
			Op:    OpTensorNew,
			Type:  typ,
			Left:  rowsT,
			Right: colsT,
		}
		if pool, ok := l.arenaOriginPlace(e); ok {
			val.HasPlace = true
			val.SrcPlace = pool
		}
		t := l.newStmtTemp(typ)
		l.emit(out, &AssignStmt{
			Target: t,
			Value:  val,
			Span:   e.Span,
		})
		return t

	case *ast.DequeNewExpr:
		val := Value{
			Op:   OpDequeNew,
			Type: typ,
		}
		if pool, ok := l.arenaOriginPlace(e); ok {
			val.HasPlace = true
			val.SrcPlace = pool
		}
		t := l.newStmtTemp(typ)
		l.emit(out, &AssignStmt{
			Target: t,
			Value:  val,
			Span:   e.Span,
		})
		return t

	case *ast.MapNewExpr:
		val := Value{
			Op:   OpMapNew,
			Type: typ,
		}
		if pool, ok := l.arenaOriginPlace(e); ok {
			val.HasPlace = true
			val.SrcPlace = pool
		}
		t := l.newStmtTemp(typ)
		l.emit(out, &AssignStmt{
			Target: t,
			Value:  val,
			Span:   e.Span,
		})
		return t

	case *ast.ListNewExpr:
		val := Value{
			Op:   OpListNew,
			Type: typ,
		}
		if pool, ok := l.arenaOriginPlace(e); ok {
			val.HasPlace = true
			val.SrcPlace = pool
		}
		t := l.newStmtTemp(typ)
		l.emit(out, &AssignStmt{
			Target: t,
			Value:  val,
			Span:   e.Span,
		})
		return t

	case *ast.CallExpr:
		val, postDead := l.lowerCallValue(out, e)
		if val.Type == nil || val.Type.Kind == types.Void {
			l.emit(out, &CallStmt{Value: val, Span: e.Span})
			l.emitMarkDead(out, postDead, e.Span)
			return 0
		}
		t := l.newStmtTemp(val.Type)
		l.emit(out, &AssignStmt{
			Target: t,
			Value:  val,
			Span:   e.Span,
		})
		l.emitMarkDead(out, postDead, e.Span)
		return t

	case *ast.StructLit:
		fieldNames := make([]string, len(e.Fields))
		args := make([]TempID, len(e.Fields))
		var postDead []TempID
		for i, f := range e.Fields {
			fieldNames[i] = f.Name
			args[i] = l.lowerExpr(out, f.Value)
			if l.isOwning(l.info.ExprTypes[f.Value]) {
				postDead = append(postDead, args[i])
			}
		}
		t := l.newStmtTemp(typ)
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
		l.emitMarkDead(out, postDead, e.Span)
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
		objType := l.info.ExprTypes[e.Object]
		if objType != nil && objType.Kind == types.Tensor && (e.Field == "len" || e.Field == "rows" || e.Field == "cols") {
			op := OpFieldGet
			if e.Field == "len" {
				op = OpLen
			}
			val := Value{
				Op:        op,
				Type:      types.TypeI64,
				FieldName: e.Field,
			}
			if p, ok := l.tryLowerPlace(out, e.Object); ok {
				val.HasPlace = true
				val.SrcPlace = p
			} else {
				val.Left = l.lowerExpr(out, e.Object)
			}
			t := l.newTemp(types.TypeI64)
			l.emit(out, &AssignStmt{
				Target: t,
				Value:  val,
				Span:   e.Span,
			})
			return t
		}
		if objType != nil && (objType.Kind == types.Array || objType.Kind == types.Slice || objType.Kind == types.List || objType.Kind == types.Deque || objType.Kind == types.Map || objType.Kind == types.String) && e.Field == "len" {
			val := Value{
				Op:   OpLen,
				Type: types.TypeI64,
			}
			if objType.Kind == types.List || objType.Kind == types.Deque || objType.Kind == types.Map || objType.Kind == types.String || objType.Kind == types.Array {
				if p, ok := l.tryLowerPlace(out, e.Object); ok {
					val.HasPlace = true
					val.SrcPlace = p
				} else {
					val.Left = l.lowerExpr(out, e.Object)
				}
			} else {
				val.Left = l.lowerExpr(out, e.Object)
			}
			t := l.newTemp(types.TypeI64)
			l.emit(out, &AssignStmt{
				Target: t,
				Value:  val,
				Span:   e.Span,
			})
			return t
		}
		if l.isOwning(objType) {
			if p, ok := l.tryLowerPlace(out, e.Object); ok {
				t := l.newTemp(typ)
				l.emit(out, &AssignStmt{
					Target: t,
					Value: Value{
						Op:        OpFieldGet,
						Type:      typ,
						FieldName: e.Field,
						HasPlace:  true,
						SrcPlace:  p,
					},
					Span: e.Span,
				})
				return t
			}
		}
		objT := l.lowerExpr(out, e.Object)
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
		var postDead []TempID
		if l.isOwning(l.info.ExprTypes[e.Args[0]]) {
			postDead = append(postDead, payloadT)
		}
		t := l.newStmtTemp(typ)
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
		l.emitMarkDead(out, postDead, e.Span)
		return t

	case *ast.ArrayLit:
		args := make([]TempID, len(e.Elems))
		var postDead []TempID
		for i, elem := range e.Elems {
			args[i] = l.lowerExpr(out, elem)
			if l.isOwning(l.info.ExprTypes[elem]) {
				postDead = append(postDead, args[i])
			}
		}
		t := l.newStmtTemp(typ)
		l.emit(out, &AssignStmt{
			Target: t,
			Value: Value{
				Op:   OpArrayLit,
				Type: typ,
				Args: args,
			},
			Span: e.Span,
		})
		l.emitMarkDead(out, postDead, e.Span)
		return t

	case *ast.ArrayRepeatLit:
		valT := l.lowerExpr(out, e.Value)
		var postDead []TempID
		if l.isOwning(l.info.ExprTypes[e.Value]) {
			postDead = append(postDead, valT)
		}
		var count int64
		if typ != nil && typ.Kind == types.Array {
			count = int64(typ.Len)
		} else {
			n, err := ast.ParseIntRaw(e.CountRaw)
			if err != nil {
				panic(fmt.Sprintf("ir: invalid array repeat count %q: %v", e.CountRaw, err))
			}
			if n > math.MaxInt64 {
				panic(fmt.Sprintf("ir: array repeat count %q overflows int64", e.CountRaw))
			}
			count = int64(n)
		}
		t := l.newStmtTemp(typ)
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
		l.emitMarkDead(out, postDead, e.Span)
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
		return l.lowerSliceExpr(out, e, typ, false)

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
		raw := strings.ReplaceAll(e.Raw, "_", "")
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
		u, err := ast.ParseIntRaw(e.Raw)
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

func (l *lowerer) lowerSliceExpr(out *Block, e *ast.SliceExpr, sliceType *types.Type, promoteBacking bool) TempID {
	objType := l.info.ExprTypes[e.Object]
	if objType != nil && objType.Kind == types.Array {
		return l.lowerSliceFromArrayExpr(out, e.Object, sliceType, e.Start, e.End, e.Span, promoteBacking)
	}
	if objType != nil && objType.Kind == types.List {
		return l.lowerSliceFromListExpr(out, e.Object, sliceType, e.Start, e.End, e.Span, promoteBacking)
	}
	var sliceT TempID
	if promoteBacking {
		if inner, ok := e.Object.(*ast.SliceExpr); ok {
			sliceT = l.lowerSliceExpr(out, inner, objType, true)
		} else {
			sliceT = l.lowerMaybeCoercedExpr(out, e.Object, objType, true)
		}
	} else {
		sliceT = l.lowerExpr(out, e.Object)
	}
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
	resOwning := l.isOwning(resType)
	okOwning := l.isOwning(resType.Ok)
	errOwning := l.isOwning(resType.Err)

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
	if resOwning && errOwning {
		l.emit(thenBlock, &MarkDeadStmt{
			Target: resT,
			Span:   e.Span,
		})
	}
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
	if errOwning {
		l.emit(thenBlock, &MarkDeadStmt{
			Target: errPayloadT,
			Span:   e.Span,
		})
	}
	l.emitDropsForExit(thenBlock, false, errResT, e.Span)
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

	okT := l.newStmtTemp(resType.Ok)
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
	if resOwning && okOwning {
		l.emit(out, &MarkDeadStmt{
			Target: resT,
			Span:   e.Span,
		})
		l.removeFromTopStmtBucket(resT)
	}
	return okT
}

func (l *lowerer) matchBindsOwningPayload(m *ast.MatchExpr) bool {
	for i := range m.Arms {
		arm := &m.Arms[i]
		if arm.Pattern.Binding != "" && l.isOwning(l.info.VarTypes[arm]) {
			return true
		}
	}
	return false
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
		resT = l.newStmtTemp(matchType)
	}

	subjT := l.lowerExpr(out, m.Subject)
	subjType := l.info.ExprTypes[m.Subject]
	subjOwning := l.isOwning(subjType)
	if subjOwning && subjT != 0 && l.matchBindsOwningPayload(m) {
		if _, isIdent := m.Subject.(*ast.IdentExpr); isIdent {
			movedSubjT := l.newStmtTemp(subjType)
			l.moveOrCopyInto(out, movedSubjT, subjT, subjType, m.Span)
			subjT = movedSubjT
		}
	}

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
			l.lowerMatchArmInto(curBlock, arm, subjT, subjOwning, hasRes, resT, matchType)
			break
		}

		condT := l.lowerMatchCond(curBlock, arm.Pattern, subjT, tagT)
		thenBlock := &Block{Span: arm.Span}
		l.lowerMatchArmInto(thenBlock, arm, subjT, subjOwning, hasRes, resT, matchType)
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

func (l *lowerer) lowerMatchArmInto(armBlock *Block, arm *ast.MatchArm, subjT TempID, subjOwning bool, hasRes bool, resT TempID, matchType *types.Type) {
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
		if l.isOwning(bindType) {
			l.trackOwnedLocal(bindID)
			if subjOwning {
				l.emit(armBlock, &MarkDeadStmt{
					Target: subjT,
					Span:   arm.Pattern.Span,
				})
			}
		}
	}

	diverged := false
	if arm.Block != nil {
		for _, stmt := range arm.Block.Stmts {
			if l.lowerStmt(armBlock, stmt) {
				diverged = true
				break
			}
		}
		if !diverged && arm.Tail != nil {
			l.pushStmtTemps()
			tailT := l.lowerExpr(armBlock, arm.Tail)
			tailType := l.info.ExprTypes[arm.Tail]
			if hasRes && tailT != 0 && tailType != nil && tailType.Kind != types.Never && tailType.Kind != types.Void {
				l.moveOrCopyInto(armBlock, resT, tailT, matchType, arm.Span)
			}
			if tailT == 0 && tailType != nil && tailType.Kind == types.Never {
				l.discardStmtTemps()
				diverged = true
			} else {
				l.flushStmtTemps(armBlock, arm.Span)
			}
		}
	} else if arm.Value != nil {
		l.pushStmtTemps()
		valT := l.lowerExpr(armBlock, arm.Value)
		valType := l.info.ExprTypes[arm.Value]
		if hasRes && valT != 0 && valType != nil && valType.Kind != types.Never && valType.Kind != types.Void {
			l.moveOrCopyInto(armBlock, resT, valT, matchType, arm.Span)
		}
		if valT == 0 && valType != nil && valType.Kind == types.Never {
			l.discardStmtTemps()
			diverged = true
		} else {
			l.flushStmtTemps(armBlock, arm.Span)
		}
	}
	if !diverged {
		l.emitScopeLocalDrops(armBlock, arm.Span)
	}
	l.popScope()
}

func (l *lowerer) lowerShortCircuitAnd(out *Block, e *ast.BinaryExpr) TempID {
	lhsT := l.lowerExpr(out, e.Left)
	resT := l.newTemp(types.TypeBool)

	thenBlock := &Block{Span: e.Right.NodeSpan()}
	l.pushStmtTemps()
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
	l.flushStmtTemps(thenBlock, e.Right.NodeSpan())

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
	l.pushStmtTemps()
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
	l.flushStmtTemps(elseBlock, e.Right.NodeSpan())

	l.emit(out, &IfStmt{
		Cond: lhsT,
		Then: thenBlock,
		Else: elseBlock,
		Span: e.Span,
	})
	return resT
}

func (l *lowerer) lowerCallValue(out *Block, e *ast.CallExpr) (Value, []TempID) {
	retType := l.info.ExprTypes[e]
	if checker.IsV11StdlibBuiltin(e.Callee) {
		args := make([]TempID, 0, len(e.Args))
		for _, a := range e.Args {
			args = append(args, l.lowerExpr(out, a))
		}
		return Value{
			Op:     OpStdlib,
			Callee: e.Callee,
			Type:   retType,
			Args:   args,
		}, nil
	}
	switch e.Callee {
	case "Ok":
		valT := l.lowerExpr(out, e.Args[0])
		var postDead []TempID
		if l.isOwning(l.info.ExprTypes[e.Args[0]]) {
			postDead = append(postDead, valT)
		}
		return Value{
			Op:   OpResultOk,
			Type: retType,
			Left: valT,
		}, postDead

	case "Err":
		valT := l.lowerExpr(out, e.Args[0])
		var postDead []TempID
		if l.isOwning(l.info.ExprTypes[e.Args[0]]) {
			postDead = append(postDead, valT)
		}
		return Value{
			Op:   OpResultErr,
			Type: retType,
			Left: valT,
		}, postDead

	case "print", "println":
		args := make([]TempID, len(e.Args))
		for i, arg := range e.Args {
			if l.info.StringAutoBorrow[arg] {
				args[i] = l.lowerStringView(out, arg)
			} else {
				args[i] = l.lowerExpr(out, arg)
			}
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
		}, nil

	case "String":
		val := Value{
			Op:   OpStringNew,
			Type: types.TypeString,
		}
		if pool, ok := l.arenaOriginPlace(e); ok {
			val.HasPlace = true
			val.SrcPlace = pool
		}
		return val, nil

	case "to_string":
		var argT TempID
		if l.info.StringAutoBorrow[e.Args[0]] {
			argT = l.lowerStringView(out, e.Args[0])
		} else {
			argT = l.lowerExpr(out, e.Args[0])
		}
		val := Value{
			Op:   OpStringFromStr,
			Type: types.TypeString,
			Left: argT,
		}
		if pool, ok := l.arenaOriginPlace(e); ok {
			val.HasPlace = true
			val.SrcPlace = pool
		}
		return val, nil

	case "push":
		place := l.lowerPlace(out, e.Args[0])
		valT := l.lowerExpr(out, e.Args[1])
		var postDead []TempID
		if l.isOwning(l.info.ExprTypes[e.Args[1]]) {
			postDead = append(postDead, valT)
		}
		return Value{
			Op:       OpListPush,
			Type:     types.TypeVoid,
			HasPlace: true,
			SrcPlace: place,
			Left:     valT,
		}, postDead

	case "join":
		taskT := l.lowerExpr(out, e.Args[0])
		postDead := []TempID{taskT}
		return Value{
			Op:   OpJoin,
			Type: retType,
			Left: taskT,
		}, postDead

	case "push_back", "push_front":
		place := l.lowerPlace(out, e.Args[0])
		valT := l.lowerExpr(out, e.Args[1])
		var postDead []TempID
		if l.isOwning(l.info.ExprTypes[e.Args[1]]) {
			postDead = append(postDead, valT)
		}
		op := OpDequePushBack
		if e.Callee == "push_front" {
			op = OpDequePushFront
		}
		return Value{
			Op:       op,
			Type:     types.TypeVoid,
			HasPlace: true,
			SrcPlace: place,
			Left:     valT,
		}, postDead

	case "pop_back", "pop_front":
		place := l.lowerPlace(out, e.Args[0])
		op := OpDequePopBack
		if e.Callee == "pop_front" {
			op = OpDequePopFront
		}
		return Value{
			Op:       op,
			Type:     retType,
			HasPlace: true,
			SrcPlace: place,
		}, nil

	case "clear_deque":
		place := l.lowerPlace(out, e.Args[0])
		return Value{
			Op:       OpDequeClear,
			Type:     types.TypeVoid,
			HasPlace: true,
			SrcPlace: place,
		}, nil

	case "map_set":
		place := l.lowerPlace(out, e.Args[0])
		kt := l.lowerExpr(out, e.Args[1])
		vt := l.lowerExpr(out, e.Args[2])
		return Value{
			Op:       OpMapSet,
			Type:     types.TypeVoid,
			HasPlace: true,
			SrcPlace: place,
			Left:     kt,
			Right:    vt,
		}, nil

	case "map_get":
		place := l.lowerPlace(out, e.Args[0])
		kt := l.lowerExpr(out, e.Args[1])
		return Value{
			Op:       OpMapGet,
			Type:     retType,
			HasPlace: true,
			SrcPlace: place,
			Left:     kt,
		}, nil

	case "map_has":
		place := l.lowerPlace(out, e.Args[0])
		kt := l.lowerExpr(out, e.Args[1])
		return Value{
			Op:       OpMapHas,
			Type:     types.TypeBool,
			HasPlace: true,
			SrcPlace: place,
			Left:     kt,
		}, nil

	case "map_remove":
		place := l.lowerPlace(out, e.Args[0])
		kt := l.lowerExpr(out, e.Args[1])
		return Value{
			Op:       OpMapRemove,
			Type:     types.TypeBool,
			HasPlace: true,
			SrcPlace: place,
			Left:     kt,
		}, nil

	case "clear_map":
		place := l.lowerPlace(out, e.Args[0])
		return Value{
			Op:       OpMapClear,
			Type:     types.TypeVoid,
			HasPlace: true,
			SrcPlace: place,
		}, nil

	case "tensor_get":
		at := l.lowerExpr(out, e.Args[0])
		rt := l.lowerExpr(out, e.Args[1])
		ct := l.lowerExpr(out, e.Args[2])
		return Value{
			Op:   OpTensorGet,
			Type: retType,
			Args: []TempID{at, rt, ct},
		}, nil

	case "tensor_set":
		place := l.lowerPlace(out, e.Args[0])
		rt := l.lowerExpr(out, e.Args[1])
		ct := l.lowerExpr(out, e.Args[2])
		vt := l.lowerExpr(out, e.Args[3])
		return Value{
			Op:       OpTensorSet,
			Type:     types.TypeVoid,
			HasPlace: true,
			SrcPlace: place,
			Args:     []TempID{rt, ct, vt},
		}, nil

	case "tensor_fill":
		place := l.lowerPlace(out, e.Args[0])
		vt := l.lowerExpr(out, e.Args[1])
		return Value{
			Op:       OpTensorFill,
			Type:     types.TypeVoid,
			HasPlace: true,
			SrcPlace: place,
			Left:     vt,
		}, nil

	case "tensor_add", "tensor_sub", "tensor_mul", "tensor_scale", "tensor_dot", "tensor_matmul", "tensor_matmul_par":
		op := OpTensorAdd
		switch e.Callee {
		case "tensor_sub":
			op = OpTensorSub
		case "tensor_mul":
			op = OpTensorMul
		case "tensor_scale":
			op = OpTensorScale
		case "tensor_dot":
			op = OpTensorDot
		case "tensor_matmul":
			op = OpTensorMatmul
		case "tensor_matmul_par":
			op = OpTensorMatmulPar
		}
		at := l.lowerExpr(out, e.Args[0])
		bt := l.lowerExpr(out, e.Args[1])
		return Value{
			Op:    op,
			Type:  retType,
			Left:  at,
			Right: bt,
		}, nil

	case "tensor_transpose", "tensor_relu", "tensor_sigmoid", "tensor_tanh", "tensor_softmax", "tensor_sum", "tensor_argmax":
		op := OpTensorTranspose
		switch e.Callee {
		case "tensor_relu":
			op = OpTensorRelu
		case "tensor_sigmoid":
			op = OpTensorSigmoid
		case "tensor_tanh":
			op = OpTensorTanh
		case "tensor_softmax":
			op = OpTensorSoftmax
		case "tensor_sum":
			op = OpTensorSum
		case "tensor_argmax":
			op = OpTensorArgmax
		}
		at := l.lowerExpr(out, e.Args[0])
		return Value{
			Op:   op,
			Type: retType,
			Left: at,
		}, nil

	case "pop":
		place := l.lowerPlace(out, e.Args[0])
		return Value{
			Op:       OpListPop,
			Type:     retType,
			HasPlace: true,
			SrcPlace: place,
		}, nil

	case "clear":
		place := l.lowerPlace(out, e.Args[0])
		return Value{
			Op:       OpListClear,
			Type:     types.TypeVoid,
			HasPlace: true,
			SrcPlace: place,
		}, nil

	case "push_str":
		place := l.lowerPlace(out, e.Args[0])
		var partT TempID
		if l.info.StringAutoBorrow[e.Args[1]] {
			partT = l.lowerStringView(out, e.Args[1])
		} else {
			partT = l.lowerExpr(out, e.Args[1])
		}
		return Value{
			Op:       OpStringPush,
			Type:     types.TypeVoid,
			HasPlace: true,
			SrcPlace: place,
			Left:     partT,
		}, nil

	case "clear_str":
		place := l.lowerPlace(out, e.Args[0])
		return Value{
			Op:       OpStringClear,
			Type:     types.TypeVoid,
			HasPlace: true,
			SrcPlace: place,
		}, nil

	case "Arena":
		capT := l.lowerExpr(out, e.Args[0])
		return Value{
			Op:   OpArenaNew,
			Type: types.TypeArena,
			Left: capT,
		}, nil

	case "arena_reset":
		place := l.lowerPlace(out, e.Args[0])
		return Value{
			Op:       OpArenaReset,
			Type:     types.TypeVoid,
			HasPlace: true,
			SrcPlace: place,
		}, nil

	case "arena_used":
		val := Value{
			Op:   OpArenaUsed,
			Type: types.TypeI64,
		}
		if p, ok := l.tryLowerPlace(out, e.Args[0]); ok {
			val.HasPlace = true
			val.SrcPlace = p
		} else {
			val.Left = l.lowerExpr(out, e.Args[0])
		}
		return val, nil

	case "arena_cap":
		val := Value{
			Op:   OpArenaCap,
			Type: types.TypeI64,
		}
		if p, ok := l.tryLowerPlace(out, e.Args[0]); ok {
			val.HasPlace = true
			val.SrcPlace = p
		} else {
			val.Left = l.lowerExpr(out, e.Args[0])
		}
		return val, nil

	case "wrapping_add", "wrapping_sub", "wrapping_mul",
		"saturating_add", "saturating_sub", "saturating_mul":
		leftT := l.lowerExpr(out, e.Args[0])
		rightT := l.lowerExpr(out, e.Args[1])
		var op Op
		switch e.Callee {
		case "wrapping_add":
			op = OpWrappingAdd
		case "wrapping_sub":
			op = OpWrappingSub
		case "wrapping_mul":
			op = OpWrappingMul
		case "saturating_add":
			op = OpSaturatingAdd
		case "saturating_sub":
			op = OpSaturatingSub
		case "saturating_mul":
			op = OpSaturatingMul
		}
		return Value{
			Op:    op,
			Type:  retType,
			Left:  leftT,
			Right: rightT,
		}, nil

	case "mmio_read_u8", "mmio_read_u16", "mmio_read_u32":
		addrT := l.lowerExpr(out, e.Args[0])
		var widthType *types.Type
		switch e.Callee {
		case "mmio_read_u8":
			widthType = types.TypeU8
		case "mmio_read_u16":
			widthType = types.TypeU16
		case "mmio_read_u32":
			widthType = types.TypeU32
		}
		return Value{
			Op:   OpMmioRead,
			Type: widthType,
			Left: addrT,
		}, nil

	case "mmio_write_u8", "mmio_write_u16", "mmio_write_u32":
		addrT := l.lowerExpr(out, e.Args[0])
		valT := l.lowerExpr(out, e.Args[1])
		var widthType *types.Type
		switch e.Callee {
		case "mmio_write_u8":
			widthType = types.TypeU8
		case "mmio_write_u16":
			widthType = types.TypeU16
		case "mmio_write_u32":
			widthType = types.TypeU32
		}
		return Value{
			Op:      OpMmioWrite,
			Type:    types.TypeVoid,
			SrcType: widthType,
			Left:    addrT,
			Right:   valT,
		}, nil

	case "sort":
		place := l.lowerPlace(out, e.Args[0])
		argType := l.info.ExprTypes[e.Args[0]]
		var elemType *types.Type
		if argType != nil {
			elemType = argType.Elem
		}
		return Value{
			Op:       OpSort,
			Type:     types.TypeVoid,
			SrcType:  elemType,
			SrcPlace: place,
		}, nil

	case "assert":
		condT := l.lowerExpr(out, e.Args[0])
		msg := fmt.Sprintf("assertion failed at %s:%d:%d", filepath.Base(e.Span.File), e.Span.Line, e.Span.Col)
		return Value{
			Op:     OpAssert,
			Type:   types.TypeVoid,
			Left:   condT,
			StrVal: msg,
		}, nil

	case "assert_eq":
		lt := l.lowerExpr(out, e.Args[0])
		rt := l.lowerExpr(out, e.Args[1])
		eqVal := Value{
			Op:    OpEq,
			Type:  types.TypeBool,
			Left:  lt,
			Right: rt,
		}
		eqT := l.newTemp(types.TypeBool)
		out.Stmts = append(out.Stmts, &AssignStmt{
			Target: eqT,
			Value:  eqVal,
			Span:   e.Span,
		})
		msg := fmt.Sprintf("assert_eq failed at %s:%d:%d", filepath.Base(e.Span.File), e.Span.Line, e.Span.Col)
		return Value{
			Op:     OpAssert,
			Type:   types.TypeVoid,
			Left:   eqT,
			StrVal: msg,
		}, nil
	}

	sig := l.info.Funcs[e.Callee]
	args := make([]TempID, len(e.Args))
	argModes := make([]PassMode, len(e.Args))
	var argPlaces []Place
	var argHasPlace []bool
	var hasAnyPlace bool
	var postDead []TempID

	for i, arg := range e.Args {
		var paramType *types.Type
		mode := PassRead
		if sig != nil && i < len(sig.Params) {
			paramType = sig.Params[i]
		}
		if sig != nil && i < len(sig.ParamModes) {
			mode = mapPassMode(sig.ParamModes[i])
		}
		argModes[i] = mode

		if l.info.StringAutoBorrow[arg] {
			args[i] = l.lowerStringView(out, arg)
			continue
		}

		needsPtrBorrow := (mode == PassRead && l.isOwning(paramType)) ||
			(mode == PassMut && (paramType == nil || paramType.Kind != types.Slice))
		if needsPtrBorrow {
			if p, ok := l.tryLowerPlace(out, arg); ok {
				if !hasAnyPlace {
					argPlaces = make([]Place, len(e.Args))
					argHasPlace = make([]bool, len(e.Args))
					hasAnyPlace = true
				}
				argHasPlace[i] = true
				argPlaces[i] = p
				args[i] = p.Root
				continue
			}
		}

		args[i] = l.lowerMaybeCoercedExpr(out, arg, paramType, false)
		if mode == PassTake && l.isOwning(paramType) {
			postDead = append(postDead, args[i])
		}
	}

	val := Value{
		Op:       OpCall,
		Type:     retType,
		Callee:   e.Callee,
		Args:     args,
		ArgModes: argModes,
		IsExtern: sig != nil && sig.IsExtern,
	}
	if hasAnyPlace {
		val.ArgPlaces = argPlaces
		val.ArgHasPlace = argHasPlace
	}
	return val, postDead
}

func parseIntLit(e *ast.IntLit) int64 {
	u, err := ast.ParseIntRaw(e.Raw)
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
	case lexer.Amp:
		return OpBitAnd
	case lexer.Pipe:
		return OpBitOr
	case lexer.Caret:
		return OpBitXor
	case lexer.Shl:
		return OpShl
	case lexer.Shr:
		return OpShr
	default:
		panic(fmt.Sprintf("ir: unsupported binary op %v", op))
	}
}
