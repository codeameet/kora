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

func findDiag(diags *diag.Bag, code string) (diag.Diagnostic, bool) {
	for _, d := range diags.All() {
		if d.Code == code {
			return d, true
		}
	}
	return diag.Diagnostic{}, false
}

func TestTypesLookupAndString(t *testing.T) {
	cases := []struct {
		name string
		want types.Kind
		ok   bool
	}{
		{"i64", types.I64, true},
		{"f64", types.F64, true},
		{"bool", types.Bool, true},
		{"str", types.Str, true},
		{"void", types.Void, true},
		{"i32", types.Unknown, false},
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
		want types.Kind
	}{
		{0, types.I64},
		{1, types.Str},
		{2, types.Bool},
		{3, types.F64},
		{4, types.I64},
	}
	for _, tc := range wantVarTypes {
		letStmt := body[tc.idx].(*ast.LetStmt)
		if got := info.VarTypes[letStmt]; got != tc.want {
			t.Errorf("VarTypes[%q] = %v, want %v", letStmt.Name, got, tc.want)
		}
	}
	forStmt := body[7].(*ast.ForStmt)
	if got := info.VarTypes[forStmt]; got != types.I64 {
		t.Errorf("VarTypes[for %q] = %v, want %v", forStmt.Var, got, types.I64)
	}

	var immutCount int
	for _, d := range diags.All() {
		if d.Code == "E2008" {
			immutCount++
		}
	}
	if immutCount != 2 {
		t.Errorf("expected 2 immutability errors (E2008), got %d:\n%s", immutCount, diags.FormatHuman(src))
	}
}

func TestCheckerRejectsBuiltinRedefinition(t *testing.T) {
	src := `fn print(x: i64) {
}
fn println(x: str) {
}
fn main() {
}`
	_, _, diags := checkSource(t, src)
	var dupCount int
	for _, d := range diags.All() {
		if d.Code == "E2002" {
			dupCount++
		}
	}
	if dupCount != 2 {
		t.Errorf("expected 2 E2002 errors for redefining print/println, got %d:\n%s", dupCount, diags.FormatHuman(src))
	}
}

func TestCheckerRejectsImplicitNumericMixing(t *testing.T) {
	src := `fn main() {
	let z = 1 + 2.0
}`
	_, _, diags := checkSource(t, src)
	d, ok := findDiag(diags, "E2004")
	if !ok {
		t.Fatalf("expected E2004 for 1 + 2.0, got:\n%s", diags.FormatHuman(src))
	}
	if d.Suggestion == "" || !containsSubstr(d.Suggestion, "as f64") {
		t.Errorf("expected suggestion mentioning 'as f64', got %q", d.Suggestion)
	}
}

func TestCheckerCasts(t *testing.T) {
	validSrc := `fn main() {
	let a = 1 as f64
	let b = 2.5 as i64
	let c = 3 as i64
	let d = 4.0 as f64
	println(a)
	println(b)
	println(c)
	println(d)
}`
	prog, info, diags := checkSource(t, validSrc)
	if diags.HasErrors() {
		t.Fatalf("expected valid casts to pass, got:\n%s", diags.FormatHuman(validSrc))
	}
	wantCasts := []types.Kind{types.F64, types.I64, types.I64, types.F64}
	for i, want := range wantCasts {
		ls := prog.Funcs[0].Body.Stmts[i].(*ast.LetStmt)
		if got := info.VarTypes[ls]; got != want {
			t.Errorf("VarTypes[%q] = %v, want %v", ls.Name, got, want)
		}
	}

	invalidSrc := `fn main() {
	let x = true as i64
	let y = "hi" as f64
}`
	_, _, diags = checkSource(t, invalidSrc)
	var castErrs int
	for _, d := range diags.All() {
		if d.Code == "E2005" {
			castErrs++
		}
	}
	if castErrs != 2 {
		t.Errorf("expected 2 E2005 invalid cast errors, got %d:\n%s", castErrs, diags.FormatHuman(invalidSrc))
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
	if len(diags.All()) != 2 {
		t.Errorf("expected 2 errors for str '<' and '+', got %d:\n%s", len(diags.All()), diags.FormatHuman(invalidSrc))
	}
	if !hasCode(diags, "E2012") {
		t.Errorf("expected E2012 for unsupported string operators, got:\n%s", diags.FormatHuman(invalidSrc))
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

	overflowSrc := `fn main() {
	let bad = 9223372036854775808
}`
	_, _, diags = checkSource(t, overflowSrc)
	if !hasCode(diags, "E2009") {
		t.Errorf("expected E2009 for 9223372036854775808, got:\n%s", diags.FormatHuman(overflowSrc))
	}

	negOverflowSrc := `fn main() {
	let bad = -9223372036854775809
}`
	_, _, diags = checkSource(t, negOverflowSrc)
	if !hasCode(diags, "E2009") {
		t.Errorf("expected E2009 for -9223372036854775809, got:\n%s", diags.FormatHuman(negOverflowSrc))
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
	var count int
	for _, d := range diags.All() {
		if d.Code == "E2007" {
			count++
		}
	}
	if count != 2 {
		t.Errorf("expected 2 E2007 errors for break/continue outside loop, got %d:\n%s", count, diags.FormatHuman(badSrc))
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
	print(1)
	println(1)
	print(1.5)
	println(1.5)
	print(true)
	println(false)
	print("a")
	println("b")
}`
	_, _, diags := checkSource(t, okSrc)
	if diags.HasErrors() {
		t.Fatalf("expected valid print/println calls to pass, got:\n%s", diags.FormatHuman(okSrc))
	}

	badPrintSrc := `fn noop() {
}
fn main() {
	print()
	println(1, 2)
	print(noop())
}`
	_, _, diags = checkSource(t, badPrintSrc)
	if !hasCode(diags, "E2010") {
		t.Errorf("expected E2010 for wrong print/println arg count, got:\n%s", diags.FormatHuman(badPrintSrc))
	}
	if !hasCode(diags, "E2004") {
		t.Errorf("expected E2004 for printing void value, got:\n%s", diags.FormatHuman(badPrintSrc))
	}

	noMainSrc := `fn helper() -> i64 {
	return 1
}`
	_, _, diags = checkSource(t, noMainSrc)
	if !hasCode(diags, "E2011") {
		t.Errorf("expected E2011 for missing main, got:\n%s", diags.FormatHuman(noMainSrc))
	}

	paramMainSrc := `fn main(x: i64) {
}`
	_, _, diags = checkSource(t, paramMainSrc)
	if !hasCode(diags, "E2011") {
		t.Errorf("expected E2011 for main with params, got:\n%s", diags.FormatHuman(paramMainSrc))
	}

	retMainSrc := `fn main() -> i64 {
	return 0
}`
	_, _, diags = checkSource(t, retMainSrc)
	if !hasCode(diags, "E2011") {
		t.Errorf("expected E2011 for main with non-void return, got:\n%s", diags.FormatHuman(retMainSrc))
	}
}

func TestCheckerForBoundsMustBeI64(t *testing.T) {
	src := `fn main() {
	for i in 0.0..5.0 {
		println(i)
	}
}`
	_, _, diags := checkSource(t, src)
	var count int
	for _, d := range diags.All() {
		if d.Code == "E2004" {
			count++
		}
	}
	if count != 2 {
		t.Errorf("expected 2 E2004 errors for float for-loop bounds, got %d:\n%s", count, diags.FormatHuman(src))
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
	if got := info.VarTypes[param]; got != types.I64 {
		t.Errorf("VarTypes[param n] = %v, want i64", got)
	}
	if sig := info.Funcs["is_odd"]; sig == nil || sig.Return != types.Bool {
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

func TestCheckerModuloI64OnlyAndUnaryOps(t *testing.T) {
	src := `fn main() {
	let a = 7 % 3
	let b = 7.0 % 3.0
	let c = -"hi"
	let d = not 1
	println(a)
}`
	_, _, diags := checkSource(t, src)
	if !hasCode(diags, "E2012") {
		t.Errorf("expected E2012 for float modulo, got:\n%s", diags.FormatHuman(src))
	}
	var e2004 int
	for _, d := range diags.All() {
		if d.Code == "E2004" {
			e2004++
		}
	}
	if e2004 != 2 {
		t.Errorf("expected 2 E2004 errors for unary -str and not i64, got %d:\n%s", e2004, diags.FormatHuman(src))
	}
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
