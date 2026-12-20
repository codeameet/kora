package checker

import (
	"testing"

	"kora/internal/ast"
	"kora/internal/diag"
	"kora/internal/parser"
	"kora/internal/types"
)

func checkSource(t *testing.T, src string) (*ast.Program, *Info, *diag.Bag) {
	t.Helper()
	var diags diag.Bag
	prog := parser.Parse("test.kora", src, &diags)
	if diags.HasErrors() {
		t.Fatalf("unexpected parse errors:\n%s", diags.FormatHuman(src))
	}
	info := Check(prog, &diags)
	return prog, info, &diags
}

func hasCode(diags *diag.Bag, code string) bool {
	for _, d := range diags.All() {
		if d.Code == code {
			return true
		}
	}
	return false
}

func countCode(diags *diag.Bag, code string) int {
	n := 0
	for _, d := range diags.All() {
		if d.Code == code {
			n++
		}
	}
	return n
}

func findDiag(diags *diag.Bag, code string) (diag.Diagnostic, bool) {
	for _, d := range diags.All() {
		if d.Code == code {
			return d, true
		}
	}
	return diag.Diagnostic{}, false
}

func containsSubstr(s, sub string) bool {
	if len(sub) == 0 {
		return true
	}
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// --- v0.1 tests updated for v0.2 types API ---

func TestTypesLookupAndString(t *testing.T) {
	cases := []struct {
		name string
		want types.Kind
		ok   bool
	}{
		{"i8", types.I8, true},
		{"i16", types.I16, true},
		{"i32", types.I32, true},
		{"i64", types.I64, true},
		{"u8", types.U8, true},
		{"u16", types.U16, true},
		{"u32", types.U32, true},
		{"u64", types.U64, true},
		{"f32", types.F32, true},
		{"f64", types.F64, true},
		{"bool", types.Bool, true},
		{"str", types.Str, true},
		{"void", types.Void, true},
		{"i128", types.Unknown, false},
		{"", types.Unknown, false},
	}
	for _, tc := range cases {
		got, ok := types.Lookup(tc.name)
		if got != tc.want || ok != tc.ok {
			t.Errorf("Lookup(%q) = (%v, %v), want (%v, %v)", tc.name, got, ok, tc.want, tc.ok)
		}
		if ok && got.String() != tc.name {
			t.Errorf("Kind(%v).String() = %q, want %q", got, got.String(), tc.name)
		}
	}
	if types.Unknown.String() != "unknown" {
		t.Errorf("Unknown.String() = %q, want %q", types.Unknown.String(), "unknown")
	}
}

func TestCheckerTypeInferenceAndMutability(t *testing.T) {
	src := `fn main() {
	let x = 42
	let s = "hi"
	let b = true
	let f = 1.5
	let mut y = 1
	y = 2
	x = 3
	for i in 0..5 {
		i = 1
	}
}`
	prog, info, diags := checkSource(t, src)
	body := prog.Funcs[0].Body.Stmts

	wantVarTypes := []struct {
		idx  int
		want *types.Type
	}{
		{0, types.TypeI64},
		{1, types.TypeStr},
		{2, types.TypeBool},
		{3, types.TypeF64},
		{4, types.TypeI64},
	}
	for _, tc := range wantVarTypes {
		letStmt := body[tc.idx].(*ast.LetStmt)
		if got := info.VarTypes[letStmt]; !got.Equal(tc.want) {
			t.Errorf("VarTypes[%q] = %v, want %v", letStmt.Name, got, tc.want)
		}
	}
	forStmt := body[7].(*ast.ForStmt)
	if got := info.VarTypes[forStmt]; !got.Equal(types.TypeI64) {
		t.Errorf("VarTypes[for %q] = %v, want %v", forStmt.Var, got, types.TypeI64)
	}

	if n := countCode(diags, "E2008"); n != 2 {
		t.Errorf("expected 2 immutability errors (E2008), got %d:\n%s", n, diags.FormatHuman(src))
	}
}

func TestCheckerRejectsBuiltinRedefinition(t *testing.T) {
	src := `fn print(x: i64) {
}
fn println(x: str) {
}
fn Ok(x: i32) {
}
fn Err(x: i32) {
}
fn Result() {
}
fn main() {
}`
	_, _, diags := checkSource(t, src)
	if n := countCode(diags, "E2002"); n != 5 {
		t.Errorf("expected 5 E2002 errors for redefining print/println/Ok/Err/Result, got %d:\n%s", n, diags.FormatHuman(src))
	}
}

func TestCheckerRejectsImplicitNumericMixing(t *testing.T) {
	src := `fn main() {
	let a: i32 = 1
	let b: i64 = 2
	let z = a + b
	let w = 1 + 2.0
}`
	_, _, diags := checkSource(t, src)
	if n := countCode(diags, "E2004"); n != 2 {
		t.Fatalf("expected 2 E2004 errors for numeric mixing, got %d:\n%s", n, diags.FormatHuman(src))
	}
	d, _ := findDiag(diags, "E2004")
	if !containsSubstr(d.Suggestion, "as ") {
		t.Errorf("expected suggestion mentioning 'as ', got %q", d.Suggestion)
	}
}

func TestCheckerCasts(t *testing.T) {
	validSrc := `fn main() {
	let a = 1 as f64
	let b = 2.5 as i64
	let c = 3 as i64
	let d = 4.0 as f64
	let e: i8 = 42
	let f = e as u64
	let g = f as f32
	let h = g as u8
	let i = h as i16
	println(a)
	println(b)
	println(c)
	println(d)
	println(i)
}`
	prog, info, diags := checkSource(t, validSrc)
	if diags.HasErrors() {
		t.Fatalf("expected valid casts to pass, got:\n%s", diags.FormatHuman(validSrc))
	}
	wantCasts := []*types.Type{types.TypeF64, types.TypeI64, types.TypeI64, types.TypeF64, types.TypeI8, types.TypeU64, types.TypeF32, types.TypeU8, types.TypeI16}
	for i, want := range wantCasts {
		ls := prog.Funcs[0].Body.Stmts[i].(*ast.LetStmt)
		if got := info.VarTypes[ls]; !got.Equal(want) {
			t.Errorf("VarTypes[%q] = %v, want %v", ls.Name, got, want)
		}
	}

	invalidSrc := `struct P { x: i32 }
fn main() {
	let x = true as i64
	let y = "hi" as f64
	let p = P { x: 1 }
	let z = p as i32
	let a = [1, 2]
	let w = a as i64
}`
	_, _, diags = checkSource(t, invalidSrc)
	if n := countCode(diags, "E2005"); n != 4 {
		t.Errorf("expected 4 E2005 invalid cast errors, got %d:\n%s", n, diags.FormatHuman(invalidSrc))
	}
}

func TestCheckerStringEqualityOnly(t *testing.T) {
	validSrc := `fn main() {
	let a = "hello" == "world"
	let b = "hello" != "world"
	println(a)
	println(b)
}`
	_, _, diags := checkSource(t, validSrc)
	if diags.HasErrors() {
		t.Fatalf("expected str == and != to pass, got:\n%s", diags.FormatHuman(validSrc))
	}

	invalidSrc := `fn main() {
	let c = "a" < "b"
	let d = "a" + "b"
}`
	_, _, diags = checkSource(t, invalidSrc)
	if len(diags.All()) != 2 || countCode(diags, "E2012") != 2 {
		t.Errorf("expected 2 E2012 errors for str '<' and '+', got %d:\n%s", len(diags.All()), diags.FormatHuman(invalidSrc))
	}
}

func TestCheckerInt64Range(t *testing.T) {
	validSrc := `fn main() {
	let min = -9223372036854775808
	let max = 9223372036854775807
	println(min)
	println(max)
}`
	_, _, diags := checkSource(t, validSrc)
	if diags.HasErrors() {
		t.Fatalf("expected INT64_MIN and INT64_MAX to pass, got:\n%s", diags.FormatHuman(validSrc))
	}

	for _, bad := range []string{
		`fn main() { let bad = 9223372036854775808 }`,
		`fn main() { let bad = -9223372036854775809 }`,
	} {
		_, _, diags = checkSource(t, bad)
		if !hasCode(diags, "E2009") {
			t.Errorf("expected E2009 for %q, got:\n%s", bad, diags.FormatHuman(bad))
		}
	}
}

func TestCheckerDefiniteReturn(t *testing.T) {
	missingSrc := `fn foo(x: i64) -> i64 {
	if x > 0 {
		return 1
	}
}
fn main() {
}`
	_, _, diags := checkSource(t, missingSrc)
	if !hasCode(diags, "E2006") {
		t.Errorf("expected E2006 for missing return on else branch, got:\n%s", diags.FormatHuman(missingSrc))
	}

	loopOnlySrc := `fn bar(flag: bool) -> i64 {
	while flag {
		return 1
	}
}
fn main() {
}`
	_, _, diags = checkSource(t, loopOnlySrc)
	if !hasCode(diags, "E2006") {
		t.Errorf("expected E2006 when return is only inside while loop, got:\n%s", diags.FormatHuman(loopOnlySrc))
	}

	okSrc := `fn sign(x: i64) -> i64 {
	if x > 0 {
		return 1
	} else if x < 0 {
		return -1
	} else {
		return 0
	}
}
fn dead(x: i64) -> i64 {
	return x
	let _unused = 1
}
fn main() {
	println(sign(1))
	println(dead(2))
}`
	_, _, diags = checkSource(t, okSrc)
	if diags.HasErrors() {
		t.Fatalf("expected valid definite returns to pass, got:\n%s", diags.FormatHuman(okSrc))
	}
}

func TestCheckerLoopControl(t *testing.T) {
	badSrc := `fn main() {
	break
	continue
}`
	_, _, diags := checkSource(t, badSrc)
	if n := countCode(diags, "E2007"); n != 2 {
		t.Errorf("expected 2 E2007 errors for break/continue outside loop, got %d:\n%s", n, diags.FormatHuman(badSrc))
	}

	okSrc := `fn main() {
	while true {
		if false {
			continue
		}
		break
	}
	for i in 0..10 {
		if i == 2 {
			continue
		}
		if i == 5 {
			break
		}
	}
}`
	_, _, diags = checkSource(t, okSrc)
	if diags.HasErrors() {
		t.Fatalf("expected break/continue inside loops to pass, got:\n%s", diags.FormatHuman(okSrc))
	}
}

func TestCheckerBuiltinsAndMain(t *testing.T) {
	okSrc := `fn main() {
	print(1i8)
	println(2i16)
	print(3i32)
	println(4i64)
	print(5u8)
	println(6u16)
	print(7u32)
	println(8u64)
	print(1.5f32)
	println(2.5f64)
	print(true)
	println(false)
	print("a")
	println("b")
}`
	_, _, diags := checkSource(t, okSrc)
	if diags.HasErrors() {
		t.Fatalf("expected valid print/println calls to pass, got:\n%s", diags.FormatHuman(okSrc))
	}

	badPrintSrc := `struct S { x: i32 }
fn noop() {
}
fn main() {
	print()
	println(1, 2)
	print(noop())
	println(S { x: 1 })
}`
	_, _, diags = checkSource(t, badPrintSrc)
	if !hasCode(diags, "E2010") {
		t.Errorf("expected E2010 for wrong print/println arg count, got:\n%s", diags.FormatHuman(badPrintSrc))
	}
	if n := countCode(diags, "E2004"); n != 2 {
		t.Errorf("expected 2 E2004 errors for printing void/struct, got %d:\n%s", n, diags.FormatHuman(badPrintSrc))
	}

	for _, bad := range []string{
		`fn helper() -> i64 { return 1 }`,
		`fn main(x: i64) {}`,
		`fn main() -> i64 { return 0 }`,
	} {
		_, _, diags = checkSource(t, bad)
		if !hasCode(diags, "E2011") {
			t.Errorf("expected E2011 for %q, got:\n%s", bad, diags.FormatHuman(bad))
		}
	}
}

func TestCheckerForBoundsMustBeI64(t *testing.T) {
	src := `fn main() {
	for i in 0.0..5.0 {
		println(i)
	}
}`
	_, _, diags := checkSource(t, src)
	if n := countCode(diags, "E2004"); n != 2 {
		t.Errorf("expected 2 E2004 errors for float for-loop bounds, got %d:\n%s", n, diags.FormatHuman(src))
	}
}

func TestCheckerForwardCallsAndMutualRecursion(t *testing.T) {
	src := `fn main() {
	println(is_even(4))
}
fn is_even(n: i64) -> bool {
	if n == 0 {
		return true
	}
	return is_odd(n - 1)
}
fn is_odd(n: i64) -> bool {
	if n == 0 {
		return false
	}
	return is_even(n - 1)
}`
	prog, info, diags := checkSource(t, src)
	if diags.HasErrors() {
		t.Fatalf("expected forward calls and mutual recursion to pass, got:\n%s", diags.FormatHuman(src))
	}
	param := &prog.Funcs[1].Params[0]
	if got := info.VarTypes[param]; !got.Equal(types.TypeI64) {
		t.Errorf("VarTypes[param n] = %v, want i64", got)
	}
	if sig := info.Funcs["is_odd"]; sig == nil || !sig.Return.Equal(types.TypeBool) {
		t.Errorf("Funcs[is_odd] = %+v, want return bool", sig)
	}
}

func TestCheckerParamImmutabilityAndVoidRejection(t *testing.T) {
	src := `fn bad(v: void, x: i64) {
	x = 2
	let y: void = 1
}
fn main() -> void {
}`
	_, _, diags := checkSource(t, src)
	if !hasCode(diags, "E2003") {
		t.Errorf("expected E2003 for void param/var types, got:\n%s", diags.FormatHuman(src))
	}
	if !hasCode(diags, "E2008") {
		t.Errorf("expected E2008 for reassigning parameter, got:\n%s", diags.FormatHuman(src))
	}
}

func TestCheckerUnknownSuppressesCascadingErrors(t *testing.T) {
	src := `fn main() {
	let x = missing_var + 1
	let y = x * 2
	if y == 3 {
		println(y)
	}
}`
	_, _, diags := checkSource(t, src)
	all := diags.All()
	if len(all) != 1 || all[0].Code != "E2001" {
		t.Errorf("expected exactly 1 E2001 error (no cascading), got %d:\n%s", len(all), diags.FormatHuman(src))
	}
}

func TestCheckerScopeShadowing(t *testing.T) {
	src := `fn main() {
	let x = 1
	if true {
		let x = "inner"
		println(x)
	}
	let y: i64 = x
	println(y)
}`
	_, _, diags := checkSource(t, src)
	if diags.HasErrors() {
		t.Fatalf("expected inner block shadowing to pass, got:\n%s", diags.FormatHuman(src))
	}
}

func TestCheckerModuloIntAndUnaryOps(t *testing.T) {
	src := `fn main() {
	let a = 7 % 3
	let u: u8 = 10
	let um = u % 3
	let b = 7.0 % 3.0
	let c = -"hi"
	let d = not 1
	let e = -u
	println(a)
	println(um)
}`
	_, _, diags := checkSource(t, src)
	if n := countCode(diags, "E2012"); n != 2 {
		t.Errorf("expected 2 E2012 errors (float modulo and unary - on u8), got %d:\n%s", n, diags.FormatHuman(src))
	}
	if n := countCode(diags, "E2004"); n != 2 {
		t.Errorf("expected 2 E2004 errors (unary -str and not i64), got %d:\n%s", n, diags.FormatHuman(src))
	}
}

// --- v0.2 tests ---

func TestV02Pass1TypeDeclValidation(t *testing.T) {
	// Reserved names, duplicates across struct/enum, empty struct/enum, dup fields/variants.
	src := `struct i32 { x: i64 }
enum Result { A }
struct Ok { x: i64 }
struct Dup { x: i64 }
enum Dup { A }
struct Empty {}
enum EmptyE {}
struct DupField { x: i32, x: i64 }
enum DupVar { A, A }
fn main() {}`
	_, _, diags := checkSource(t, src)
	if n := countCode(diags, "E2002"); n != 6 {
		t.Errorf("expected 6 E2002 errors, got %d:\n%s", n, diags.FormatHuman(src))
	}
	if n := countCode(diags, "E2003"); n != 2 {
		t.Errorf("expected 2 E2003 errors for empty struct/enum, got %d:\n%s", n, diags.FormatHuman(src))
	}
}

func TestV02Pass1CyclesAndSlicesBanned(t *testing.T) {
	cycleSrc := `struct A { b: B }
struct B { a: A }
enum E { Self(E) }
struct ArrNode { kids: [ArrNode; 2] }
fn main() {}`
	_, _, diags := checkSource(t, cycleSrc)
	if n := countCode(diags, "E2003"); n != 3 {
		t.Errorf("expected 3 E2003 cycle errors, got %d:\n%s", n, diags.FormatHuman(cycleSrc))
	}

	sliceSrc := `struct S { xs: []i32 }
enum E { Bad([]u8) }
fn bad_ret() -> []i32 {}
fn bad_nested(x: [][]i32) {}
fn bad_arr(x: [[]i32; 2]) {}
fn bad_res(x: Result<[]i32, str>) {}
fn bad_res2(x: Result<i32, []str>) {}
fn main() {
	let a = [[1, 2], [3, 4]]
	let b = a[0][..]
	let c = [b]
}`
	_, _, diags = checkSource(t, sliceSrc)
	if n := countCode(diags, "E2013"); n < 8 {
		t.Errorf("expected at least 8 E2013 slice containment errors, got %d:\n%s", n, diags.FormatHuman(sliceSrc))
	}
}

func TestV02ContextualLiteralsAndSuffixes(t *testing.T) {
	okSrc := `struct Cmd { torque: f32, id: u8 }
enum Ev { Code(i16), Empty }
fn takes_u8(x: u8) -> u8 {
	return x + 1
}
fn main() {
	let a: i8 = -128
	let b: i8 = 127
	let c: u8 = 255
	let d: u64 = 18446744073709551615
	let e: u8 = 1 + 2
	let f = c == 0
	let g = 0 == c
	let h = 1 + e
	let i = 42u8
	let j = 1.5f32
	let k = 0f32
	let l: f32 = 2.5
	let cmd = Cmd { torque: 0.5, id: 7 }
	let ev = Ev.Code(-32768)
	let arr: [u8; 3] = [1, 2, 3]
	let rep: [i16; 4] = [0; 4]
	let mut ma: [u8; 2] = [0; 2]
	ma[0] = 200
	let r: Result<u8, str> = Ok(42)
	let s = takes_u8(10)
	println(a)
	println(b)
	println(c)
	println(d)
	println(f)
	println(g)
	println(h)
	println(i)
	println(j)
	println(k)
	println(l)
	println(cmd.id)
	println(arr[0])
	println(rep[0])
	println(s)
}`
	_, _, diags := checkSource(t, okSrc)
	if diags.HasErrors() {
		t.Fatalf("expected contextual literal program to pass, got:\n%s", diags.FormatHuman(okSrc))
	}

	// Out-of-range literals and suffix mismatch.
	for _, tc := range []struct {
		src  string
		code string
	}{
		{`fn main() { let x: i8 = 128 }`, "E2009"},
		{`fn main() { let x: i8 = -129 }`, "E2009"},
		{`fn main() { let x: u8 = 256 }`, "E2009"},
		{`fn main() { let x: u8 = -1 }`, "E2009"},
		{`fn main() { let x = -1u8 }`, "E2009"},
		{`fn main() { let x: i32 = 42u8 }`, "E2004"},
		{`fn main() { let x: f32 = 1 }`, "E2004"},
		{`fn main() { let x = 10; let y = -x; let u: u32 = 1; let z = -u }`, "E2012"},
	} {
		_, _, diags := checkSource(t, tc.src)
		if !hasCode(diags, tc.code) {
			t.Errorf("expected %s for %q, got:\n%s", tc.code, tc.src, diags.FormatHuman(tc.src))
		}
	}
}

func TestV02StructsAndMemberCalls(t *testing.T) {
	okSrc := `struct Outer { inner: Inner, count: i32 }
struct Inner { torque: f32, enabled: bool }
fn main() {
	let mut o = Outer { count: 1, inner: Inner { enabled: true, torque: 0.5 } }
	o.inner.torque = 1.0
	println(o.inner.torque)
}`
	_, _, diags := checkSource(t, okSrc)
	if diags.HasErrors() {
		t.Fatalf("expected valid struct forward-ref/nested write to pass, got:\n%s", diags.FormatHuman(okSrc))
	}

	badSrc := `struct S { a: i32, b: bool }
fn make_s() -> S { return S { a: 1, b: true } }
fn main() {
	let s1 = S { a: 1 }
	let s2 = S { a: 1, b: true, c: 3 }
	let s3 = S { a: 1, a: 2, b: false }
	s3.a = 9
	make_s().a = 5
	s3.foo()
	let eq = s2 == s3
}`
	_, _, diags = checkSource(t, badSrc)
	if !hasCode(diags, "E2002") {
		t.Errorf("expected E2002 for dup struct lit field:\n%s", diags.FormatHuman(badSrc))
	}
	if n := countCode(diags, "E2014"); n < 3 {
		t.Errorf("expected >=3 E2014 errors (missing/unknown field, OOP method), got %d:\n%s", n, diags.FormatHuman(badSrc))
	}
	if n := countCode(diags, "E2008"); n < 2 {
		t.Errorf("expected >=2 E2008 errors (immutable field, non-addressable base), got %d:\n%s", n, diags.FormatHuman(badSrc))
	}
	if !hasCode(diags, "E2012") {
		t.Errorf("expected E2012 for struct equality:\n%s", diags.FormatHuman(badSrc))
	}
}

func TestV02ArraysAndSlicesRules(t *testing.T) {
	okSrc := `fn sum(xs: []u8) -> i64 {
	return xs.len
}
fn bump(mut xs: []u8) {
	xs[0] = 99
}
fn make_arr() -> [u8; 2] {
	return [1, 2]
}
fn main() {
	let imm: [u8; 3] = [1, 2, 3]
	let mut m: [u8; 3] = [4, 5, 6]
	let s1: []u8 = imm
	let mut s2 = m[..]
	s2[1] = 42
	let s3 = [10u8, 20u8][..]
	let s4: []u8 = [1, 2, 3]
	let s5 = make_arr()[..]
	bump(m)
	bump(s2)
	println(sum(imm))
	println(sum([7, 8, 9]))
	println(sum(make_arr()))
	println(s1.len + s3.len + s4.len + s5.len)
}`
	prog, info, diags := checkSource(t, okSrc)
	if diags.HasErrors() {
		t.Fatalf("expected valid slice program to pass, got:\n%s", diags.FormatHuman(okSrc))
	}
	if len(info.SliceAutoCoerce) < 4 {
		t.Errorf("expected >=4 SliceAutoCoerce entries, got %d", len(info.SliceAutoCoerce))
	}
	if len(info.RvalueSliceTemps) < 4 {
		t.Errorf("expected >=4 RvalueSliceTemps entries, got %d", len(info.RvalueSliceTemps))
	}
	// Verify mut param recorded in FuncSig.
	if sig := info.Funcs["bump"]; sig == nil || len(sig.ParamModes) != 1 || sig.ParamModes[0] != ast.PassMut {
		t.Errorf("expected bump ParamModes=[PassMut], got %+v", sig)
	}
	// Verify s1 init recorded in SliceAutoCoerce.
	s1 := prog.Funcs[3].Body.Stmts[2].(*ast.LetStmt)
	if !info.SliceAutoCoerce[s1.Init] {
		t.Errorf("expected s1 init to be marked in SliceAutoCoerce")
	}

	badSrc := `fn take_mut(mut xs: []i32) {}
fn make_arr() -> [i32; 2] { return [1, 2] }
fn main() {
	let imm = [1, 2, 3]
	let mut m = [1, 2, 3]
	let mut ms = m[..]
	ms = imm[..]
	let mut bad_from_imm = imm[..]
	let mut bad_from_rv = [1, 2][..]
	take_mut(imm)
	take_mut([1, 2])
	take_mut(make_arr())
	imm.len = 5
	let x: [i32; 2] = [1, 2, 3]
}`
	_, _, diags = checkSource(t, badSrc)
	if !hasCode(diags, "E2008") {
		t.Errorf("expected E2008 for slice rebind, imm->mut slice, .len assign:\n%s", diags.FormatHuman(badSrc))
	}
	if !hasCode(diags, "E2013") {
		t.Errorf("expected E2013 for rvalue->mut slice:\n%s", diags.FormatHuman(badSrc))
	}
	if !hasCode(diags, "E2004") {
		t.Errorf("expected E2004 for array length mismatch:\n%s", diags.FormatHuman(badSrc))
	}
}

func TestV02EnumsMatchExhaustivenessAndDivergence(t *testing.T) {
	okSrc := `enum Mode { Idle, Active }
enum Sensor {
	Off
	Reading(f32)
	Fault(i32)
}
fn describe(s: Sensor) -> str {
	match s {
		Sensor.Off => return "off"
		Sensor.Reading(v) => {
			let _copy = v
			return "ok"
		}
		Sensor.Fault(code) => return "fault"
	}
}
fn unwrap_or_ret(r: Result<i32, str>) -> Result<i32, str> {
	let v = match r {
		Ok(x) => x
		Err(e) => return Err(e)
	}
	return Ok(v + 1)
}
fn main() {
	let m1 = Mode.Idle
	let m2 = Mode.Active
	println(m1 == m2)
	let s = Sensor.Reading(3.3)
	println(describe(s))
	match s {
		Sensor.Off => 1
		Sensor.Reading(_) => "two"
		_ => true
	}
	let n = match true {
		true => {
			let x = 10
			x + 1
		}
		false => 20
	}
	for i in 0..3 {
		let k = match unwrap_or_ret(Ok(i as i32)) {
			Ok(v) => v
			Err(e) => break
		}
		println(k)
	}
	println(n)
}`
	_, info, diags := checkSource(t, okSrc)
	if diags.HasErrors() {
		t.Fatalf("expected valid enums/match program to pass, got:\n%s", diags.FormatHuman(okSrc))
	}
	if len(info.MatchArmValues) < 4 {
		t.Errorf("expected MatchArmValues populated, got %d", len(info.MatchArmValues))
	}

	// Non-exhaustive, duplicate, unreachable, wrong enum, payload-as-unit, payload enum ==.
	badSrc := `enum A { One, Two(i32) }
enum B { X }
fn main() {
	let a1 = A.One
	let a2 = A.Two
	let eq = a1 == A.One
	match a1 {
		A.One => 1
	}
	match a1 {
		A.One => 1
		A.One => 2
		A.Two(v) => v
	}
	match a1 {
		_ => 0
		A.One => 1
	}
	match a1 {
		B.X => 1
		_ => 2
	}
	match true {
		true => 1
	}
	match 5 {
		_ => 1
	}
}`
	_, _, diags = checkSource(t, badSrc)
	if !hasCode(diags, "E2014") {
		t.Errorf("expected E2014 for payload variant without parens:\n%s", diags.FormatHuman(badSrc))
	}
	if !hasCode(diags, "E2012") {
		t.Errorf("expected E2012 for payload enum equality:\n%s", diags.FormatHuman(badSrc))
	}
	if n := countCode(diags, "E2015"); n < 6 {
		t.Errorf("expected >=6 E2015 match errors, got %d:\n%s", n, diags.FormatHuman(badSrc))
	}
}

func TestV02MatchBindingImmutableAndVarTypes(t *testing.T) {
	src := `enum E { Val(i32) }
fn main() {
	let e = E.Val(7)
	let out = match e {
		E.Val(v) => {
			v = 9
			v
		}
	}
	println(out)
}`
	prog, info, diags := checkSource(t, src)
	if !hasCode(diags, "E2008") {
		t.Fatalf("expected E2008 when mutating match binding, got:\n%s", diags.FormatHuman(src))
	}
	matchExpr := prog.Funcs[0].Body.Stmts[1].(*ast.LetStmt).Init.(*ast.MatchExpr)
	arm := &matchExpr.Arms[0]
	if got := info.VarTypes[arm]; !got.Equal(types.TypeI32) {
		t.Errorf("VarTypes[match arm] = %v, want i32", got)
	}
}

func TestV02ResultAndTryOperator(t *testing.T) {
	okSrc := `fn inner(x: i32) -> Result<i32, str> {
	if x < 0 {
		return Err("neg")
	}
	return Ok(x * 2)
}
fn outer(x: i32) -> Result<i32, str> {
	let a = inner(x)?
	let b: Result<i32, str> = Ok(a + 1)
	return Ok(b?)
}
fn main() {
	match outer(5) {
		Ok(v) => println(v)
		Err(e) => println(e)
	}
}`
	_, _, diags := checkSource(t, okSrc)
	if diags.HasErrors() {
		t.Fatalf("expected valid Result/? program to pass, got:\n%s", diags.FormatHuman(okSrc))
	}

	badSrc := `fn ok_i32() -> Result<i32, i32> { return Ok(1) }
fn wrong_err() -> Result<i32, str> {
	let x = ok_i32()?
	return Ok(x)
}
fn no_ctx() -> Result<i32, str> {
	let r = Ok(42)
	return r
}
fn main() {
	let a = ok_i32()?
	let b = 5?
	let r: Result<i32, str> = Ok(1)
	let eq = r == r
}`
	_, _, diags = checkSource(t, badSrc)
	if n := countCode(diags, "E2016"); n < 4 {
		t.Errorf("expected >=4 E2016 Result/? errors, got %d:\n%s", n, diags.FormatHuman(badSrc))
	}
	if !hasCode(diags, "E2012") {
		t.Errorf("expected E2012 for Result equality:\n%s", diags.FormatHuman(badSrc))
	}
}

func TestV02MatchSliceAndTailFlowFixes(t *testing.T) {
	// 1. Value-position match evaluating to a slice must be rejected with E2013.
	sliceMatchSrc := `fn main() {
	let s = match true {
		true => {
			let tmp = [1, 2, 3]
			tmp[..]
		}
		false => [4, 5, 6][..]
	}
	println(s.len)
}`
	_, _, diags := checkSource(t, sliceMatchSrc)
	if !hasCode(diags, "E2013") {
		t.Fatalf("expected E2013 for slice-valued match expression, got:\n%s", diags.FormatHuman(sliceMatchSrc))
	}

	// 2. Braced match arm ending in a nested exhaustive match where every arm returns
	//    must satisfy definite-return (no spurious E2006).
	nestedRetSrc := `fn classify(a: bool, b: bool) -> i32 {
	match a {
		true => {
			let base: i32 = 1
			match b {
				true => return base + 1
				false => return base + 2
			}
		}
		false => return 0
	}
}
fn main() {
	println(classify(true, false))
}`
	_, _, diags = checkSource(t, nestedRetSrc)
	if diags.HasErrors() {
		t.Fatalf("expected nested returning match in braced arm tail to pass definite-return, got:\n%s", diags.FormatHuman(nestedRetSrc))
	}

	// 3. Statement-position outer match whose braced arm ends in a nested match with
	//    differing arm types (i32 vs str) compiles cleanly with MatchArmValues[inner] == false.
	stmtNestedSrc := `fn main() {
	match true {
		true => {
			let _x = 1
			match false {
				true => 42i32
				false => "hello"
			}
		}
		false => 0
	}
}`
	prog, info, diags := checkSource(t, stmtNestedSrc)
	if diags.HasErrors() {
		t.Fatalf("expected statement-position nested match in braced tail to pass, got:\n%s", diags.FormatHuman(stmtNestedSrc))
	}
	outerMatch := prog.Funcs[0].Body.Stmts[0].(*ast.ExprStmt).Value.(*ast.MatchExpr)
	innerMatch := outerMatch.Arms[0].Tail.(*ast.MatchExpr)
	val, ok := info.MatchArmValues[innerMatch]
	if !ok || val {
		t.Errorf("expected MatchArmValues[innerMatch] == false, got (val=%v, ok=%v)", val, ok)
	}

	// 4. [1, 2, 3][..].len and make_arr()[0..2][0] populate RvalueSliceTemps for Object.
	rvalueSliceSrc := `fn make_arr() -> [i32; 3] {
	return [10, 20, 30]
}
fn main() {
	let n = [1, 2, 3][..].len
	let x = make_arr()[0..2][0]
	println(n)
	println(x)
}`
	prog, info, diags = checkSource(t, rvalueSliceSrc)
	if diags.HasErrors() {
		t.Fatalf("expected rvalue slice expressions to pass, got:\n%s", diags.FormatHuman(rvalueSliceSrc))
	}
	lenField := prog.Funcs[1].Body.Stmts[0].(*ast.LetStmt).Init.(*ast.FieldExpr)
	litSlice := lenField.Object.(*ast.SliceExpr)
	if got := info.RvalueSliceTemps[litSlice.Object]; got == nil || got.Kind != types.Array {
		t.Errorf("expected RvalueSliceTemps populated for [1, 2, 3], got %v", got)
	}
	idxExpr := prog.Funcs[1].Body.Stmts[1].(*ast.LetStmt).Init.(*ast.IndexExpr)
	callSlice := idxExpr.Object.(*ast.SliceExpr)
	if got := info.RvalueSliceTemps[callSlice.Object]; got == nil || got.Kind != types.Array {
		t.Errorf("expected RvalueSliceTemps populated for make_arr(), got %v", got)
	}
}

func TestV02NeverLetAndAssignFlowPropagation(t *testing.T) {
	src := `fn f(flag: bool) -> i32 {
	let x = match flag {
		true => return 1,
		false => return 2,
	}
}

fn f_with_unreachable_return(flag: bool) -> i32 {
	let x = match flag {
		true => return 1,
		false => return 2,
	}
	return x
}

fn f_assign(flag: bool) -> i32 {
	let mut x: i32 = 0
	x = match flag {
		true => return 1,
		false => return 2,
	}
}

fn main() {
	println(f(true))
	println(f_with_unreachable_return(false))
	println(f_assign(true))
}`
	_, _, diags := checkSource(t, src)
	if diags.HasErrors() {
		t.Fatalf("expected diverging let/assign match functions to compile with zero errors, got:\n%s", diags.FormatHuman(src))
	}
}

func TestV02FriendlyPrimitiveAliases(t *testing.T) {
	src := `struct Packet {
	header: byte
	count: int
	gain: float
}

enum Msg {
	Byte(byte)
	Count(int)
	Gain(float)
}

fn take_i64(x: i64) -> int {
	return x + 1
}

fn take_f64(x: f64) -> float {
	return x * 2.0
}

fn take_u8(x: u8) -> byte {
	return x
}

fn sum_slice(xs: []int) -> i64 {
	let mut acc: i64 = 0
	for i in 0..xs.len {
		acc = acc + xs[i]
	}
	return acc
}

fn check_res(r: Result<float, str>) -> Result<f64, str> {
	return r
}

fn main() {
	let p = Packet { header: 7, count: 10, gain: 1.5 }
	let a: i64 = p.count
	let b: int = take_i64(a)
	let f: f64 = p.gain
	let g: float = take_f64(f)
	let u: u8 = p.header
	let v: byte = take_u8(u)

	let c_int: int = 3.5 as int
	let c_float: float = b as float
	let c_byte: byte = c_int as byte

	let arr_b: [byte; 4] = [1, 2, 3, v]
	let arr_u: [u8; 4] = arr_b
	let arr_i: [int; 2] = [b, c_int]
	let s: i64 = sum_slice(arr_i[..])

	let m1 = Msg.Byte(c_byte)
	let m2 = Msg.Count(s)
	let m3 = Msg.Gain(c_float)

	let r1: Result<float, str> = Ok(g)
	let r2: Result<f64, str> = check_res(r1)
	println(arr_u[0])
	match m1 {
		Msg.Byte(x) => println(x)
		Msg.Count(x) => println(x)
		Msg.Gain(x) => println(x)
	}
	match m2 {
		Msg.Byte(x) => println(x)
		Msg.Count(x) => println(x)
		Msg.Gain(x) => println(x)
	}
	match m3 {
		Msg.Byte(x) => println(x)
		Msg.Count(x) => println(x)
		Msg.Gain(x) => println(x)
	}
	match r2 {
		Ok(val) => println(val)
		Err(e) => println(e)
	}
}`
	_, info, diags := checkSource(t, src)
	if diags.HasErrors() {
		t.Fatalf("expected friendly aliases program to check without errors, got:\n%s", diags.FormatHuman(src))
	}
	if pkt, ok := info.Registry.LookupStruct("Packet"); !ok {
		t.Fatal("Packet struct not registered")
	} else {
		if pkt.Fields[0].Type != types.TypeU8 || pkt.Fields[1].Type != types.TypeI64 || pkt.Fields[2].Type != types.TypeF64 {
			t.Errorf("unexpected Packet field types: %+v", pkt.Fields)
		}
	}

	// Reserved type names must reject int, float, and byte for struct/enum declarations.
	badSrc := `struct int { x: i64 }
enum byte { A }
struct float { x: f64 }
enum int { B }
fn main() {}`
	_, _, badDiags := checkSource(t, badSrc)
	if n := countCode(badDiags, "E2002"); n != 4 {
		t.Errorf("expected 4 E2002 errors for reserved struct/enum names (int, byte, float), got %d:\n%s", n, badDiags.FormatHuman(badSrc))
	}
}

// --- v0.3 tests: pass modes, exclusivity, moves, List, String, Arena ---

func TestV03ReservedNamesAndUsesAlloc(t *testing.T) {
	// v0.2 program must leave UsesAlloc == false.
	v02Src := `struct Vec2 { x: float, y: float }
fn add(a: Vec2, b: Vec2) -> float { return a.x + b.y }
fn main() {
	let v = Vec2 { x: 1.0, y: 2.0 }
	println(add(v, v))
}`
	_, v02Info, v02Diags := checkSource(t, v02Src)
	if v02Diags.HasErrors() {
		t.Fatalf("unexpected v0.2 errors:\n%s", v02Diags.FormatHuman(v02Src))
	}
	if v02Info.UsesAlloc {
		t.Errorf("expected UsesAlloc=false on v0.2 program")
	}

	// Each v0.3 type/expr must set UsesAlloc == true.
	allocCases := []string{
		`struct Holder { items: List<int> } fn main() {}`,
		`fn f(s: String) {} fn main() {}`,
		`fn f() -> Arena { return Arena(64) } fn main() {}`,
		`fn main() { let xs = List<int>() }`,
		`fn main() { let s = String() }`,
		`fn main() { let s = to_string("hi") }`,
		`fn main() { let mut p = Arena(64); arena p {} }`,
	}
	for i, src := range allocCases {
		_, info, diags := checkSource(t, src)
		if diags.HasErrors() {
			t.Errorf("case %d unexpected errors:\n%s", i, diags.FormatHuman(src))
		}
		if !info.UsesAlloc {
			t.Errorf("case %d expected UsesAlloc=true for %q", i, src)
		}
	}

	// Reserved type names: List, String, Arena.
	badTypes := `struct List { x: int }
struct String { x: int }
enum Arena { A }
fn main() {}`
	_, _, typeDiags := checkSource(t, badTypes)
	if n := countCode(typeDiags, "E2002"); n != 3 {
		t.Errorf("expected 3 E2002 errors for reserved type names, got %d:\n%s", n, typeDiags.FormatHuman(badTypes))
	}

	// Reserved func names.
	badFuncs := `fn push() {}
fn pop() {}
fn clear() {}
fn to_string() {}
fn push_str() {}
fn clear_str() {}
fn arena_reset() {}
fn arena_used() {}
fn arena_cap() {}
fn List() {}
fn String() {}
fn Arena() {}
fn main() {}`
	_, _, fnDiags := checkSource(t, badFuncs)
	if n := countCode(fnDiags, "E2002"); n != 12 {
		t.Errorf("expected 12 E2002 errors for reserved func names, got %d:\n%s", n, fnDiags.FormatHuman(badFuncs))
	}
}

func TestV03RecursiveListAndListElementRules(t *testing.T) {
	okSrc := `struct Node {
	val: int
	kids: List<Node>
}
fn main() {
	let mut root = Node { val: 1, kids: List<Node>() }
	let child = Node { val: 2, kids: List<Node>() }
	push(root.kids, child)
	println(root.kids.len)
}`
	_, info, diags := checkSource(t, okSrc)
	if diags.HasErrors() {
		t.Fatalf("expected recursive List<Node> to pass, got:\n%s", diags.FormatHuman(okSrc))
	}
	if !info.UsesAlloc {
		t.Errorf("expected UsesAlloc=true")
	}

	badSrc := `fn main() {
	let a = List<void>()
	let b = List<[]int>()
}`
	_, _, badDiags := checkSource(t, badSrc)
	if !hasCode(badDiags, "E2003") {
		t.Errorf("expected E2003 for List<void>, got:\n%s", badDiags.FormatHuman(badSrc))
	}
	if !hasCode(badDiags, "E2013") {
		t.Errorf("expected E2013 for List<[]int>, got:\n%s", badDiags.FormatHuman(badSrc))
	}
}

func TestV03PassModesMutOnCopyAndBorrowedParamMoves(t *testing.T) {
	okSrc := `struct MotorCmd { torque: float }
fn bump(mut x: int) { x = x + 1 }
fn scale(mut cmd: MotorCmd, k: float) { cmd.torque = cmd.torque * k }
fn take_copy(take n: int) -> int { return n + 1 }
fn take_owned(take xs: List<int>) -> int { return xs.len }
fn add_lens(a: List<int>, b: List<int>) -> int { return a.len + b.len }
fn main() {
	let mut n = 10
	bump(n)
	let mut m = MotorCmd { torque: 2.0 }
	scale(m, 3.0)
	let _k = take_copy(n)
	let _k2 = take_copy(n)
	let xs = List<int>()
	let _l = add_lens(xs, xs)
	let _z = take_owned(xs)
}`
	_, info, diags := checkSource(t, okSrc)
	if diags.HasErrors() {
		t.Fatalf("expected valid pass-modes program to pass, got:\n%s", diags.FormatHuman(okSrc))
	}
	if info.Funcs["bump"].ParamModes[0] != ast.PassMut {
		t.Errorf("expected bump mode PassMut")
	}
	if info.Funcs["take_owned"].ParamModes[0] != ast.PassTake {
		t.Errorf("expected take_owned mode PassTake")
	}
	if info.Funcs["add_lens"].ParamModes[0] != ast.PassRead || info.Funcs["add_lens"].ParamModes[1] != ast.PassRead {
		t.Errorf("expected add_lens modes [PassRead, PassRead]")
	}

	// Reject moving/returning/passing-to-take on read/mut owning params,
	// and reject passing immutable var as mut, and reject projections on take.
	badSrc := `struct Holder { items: List<int> }
fn consume(take xs: List<int>) {}
fn bad_move_read(xs: List<int>) { let y = xs }
fn bad_ret_read(xs: List<int>) -> List<int> { return xs }
fn bad_take_mut(mut xs: List<int>) { consume(xs) }
fn bad_match_read(r: Result<String, str>) {
	match r {
		Ok(s) => println(s)
		Err(e) => println(e)
	}
}
fn bump(mut x: int) { x = x + 1 }
fn main() {
	let imm = 5
	bump(imm)
	let h = Holder { items: List<int>() }
	consume(h.items)
	let mut grid = List<List<int>>()
	push(grid, List<int>())
	consume(grid[0])
}`
	_, _, badDiags := checkSource(t, badSrc)
	if n := countCode(badDiags, "E2017"); n < 6 {
		t.Errorf("expected >=6 E2017 errors (read/mut moves, match payload out of read param, field/index take projections), got %d:\n%s", n, badDiags.FormatHuman(badSrc))
	}
	if !hasCode(badDiags, "E2008") {
		t.Errorf("expected E2008 for immutable arg passed to mut:\n%s", badDiags.FormatHuman(badSrc))
	}
}

func TestV03LawOfExclusivity(t *testing.T) {
	okSrc := `fn read_two(xs: List<int>, ys: []int) {}
fn main() {
	let xs = List<int>()
	read_two(xs, xs[..])
}`
	_, _, okDiags := checkSource(t, okSrc)
	if okDiags.HasErrors() {
		t.Fatalf("expected multiple read borrows of same root to pass, got:\n%s", okDiags.FormatHuman(okSrc))
	}

	badSrc := `struct Pair { a: int, b: int }
fn swap_int(mut x: int, mut y: int) {
	let tmp = x
	x = y
	y = tmp
}
fn mut_and_slice(mut xs: List<int>, ys: []int) {}
fn take_and_read(take s: String, r: String) {}
fn main() {
	let mut a = 1
	swap_int(a, a)
	let mut p = Pair { a: 1, b: 2 }
	swap_int(p.a, p.b)
	let mut s = to_string("hi")
	push_str(s, s)
	let mut xs = List<int>()
	mut_and_slice(xs, xs[..])
	let t = to_string("yo")
	take_and_read(t, t)
	push(xs, xs[0])
}`
	_, _, diags := checkSource(t, badSrc)
	if n := countCode(diags, "E2018"); n != 6 {
		t.Errorf("expected 6 E2018 exclusivity errors, got %d:\n%s", n, diags.FormatHuman(badSrc))
	}
}

func TestV03MovesConditionalLoopAndOverwrite(t *testing.T) {
	okSrc := `fn consume(take s: String) {}
fn transform(take s: String) -> String {
	let mut out = s
	push_str(out, "!")
	return out
}
fn make_new(s: String) -> String {
	return to_string(s)
}
fn test_if_diverge(flag: bool) -> String {
	let s = to_string("hi")
	if flag {
		return s
	}
	return s
}
fn main() {
	// Overwrite while target is still live.
	let mut a = to_string("hello")
	a = transform(a)
	a = make_new(a)
	println(a)

	// Reassign after move.
	consume(a)
	a = to_string("reborn")
	println(a)

	// Reassign every loop iteration.
	let mut loop_s = to_string("x")
	for i in 0..3 {
		loop_s = transform(loop_s)
	}
	println(loop_s)

	// Immutable conditional move allowed when not used after merge.
	let imm = to_string("once")
	if true {
		consume(imm)
	}

	// Move before break is valid if not used after loop.
	let brk = to_string("bye")
	while true {
		consume(brk)
		break
	}
}`
	_, _, diags := checkSource(t, okSrc)
	if diags.HasErrors() {
		t.Fatalf("expected valid move/overwrite program to pass, got:\n%s", diags.FormatHuman(okSrc))
	}

	badSrc := `fn consume(take s: String) {}
fn main() {
	// Simple use-after-move.
	let a = to_string("a")
	let b = a
	println(a)

	// Conditional move then use after merge.
	let c = to_string("c")
	if true {
		consume(c)
	}
	println(c)

	// Move inside loop without reassign.
	let d = to_string("d")
	for i in 0..3 {
		consume(d)
	}

	// Move before continue without reassign.
	let mut e = to_string("e")
	for i in 0..3 {
		consume(e)
		if i == 0 {
			continue
		}
		e = to_string("e2")
	}

	// ArrayRepeatLit of owning type with N > 1.
	let s = to_string("dup")
	let arr = [s; 4]

	// Partial move out of List.
	let mut xs = List<String>()
	push(xs, to_string("one"))
	let first = xs[0]

	// Use after move out of break.
	let g = to_string("g")
	while true {
		consume(g)
		break
	}
	println(g)
}`
	_, _, badDiags := checkSource(t, badSrc)
	if n := countCode(badDiags, "E2017"); n < 7 {
		t.Errorf("expected >=7 E2017 move errors, got %d:\n%s", n, badDiags.FormatHuman(badSrc))
	}
}

func TestV03MatchOwningPayloadMove(t *testing.T) {
	okSrc := `fn consume(take s: String) {}
fn main() {
	let mut xs = List<String>()
	push(xs, to_string("a"))
	let r: Result<String, str> = pop(xs)
	match r {
		Ok(s) => consume(s)
		Err(e) => println(e)
	}
}`
	_, _, diags := checkSource(t, okSrc)
	if diags.HasErrors() {
		t.Fatalf("expected valid owning match to pass, got:\n%s", diags.FormatHuman(okSrc))
	}

	badSrc := `struct Wrap { res: Result<String, str> }
fn main() {
	let mut xs = List<String>()
	push(xs, to_string("a"))
	let r: Result<String, str> = pop(xs)
	match r {
		Ok(s) => println(s)
		Err(e) => println(e)
	}
	let _use_after = r

	let w = Wrap { res: Ok(to_string("b")) }
	match w.res {
		Ok(s) => println(s)
		Err(e) => println(e)
	}
}`
	_, _, badDiags := checkSource(t, badSrc)
	if n := countCode(badDiags, "E2017"); n < 2 {
		t.Errorf("expected >=2 E2017 errors (use after owning match, projection match), got %d:\n%s", n, badDiags.FormatHuman(badSrc))
	}
}

func TestV03ListStringArenaBuiltinsAndAutoBorrow(t *testing.T) {
	okSrc := `fn read_str(s: str) -> int { return 1 }
fn sum_slice(xs: []int) -> int {
	let mut acc = 0
	for i in 0..xs.len {
		acc = acc + xs[i]
	}
	return acc
}
fn main() {
	let mut s = String()
	push_str(s, "hello")
	let t = to_string(" world")
	push_str(s, t)
	println(s)
	print(s)
	let _n = read_str(s)
	let _eq = s == t
	let _ne = s != t
	let _slen = s.len
	clear_str(s)

	let mut xs = List<int>()
	push(xs, 10)
	push(xs, 20)
	xs[0] = 30
	{
		let _sl: []int = xs
		let _s2 = sum_slice(xs)
		let _s3 = sum_slice(xs[..])
		let _s4 = sum_slice(xs[0..1])
	}
	let _popped = pop(xs)
	clear(xs)

	let mut names = List<String>()
	push(names, to_string("kora"))
	println(names[0])
	push_str(names[0], "!")
	let _nl = names[0].len
	names[0] = to_string("updated")
}`
	_, info, diags := checkSource(t, okSrc)
	if diags.HasErrors() {
		t.Fatalf("expected valid List/String program to pass, got:\n%s", diags.FormatHuman(okSrc))
	}
	if len(info.StringAutoBorrow) < 5 {
		t.Errorf("expected >=5 StringAutoBorrow entries (push_str, println, print, read_str, names[0]), got %d", len(info.StringAutoBorrow))
	}
	if len(info.SliceAutoCoerce) < 2 {
		t.Errorf("expected >=2 SliceAutoCoerce entries for List->[]int, got %d", len(info.SliceAutoCoerce))
	}

	// String -> str auto-borrow is call-argument-only.
	badSrc := `struct S { view: str }
fn bad_ret(s: String) -> str { return s }
fn main() {
	let owned = to_string("hi")
	let v: str = owned
	let st = S { view: owned }
}`
	_, _, badDiags := checkSource(t, badSrc)
	if n := countCode(badDiags, "E2004"); n != 3 {
		t.Errorf("expected 3 E2004 errors for non-call-arg String->str, got %d:\n%s", n, badDiags.FormatHuman(badSrc))
	}
}

func TestV03ArenaOriginsEscapeAndActivePoolProtection(t *testing.T) {
	okSrc := `fn main() {
	let mut pool = Arena(4096)
	let mut pool2 = Arena(1024)
	let heap_list = List<int>()
	let mut heap_str = to_string("outer")
	arena pool {
		let xs = List<int>()
		let s = String()
		let t = to_string("in-arena")
		push_str(heap_str, t)
		let _u = arena_used(pool)
		let _c = arena_cap(pool)
		arena pool2 {
			let inner = List<String>()
			let is = to_string("nested")
			println(is)
		}
	}
	arena_reset(pool)
	println(heap_list.len)
}`
	_, info, diags := checkSource(t, okSrc)
	if diags.HasErrors() {
		t.Fatalf("expected valid arena program to pass, got:\n%s", diags.FormatHuman(okSrc))
	}
	if len(info.ArenaOrigins) != 5 {
		t.Errorf("expected 5 ArenaOrigins entries (xs, s, t, inner, is), got %d", len(info.ArenaOrigins))
	}

	badSrc := `fn take_arena(take a: Arena) {}
fn mut_arena(mut a: Arena) {}
fn bad_escape_ret() -> List<int> {
	let mut pool = Arena(1024)
	arena pool {
		let xs = List<int>()
		return xs
	}
	return List<int>()
}
fn main() {
	let imm_pool = Arena(512)
	arena imm_pool {}

	let mut pool = Arena(1024)
	let mut outer_list = List<String>()
	let mut outer_str = String()
	arena pool {
		let inner = to_string("escape")
		outer_str = inner
		push(outer_list, to_string("escape2"))
		arena_reset(pool)
		mut_arena(pool)
		arena pool {}
		take_arena(pool)
	}
}`
	_, _, badDiags := checkSource(t, badSrc)
	if !hasCode(badDiags, "E2008") {
		t.Errorf("expected E2008 for immutable arena pool:\n%s", badDiags.FormatHuman(badSrc))
	}
	if n := countCode(badDiags, "E2019"); n < 6 {
		t.Errorf("expected >=6 E2019 arena safety errors, got %d:\n%s", n, badDiags.FormatHuman(badSrc))
	}
}

func TestV03InterproceduralArenaWhileCondAndMutStrFixes(t *testing.T) {
	// 1. Interprocedural arena escapes (stash, overwrite, return id, outer = id).
	arenaEscSrc := `fn id(take s: String) -> String { return s }
fn stash(mut dst: List<String>, take s: String) { push(dst, s) }
fn overwrite(mut dst: String, take s: String) { dst = s }
fn bad_ret() -> String {
	let mut pool = Arena(64)
	arena pool {
		return id(to_string("dangling"))
	}
	return String()
}
fn main() {
	let mut pool = Arena(64)
	let mut outer = List<String>()
	let mut out_s = String()
	arena pool {
		let s = to_string("dangling")
		stash(outer, s)
		overwrite(out_s, to_string("dangling2"))
		out_s = id(to_string("dangling3"))
	}
}`
	_, _, aDiags := checkSource(t, arenaEscSrc)
	if n := countCode(aDiags, "E2019"); n != 4 {
		t.Errorf("expected 4 E2019 interprocedural arena escape errors, got %d:\n%s", n, aDiags.FormatHuman(arenaEscSrc))
	}

	// 2. While condition moves must be visible after loop exit.
	whileSrc := `fn consume_bool(take s: String) -> bool { return false }
fn exit_via_return() {
	let s = to_string("x")
	while consume_bool(s) {
		return
	}
	println(s)
}
fn main() {
	let mut s = to_string("x")
	while consume_bool(s) {
		s = to_string("y")
	}
	println(s)
}`
	_, _, wDiags := checkSource(t, whileSrc)
	if n := countCode(wDiags, "E2017"); n < 2 {
		t.Errorf("expected >=2 E2017 while-cond move-on-exit errors, got %d:\n%s", n, wDiags.FormatHuman(whileSrc))
	}

	// 3. String -> str auto-borrow must reject mut str parameters.
	mutStrSrc := `fn mutate_str(mut s: str) {}
fn main() {
	let mut s = to_string("hi")
	mutate_str(s)
}`
	_, _, mDiags := checkSource(t, mutStrSrc)
	if !hasCode(mDiags, "E2008") {
		t.Errorf("expected E2008 for auto-borrowed String passed to 'mut str':\n%s", mDiags.FormatHuman(mutStrSrc))
	}
}

func TestV03FinalMemorySafetyFixes(t *testing.T) {
	// 1. Critical #1: TryExpr ('?') must move/guard owning Result<T, E>.
	tryLocalMoveSrc := `fn use_after_try(mut xs: List<String>) -> Result<String, str> {
	let r: Result<String, str> = pop(xs)
	let s = r?
	match r {
		Ok(v) => println(v)
		Err(e) => println(e)
	}
	return Ok(s)
}
fn main() {}`
	_, _, d1 := checkSource(t, tryLocalMoveSrc)
	if !hasCode(d1, "E2017") {
		t.Errorf("expected E2017 for use of owning Result after '?':\n%s", d1.FormatHuman(tryLocalMoveSrc))
	}

	tryReadParamSrc := `fn f(r: Result<String, str>) -> Result<String, str> {
	let s = r?
	return Ok(s)
}
fn main() {}`
	_, _, d2 := checkSource(t, tryReadParamSrc)
	if !hasCode(d2, "E2017") {
		t.Errorf("expected E2017 for '?' on read-param owning Result:\n%s", d2.FormatHuman(tryReadParamSrc))
	}

	tryProjSrc := `struct Holder { res: Result<String, str> }
fn try_index(xs: []Result<String, str>) -> Result<String, str> {
	let s = xs[0]?
	return Ok(s)
}
fn try_field(st: Holder) -> Result<String, str> {
	let s = st.res?
	return Ok(s)
}
fn main() {}`
	_, _, d3 := checkSource(t, tryProjSrc)
	if n := countCode(d3, "E2017"); n < 2 {
		t.Errorf("expected >=2 E2017 for '?' on owning Result projections (xs[0]?, st.res?), got %d:\n%s", n, d3.FormatHuman(tryProjSrc))
	}

	tryLoopSrc := `fn loop_try(cond: bool, mut xs: List<String>) -> Result<String, str> {
	let r: Result<String, str> = pop(xs)
	while cond {
		let s = r?
		println(s)
	}
	return Ok(String())
}
fn main() {}`
	_, _, d4 := checkSource(t, tryLoopSrc)
	if !hasCode(d4, "E2017") {
		t.Errorf("expected E2017 for '?' moving outer owning Result in loop:\n%s", d4.FormatHuman(tryLoopSrc))
	}

	// Copy Result<int, str> with '?' must remain allowed on read params and in loops.
	tryCopyOkSrc := `fn copy_ok(r: Result<int, str>, cond: bool) -> Result<int, str> {
	let a = r?
	let b = r?
	while cond {
		let _c = r?
	}
	return Ok(a + b)
}
fn main() {}`
	_, _, dCopyOk := checkSource(t, tryCopyOkSrc)
	if dCopyOk.HasErrors() {
		t.Errorf("expected Copy Result '?' to pass, got:\n%s", dCopyOk.FormatHuman(tryCopyOkSrc))
	}

	// 2. Critical #2: Interprocedural arena escape via PassMut owning parameters.
	mutArenaEscSrc := `fn bad_pop(mut xs: List<String>) -> Result<String, str> {
	return pop(xs)
}
fn steal(mut src: List<String>, mut dst: List<String>) {
	match pop(src) {
		Ok(s) => push(dst, s)
		Err(e) => println(e)
	}
}
fn main() {
	let mut pool = Arena(256)
	let mut outer_xs = List<String>()
	let mut outer_res: Result<String, str> = Ok(String())
	arena pool {
		let mut arena_xs = List<String>()
		push(arena_xs, to_string("a"))
		outer_res = bad_pop(arena_xs)
		steal(arena_xs, outer_xs)
	}
}`
	_, _, d5 := checkSource(t, mutArenaEscSrc)
	if n := countCode(d5, "E2019"); n != 2 {
		t.Errorf("expected 2 E2019 errors (outer_res = bad_pop(arena_xs), steal(arena_xs, outer_xs)), got %d:\n%s", n, d5.FormatHuman(mutArenaEscSrc))
	}

	// 3. Important #3: Named List<T> slice pinning.
	pinBadSrc := `fn take_list(take xs: List<int>) {}
fn mut_list(mut xs: List<int>) {}
fn main() {
	let mut xs = List<int>()
	push(xs, 10)
	let s: []int = xs
	push(xs, 1)
	let _p = pop(xs)
	clear(xs)
	xs = List<int>()
	mut_list(xs)
	take_list(xs)
	println(s.len)
}`
	_, _, d6 := checkSource(t, pinBadSrc)
	if n := countCode(d6, "E2018"); n != 6 {
		t.Errorf("expected 6 E2018 errors (push, pop, clear, reassign, mut_list, take_list) while list is pinned, got %d:\n%s", n, d6.FormatHuman(pinBadSrc))
	}

	// Valid slice reads and scope-exit unpinning.
	pinOkSrc := `fn sum_slice(s: []int) -> int {
	let mut acc = 0
	for i in 0..s.len {
		acc = acc + s[i]
	}
	return acc
}
fn main() {
	let mut xs = List<int>()
	push(xs, 10)
	let s: []int = xs
	let _a = sum_slice(s)
	let _b = sum_slice(xs)
	let _c = xs[0]
	let _d = xs.len
	if true {
		let mut ys = List<int>()
		push(ys, 1)
		if true {
			let t: []int = ys
			println(t.len)
		}
		push(ys, 99)
	}
}`
	_, _, d7 := checkSource(t, pinOkSrc)
	if d7.HasErrors() {
		t.Errorf("expected read-only borrows and scope-released slice pin to pass, got:\n%s", d7.FormatHuman(pinOkSrc))
	}

	// Also confirm direct pattern: if true { let s: []int = xs; ... }; push(xs, 99)
	pinReleaseSrc := `fn main() {
	let mut xs = List<int>()
	push(xs, 1)
	if true {
		let s: []int = xs
		println(s.len)
	}
	push(xs, 99)
}`
	_, _, d8 := checkSource(t, pinReleaseSrc)
	if d8.HasErrors() {
		t.Errorf("expected push after inner 'if' slice goes out of scope to pass, got:\n%s", d8.FormatHuman(pinReleaseSrc))
	}
}

// --- v0.4 tests ---

func checkSourceWithOpts(t *testing.T, src string, opts CheckOptions) (*ast.Program, *Info, *diag.Bag) {
	t.Helper()
	var diags diag.Bag
	prog := parser.Parse("test.kora", src, &diags)
	if diags.HasErrors() {
		t.Fatalf("unexpected parse errors:\n%s", diags.FormatHuman(src))
	}
	info := CheckWithOptions(prog, &diags, opts)
	return prog, info, &diags
}

func TestV04HexBinUnderscoreAndBase10(t *testing.T) {
	okSrc := `fn main() {
	let a: u8 = 0xFF
	let b: u8 = 0b1010_0101
	let c = 010
	let d: i8 = -0x80i8
	let e: i64 = 1_000_000
	let f: u64 = 0xFFFF_FFFF_FFFF_FFFF
	let g: i64 = -0x8000_0000_0000_0000
	let arr: [byte; 0x10] = [0; 0x10]
	let rep = [0; 0b100]
	let _eq = c == 10
	println(arr.len + rep.len)
}`
	prog, info, diags := checkSource(t, okSrc)
	if diags.HasErrors() {
		t.Fatalf("expected valid hex/bin/underscore/base-10 literals, got:\n%s", diags.FormatHuman(okSrc))
	}
	if info.UsesAlloc {
		t.Errorf("expected UsesAlloc == false")
	}
	stmts := prog.Funcs[0].Body.Stmts
	arrVar := stmts[7].(*ast.LetStmt)
	if got := info.VarTypes[arrVar]; !got.Equal(types.NewArray(types.TypeU8, 16)) {
		t.Errorf("arr type = %s, want [u8; 16]", got)
	}
	repVar := stmts[8].(*ast.LetStmt)
	if got := info.VarTypes[repVar]; !got.Equal(types.NewArray(types.TypeI64, 4)) {
		t.Errorf("rep type = %s, want [i64; 4]", got)
	}
	if v, err := ast.ParseIntRaw("010"); err != nil || v != 10 {
		t.Errorf("ParseIntRaw(\"010\") = (%d, %v), want (10, nil)", v, err)
	}

	// Out-of-range and invalid array length cases.
	badSrc := `fn main() {
	let a = 0x100u8
	let b = 0b1_0000_0000u8
	let c = -0x81i8
	let d: i8 = 0x80
	let e: [byte; 0x0] = [0; 0b0]
}`
	_, _, badDiags := checkSource(t, badSrc)
	if n := countCode(badDiags, "E2009"); n != 4 {
		t.Errorf("expected 4 E2009 out-of-range literal errors, got %d:\n%s", n, badDiags.FormatHuman(badSrc))
	}
	if n := countCode(badDiags, "E2003"); n < 2 {
		t.Errorf("expected at least 2 E2003 zero-length array errors, got %d:\n%s", n, badDiags.FormatHuman(badSrc))
	}
}

func TestV04BitwiseShiftsAndUnaryTilde(t *testing.T) {
	okSrc := `fn main() {
	let m: u8 = ~0x0F
	let reg: u8 = 0xAA
	let r1 = reg & 0x0F
	let r2 = 0x0F | reg
	let r3 = reg ^ 0xFF
	let r4 = reg << 3
	let r5 = reg >> 2
	let x: u8 = 1 << 3
	let shift_u8: u8 = 3
	let y = 1 << shift_u8
	let z: u8 = 0xFF & ~0x0F
	let _ok = (r1 & r2 | r3 ^ r4 ^ r5 ^ x ^ y ^ z ^ m) == 0
}`
	prog, info, diags := checkSource(t, okSrc)
	if diags.HasErrors() {
		t.Fatalf("expected valid bitwise/shift expressions, got:\n%s", diags.FormatHuman(okSrc))
	}
	stmts := prog.Funcs[0].Body.Stmts
	for _, idx := range []int{0, 2, 3, 4, 5, 6, 7, 9, 10} {
		ls := stmts[idx].(*ast.LetStmt)
		if got := info.VarTypes[ls]; !got.Equal(types.TypeU8) {
			t.Errorf("stmt %d (%s) type = %s, want u8", idx, ls.Name, got)
		}
	}

	badSrc := `fn main() {
	let a = 1.5 & 2.5
	let b = true | false
	let c = true ^ false
	let d = 1.0 << 1.0
	let e = 1.0 >> 1.0
	let f = ~1.5
	let g = ~true
	let h = "a" & "b"
	let i = 1u8 & 1u16
	let j = 1u8 << 1u16
}`
	_, _, badDiags := checkSource(t, badSrc)
	if n := countCode(badDiags, "E2012"); n != 8 {
		t.Errorf("expected 8 E2012 errors for non-integer bitwise/shift/tilde ops, got %d:\n%s", n, badDiags.FormatHuman(badSrc))
	}
	if n := countCode(badDiags, "E2004"); n != 2 {
		t.Errorf("expected 2 E2004 errors for mismatched integer widths, got %d:\n%s", n, badDiags.FormatHuman(badSrc))
	}
}

func TestV04WrappingSaturatingAndMMIO(t *testing.T) {
	okSrc := `fn main() {
	let y: u8 = wrapping_add(250, 10)
	let y2: u8 = wrapping_sub(0, 1)
	let y3: u8 = wrapping_mul(20, 20)
	let s1 = saturating_sub(0u8, 5)
	let x: u8 = 200
	let s2 = saturating_add(x, 100)
	let s3 = wrapping_add(1, x)
	let s4 = saturating_mul(2, x)
	let s5: i16 = wrapping_add(-32768, -1)
	mmio_write_u8(0x40020000, 0xFF)
	mmio_write_u16(0x40020000, 0x1234)
	mmio_write_u32(0x40020000, 0x01)
	let r8 = mmio_read_u8(0x40020000)
	let r16 = mmio_read_u16(0x40020000)
	let r32 = mmio_read_u32(0x40020000)
	let _sum = (y as u64) + (y2 as u64) + (y3 as u64) + (s1 as u64) + (s2 as u64) + (s3 as u64) + (s4 as u64) + (s5 as u64) + (r8 as u64) + (r16 as u64) + (r32 as u64)
}`
	prog, info, diags := checkSource(t, okSrc)
	if diags.HasErrors() {
		t.Fatalf("expected valid wrapping/saturating/MMIO calls, got:\n%s", diags.FormatHuman(okSrc))
	}
	if info.UsesAlloc {
		t.Errorf("expected UsesAlloc == false")
	}
	stmts := prog.Funcs[0].Body.Stmts
	wantTypes := map[int]*types.Type{
		0:  types.TypeU8,
		1:  types.TypeU8,
		2:  types.TypeU8,
		3:  types.TypeU8,
		5:  types.TypeU8,
		6:  types.TypeU8,
		7:  types.TypeU8,
		8:  types.TypeI16,
		12: types.TypeU8,
		13: types.TypeU16,
		14: types.TypeU32,
	}
	for idx, want := range wantTypes {
		ls := stmts[idx].(*ast.LetStmt)
		if got := info.VarTypes[ls]; !got.Equal(want) {
			t.Errorf("stmt %d (%s) type = %s, want %s", idx, ls.Name, got, want)
		}
	}

	badSrc := `fn wrapping_add(a: int, b: int) -> int { return a + b }
fn mmio_read_u32(a: u64) -> u32 { return 0 }
fn main() {
	let a = wrapping_add(1.5, 2.5)
	let b = saturating_sub(true, false)
	let c = wrapping_mul(1u8, 2u16)
	let d = wrapping_add(1)
	let e = mmio_read_u16(1i32)
	let f = mmio_read_u8(1, 2)
	mmio_write_u8(1i32, 1u16)
	mmio_write_u32(1)
}`
	_, _, badDiags := checkSource(t, badSrc)
	if n := countCode(badDiags, "E2002"); n != 2 {
		t.Errorf("expected 2 E2002 reserved builtin redefinition errors, got %d:\n%s", n, badDiags.FormatHuman(badSrc))
	}
	if n := countCode(badDiags, "E2012"); n != 2 {
		t.Errorf("expected 2 E2012 non-integer errors, got %d:\n%s", n, badDiags.FormatHuman(badSrc))
	}
	if n := countCode(badDiags, "E2010"); n != 3 {
		t.Errorf("expected 3 E2010 arity errors, got %d:\n%s", n, badDiags.FormatHuman(badSrc))
	}
	if n := countCode(badDiags, "E2004"); n != 4 {
		t.Errorf("expected 4 E2004 type mismatch errors, got %d:\n%s", n, badDiags.FormatHuman(badSrc))
	}
}

func TestV04NoHeapEnforcement(t *testing.T) {
	okSrc := `@no_heap
extern fn hal_kick(val: u32)

@no_heap
fn helper(a: u8, b: u8) -> u8 {
	return wrapping_add(a & 0x0F, ~b)
}

@no_heap
fn control_step() {
	let x = helper(0x12, 0x0F)
	let s = saturating_sub(x, 1)
	mmio_write_u32(0x40020000, s as u32)
	let v = mmio_read_u8(0x40020000)
	hal_kick(v as u32)
	println(v)
}

fn main() {
	control_step()
}`
	_, info, diags := checkSource(t, okSrc)
	if diags.HasErrors() {
		t.Fatalf("expected valid @no_heap program (including hosted println), got:\n%s", diags.FormatHuman(okSrc))
	}
	if info.UsesAlloc {
		t.Errorf("expected UsesAlloc == false for @no_heap program")
	}

	badSrc := `struct Boxed {
	items: List<int>
}

fn heap_fn() {}
extern fn ext_alloc(n: u32)

@foo
fn unknown_attr_fn() {}

@bar
extern fn unknown_attr_ext()

@no_heap
fn bad_sig(xs: List<int>, s: String, b: Boxed) -> String {
	return s
}

@no_heap
fn bad_body() {
	let mut xs = List<int>()
	let mut s = String()
	let s2 = to_string("hi")
	let mut p = Arena(64)
	push(xs, 1)
	let _v = pop(xs)
	clear(xs)
	push_str(s, "x")
	clear_str(s)
	arena_reset(p)
	let _u = arena_used(p)
	let _c = arena_cap(p)
	arena p {
		let _inner = 1
	}
	heap_fn()
	ext_alloc(4)
	println(s2)
}

fn main() {}`
	_, _, badDiags := checkSource(t, badSrc)
	if n := countCode(badDiags, "E2020"); n < 20 {
		t.Errorf("expected >= 20 E2020 errors for @no_heap and unknown attrs, got %d:\n%s", n, badDiags.FormatHuman(badSrc))
	}

	// Ensure duplicate @no_heap is not double-reported by the checker.
	dupSrc := `@no_heap
@no_heap
fn f() {}
fn main() {}`
	var dupDiags diag.Bag
	dupProg := parser.Parse("dup.kora", dupSrc, &dupDiags)
	Check(dupProg, &dupDiags)
	if n := countCode(&dupDiags, "E2020"); n != 1 {
		t.Errorf("expected exactly 1 E2020 for duplicate @no_heap (parser only), got %d:\n%s", n, dupDiags.FormatHuman(dupSrc))
	}
}

func TestV04ExternFuncABIAndFreestandingMain(t *testing.T) {
	okSrc := `struct Vec2 {
	x: f32
	y: f32
}

struct Pose {
	pos: Vec2
	yaw: f32
	ok: bool
}

@no_heap
extern fn c_step(p: Pose, label: str, n: u32) -> Pose

@no_heap
fn tick(p: Pose) -> Pose {
	return c_step(p, "ok", 1)
}`
	_, info, diags := checkSourceWithOpts(t, okSrc, CheckOptions{Freestanding: true})
	if diags.HasErrors() {
		t.Fatalf("expected valid extern fn + missing main in freestanding mode, got:\n%s", diags.FormatHuman(okSrc))
	}
	if !info.Freestanding {
		t.Errorf("expected info.Freestanding == true")
	}
	extSig, ok := info.Externs["c_step"]
	if !ok {
		t.Fatalf("expected c_step in info.Externs")
	}
	if !extSig.IsExtern || !extSig.NoHeap {
		t.Errorf("expected c_step IsExtern=true NoHeap=true, got %+v", extSig)
	}
	if info.Funcs["c_step"] != extSig {
		t.Errorf("expected info.Funcs[\"c_step\"] to match info.Externs[\"c_step\"]")
	}

	// Missing main in hosted mode still emits E2011.
	_, _, hostedDiags := checkSource(t, okSrc)
	if !hasCode(hostedDiags, "E2011") {
		t.Errorf("expected E2011 for missing main in hosted mode, got:\n%s", hostedDiags.FormatHuman(okSrc))
	}

	// Invalid main signature is still diagnosed in freestanding mode.
	badMainSrc := `fn main(x: int) -> int { return x }`
	_, _, badMainDiags := checkSourceWithOpts(t, badMainSrc, CheckOptions{Freestanding: true})
	if n := countCode(badMainDiags, "E2011"); n != 2 {
		t.Errorf("expected 2 E2011 errors for invalid main signature in freestanding mode, got %d:\n%s", n, badMainDiags.FormatHuman(badMainSrc))
	}

	// Print/println rejected in freestanding mode.
	printSrc := `fn f() {
	print(1)
	println("hi")
}`
	_, _, printDiags := checkSourceWithOpts(t, printSrc, CheckOptions{Freestanding: true})
	if n := countCode(printDiags, "E2021"); n != 2 {
		t.Errorf("expected 2 E2021 errors for print/println in freestanding mode, got %d:\n%s", n, printDiags.FormatHuman(printSrc))
	}
	if d, found := findDiag(printDiags, "E2021"); !found || !containsSubstr(d.Message, "print/println are unavailable in freestanding mode") {
		t.Errorf("expected clear freestanding print/println message, got %+v", d)
	}

	// C ABI violations on extern fn.
	badAbiSrc := `enum Mode {
	Idle
	Run
}

struct HasStr {
	name: str
}

struct NestedStr {
	inner: HasStr
}

struct HasArr {
	buf: [u8; 4]
}

struct HasEnum {
	mode: Mode
}

struct HasList {
	xs: List<u8>
}

fn collide() {}

extern fn main()
extern fn collide()
extern fn wrapping_add(a: u32, b: u32) -> u32
extern fn ret_str() -> str
extern fn mut_param(mut x: u32)
extern fn take_param(take x: u32)
extern fn nested_str_param(p: NestedStr)
extern fn arr_param(p: HasArr)
extern fn enum_param(p: HasEnum)
extern fn list_ret() -> HasList
extern fn res_ret() -> Result<u32, str>;

fn main() {}`
	_, _, abiDiags := checkSource(t, badAbiSrc)
	if n := countCode(abiDiags, "E2002"); n != 3 {
		t.Errorf("expected 3 E2002 errors (main/collide/reserved), got %d:\n%s", n, abiDiags.FormatHuman(badAbiSrc))
	}
	if n := countCode(abiDiags, "E2008"); n != 2 {
		t.Errorf("expected 2 E2008 errors (mut/take params), got %d:\n%s", n, abiDiags.FormatHuman(badAbiSrc))
	}
	if n := countCode(abiDiags, "E2021"); n != 6 {
		t.Errorf("expected 6 E2021 errors (ret_str, nested_str, arr, enum, list_ret, res_ret), got %d:\n%s", n, abiDiags.FormatHuman(badAbiSrc))
	}
}
