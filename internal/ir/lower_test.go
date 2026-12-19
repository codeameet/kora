package ir_test

import (
	"math"
	"testing"

	"kora/internal/checker"
	"kora/internal/diag"
	"kora/internal/ir"
	"kora/internal/parser"
	"kora/internal/types"
)

func lowerSource(t *testing.T, src string) *ir.Module {
	t.Helper()
	diags := &diag.Bag{}
	prog := parser.Parse("test.kora", src, diags)
	if diags.HasErrors() {
		t.Fatalf("parse errors:\n%s", diags.FormatHuman(src))
	}
	info := checker.Check(prog, diags)
	if diags.HasErrors() {
		t.Fatalf("check errors:\n%s", diags.FormatHuman(src))
	}
	return ir.Lower(prog, info)
}

func findFunc(t *testing.T, mod *ir.Module, name string) *ir.Function {
	t.Helper()
	for _, fn := range mod.Funcs {
		if fn.Name == name {
			return fn
		}
	}
	t.Fatalf("function %q not found in lowered module", name)
	return nil
}

func countCalls(block *ir.Block, callee string) int {
	if block == nil {
		return 0
	}
	n := 0
	for _, stmt := range block.Stmts {
		switch s := stmt.(type) {
		case *ir.Block:
			n += countCalls(s, callee)
		case *ir.AssignStmt:
			if s.Value.Op == ir.OpCall && s.Value.Callee == callee {
				n++
			}
		case *ir.CallStmt:
			if s.Value.Op == ir.OpCall && s.Value.Callee == callee {
				n++
			}
		case *ir.IfStmt:
			n += countCalls(s.Then, callee)
			n += countCalls(s.Else, callee)
		case *ir.WhileStmt:
			n += countCalls(s.CondBlock, callee)
			n += countCalls(s.Body, callee)
		}
	}
	return n
}

func findFirstWhile(block *ir.Block) *ir.WhileStmt {
	if block == nil {
		return nil
	}
	for _, stmt := range block.Stmts {
		switch s := stmt.(type) {
		case *ir.WhileStmt:
			return s
		case *ir.IfStmt:
			if w := findFirstWhile(s.Then); w != nil {
				return w
			}
			if w := findFirstWhile(s.Else); w != nil {
				return w
			}
		case *ir.Block:
			if w := findFirstWhile(s); w != nil {
				return w
			}
		}
	}
	return nil
}

func findFirstIf(block *ir.Block) *ir.IfStmt {
	if block == nil {
		return nil
	}
	for _, stmt := range block.Stmts {
		switch s := stmt.(type) {
		case *ir.IfStmt:
			return s
		case *ir.Block:
			if i := findFirstIf(s); i != nil {
				return i
			}
		}
	}
	return nil
}

func TestLowerForLoopSingleEval(t *testing.T) {
	src := `
fn start() -> i64 {
	return 0
}
fn end() -> i64 {
	return 10
}
fn main() {
	let mut acc = 0
	for i in start()..end() {
		if i == 3 {
			continue
		}
		acc = acc + i
	}
}
`
	mod := lowerSource(t, src)
	mainFn := findFunc(t, mod, "main")

	// start() and end() must each be evaluated exactly once across the entire function.
	if got := countCalls(mainFn.Body, "start"); got != 1 {
		t.Fatalf("expected start() to be called exactly once, got %d", got)
	}
	if got := countCalls(mainFn.Body, "end"); got != 1 {
		t.Fatalf("expected end() to be called exactly once, got %d", got)
	}

	// Verify the loop is wrapped in an if (start < end) guard containing a WhileStmt.
	guard := findFirstIf(mainFn.Body)
	if guard == nil {
		t.Fatalf("expected IfStmt guard (start < end) around lowered for loop")
	}
	ws := findFirstWhile(guard.Then)
	if ws == nil {
		t.Fatalf("expected WhileStmt inside for-loop guard's Then branch")
	}

	// Neither start() nor end() may appear inside CondBlock or Body.
	if got := countCalls(ws.CondBlock, "start"); got != 0 {
		t.Fatalf("start() must not be called inside WhileStmt.CondBlock, got %d", got)
	}
	if got := countCalls(ws.CondBlock, "end"); got != 0 {
		t.Fatalf("end() must not be called inside WhileStmt.CondBlock, got %d", got)
	}
	if got := countCalls(ws.Body, "start"); got != 0 {
		t.Fatalf("start() must not be called inside WhileStmt.Body, got %d", got)
	}
	if got := countCalls(ws.Body, "end"); got != 0 {
		t.Fatalf("end() must not be called inside WhileStmt.Body, got %d", got)
	}

	// Verify the guard condition came from OpLt (start < end).
	foundLt := false
	for _, stmt := range mainFn.Body.Stmts {
		if as, ok := stmt.(*ir.AssignStmt); ok && as.Target == guard.Cond && as.Value.Op == ir.OpLt {
			foundLt = true
			break
		}
	}
	if !foundLt {
		t.Fatalf("expected guard condition to be computed with OpLt (start < end)")
	}

	// Verify the first statement of WhileStmt.Body is the overflow-free `first` step header:
	// if first { first = false; i = start } else { if i == end - 1 { break }; i = i + 1 }
	if len(ws.Body.Stmts) < 2 {
		t.Fatalf("expected WhileStmt.Body to contain step header + lowered body, got %d stmt(s)", len(ws.Body.Stmts))
	}
	header, ok := ws.Body.Stmts[0].(*ir.IfStmt)
	if !ok {
		t.Fatalf("expected first statement of WhileStmt.Body to be IfStmt header, got %T", ws.Body.Stmts[0])
	}
	if header.Else == nil {
		t.Fatalf("expected step header IfStmt to have Else branch for increment/break")
	}

	// Confirm Else branch checks OpSub (end - 1), OpEq (i == end - 1), contains BreakStmt, and OpAdd (i + 1).
	var hasSub, hasEq, hasBreak, hasAdd bool
	for _, stmt := range header.Else.Stmts {
		switch s := stmt.(type) {
		case *ir.AssignStmt:
			switch s.Value.Op {
			case ir.OpSub:
				hasSub = true
			case ir.OpEq:
				hasEq = true
			case ir.OpAdd:
				hasAdd = true
			}
		case *ir.IfStmt:
			for _, inner := range s.Then.Stmts {
				if _, ok := inner.(*ir.BreakStmt); ok {
					hasBreak = true
				}
			}
		}
	}
	if !hasSub || !hasEq || !hasBreak || !hasAdd {
		t.Fatalf("expected header Else to contain OpSub, OpEq, BreakStmt, and OpAdd; got sub=%v eq=%v break=%v add=%v",
			hasSub, hasEq, hasBreak, hasAdd)
	}
}

func TestLowerShortCircuitAndOr(t *testing.T) {
	src := `
fn lhs() -> bool {
	return true
}
fn rhs() -> bool {
	return false
}
fn main() {
	let a = lhs() and rhs()
	let b = lhs() or rhs()
}
`
	mod := lowerSource(t, src)
	mainFn := findFunc(t, mod, "main")

	var ifs []*ir.IfStmt
	for _, stmt := range mainFn.Body.Stmts {
		if ifStmt, ok := stmt.(*ir.IfStmt); ok {
			ifs = append(ifs, ifStmt)
		}
	}
	if len(ifs) != 2 {
		t.Fatalf("expected 2 IfStmts for short-circuit `and` and `or`, got %d", len(ifs))
	}

	// For `a = lhs() and rhs()`: rhs() must run ONLY in Then branch, Else sets false.
	andIf := ifs[0]
	if andIf.Then == nil || andIf.Else == nil {
		t.Fatalf("expected short-circuit `and` IfStmt to have both Then and Else branches")
	}
	if got := countCalls(andIf.Then, "rhs"); got != 1 {
		t.Fatalf("expected rhs() in Then branch of `and`, got %d", got)
	}
	if got := countCalls(andIf.Else, "rhs"); got != 0 {
		t.Fatalf("expected no rhs() in Else branch of `and`, got %d", got)
	}
	foundFalse := false
	for _, stmt := range andIf.Else.Stmts {
		if as, ok := stmt.(*ir.AssignStmt); ok && as.Value.Op == ir.OpConstBool && !as.Value.BoolVal {
			foundFalse = true
		}
	}
	if !foundFalse {
		t.Fatalf("expected Else branch of `and` to assign false")
	}

	// For `b = lhs() or rhs()`: Then sets true, rhs() must run ONLY in Else branch.
	orIf := ifs[1]
	if orIf.Then == nil || orIf.Else == nil {
		t.Fatalf("expected short-circuit `or` IfStmt to have both Then and Else branches")
	}
	if got := countCalls(orIf.Then, "rhs"); got != 0 {
		t.Fatalf("expected no rhs() in Then branch of `or`, got %d", got)
	}
	if got := countCalls(orIf.Else, "rhs"); got != 1 {
		t.Fatalf("expected rhs() in Else branch of `or`, got %d", got)
	}
	foundTrue := false
	for _, stmt := range orIf.Then.Stmts {
		if as, ok := stmt.(*ir.AssignStmt); ok && as.Value.Op == ir.OpConstBool && as.Value.BoolVal {
			foundTrue = true
		}
	}
	if !foundTrue {
		t.Fatalf("expected Then branch of `or` to assign true")
	}
}

func TestLowerPassModeDefaultRead(t *testing.T) {
	src := `
fn add(a: i64, b: i64, flag: bool, msg: str) -> i64 {
	return a + b
}
fn main() {
	let x = add(1, 2, true, "ok")
}
`
	mod := lowerSource(t, src)
	addFn := findFunc(t, mod, "add")
	if len(addFn.Params) != 4 {
		t.Fatalf("expected 4 params on add, got %d", len(addFn.Params))
	}
	for _, p := range addFn.Params {
		if p.Mode != ir.PassRead {
			t.Fatalf("expected param %q to have PassRead, got %v", p.Name, p.Mode)
		}
	}
	if addFn.Return != types.I64 {
		t.Fatalf("expected add return type i64, got %v", addFn.Return)
	}
}

func TestLowerInt64Min(t *testing.T) {
	src := `
fn main() {
	let lo: i64 = -9223372036854775808
	let hi: i64 = 9223372036854775807
}
`
	mod := lowerSource(t, src)
	mainFn := findFunc(t, mod, "main")

	var foundMin, foundMax bool
	for _, stmt := range mainFn.Body.Stmts {
		if as, ok := stmt.(*ir.AssignStmt); ok && as.Value.Op == ir.OpConstInt {
			if as.Value.IntVal == math.MinInt64 {
				foundMin = true
			}
			if as.Value.IntVal == math.MaxInt64 {
				foundMax = true
			}
		}
	}
	if !foundMin {
		t.Fatalf("expected OpConstInt with exact value math.MinInt64 (%d)", int64(math.MinInt64))
	}
	if !foundMax {
		t.Fatalf("expected OpConstInt with exact value math.MaxInt64 (%d)", int64(math.MaxInt64))
	}
}

func TestLowerWhileCondBlockAndSpans(t *testing.T) {
	src := `
fn cond() -> bool {
	return false
}
fn main() {
	while cond() {
		println("loop")
	}
}
`
	mod := lowerSource(t, src)
	mainFn := findFunc(t, mod, "main")
	ws := findFirstWhile(mainFn.Body)
	if ws == nil {
		t.Fatalf("expected WhileStmt")
	}
	if got := countCalls(ws.CondBlock, "cond"); got != 1 {
		t.Fatalf("expected cond() inside WhileStmt.CondBlock, got %d", got)
	}
	if ws.NodeSpan().Line != 6 {
		t.Fatalf("expected while stmt span line 6, got %d", ws.NodeSpan().Line)
	}
	// println("loop") lowers to AssignStmt(OpConstStr) + CallStmt(OpPrintln).
	if len(ws.Body.Stmts) != 2 {
		t.Fatalf("expected 2 stmts in while body, got %d", len(ws.Body.Stmts))
	}
	strAssign, ok := ws.Body.Stmts[0].(*ir.AssignStmt)
	if !ok || strAssign.Value.Op != ir.OpConstStr || strAssign.Value.StrVal != "loop" {
		t.Fatalf("expected AssignStmt with OpConstStr(\"loop\"), got %T", ws.Body.Stmts[0])
	}
	cs, ok := ws.Body.Stmts[1].(*ir.CallStmt)
	if !ok || cs.Value.Op != ir.OpPrintln {
		t.Fatalf("expected CallStmt with OpPrintln, got %T", ws.Body.Stmts[1])
	}
	if cs.NodeSpan().Line != 7 {
		t.Fatalf("expected println span line 7, got %d", cs.NodeSpan().Line)
	}
}

func TestLowerShadowingUsesDistinctTempIDs(t *testing.T) {
	src := `
fn main() {
	let x = 1
	{
		let x = x + 2
		println(x)
	}
	println(x)
}
`
	mod := lowerSource(t, src)
	mainFn := findFunc(t, mod, "main")

	var xLocals []ir.Local
	for _, l := range mainFn.Locals {
		if l.Name == "x" {
			xLocals = append(xLocals, l)
		}
	}
	if len(xLocals) != 2 {
		t.Fatalf("expected 2 distinct locals named 'x', got %d", len(xLocals))
	}
	if xLocals[0].ID == xLocals[1].ID {
		t.Fatalf("expected distinct TempIDs for shadowed 'x', both are %d", xLocals[0].ID)
	}

	// Verify the inner `let x = x + 2` reads the outer `x` (xLocals[0].ID).
	innerBlock, ok := mainFn.Body.Stmts[2].(*ir.Block)
	if !ok {
		t.Fatalf("expected nested Block at stmt 2, got %T", mainFn.Body.Stmts[2])
	}
	foundOuterRead := false
	for _, stmt := range innerBlock.Stmts {
		if as, ok := stmt.(*ir.AssignStmt); ok && as.Value.Op == ir.OpAdd {
			if as.Value.Left == xLocals[0].ID {
				foundOuterRead = true
			}
		}
	}
	if !foundOuterRead {
		t.Fatalf("expected inner `x + 2` to read outer x temp %d", xLocals[0].ID)
	}
}

func TestLowerCastAndOperators(t *testing.T) {
	src := `
fn main() {
	let x: i64 = 42
	let y: f64 = x as f64
	let z: i64 = -x
	let b: bool = not (x == 0)
	print(y)
}
`
	mod := lowerSource(t, src)
	mainFn := findFunc(t, mod, "main")

	var hasCast, hasNeg, hasNot, hasPrint bool
	for _, stmt := range mainFn.Body.Stmts {
		switch s := stmt.(type) {
		case *ir.AssignStmt:
			if s.Value.Op == ir.OpCast && s.Value.SrcType == types.I64 && s.Value.Type == types.F64 {
				hasCast = true
			}
			if s.Value.Op == ir.OpNeg && s.Value.Type == types.I64 {
				hasNeg = true
			}
			if s.Value.Op == ir.OpNot && s.Value.Type == types.Bool {
				hasNot = true
			}
		case *ir.CallStmt:
			if s.Value.Op == ir.OpPrint {
				hasPrint = true
			}
		}
	}
	if !hasCast || !hasNeg || !hasNot || !hasPrint {
		t.Fatalf("missing expected ops: cast=%v neg=%v not=%v print=%v", hasCast, hasNeg, hasNot, hasPrint)
	}
}
