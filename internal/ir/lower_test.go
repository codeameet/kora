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

func countAssignsTo(block *ir.Block, target ir.TempID) int {
	if block == nil {
		return 0
	}
	n := 0
	for _, stmt := range block.Stmts {
		switch s := stmt.(type) {
		case *ir.Block:
			n += countAssignsTo(s, target)
		case *ir.AssignStmt:
			if s.Target == target {
				n++
			}
		case *ir.IfStmt:
			n += countAssignsTo(s.Then, target)
			n += countAssignsTo(s.Else, target)
		case *ir.WhileStmt:
			n += countAssignsTo(s.CondBlock, target)
			n += countAssignsTo(s.Body, target)
		}
	}
	return n
}

func collectAssigns(block *ir.Block) []*ir.AssignStmt {
	if block == nil {
		return nil
	}
	var out []*ir.AssignStmt
	for _, stmt := range block.Stmts {
		switch s := stmt.(type) {
		case *ir.Block:
			out = append(out, collectAssigns(s)...)
		case *ir.AssignStmt:
			out = append(out, s)
		case *ir.IfStmt:
			out = append(out, collectAssigns(s.Then)...)
			out = append(out, collectAssigns(s.Else)...)
		case *ir.WhileStmt:
			out = append(out, collectAssigns(s.CondBlock)...)
			out = append(out, collectAssigns(s.Body)...)
		}
	}
	return out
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

func findLocal(fn *ir.Function, id ir.TempID) (ir.Local, bool) {
	for _, l := range fn.Locals {
		if l.ID == id {
			return l, true
		}
	}
	return ir.Local{}, false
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
	if mod.Registry == nil {
		t.Fatalf("expected non-nil Module.Registry")
	}
	mainFn := findFunc(t, mod, "main")

	if got := countCalls(mainFn.Body, "start"); got != 1 {
		t.Fatalf("expected start() to be called exactly once, got %d", got)
	}
	if got := countCalls(mainFn.Body, "end"); got != 1 {
		t.Fatalf("expected end() to be called exactly once, got %d", got)
	}

	guard := findFirstIf(mainFn.Body)
	if guard == nil {
		t.Fatalf("expected IfStmt guard (start < end) around lowered for loop")
	}
	ws := findFirstWhile(guard.Then)
	if ws == nil {
		t.Fatalf("expected WhileStmt inside for-loop guard's Then branch")
	}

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
	if !addFn.Return.Equal(types.TypeI64) {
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
		if as, ok := stmt.(*ir.AssignStmt); ok && as.Value.Op == ir.OpConstInt && as.Value.Type.Equal(types.TypeI64) {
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
			if s.Value.Op == ir.OpCast && s.Value.SrcType.Equal(types.TypeI64) && s.Value.Type.Equal(types.TypeF64) {
				hasCast = true
			}
			if s.Value.Op == ir.OpNeg && s.Value.Type.Equal(types.TypeI64) {
				hasNeg = true
			}
			if s.Value.Op == ir.OpNot && s.Value.Type.Equal(types.TypeBool) {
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

// --- v0.2 Tests ---

func TestLowerPassMutForSliceParam(t *testing.T) {
	src := `
fn update(mut xs: []i32, ys: []i32, n: i64) {
	xs[n] = ys[n]
}
fn main() {
	let mut a: [i32; 2] = [1, 2]
	let b: [i32; 2] = [3, 4]
	update(a, b, 0)
}
`
	mod := lowerSource(t, src)
	fn := findFunc(t, mod, "update")
	if len(fn.Params) != 3 {
		t.Fatalf("expected 3 params, got %d", len(fn.Params))
	}
	if fn.Params[0].Mode != ir.PassMut {
		t.Fatalf("expected mut slice param xs to have PassMut, got %v", fn.Params[0].Mode)
	}
	if !fn.Params[0].Type.Equal(types.NewSlice(types.TypeI32)) {
		t.Fatalf("expected xs type []i32, got %v", fn.Params[0].Type)
	}
	if fn.Params[1].Mode != ir.PassRead {
		t.Fatalf("expected read-only slice param ys to have PassRead, got %v", fn.Params[1].Mode)
	}
	if fn.Params[2].Mode != ir.PassRead {
		t.Fatalf("expected scalar param n to have PassRead, got %v", fn.Params[2].Mode)
	}
}

func TestLowerArrayRepeatSingleEval(t *testing.T) {
	src := `
fn make_val() -> i32 {
	return 7
}
fn main() {
	let arr: [i32; 4] = [make_val(); 4]
}
`
	mod := lowerSource(t, src)
	mainFn := findFunc(t, mod, "main")

	if got := countCalls(mainFn.Body, "make_val"); got != 1 {
		t.Fatalf("expected make_val() to be called exactly once for [make_val(); 4], got %d", got)
	}

	var callTemp ir.TempID
	var repeatVal *ir.Value
	for _, stmt := range mainFn.Body.Stmts {
		as, ok := stmt.(*ir.AssignStmt)
		if !ok {
			continue
		}
		if as.Value.Op == ir.OpCall && as.Value.Callee == "make_val" {
			callTemp = as.Target
		}
		if as.Value.Op == ir.OpArrayRepeat {
			v := as.Value
			repeatVal = &v
		}
	}
	if repeatVal == nil {
		t.Fatalf("expected OpArrayRepeat in main")
	}
	if repeatVal.Left != callTemp || repeatVal.IntVal != 4 {
		t.Fatalf("expected OpArrayRepeat(Left=%d, IntVal=4), got Left=%d IntVal=%d",
			callTemp, repeatVal.Left, repeatVal.IntVal)
	}
	if !repeatVal.Type.Equal(types.NewArray(types.TypeI32, 4)) {
		t.Fatalf("expected OpArrayRepeat type [i32; 4], got %v", repeatVal.Type)
	}
}

func TestLowerPlaceAssignment(t *testing.T) {
	src := `
struct Joint {
	torque: f64,
}
fn main() {
	let mut a: [Joint; 2] = [Joint { torque: 0.0 }, Joint { torque: 0.0 }]
	let i = 1
	a[i].torque = 1.5
}
`
	mod := lowerSource(t, src)
	mainFn := findFunc(t, mod, "main")

	var aID ir.TempID
	for _, l := range mainFn.Locals {
		if l.Name == "a" {
			aID = l.ID
		}
	}
	if aID == 0 {
		t.Fatalf("expected local 'a'")
	}

	var placeStmt *ir.AssignPlaceStmt
	for _, stmt := range mainFn.Body.Stmts {
		if ap, ok := stmt.(*ir.AssignPlaceStmt); ok {
			placeStmt = ap
		}
	}
	if placeStmt == nil {
		t.Fatalf("expected AssignPlaceStmt for a[i].torque = 1.5")
	}
	if placeStmt.Target.Root != aID {
		t.Fatalf("expected place root %d ('a'), got %d", aID, placeStmt.Target.Root)
	}
	if len(placeStmt.Target.Steps) != 2 {
		t.Fatalf("expected 2 place steps, got %d", len(placeStmt.Target.Steps))
	}
	if placeStmt.Target.Steps[0].Kind != ir.StepIndex || placeStmt.Target.Steps[0].Index == 0 {
		t.Fatalf("expected step 0 StepIndex with non-zero temp, got %+v", placeStmt.Target.Steps[0])
	}
	if placeStmt.Target.Steps[1].Kind != ir.StepField || placeStmt.Target.Steps[1].Field != "torque" {
		t.Fatalf("expected step 1 StepField(\"torque\"), got %+v", placeStmt.Target.Steps[1])
	}
}

func TestLowerSliceFromArrAndRvalueTemp(t *testing.T) {
	src := `
struct Robot {
	joints: [i64; 3],
}
fn foo(xs: []i64) -> i64 {
	return xs.len
}
fn main() {
	let arr: [i64; 3] = [1, 2, 3]
	let r = Robot { joints: [4, 5, 6] }
	let n1 = foo(arr)
	let n2 = foo([1, 2, 3])
	let s = r.joints[1..3]
}
`
	mod := lowerSource(t, src)
	mainFn := findFunc(t, mod, "main")

	var arrID, rID ir.TempID
	for _, l := range mainFn.Locals {
		switch l.Name {
		case "arr":
			arrID = l.ID
		case "r":
			rID = l.ID
		}
	}

	var slices []ir.Value
	for _, as := range collectAssigns(mainFn.Body) {
		if as.Value.Op == ir.OpSliceFromArr {
			slices = append(slices, as.Value)
		}
	}
	if len(slices) != 3 {
		t.Fatalf("expected 3 OpSliceFromArr ops (arr, rvalue, r.joints[1..3]), got %d", len(slices))
	}

	// 1. foo(arr): SrcPlace points directly at `arr` (no hidden copy).
	s0 := slices[0]
	if !s0.HasPlace || s0.SrcPlace.Root != arrID || len(s0.SrcPlace.Steps) != 0 {
		t.Fatalf("expected foo(arr) SrcPlace to point directly to arr (%d), got HasPlace=%v %+v", arrID, s0.HasPlace, s0.SrcPlace)
	}
	if s0.HasBounds {
		t.Fatalf("expected foo(arr) to have HasBounds=false")
	}

	// 2. foo([1, 2, 3]): SrcPlace points at a hidden unnamed local temp of type [i64; 3].
	s1 := slices[1]
	if !s1.HasPlace || s1.SrcPlace.Root == arrID || len(s1.SrcPlace.Steps) != 0 {
		t.Fatalf("expected foo([1, 2, 3]) SrcPlace to point to hidden local temp, got %+v", s1.SrcPlace)
	}
	tmpLocal, ok := findLocal(mainFn, s1.SrcPlace.Root)
	if !ok || tmpLocal.Name != "" || !tmpLocal.Type.Equal(types.NewArray(types.TypeI64, 3)) {
		t.Fatalf("expected unnamed [i64; 3] temp local for rvalue slice, got %+v (found=%v)", tmpLocal, ok)
	}

	// 3. r.joints[1..3]: SrcPlace points to r.joints with HasBounds=true and 2 bound temps.
	s2 := slices[2]
	if !s2.HasPlace || s2.SrcPlace.Root != rID || len(s2.SrcPlace.Steps) != 1 ||
		s2.SrcPlace.Steps[0].Kind != ir.StepField || s2.SrcPlace.Steps[0].Field != "joints" {
		t.Fatalf("expected r.joints[1..3] SrcPlace at r.joints, got %+v", s2.SrcPlace)
	}
	if !s2.HasBounds || len(s2.Args) != 2 {
		t.Fatalf("expected r.joints[1..3] HasBounds=true with 2 bound temps, got HasBounds=%v Args=%v", s2.HasBounds, s2.Args)
	}
}

func TestLowerMatchAndDivergingArm(t *testing.T) {
	src := `
enum Msg {
	Ping,
	Data(i32),
}
fn get_res() -> Result<i32, str> {
	return Ok(10)
}
fn handle() -> Result<i32, str> {
	let v = match get_res() {
		Ok(x) => x,
		Err(e) => return Err(e),
	}
	return Ok(v)
}
fn main() {
	let m = Msg.Data(42)
	let out: i32 = match m {
		Msg.Ping => 0,
		Msg.Data(d) => d,
	}
}
`
	mod := lowerSource(t, src)
	handleFn := findFunc(t, mod, "handle")

	// Subject `get_res()` must be evaluated exactly once.
	if got := countCalls(handleFn.Body, "get_res"); got != 1 {
		t.Fatalf("expected get_res() to be called exactly once, got %d", got)
	}

	// Find `v` copy target and the matchResultT it copies from.
	var vID, matchResID ir.TempID
	for _, l := range handleFn.Locals {
		if l.Name == "v" {
			vID = l.ID
		}
	}
	for _, as := range collectAssigns(handleFn.Body) {
		if as.Target == vID && as.Value.Op == ir.OpCopy {
			matchResID = as.Value.Left
		}
	}
	if matchResID == 0 {
		t.Fatalf("expected let v to copy from match result temp")
	}

	// Only Ok(x) arm should assign matchResID; bare `return Err(e)` arm must skip assigning it.
	if got := countAssignsTo(handleFn.Body, matchResID); got != 1 {
		t.Fatalf("expected matchResultT (%d) to be assigned exactly once (skipping diverging Err arm), got %d", matchResID, got)
	}

	// Verify Err payload binding `e` is bound once with OpPayload(Tag=1).
	var payloadErrCount int
	var hasRet bool
	ifStmt := findFirstIf(handleFn.Body)
	if ifStmt == nil || ifStmt.Else == nil {
		t.Fatalf("expected IfStmt with Else for Result match")
	}
	for _, stmt := range ifStmt.Else.Stmts {
		if as, ok := stmt.(*ir.AssignStmt); ok && as.Value.Op == ir.OpPayload && as.Value.Tag == 1 {
			payloadErrCount++
		}
		if _, ok := stmt.(*ir.ReturnStmt); ok {
			hasRet = true
		}
	}
	if payloadErrCount != 1 || !hasRet {
		t.Fatalf("expected Err arm to bind payload once (got %d) and emit ReturnStmt (got %v)", payloadErrCount, hasRet)
	}

	// Verify enum literal & match payload binding in main.
	mainFn := findFunc(t, mod, "main")
	var hasEnumLit, hasTag, hasEnumPayload bool
	for _, as := range collectAssigns(mainFn.Body) {
		if as.Value.Op == ir.OpEnumLit && as.Value.HasPayload && as.Value.Tag == 1 {
			hasEnumLit = true
		}
		if as.Value.Op == ir.OpTag {
			hasTag = true
		}
		if as.Value.Op == ir.OpPayload && as.Value.Tag == 1 && as.Value.Type.Equal(types.TypeI32) {
			hasEnumPayload = true
		}
	}
	if !hasEnumLit || !hasTag || !hasEnumPayload {
		t.Fatalf("missing expected enum match ops: lit=%v tag=%v payload=%v", hasEnumLit, hasTag, hasEnumPayload)
	}
}

func TestLowerTryOperator(t *testing.T) {
	src := `
fn step() -> Result<i32, str> {
	return Ok(12)
}
fn outer() -> Result<i64, str> {
	let x: i32 = step()?
	return Ok(x as i64)
}
fn main() {}
`
	mod := lowerSource(t, src)
	outerFn := findFunc(t, mod, "outer")
	wantFnRet := types.NewResult(types.TypeI64, types.TypeStr)
	if !outerFn.Return.Equal(wantFnRet) {
		t.Fatalf("expected outer return type %s, got %s", wantFnRet, outerFn.Return)
	}

	if got := countCalls(outerFn.Body, "step"); got != 1 {
		t.Fatalf("expected step() called once, got %d", got)
	}

	ifStmt := findFirstIf(outerFn.Body)
	if ifStmt == nil {
		t.Fatalf("expected IfStmt generated by `?` operator")
	}

	// Err branch must construct OpResultErr with the ENCLOSING function's Result<i64, str> type and return it.
	var errResTemp ir.TempID
	var hasErrPayload, hasErrReturn bool
	for _, stmt := range ifStmt.Then.Stmts {
		switch s := stmt.(type) {
		case *ir.AssignStmt:
			if s.Value.Op == ir.OpPayload && s.Value.Tag == 1 && s.Value.Type.Equal(types.TypeStr) {
				hasErrPayload = true
			}
			if s.Value.Op == ir.OpResultErr {
				if !s.Value.Type.Equal(wantFnRet) {
					t.Fatalf("expected OpResultErr type to be enclosing fn return %s, got %s", wantFnRet, s.Value.Type)
				}
				errResTemp = s.Target
			}
		case *ir.ReturnStmt:
			if s.HasValue && s.Value == errResTemp && errResTemp != 0 {
				hasErrReturn = true
			}
		}
	}
	if !hasErrPayload || !hasErrReturn {
		t.Fatalf("expected `?` Err branch to extract payload (got %v) and return enclosing Result (got %v)", hasErrPayload, hasErrReturn)
	}

	// Fallthrough must extract Ok payload (tag 0) of type i32.
	var hasOkPayload bool
	for _, stmt := range outerFn.Body.Stmts {
		if as, ok := stmt.(*ir.AssignStmt); ok && as.Value.Op == ir.OpPayload && as.Value.Tag == 0 && as.Value.Type.Equal(types.TypeI32) {
			hasOkPayload = true
		}
	}
	if !hasOkPayload {
		t.Fatalf("expected `?` fallthrough to extract Ok payload (tag=0, type=i32)")
	}
}

func TestLowerFuncSeparateBodyScope(t *testing.T) {
	src := `
fn f(x: i64) -> i64 {
	let x = x + 2
	return x
}
fn main() {
	let y = f(1)
}
`
	mod := lowerSource(t, src)
	fn := findFunc(t, mod, "f")
	if len(fn.Params) != 1 {
		t.Fatalf("expected 1 param on f, got %d", len(fn.Params))
	}
	paramID := fn.Params[0].ID

	var innerX ir.Local
	var found bool
	for _, l := range fn.Locals {
		if l.Name == "x" {
			innerX = l
			found = true
		}
	}
	if !found {
		t.Fatalf("expected inner local named 'x' in f")
	}
	if innerX.ID == paramID {
		t.Fatalf("expected inner 'x' TempID to differ from param 'x' TempID (%d)", paramID)
	}

	// Verify `let x = x + 2` reads the parameter ID, and `return x` returns the inner local ID.
	var readParam, returnedInner bool
	for _, stmt := range fn.Body.Stmts {
		switch s := stmt.(type) {
		case *ir.AssignStmt:
			if s.Value.Op == ir.OpAdd && s.Value.Left == paramID {
				readParam = true
			}
		case *ir.ReturnStmt:
			if s.HasValue && s.Value == innerX.ID {
				returnedInner = true
			}
		}
	}
	if !readParam || !returnedInner {
		t.Fatalf("expected inner `let x = x + 2` to read param (got %v) and return inner x (got %v)", readParam, returnedInner)
	}
}

func TestLowerUint64MaxAndF32Suffix(t *testing.T) {
	src := `
fn main() {
	let maxu: u64 = 18446744073709551615u64
	let zero: f32 = 0f32
}
`
	mod := lowerSource(t, src)
	mainFn := findFunc(t, mod, "main")

	var foundMaxU, foundZeroF32 bool
	for _, stmt := range mainFn.Body.Stmts {
		as, ok := stmt.(*ir.AssignStmt)
		if !ok {
			continue
		}
		if as.Value.Op == ir.OpConstInt && as.Value.Type.Equal(types.TypeU64) && as.Value.UintVal == math.MaxUint64 {
			foundMaxU = true
		}
		if as.Value.Op == ir.OpConstFloat && as.Value.Type.Equal(types.TypeF32) && as.Value.FloatVal == 0 {
			foundZeroF32 = true
		}
	}
	if !foundMaxU {
		t.Fatalf("expected OpConstInt(u64) with UintVal=%d", uint64(math.MaxUint64))
	}
	if !foundZeroF32 {
		t.Fatalf("expected OpConstFloat(f32) with FloatVal=0 for 0f32")
	}
}

func TestLowerAggregatesAndSubSlicing(t *testing.T) {
	src := `
struct Pair {
	a: i32,
	b: i32,
}
enum Mode {
	Idle,
	Run,
}
fn main() {
	let p = Pair { b: 2, a: 1 }
	let x: i32 = p.a
	let m = Mode.Idle
	let arr: [i32; 4] = [10, 20, 30, 40]
	let s: []i32 = arr
	let sub = s[1..3]
	let n = sub.len
	let elem = sub[0]
	let flag = match m {
		Mode.Idle => true,
		_ => false,
	}
	let chosen = match flag {
		true => 1i32,
		false => 2i32,
	}
}
`
	mod := lowerSource(t, src)
	mainFn := findFunc(t, mod, "main")

	var hasStructLit, hasFieldGet, hasUnitEnum, hasSliceFromSlice, hasLen, hasIndexGet bool
	for _, as := range collectAssigns(mainFn.Body) {
		switch as.Value.Op {
		case ir.OpStructLit:
			if len(as.Value.FieldNames) == 2 && as.Value.FieldNames[0] == "b" && as.Value.FieldNames[1] == "a" {
				hasStructLit = true
			}
		case ir.OpFieldGet:
			if as.Value.FieldName == "a" && as.Value.Type.Equal(types.TypeI32) {
				hasFieldGet = true
			}
		case ir.OpEnumLit:
			if !as.Value.HasPayload && as.Value.Tag == 0 {
				hasUnitEnum = true
			}
		case ir.OpSliceFromSlice:
			if as.Value.HasBounds && len(as.Value.Args) == 2 {
				hasSliceFromSlice = true
			}
		case ir.OpLen:
			if as.Value.Type.Equal(types.TypeI64) {
				hasLen = true
			}
		case ir.OpIndexGet:
			if as.Value.Type.Equal(types.TypeI32) {
				hasIndexGet = true
			}
		}
	}
	if !hasStructLit || !hasFieldGet || !hasUnitEnum || !hasSliceFromSlice || !hasLen || !hasIndexGet {
		t.Fatalf("missing expected aggregate ops: structLit=%v fieldGet=%v unitEnum=%v sliceFromSlice=%v len=%v indexGet=%v",
			hasStructLit, hasFieldGet, hasUnitEnum, hasSliceFromSlice, hasLen, hasIndexGet)
	}
}

func assertNoZeroTemp(t *testing.T, fnName string, block *ir.Block) {
	t.Helper()
	if block == nil {
		return
	}
	for _, stmt := range block.Stmts {
		switch s := stmt.(type) {
		case *ir.Block:
			assertNoZeroTemp(t, fnName, s)
		case *ir.AssignStmt:
			if s.Target == 0 {
				t.Fatalf("%s: AssignStmt has Target TempID(0): %+v", fnName, s)
			}
			v := s.Value
			switch v.Op {
			case ir.OpCopy, ir.OpMove, ir.OpNeg, ir.OpNot, ir.OpCast,
				ir.OpArrayRepeat, ir.OpResultOk, ir.OpResultErr, ir.OpTag, ir.OpPayload,
				ir.OpSliceFromSlice, ir.OpArenaNew, ir.OpStringFromStr:
				if v.Left == 0 {
					t.Fatalf("%s: op %s has Left TempID(0)", fnName, v.Op)
				}
			case ir.OpLen, ir.OpFieldGet, ir.OpStringView, ir.OpArenaUsed, ir.OpArenaCap:
				if v.HasPlace {
					if v.SrcPlace.Root == 0 {
						t.Fatalf("%s: op %s has HasPlace=true with SrcPlace.Root TempID(0)", fnName, v.Op)
					}
				} else if v.Left == 0 {
					t.Fatalf("%s: op %s has Left TempID(0)", fnName, v.Op)
				}
			case ir.OpAdd, ir.OpSub, ir.OpMul, ir.OpDiv, ir.OpMod, ir.OpEq, ir.OpNe,
				ir.OpLt, ir.OpLe, ir.OpGt, ir.OpGe, ir.OpAnd, ir.OpOr, ir.OpIndexGet:
				if v.Left == 0 || v.Right == 0 {
					t.Fatalf("%s: op %s has zero operand (Left=%d, Right=%d)", fnName, v.Op, v.Left, v.Right)
				}
			case ir.OpEnumLit:
				if v.HasPayload && v.Left == 0 {
					t.Fatalf("%s: OpEnumLit with payload has Left TempID(0)", fnName)
				}
			case ir.OpSliceFromArr, ir.OpSliceFromList, ir.OpAddrOf,
				ir.OpListPush, ir.OpListPop, ir.OpListClear,
				ir.OpStringPush, ir.OpStringClear, ir.OpArenaReset:
				if v.HasPlace && v.SrcPlace.Root == 0 {
					t.Fatalf("%s: op %s has SrcPlace.Root TempID(0)", fnName, v.Op)
				}
			}
			for _, arg := range v.Args {
				if arg == 0 {
					t.Fatalf("%s: op %s has zero Arg TempID", fnName, v.Op)
				}
			}
			for _, step := range v.SrcPlace.Steps {
				if step.Kind == ir.StepIndex && step.Index == 0 {
					t.Fatalf("%s: op %s has zero SrcPlace StepIndex", fnName, v.Op)
				}
			}
		case *ir.AssignPlaceStmt:
			if s.Target.Root == 0 || s.Value == 0 {
				t.Fatalf("%s: AssignPlaceStmt has zero Root (%d) or Value (%d)", fnName, s.Target.Root, s.Value)
			}
			for _, step := range s.Target.Steps {
				if step.Kind == ir.StepIndex && step.Index == 0 {
					t.Fatalf("%s: AssignPlaceStmt has zero StepIndex", fnName)
				}
			}
		case *ir.IfStmt:
			if s.Cond == 0 {
				t.Fatalf("%s: IfStmt has zero Cond TempID", fnName)
			}
			assertNoZeroTemp(t, fnName, s.Then)
			assertNoZeroTemp(t, fnName, s.Else)
		case *ir.WhileStmt:
			if s.Cond == 0 {
				t.Fatalf("%s: WhileStmt has zero Cond TempID", fnName)
			}
			assertNoZeroTemp(t, fnName, s.CondBlock)
			assertNoZeroTemp(t, fnName, s.Body)
		case *ir.ArenaScopeStmt:
			if s.Pool.Root == 0 || s.Watermark == 0 {
				t.Fatalf("%s: ArenaScopeStmt has zero Pool.Root (%d) or Watermark (%d)", fnName, s.Pool.Root, s.Watermark)
			}
			assertNoZeroTemp(t, fnName, s.Body)
		case *ir.ArenaRestoreStmt:
			if s.Pool.Root == 0 || s.Watermark == 0 {
				t.Fatalf("%s: ArenaRestoreStmt has zero Pool.Root (%d) or Watermark (%d)", fnName, s.Pool.Root, s.Watermark)
			}
		case *ir.DropStmt:
			if s.Target == 0 {
				t.Fatalf("%s: DropStmt has zero Target TempID", fnName)
			}
		case *ir.DropPlaceStmt:
			if s.Target.Root == 0 {
				t.Fatalf("%s: DropPlaceStmt has zero Target.Root TempID", fnName)
			}
		case *ir.MarkDeadStmt:
			if s.Target == 0 {
				t.Fatalf("%s: MarkDeadStmt has zero Target TempID", fnName)
			}
		case *ir.ReturnStmt:
			if s.HasValue && s.Value == 0 {
				t.Fatalf("%s: ReturnStmt has HasValue=true with TempID(0)", fnName)
			}
		case *ir.CallStmt:
			for _, arg := range s.Value.Args {
				if arg == 0 {
					t.Fatalf("%s: CallStmt %s has zero Arg TempID", fnName, s.Value.Op)
				}
			}
		}
	}
}

func TestLowerAllDivergingMatchDoesNotEmitZeroTemp(t *testing.T) {
	src := `
fn test_let_annotated(r: Result<i32, str>) -> Result<i32, str> {
	let x: i32 = match r {
		Ok(v) => return Ok(v),
		Err(e) => return Err(e),
	}
	return Ok(x)
}
fn test_let_inferred(r: Result<i32, str>) -> Result<i32, str> {
	let x = match r {
		Ok(v) => return Ok(v),
		Err(e) => return Err(e),
	}
	return Ok(0)
}
fn test_assign(r: Result<i32, str>) -> Result<i32, str> {
	let mut y: i32 = 0
	y = match r {
		Ok(v) => return Ok(v),
		Err(e) => return Err(e),
	}
	return Ok(y)
}
fn test_assign_place(r: Result<i32, str>) -> Result<i32, str> {
	let mut a: [i32; 2] = [0, 0]
	a[0] = match r {
		Ok(v) => return Ok(v),
		Err(e) => return Err(e),
	}
	return Ok(a[0])
}
fn test_return(r: Result<i32, str>) -> Result<i32, str> {
	return match r {
		Ok(v) => return Ok(v),
		Err(e) => return Err(e),
	}
}
fn main() {}
`
	mod := lowerSource(t, src)
	for _, fn := range mod.Funcs {
		assertNoZeroTemp(t, fn.Name, fn.Body)
		for _, l := range fn.Locals {
			if l.Type != nil && l.Type.Kind == types.Never {
				t.Fatalf("%s: unexpected Local with TypeNever: %+v", fn.Name, l)
			}
		}
	}
}

func TestLowerUnannotatedNeverLetWithAndWithoutUnreachableReturn(t *testing.T) {
	src := `
fn f_no_tail(flag: bool) -> i32 {
	let x = match flag {
		true => return 1,
		false => return 2,
	}
}
fn f_with_tail(flag: bool) -> i32 {
	let x = match flag {
		true => return 1,
		false => return 2,
	}
	return x
}
fn f_assign_with_tail(flag: bool) -> i32 {
	let mut x: i32 = 0
	x = match flag {
		true => return 1,
		false => return 2,
	}
	return x
}
fn main() {}
`
	mod := lowerSource(t, src)
	for _, fn := range mod.Funcs {
		assertNoZeroTemp(t, fn.Name, fn.Body)
		for _, l := range fn.Locals {
			if l.Type != nil && l.Type.Kind == types.Never {
				t.Fatalf("%s: unexpected Local with TypeNever: %+v", fn.Name, l)
			}
		}
	}
}

// --- v0.3 Tests ---

func findLocalByName(t *testing.T, fn *ir.Function, name string) ir.Local {
	t.Helper()
	for _, l := range fn.Locals {
		if l.Name == name {
			return l
		}
	}
	t.Fatalf("local %q not found in function %q", name, fn.Name)
	return ir.Local{}
}

func collectDrops(block *ir.Block) []*ir.DropStmt {
	if block == nil {
		return nil
	}
	var out []*ir.DropStmt
	for _, stmt := range block.Stmts {
		switch s := stmt.(type) {
		case *ir.Block:
			out = append(out, collectDrops(s)...)
		case *ir.DropStmt:
			out = append(out, s)
		case *ir.IfStmt:
			out = append(out, collectDrops(s.Then)...)
			out = append(out, collectDrops(s.Else)...)
		case *ir.WhileStmt:
			out = append(out, collectDrops(s.CondBlock)...)
			out = append(out, collectDrops(s.Body)...)
		case *ir.ArenaScopeStmt:
			out = append(out, collectDrops(s.Body)...)
		}
	}
	return out
}

func TestLowerPassModesAndOwnershipFlags(t *testing.T) {
	src := `
struct MotorCmd {
	torque: f64,
}
struct Holder {
	name: String,
	count: i64,
}
fn inspect(s: String, mut cmd: MotorCmd, take xs: List<i64>) -> i64 {
	cmd.torque = 1.0
	return xs.len + s.len
}
fn main() {
	let h = Holder { name: to_string("a"), count: 1 }
	let c = 42
	let m = MotorCmd { torque: 0.0 }
	let xs = List<i64>()
	let mut mm = m
	let n = inspect(h.name, mm, xs)
}
`
	mod := lowerSource(t, src)
	if !mod.UsesAlloc {
		t.Fatalf("expected Module.UsesAlloc=true for List/String program")
	}

	inspectFn := findFunc(t, mod, "inspect")
	if len(inspectFn.Params) != 3 {
		t.Fatalf("expected 3 params on inspect, got %d", len(inspectFn.Params))
	}
	if inspectFn.Params[0].Mode != ir.PassRead || inspectFn.Params[1].Mode != ir.PassMut || inspectFn.Params[2].Mode != ir.PassTake {
		t.Fatalf("unexpected pass modes: %v, %v, %v",
			inspectFn.Params[0].Mode, inspectFn.Params[1].Mode, inspectFn.Params[2].Mode)
	}

	// Only take param (xs) must be dropped on exit; read (s) and mut (cmd) must NOT be dropped.
	drops := collectDrops(inspectFn.Body)
	var droppedS, droppedCmd, droppedXs bool
	for _, d := range drops {
		switch d.Target {
		case inspectFn.Params[0].ID:
			droppedS = true
		case inspectFn.Params[1].ID:
			droppedCmd = true
		case inspectFn.Params[2].ID:
			droppedXs = true
		}
	}
	if droppedS || droppedCmd || !droppedXs {
		t.Fatalf("expected only take param xs dropped: droppedS=%v droppedCmd=%v droppedXs=%v",
			droppedS, droppedCmd, droppedXs)
	}

	mainFn := findFunc(t, mod, "main")
	h := findLocalByName(t, mainFn, "h")
	c := findLocalByName(t, mainFn, "c")
	m := findLocalByName(t, mainFn, "m")
	xs := findLocalByName(t, mainFn, "xs")
	if !h.Owning || !xs.Owning {
		t.Fatalf("expected h and xs to be Owning=true, got h=%v xs=%v", h.Owning, xs.Owning)
	}
	if c.Owning || m.Owning {
		t.Fatalf("expected c and m to be Owning=false, got c=%v m=%v", c.Owning, m.Owning)
	}

	// Verify OpCall ArgModes and MarkDeadStmt for take arg.
	var foundCall bool
	var markedXsDead bool
	for _, stmt := range mainFn.Body.Stmts {
		switch s := stmt.(type) {
		case *ir.AssignStmt:
			if s.Value.Op == ir.OpCall && s.Value.Callee == "inspect" {
				foundCall = true
				if len(s.Value.ArgModes) != 3 ||
					s.Value.ArgModes[0] != ir.PassRead ||
					s.Value.ArgModes[1] != ir.PassMut ||
					s.Value.ArgModes[2] != ir.PassTake {
					t.Fatalf("unexpected ArgModes on inspect call: %v", s.Value.ArgModes)
				}
				if !s.Value.ArgHasPlace[0] || !s.Value.ArgHasPlace[1] || s.Value.ArgHasPlace[2] {
					t.Fatalf("unexpected ArgHasPlace on inspect call: %v", s.Value.ArgHasPlace)
				}
			}
		case *ir.MarkDeadStmt:
			if s.Target == xs.ID {
				markedXsDead = true
			}
		}
	}
	if !foundCall || !markedXsDead {
		t.Fatalf("expected inspect call (got %v) and MarkDeadStmt for take arg xs (got %v)", foundCall, markedXsDead)
	}

	assertNoZeroTemp(t, "inspect", inspectFn.Body)
	assertNoZeroTemp(t, "main", mainFn.Body)

	// Pure Copy module must keep UsesAlloc=false.
	copyMod := lowerSource(t, `fn main() { let x = 1 }`)
	if copyMod.UsesAlloc {
		t.Fatalf("expected Module.UsesAlloc=false for pure Copy program")
	}
}

func TestLowerDropOnScopeExitReturnBreakContinue(t *testing.T) {
	src := `
fn early(flag: bool) -> String {
	let a = to_string("a")
	let b = to_string("b")
	if flag {
		return a
	}
	return b
}
fn loops() {
	let outer = to_string("outer")
	for i in 0..4 {
		let inner = to_string("inner")
		if i == 1 {
			continue
		}
		if i == 3 {
			break
		}
	}
}
fn main() {}
`
	mod := lowerSource(t, src)

	earlyFn := findFunc(t, mod, "early")
	a := findLocalByName(t, earlyFn, "a")
	b := findLocalByName(t, earlyFn, "b")

	// In `if flag { return a }`: b must be dropped before return, and a must be excluded.
	ifStmt := findFirstIf(earlyFn.Body)
	if ifStmt == nil {
		t.Fatalf("expected IfStmt in early")
	}
	var thenDrops []ir.TempID
	var thenHasRet bool
	for _, stmt := range ifStmt.Then.Stmts {
		if d, ok := stmt.(*ir.DropStmt); ok {
			thenDrops = append(thenDrops, d.Target)
		}
		if r, ok := stmt.(*ir.ReturnStmt); ok && r.HasValue && r.Value == a.ID {
			thenHasRet = true
		}
	}
	if !thenHasRet || len(thenDrops) != 1 || thenDrops[0] != b.ID {
		t.Fatalf("expected `return a` to drop only b (%d) and skip a (%d); drops=%v ret=%v",
			b.ID, a.ID, thenDrops, thenHasRet)
	}

	// On outer `return b`: a must be dropped and b must be excluded.
	var outerDrops []ir.TempID
	for _, stmt := range earlyFn.Body.Stmts {
		if d, ok := stmt.(*ir.DropStmt); ok {
			outerDrops = append(outerDrops, d.Target)
		}
	}
	if len(outerDrops) != 1 || outerDrops[0] != a.ID {
		t.Fatalf("expected outer `return b` to drop only a (%d); drops=%v", a.ID, outerDrops)
	}

	// Verify reverse-order drop + loop-scoped drops on continue/break (outer NOT dropped on break/continue!).
	loopsFn := findFunc(t, mod, "loops")
	outer := findLocalByName(t, loopsFn, "outer")
	inner := findLocalByName(t, loopsFn, "inner")
	ws := findFirstWhile(loopsFn.Body)
	if ws == nil {
		t.Fatalf("expected lowered WhileStmt inside loops")
	}
	var contDrops, breakDrops []ir.TempID
	for _, stmt := range ws.Body.Stmts {
		ifs, ok := stmt.(*ir.IfStmt)
		if !ok {
			continue
		}
		var sawCont, sawBreak bool
		var ds []ir.TempID
		for _, innerStmt := range ifs.Then.Stmts {
			if d, ok := innerStmt.(*ir.DropStmt); ok {
				ds = append(ds, d.Target)
			}
			if _, ok := innerStmt.(*ir.ContinueStmt); ok {
				sawCont = true
			}
			if _, ok := innerStmt.(*ir.BreakStmt); ok {
				sawBreak = true
			}
		}
		if sawCont {
			contDrops = ds
		}
		if sawBreak {
			breakDrops = ds
		}
	}
	if len(contDrops) != 1 || contDrops[0] != inner.ID {
		t.Fatalf("expected continue to drop only inner (%d), got %v", inner.ID, contDrops)
	}
	if len(breakDrops) != 1 || breakDrops[0] != inner.ID {
		t.Fatalf("expected break to drop only inner (%d), got %v", inner.ID, breakDrops)
	}

	// Check reverse order at function exit when multiple owning locals exist.
	revFn := findFunc(t, lowerSource(t, `
fn f() {
	let first = to_string("1")
	let second = to_string("2")
	let third = to_string("3")
}
fn main() {}
`), "f")
	first := findLocalByName(t, revFn, "first")
	second := findLocalByName(t, revFn, "second")
	third := findLocalByName(t, revFn, "third")
	revDrops := collectDrops(revFn.Body)
	if len(revDrops) != 3 ||
		revDrops[0].Target != third.ID ||
		revDrops[1].Target != second.ID ||
		revDrops[2].Target != first.ID {
		t.Fatalf("expected reverse-order drops [%d, %d, %d], got %+v",
			third.ID, second.ID, first.ID, revDrops)
	}

	// Confirm outer is dropped after the loop, not during break/continue.
	var outerDroppedAtEnd bool
	for _, stmt := range loopsFn.Body.Stmts {
		if d, ok := stmt.(*ir.DropStmt); ok && d.Target == outer.ID {
			outerDroppedAtEnd = true
		}
	}
	if !outerDroppedAtEnd {
		t.Fatalf("expected outer (%d) to be dropped at end of loops()", outer.ID)
	}
}

func TestLowerOverwriteDropsOldValueAfterEval(t *testing.T) {
	src := `
fn transform(take s: String) -> String {
	return s
}
fn rebuild(s: String) -> String {
	return to_string(s)
}
fn overwrite_mut(mut dst: String, take src: String) {
	dst = src
}
fn main() {
	let mut a = to_string("one")
	a = transform(a)
	a = rebuild(a)
	let mut xs = List<String>()
	push(xs, to_string("old"))
	xs[0] = to_string("new")
}
`
	mod := lowerSource(t, src)
	mainFn := findFunc(t, mod, "main")
	a := findLocalByName(t, mainFn, "a")

	// Find sequence for `a = transform(a)` and `a = rebuild(a)`.
	var idxTransform, idxMarkDeadA, idxDropA1, idxMoveA1 int = -1, -1, -1, -1
	var idxRebuild, idxDropA2, idxMoveA2 int = -1, -1, -1
	var idxDropPlace, idxAssignPlace int = -1, -1
	for i, stmt := range mainFn.Body.Stmts {
		switch s := stmt.(type) {
		case *ir.AssignStmt:
			if s.Value.Op == ir.OpCall && s.Value.Callee == "transform" {
				idxTransform = i
			}
			if s.Value.Op == ir.OpCall && s.Value.Callee == "rebuild" {
				idxRebuild = i
			}
			if s.Target == a.ID && s.Value.Op == ir.OpMove {
				if idxDropA1 != -1 && idxMoveA1 == -1 {
					idxMoveA1 = i
				} else if idxDropA2 != -1 && idxMoveA2 == -1 {
					idxMoveA2 = i
				}
			}
		case *ir.MarkDeadStmt:
			if s.Target == a.ID && idxTransform != -1 && idxMarkDeadA == -1 {
				idxMarkDeadA = i
			}
		case *ir.DropStmt:
			if s.Target == a.ID {
				if idxTransform != -1 && idxDropA1 == -1 {
					idxDropA1 = i
				} else if idxRebuild != -1 && idxDropA2 == -1 {
					idxDropA2 = i
				}
			}
		case *ir.DropPlaceStmt:
			if idxDropPlace == -1 {
				idxDropPlace = i
			}
		case *ir.AssignPlaceStmt:
			if idxAssignPlace == -1 {
				idxAssignPlace = i
			}
		}
	}
	if !(idxTransform >= 0 && idxTransform < idxMarkDeadA && idxMarkDeadA < idxDropA1 && idxDropA1 < idxMoveA1) {
		t.Fatalf("bad `a = transform(a)` order: call=%d markDead=%d drop=%d move=%d",
			idxTransform, idxMarkDeadA, idxDropA1, idxMoveA1)
	}
	if !(idxRebuild >= 0 && idxRebuild < idxDropA2 && idxDropA2 < idxMoveA2) {
		t.Fatalf("bad `a = rebuild(a)` order: call=%d drop=%d move=%d",
			idxRebuild, idxDropA2, idxMoveA2)
	}
	if !(idxDropPlace >= 0 && idxDropPlace < idxAssignPlace) {
		t.Fatalf("expected DropPlaceStmt before AssignPlaceStmt for xs[0] overwrite: drop=%d assign=%d",
			idxDropPlace, idxAssignPlace)
	}

	// Verify mut param reassignment drops old *dst before AssignPlaceStmt and marks src dead.
	owFn := findFunc(t, mod, "overwrite_mut")
	dstID := owFn.Params[0].ID
	srcID := owFn.Params[1].ID
	var owDrop, owAssign, owMarkDead int = -1, -1, -1
	for i, stmt := range owFn.Body.Stmts {
		switch s := stmt.(type) {
		case *ir.DropPlaceStmt:
			if s.Target.Root == dstID && len(s.Target.Steps) == 0 {
				owDrop = i
			}
		case *ir.AssignPlaceStmt:
			if s.Target.Root == dstID && s.Value == srcID {
				owAssign = i
			}
		case *ir.MarkDeadStmt:
			if s.Target == srcID {
				owMarkDead = i
			}
		}
	}
	if !(owDrop >= 0 && owDrop < owAssign && owAssign < owMarkDead) {
		t.Fatalf("bad `dst = src` mut param order: drop=%d assign=%d markDead=%d",
			owDrop, owAssign, owMarkDead)
	}

	assertNoZeroTemp(t, "main", mainFn.Body)
	assertNoZeroTemp(t, "overwrite_mut", owFn.Body)
}

func TestLowerOwningTempDroppedAtStmtEnd(t *testing.T) {
	src := `
fn main() {
	println(to_string("hi"))
	let mut xs = List<String>()
	pop(xs)
}
`
	mod := lowerSource(t, src)
	mainFn := findFunc(t, mod, "main")

	var strTemp ir.TempID
	var idxFromStr, idxView, idxPrintln, idxDropStr int = -1, -1, -1, -1
	var popTemp ir.TempID
	var idxPop, idxDropPop int = -1, -1
	for i, stmt := range mainFn.Body.Stmts {
		switch s := stmt.(type) {
		case *ir.AssignStmt:
			if s.Value.Op == ir.OpStringFromStr {
				idxFromStr = i
				strTemp = s.Target
			}
			if s.Value.Op == ir.OpStringView && s.Value.Left == strTemp && strTemp != 0 {
				idxView = i
			}
			if s.Value.Op == ir.OpListPop {
				idxPop = i
				popTemp = s.Target
			}
		case *ir.CallStmt:
			if s.Value.Op == ir.OpPrintln {
				idxPrintln = i
			}
		case *ir.DropStmt:
			if strTemp != 0 && s.Target == strTemp {
				idxDropStr = i
			}
			if popTemp != 0 && s.Target == popTemp {
				idxDropPop = i
			}
		}
	}
	if !(idxFromStr >= 0 && idxFromStr < idxView && idxView < idxPrintln && idxPrintln < idxDropStr) {
		t.Fatalf("expected from_str -> string_view -> println -> drop order; got %d, %d, %d, %d",
			idxFromStr, idxView, idxPrintln, idxDropStr)
	}
	if !(idxPop >= 0 && idxPop < idxDropPop) {
		t.Fatalf("expected discarded owning pop(xs) to be captured and dropped; pop=%d drop=%d",
			idxPop, idxDropPop)
	}

	assertNoZeroTemp(t, "main", mainFn.Body)
}

func TestLowerListStringArenaOpsAndWatermark(t *testing.T) {
	src := `
fn early_arena(flag: bool) -> i64 {
	let mut pool = Arena(1024)
	arena pool {
		let mut xs = List<i64>()
		push(xs, 10)
		let empty = String()
		let msg = to_string("scoped")
		if flag {
			return msg.len
		}
		let used = arena_used(pool)
		let cap = arena_cap(pool)
		clear(xs)
		let s: []i64 = xs
	}
	arena_reset(pool)
	return 0
}
fn main() {
	let mut pool = Arena(512)
	let mut dst = String()
	push_str(dst, "hello")
	clear_str(dst)
	let mut xs = List<i64>()
	push(xs, 1)
	let r = pop(xs)
	let n = early_arena(true)
}
`
	mod := lowerSource(t, src)
	earlyFn := findFunc(t, mod, "early_arena")
	pool := findLocalByName(t, earlyFn, "pool")

	var scope *ir.ArenaScopeStmt
	var hasReset bool
	for _, stmt := range earlyFn.Body.Stmts {
		if as, ok := stmt.(*ir.ArenaScopeStmt); ok {
			scope = as
		}
		if cs, ok := stmt.(*ir.CallStmt); ok && cs.Value.Op == ir.OpArenaReset && cs.Value.HasPlace && cs.Value.SrcPlace.Root == pool.ID {
			hasReset = true
		}
	}
	if scope == nil {
		t.Fatalf("expected ArenaScopeStmt in early_arena")
	}
	if scope.Pool.Root != pool.ID || scope.Watermark == 0 {
		t.Fatalf("expected ArenaScopeStmt bound to pool (%d) with non-zero watermark, got %+v", pool.ID, scope)
	}
	if !hasReset {
		t.Fatalf("expected OpArenaReset on pool after arena block")
	}

	var hasListNewArena, hasStrNewArena, hasStrFromArena, hasSliceFromList, hasUsed, hasCap, hasClear bool
	for _, as := range collectAssigns(scope.Body) {
		switch as.Value.Op {
		case ir.OpListNew:
			if as.Value.HasPlace && as.Value.SrcPlace.Root == pool.ID {
				hasListNewArena = true
			}
		case ir.OpStringNew:
			if as.Value.HasPlace && as.Value.SrcPlace.Root == pool.ID {
				hasStrNewArena = true
			}
		case ir.OpStringFromStr:
			if as.Value.HasPlace && as.Value.SrcPlace.Root == pool.ID {
				hasStrFromArena = true
			}
		case ir.OpSliceFromList:
			hasSliceFromList = true
		case ir.OpArenaUsed:
			hasUsed = true
		case ir.OpArenaCap:
			hasCap = true
		}
	}
	for _, stmt := range scope.Body.Stmts {
		if cs, ok := stmt.(*ir.CallStmt); ok && cs.Value.Op == ir.OpListClear {
			hasClear = true
		}
	}
	if !hasListNewArena || !hasStrNewArena || !hasStrFromArena || !hasSliceFromList || !hasUsed || !hasCap || !hasClear {
		t.Fatalf("missing arena/list/string ops: listNew=%v strNew=%v strFrom=%v sliceFromList=%v used=%v cap=%v clear=%v",
			hasListNewArena, hasStrNewArena, hasStrFromArena, hasSliceFromList, hasUsed, hasCap, hasClear)
	}

	// Early return inside arena block must drop arena locals AND emit ArenaRestoreStmt before ReturnStmt.
	ifStmt := findFirstIf(scope.Body)
	if ifStmt == nil {
		t.Fatalf("expected IfStmt inside arena block")
	}
	var restoreIdx, retIdx int = -1, -1
	for i, stmt := range ifStmt.Then.Stmts {
		if ar, ok := stmt.(*ir.ArenaRestoreStmt); ok && ar.Pool.Root == pool.ID && ar.Watermark == scope.Watermark {
			restoreIdx = i
		}
		if _, ok := stmt.(*ir.ReturnStmt); ok {
			retIdx = i
		}
	}
	if !(restoreIdx >= 0 && restoreIdx < retIdx) {
		t.Fatalf("expected ArenaRestoreStmt before ReturnStmt in arena early exit; restore=%d ret=%d", restoreIdx, retIdx)
	}

	mainFn := findFunc(t, mod, "main")
	var hasArenaNew, hasPushStr, hasClearStr, hasPush, hasPop bool
	for _, stmt := range mainFn.Body.Stmts {
		switch s := stmt.(type) {
		case *ir.AssignStmt:
			if s.Value.Op == ir.OpArenaNew {
				hasArenaNew = true
			}
			if s.Value.Op == ir.OpListPop {
				hasPop = true
			}
		case *ir.CallStmt:
			switch s.Value.Op {
			case ir.OpStringPush:
				hasPushStr = true
			case ir.OpStringClear:
				hasClearStr = true
			case ir.OpListPush:
				hasPush = true
			}
		}
	}
	if !hasArenaNew || !hasPushStr || !hasClearStr || !hasPush || !hasPop {
		t.Fatalf("missing main ops: arenaNew=%v pushStr=%v clearStr=%v push=%v pop=%v",
			hasArenaNew, hasPushStr, hasClearStr, hasPush, hasPop)
	}

	assertNoZeroTemp(t, "early_arena", earlyFn.Body)
	assertNoZeroTemp(t, "main", mainFn.Body)
}

func TestLowerTryAndMatchOwningPayloadMarkDead(t *testing.T) {
	src := `
fn fallible() -> Result<String, String> {
	return Ok(to_string("ok"))
}
fn use_try() -> Result<String, String> {
	let other = to_string("other")
	let s = fallible()?
	return Ok(s)
}
fn use_match(take r: Result<String, String>) -> i64 {
	return match r {
		Ok(s) => s.len,
		Err(e) => e.len,
	}
}
fn main() {}
`
	mod := lowerSource(t, src)

	tryFn := findFunc(t, mod, "use_try")
	other := findLocalByName(t, tryFn, "other")
	ifStmt := findFirstIf(tryFn.Body)
	if ifStmt == nil {
		t.Fatalf("expected IfStmt from `?` in use_try")
	}

	var markDeadCount int
	var errResTemp ir.TempID
	var droppedOther bool
	var droppedErrRes bool
	for _, stmt := range ifStmt.Then.Stmts {
		switch s := stmt.(type) {
		case *ir.AssignStmt:
			if s.Value.Op == ir.OpResultErr {
				errResTemp = s.Target
			}
		case *ir.MarkDeadStmt:
			markDeadCount++
		case *ir.DropStmt:
			if s.Target == other.ID {
				droppedOther = true
			}
			if errResTemp != 0 && s.Target == errResTemp {
				droppedErrRes = true
			}
		}
	}
	if markDeadCount < 2 {
		t.Fatalf("expected at least 2 MarkDeadStmts in owning `?` Err branch (res + errPayload), got %d", markDeadCount)
	}
	if !droppedOther || droppedErrRes {
		t.Fatalf("expected `?` Err branch to drop other (%v) and exclude errRes (%v)", droppedOther, droppedErrRes)
	}

	// Fallthrough after `?` must mark resT dead when extracting owning Ok payload.
	var hasFallthroughMarkDead bool
	for _, stmt := range tryFn.Body.Stmts {
		if _, ok := stmt.(*ir.MarkDeadStmt); ok {
			hasFallthroughMarkDead = true
		}
	}
	if !hasFallthroughMarkDead {
		t.Fatalf("expected fallthrough MarkDeadStmt after owning `?` Ok unwrap")
	}

	// Owning match must emit MarkDeadStmt in each payload-binding arm.
	matchFn := findFunc(t, mod, "use_match")
	mIf := findFirstIf(matchFn.Body)
	if mIf == nil || mIf.Else == nil {
		t.Fatalf("expected IfStmt with Else for owning Result match")
	}
	var okMarkDead, errMarkDead bool
	for _, stmt := range mIf.Then.Stmts {
		if _, ok := stmt.(*ir.MarkDeadStmt); ok {
			okMarkDead = true
		}
	}
	for _, stmt := range mIf.Else.Stmts {
		if _, ok := stmt.(*ir.MarkDeadStmt); ok {
			errMarkDead = true
		}
	}
	if !okMarkDead || !errMarkDead {
		t.Fatalf("expected MarkDeadStmt in both owning match arms: ok=%v err=%v", okMarkDead, errMarkDead)
	}

	assertNoZeroTemp(t, "use_try", tryFn.Body)
	assertNoZeroTemp(t, "use_match", matchFn.Body)
}

func TestLowerProjectionsInCallAndStringPush(t *testing.T) {
	src := `
struct MotorCmd {
	torque: f64,
}
struct State {
	cmd: MotorCmd,
}
fn scale(mut cmd: MotorCmd, k: f64) {
	cmd.torque = cmd.torque * k
}
fn main() {
	let mut s = State { cmd: MotorCmd { torque: 2.0 } }
	scale(s.cmd, 2.0)
	let mut names = List<String>()
	push(names, to_string("arm"))
	push_str(names[0], "!")
	println(names[0])
}
`
	mod := lowerSource(t, src)
	mainFn := findFunc(t, mod, "main")
	sLocal := findLocalByName(t, mainFn, "s")
	namesLocal := findLocalByName(t, mainFn, "names")

	var hasScalePlace, hasPushStrPlace, hasViewPlace bool
	for _, stmt := range mainFn.Body.Stmts {
		switch st := stmt.(type) {
		case *ir.CallStmt:
			if st.Value.Op == ir.OpCall && st.Value.Callee == "scale" {
				if len(st.Value.ArgHasPlace) > 0 && st.Value.ArgHasPlace[0] &&
					st.Value.ArgPlaces[0].Root == sLocal.ID &&
					len(st.Value.ArgPlaces[0].Steps) == 1 &&
					st.Value.ArgPlaces[0].Steps[0].Kind == ir.StepField &&
					st.Value.ArgPlaces[0].Steps[0].Field == "cmd" {
					hasScalePlace = true
				}
			}
			if st.Value.Op == ir.OpStringPush &&
				st.Value.HasPlace &&
				st.Value.SrcPlace.Root == namesLocal.ID &&
				len(st.Value.SrcPlace.Steps) == 1 &&
				st.Value.SrcPlace.Steps[0].Kind == ir.StepIndex {
				hasPushStrPlace = true
			}
		case *ir.AssignStmt:
			if st.Value.Op == ir.OpStringView &&
				st.Value.HasPlace &&
				st.Value.SrcPlace.Root == namesLocal.ID &&
				len(st.Value.SrcPlace.Steps) == 1 &&
				st.Value.SrcPlace.Steps[0].Kind == ir.StepIndex {
				hasViewPlace = true
			}
		}
	}
	if !hasScalePlace || !hasPushStrPlace || !hasViewPlace {
		t.Fatalf("missing expected projection borrows: scalePlace=%v pushStrPlace=%v viewPlace=%v",
			hasScalePlace, hasPushStrPlace, hasViewPlace)
	}

	assertNoZeroTemp(t, "main", mainFn.Body)
}

func TestLowerSlicePromoteBackingEdgeCases(t *testing.T) {
	src := `
struct Holder {
	xs: List<int>,
}
struct ArrHolder {
	arr: [String; 2],
}
fn make_list() -> List<int> {
	let mut xs = List<int>()
	push(xs, 1)
	push(xs, 2)
	push(xs, 3)
	return xs
}
fn make_holder() -> Holder {
	return Holder { xs: make_list() }
}
fn test_nested_slice() {
	let s: []int = make_list()[0..2][0..1]
	println(s.len)
}
fn test_owning_array() {
	let s: []String = [to_string("a"), to_string("b")]
	println(s.len)
}
fn test_rvalue_field_projection() {
	let s: []int = make_holder().xs
	println(s.len)
}
fn test_rvalue_index_projection() {
	let s: []int = [make_list()][0]
	println(s.len)
}
fn make_arr_holder() -> ArrHolder {
	return ArrHolder { arr: [to_string("a"), to_string("b")] }
}
fn test_rvalue_owning_arr_field_projection() {
	let s: []String = make_arr_holder().arr
	println(s.len)
}
fn test_owning_arr_len_uses_place() {
	let h = ArrHolder { arr: [to_string("x"), to_string("y")] }
	println(h.arr.len)
}
fn main() {}
`
	mod := lowerSource(t, src)

	assertDroppedAfterPrintln := func(fnName string, matchBacking func(as *ir.AssignStmt) bool) {
		t.Helper()
		fn := findFunc(t, mod, fnName)
		assertNoZeroTemp(t, fnName, fn.Body)
		var backingID ir.TempID
		var printlnIdx = -1
		var dropIdx = -1
		for i, stmt := range fn.Body.Stmts {
			switch s := stmt.(type) {
			case *ir.AssignStmt:
				if backingID == 0 && matchBacking(s) {
					backingID = s.Target
				}
			case *ir.CallStmt:
				if s.Value.Op == ir.OpPrintln {
					printlnIdx = i
				}
			case *ir.DropStmt:
				if backingID != 0 && s.Target == backingID {
					dropIdx = i
				}
			}
		}
		if backingID == 0 {
			t.Fatalf("%s: did not find expected backing temp", fnName)
		}
		if printlnIdx < 0 || dropIdx <= printlnIdx {
			t.Fatalf("%s: expected backing temp (%d) to be dropped AFTER println (println=%d, drop=%d)",
				fnName, backingID, printlnIdx, dropIdx)
		}
	}

	assertDroppedAfterPrintln("test_nested_slice", func(as *ir.AssignStmt) bool {
		return as.Value.Op == ir.OpCall && as.Value.Callee == "make_list"
	})
	assertDroppedAfterPrintln("test_owning_array", func(as *ir.AssignStmt) bool {
		return as.Value.Op == ir.OpArrayLit
	})
	assertDroppedAfterPrintln("test_rvalue_field_projection", func(as *ir.AssignStmt) bool {
		return as.Value.Op == ir.OpCall && as.Value.Callee == "make_holder"
	})
	assertDroppedAfterPrintln("test_rvalue_index_projection", func(as *ir.AssignStmt) bool {
		return as.Value.Op == ir.OpArrayLit
	})
	assertDroppedAfterPrintln("test_rvalue_owning_arr_field_projection", func(as *ir.AssignStmt) bool {
		return as.Value.Op == ir.OpCall && as.Value.Callee == "make_arr_holder"
	})

	// Ensure test_rvalue_owning_arr_field_projection borrows directly from holder.arr without a shallow OpFieldGet copy.
	arrFieldFn := findFunc(t, mod, "test_rvalue_owning_arr_field_projection")
	for _, as := range collectAssigns(arrFieldFn.Body) {
		if as.Value.Op == ir.OpFieldGet {
			t.Fatalf("test_rvalue_owning_arr_field_projection: unexpected OpFieldGet shallow copy of owning array field: %+v", as.Value)
		}
	}

	// Ensure test_rvalue_field_projection borrows directly from holder.xs without a shallow OpFieldGet copy.
	fieldFn := findFunc(t, mod, "test_rvalue_field_projection")
	for _, as := range collectAssigns(fieldFn.Body) {
		if as.Value.Op == ir.OpFieldGet {
			t.Fatalf("test_rvalue_field_projection: unexpected OpFieldGet shallow copy of owning field: %+v", as.Value)
		}
	}

	// Ensure test_owning_arr_len_uses_place uses HasPlace=true on OpLen (no shallow copy of [String; 2]).
	lenFn := findFunc(t, mod, "test_owning_arr_len_uses_place")
	assertNoZeroTemp(t, "test_owning_arr_len_uses_place", lenFn.Body)
	var sawPlaceLen bool
	for _, as := range collectAssigns(lenFn.Body) {
		if as.Value.Op == ir.OpLen && as.Value.HasPlace {
			sawPlaceLen = true
		}
	}
	if !sawPlaceLen {
		t.Fatalf("test_owning_arr_len_uses_place: expected OpLen with HasPlace=true for h.arr.len")
	}
}

// --- v0.4 Tests ---

func lowerSourceWithOptions(t *testing.T, src string, opts checker.CheckOptions) *ir.Module {
	t.Helper()
	diags := &diag.Bag{}
	prog := parser.Parse("test.kora", src, diags)
	if diags.HasErrors() {
		t.Fatalf("parse errors:\n%s", diags.FormatHuman(src))
	}
	info := checker.CheckWithOptions(prog, diags, opts)
	if diags.HasErrors() {
		t.Fatalf("check errors:\n%s", diags.FormatHuman(src))
	}
	return ir.Lower(prog, info)
}

func TestLowerV04HexBinBitwiseAndShifts(t *testing.T) {
	src := `
fn main() {
	let a: u8 = 0xFF
	let b: u8 = 0b1010_0101
	let c: i64 = 010
	let d: i8 = -0x80i8
	let e: i64 = -0x8000_0000_0000_0000
	let f: u64 = 0xFFFF_FFFF_FFFF_FFFFu64
	let g: f64 = 1_000f64
	let buf: [byte; 0x10] = [0; 0x10]
	let rep: [i32; 4] = [0; 0b100]
	let r_and: u8 = a & b
	let r_or: u8 = a | b
	let r_xor: u8 = a ^ b
	let r_not: u8 = ~a
	let r_shl: u8 = b << 2
	let r_shr: u8 = b >> 1
}
`
	mod := lowerSource(t, src)
	mainFn := findFunc(t, mod, "main")
	assertNoZeroTemp(t, "main", mainFn.Body)

	var (
		hasHexU8, hasBinU8, hasBase10, hasNegI8, hasMinI64, hasMaxU64, hasFloatUnderscore bool
		hasBufArr, hasRepArr                                                               bool
		hasBitAnd, hasBitOr, hasBitXor, hasBitNot, hasShl, hasShr                          bool
	)
	for _, as := range collectAssigns(mainFn.Body) {
		v := as.Value
		switch v.Op {
		case ir.OpConstInt:
			if v.Type.Equal(types.TypeU8) && v.UintVal == 0xFF {
				hasHexU8 = true
			}
			if v.Type.Equal(types.TypeU8) && v.UintVal == 0b10100101 {
				hasBinU8 = true
			}
			if v.Type.Equal(types.TypeI64) && v.IntVal == 10 {
				hasBase10 = true
			}
			if v.Type.Equal(types.TypeI8) && v.IntVal == -128 {
				hasNegI8 = true
			}
			if v.Type.Equal(types.TypeI64) && v.IntVal == math.MinInt64 {
				hasMinI64 = true
			}
			if v.Type.Equal(types.TypeU64) && v.UintVal == math.MaxUint64 {
				hasMaxU64 = true
			}
		case ir.OpConstFloat:
			if v.Type.Equal(types.TypeF64) && v.FloatVal == 1000.0 {
				hasFloatUnderscore = true
			}
		case ir.OpArrayRepeat:
			if v.Type.Equal(types.NewArray(types.TypeU8, 16)) && v.IntVal == 16 {
				hasBufArr = true
			}
			if v.Type.Equal(types.NewArray(types.TypeI32, 4)) && v.IntVal == 4 {
				hasRepArr = true
			}
		case ir.OpBitAnd:
			hasBitAnd = v.Type.Equal(types.TypeU8) && v.Left != 0 && v.Right != 0
		case ir.OpBitOr:
			hasBitOr = v.Type.Equal(types.TypeU8) && v.Left != 0 && v.Right != 0
		case ir.OpBitXor:
			hasBitXor = v.Type.Equal(types.TypeU8) && v.Left != 0 && v.Right != 0
		case ir.OpBitNot:
			hasBitNot = v.Type.Equal(types.TypeU8) && v.Left != 0
		case ir.OpShl:
			hasShl = v.Type.Equal(types.TypeU8) && v.Left != 0 && v.Right != 0
		case ir.OpShr:
			hasShr = v.Type.Equal(types.TypeU8) && v.Left != 0 && v.Right != 0
		}
	}

	if !hasHexU8 || !hasBinU8 || !hasBase10 || !hasNegI8 || !hasMinI64 || !hasMaxU64 || !hasFloatUnderscore {
		t.Fatalf("missing expected constants: hexU8=%v binU8=%v base10=%v negI8=%v minI64=%v maxU64=%v float_=%v",
			hasHexU8, hasBinU8, hasBase10, hasNegI8, hasMinI64, hasMaxU64, hasFloatUnderscore)
	}
	if !hasBufArr || !hasRepArr {
		t.Fatalf("missing expected array repeats: buf16=%v rep4=%v", hasBufArr, hasRepArr)
	}
	if !hasBitAnd || !hasBitOr || !hasBitXor || !hasBitNot || !hasShl || !hasShr {
		t.Fatalf("missing expected bitwise/shift ops: and=%v or=%v xor=%v not=%v shl=%v shr=%v",
			hasBitAnd, hasBitOr, hasBitXor, hasBitNot, hasShl, hasShr)
	}
}

func TestLowerV04WrappingSaturatingAndMMIO(t *testing.T) {
	src := `
fn main() {
	let x: u8 = 250
	let y: u8 = 10
	let wa: u8 = wrapping_add(x, y)
	let ws: u8 = wrapping_sub(x, y)
	let wm: u8 = wrapping_mul(x, y)
	let sa: u8 = saturating_add(x, y)
	let ss: u8 = saturating_sub(x, y)
	let sm: u8 = saturating_mul(x, y)
	let addr: u64 = 0x4000_0000
	let r8: u8 = mmio_read_u8(addr)
	let r16: u16 = mmio_read_u16(addr)
	let r32: u32 = mmio_read_u32(addr)
	mmio_write_u8(addr, r8)
	mmio_write_u16(addr, r16)
	mmio_write_u32(addr, r32)
	let flag: bool = true
	match flag {
		true => mmio_write_u8(addr, 1),
		false => mmio_write_u8(addr, 0),
	}
}
`
	mod := lowerSource(t, src)
	mainFn := findFunc(t, mod, "main")
	assertNoZeroTemp(t, "main", mainFn.Body)

	addrLocal := findLocalByName(t, mainFn, "addr")

	gotOps := make(map[ir.Op]int)
	var readU8, readU16, readU32 bool
	for _, as := range collectAssigns(mainFn.Body) {
		v := as.Value
		switch v.Op {
		case ir.OpWrappingAdd, ir.OpWrappingSub, ir.OpWrappingMul,
			ir.OpSaturatingAdd, ir.OpSaturatingSub, ir.OpSaturatingMul:
			if !v.Type.Equal(types.TypeU8) || v.Left == 0 || v.Right == 0 {
				t.Fatalf("unexpected %s value: %+v", v.Op, v)
			}
			gotOps[v.Op]++
		case ir.OpMmioRead:
			if v.Left != addrLocal.ID {
				t.Fatalf("expected mmio_read addr %d, got %d", addrLocal.ID, v.Left)
			}
			switch {
			case v.Type.Equal(types.TypeU8):
				readU8 = true
			case v.Type.Equal(types.TypeU16):
				readU16 = true
			case v.Type.Equal(types.TypeU32):
				readU32 = true
			default:
				t.Fatalf("unexpected mmio_read type: %v", v.Type)
			}
		}
	}
	for _, op := range []ir.Op{
		ir.OpWrappingAdd, ir.OpWrappingSub, ir.OpWrappingMul,
		ir.OpSaturatingAdd, ir.OpSaturatingSub, ir.OpSaturatingMul,
	} {
		if gotOps[op] != 1 {
			t.Fatalf("expected 1 %s op, got %d", op, gotOps[op])
		}
	}
	if !readU8 || !readU16 || !readU32 {
		t.Fatalf("missing mmio_read ops: u8=%v u16=%v u32=%v", readU8, readU16, readU32)
	}

	var writeU8Count, writeU16Count, writeU32Count int
	var walk func(b *ir.Block)
	walk = func(b *ir.Block) {
		if b == nil {
			return
		}
		for _, stmt := range b.Stmts {
			switch s := stmt.(type) {
			case *ir.Block:
				walk(s)
			case *ir.IfStmt:
				walk(s.Then)
				walk(s.Else)
			case *ir.CallStmt:
				if s.Value.Op != ir.OpMmioWrite {
					continue
				}
				if !s.Value.Type.Equal(types.TypeVoid) {
					t.Fatalf("expected mmio_write Type void, got %v", s.Value.Type)
				}
				if s.Value.Left != addrLocal.ID || s.Value.Right == 0 {
					t.Fatalf("unexpected mmio_write operands: left=%d right=%d", s.Value.Left, s.Value.Right)
				}
				switch {
				case s.Value.SrcType.Equal(types.TypeU8):
					writeU8Count++
				case s.Value.SrcType.Equal(types.TypeU16):
					writeU16Count++
				case s.Value.SrcType.Equal(types.TypeU32):
					writeU32Count++
				default:
					t.Fatalf("unexpected mmio_write SrcType: %v", s.Value.SrcType)
				}
			}
		}
	}
	walk(mainFn.Body)
	if writeU8Count != 3 || writeU16Count != 1 || writeU32Count != 1 {
		t.Fatalf("unexpected mmio_write counts: u8=%d u16=%d u32=%d (want 3,1,1)",
			writeU8Count, writeU16Count, writeU32Count)
	}
}

func TestLowerV04ExternsNoHeapAndFreestanding(t *testing.T) {
	freeSrc := `
@no_heap
extern fn hal_delay_us(us: u32)

@no_heap
extern fn hal_read_reg(addr: u64) -> u32

@no_heap
fn pulse(pin: u64) {
	let v: u32 = hal_read_reg(pin)
	hal_delay_us(v)
}
`
	freeMod := lowerSourceWithOptions(t, freeSrc, checker.CheckOptions{Freestanding: true})
	if !freeMod.Freestanding {
		t.Fatalf("expected Module.Freestanding == true")
	}
	if len(freeMod.Externs) != 2 {
		t.Fatalf("expected 2 Module.Externs, got %d", len(freeMod.Externs))
	}
	ext0 := freeMod.Externs[0]
	if ext0.Name != "hal_delay_us" || !ext0.NoHeap || len(ext0.Params) != 1 || !ext0.Params[0].Equal(types.TypeU32) || !ext0.Return.Equal(types.TypeVoid) {
		t.Fatalf("unexpected Externs[0]: %+v", ext0)
	}
	ext1 := freeMod.Externs[1]
	if ext1.Name != "hal_read_reg" || !ext1.NoHeap || len(ext1.Params) != 1 || !ext1.Params[0].Equal(types.TypeU64) || !ext1.Return.Equal(types.TypeU32) {
		t.Fatalf("unexpected Externs[1]: %+v", ext1)
	}
	pulseFn := findFunc(t, freeMod, "pulse")
	if !pulseFn.NoHeap {
		t.Fatalf("expected pulseFn.NoHeap == true")
	}
	var sawReadExtern, sawDelayExtern bool
	for _, stmt := range pulseFn.Body.Stmts {
		switch s := stmt.(type) {
		case *ir.AssignStmt:
			if s.Value.Op == ir.OpCall && s.Value.Callee == "hal_read_reg" && s.Value.IsExtern {
				sawReadExtern = true
			}
		case *ir.CallStmt:
			if s.Value.Op == ir.OpCall && s.Value.Callee == "hal_delay_us" && s.Value.IsExtern {
				sawDelayExtern = true
			}
		}
	}
	if !sawReadExtern || !sawDelayExtern {
		t.Fatalf("expected IsExtern=true on extern calls: read=%v delay=%v", sawReadExtern, sawDelayExtern)
	}

	hostedSrc := `
extern fn c_puts(msg: str) -> i32

fn helper(x: i32) -> i32 {
	return x + 1
}

fn main() {
	let s = to_string("hello")
	let _n = c_puts(s)
	let _m = helper(1)
}
`
	hostedMod := lowerSource(t, hostedSrc)
	if hostedMod.Freestanding {
		t.Fatalf("expected Module.Freestanding == false in hosted mode")
	}
	if len(hostedMod.Externs) != 1 || hostedMod.Externs[0].Name != "c_puts" || hostedMod.Externs[0].NoHeap {
		t.Fatalf("unexpected hosted Externs: %+v", hostedMod.Externs)
	}
	if !hostedMod.Externs[0].Params[0].Equal(types.TypeStr) || !hostedMod.Externs[0].Return.Equal(types.TypeI32) {
		t.Fatalf("unexpected c_puts signature: %+v", hostedMod.Externs[0])
	}
	mainFn := findFunc(t, hostedMod, "main")
	if mainFn.NoHeap {
		t.Fatalf("expected mainFn.NoHeap == false")
	}
	sLocal := findLocalByName(t, mainFn, "s")
	var viewTemp ir.TempID
	var sawExtCall, sawInternalCall bool
	for _, as := range collectAssigns(mainFn.Body) {
		if as.Value.Op == ir.OpStringView && as.Value.HasPlace && as.Value.SrcPlace.Root == sLocal.ID {
			viewTemp = as.Target
		}
		if as.Value.Op == ir.OpCall && as.Value.Callee == "c_puts" {
			if !as.Value.IsExtern {
				t.Fatalf("expected c_puts call to have IsExtern=true")
			}
			if viewTemp == 0 || len(as.Value.Args) != 1 || as.Value.Args[0] != viewTemp {
				t.Fatalf("expected c_puts to receive OpStringView temp %d, got args=%v", viewTemp, as.Value.Args)
			}
			sawExtCall = true
		}
		if as.Value.Op == ir.OpCall && as.Value.Callee == "helper" {
			if as.Value.IsExtern {
				t.Fatalf("expected internal helper call to have IsExtern=false")
			}
			sawInternalCall = true
		}
	}
	if viewTemp == 0 || !sawExtCall || !sawInternalCall {
		t.Fatalf("missing expected calls/view: viewTemp=%d ext=%v internal=%v", viewTemp, sawExtCall, sawInternalCall)
	}
}
