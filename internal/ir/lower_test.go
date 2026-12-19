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
			case ir.OpCopy, ir.OpNeg, ir.OpNot, ir.OpCast, ir.OpFieldGet, ir.OpLen,
				ir.OpArrayRepeat, ir.OpResultOk, ir.OpResultErr, ir.OpTag, ir.OpPayload,
				ir.OpSliceFromSlice:
				if v.Left == 0 {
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
			case ir.OpSliceFromArr:
				if v.HasPlace && v.SrcPlace.Root == 0 {
					t.Fatalf("%s: OpSliceFromArr has SrcPlace.Root TempID(0)", fnName)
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
