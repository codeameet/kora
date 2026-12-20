package parser_test

import (
	"fmt"
	"strings"
	"testing"

	"kora/internal/ast"
	"kora/internal/diag"
	"kora/internal/lexer"
	"kora/internal/parser"
)

func parseSrc(t *testing.T, src string) (*ast.Program, *diag.Bag) {
	t.Helper()
	var diags diag.Bag
	prog := parser.Parse("test.kr", src, &diags)
	return prog, &diags
}

func formatType(t ast.TypeExpr) string {
	if t == nil {
		return ""
	}
	switch n := t.(type) {
	case *ast.NamedType:
		return n.Name
	case *ast.ArrayType:
		return fmt.Sprintf("[%s; %s]", formatType(n.Elem), n.LenRaw)
	case *ast.SliceType:
		return fmt.Sprintf("[]%s", formatType(n.Elem))
	case *ast.ResultType:
		return fmt.Sprintf("Result<%s, %s>", formatType(n.Ok), formatType(n.Err))
	case *ast.ListType:
		return fmt.Sprintf("List<%s>", formatType(n.Elem))
	default:
		return fmt.Sprintf("<unknown-type %T>", t)
	}
}

func formatExpr(e ast.Expr) string {
	if e == nil {
		return "<nil>"
	}
	switch n := e.(type) {
	case *ast.IntLit:
		raw := n.Raw + n.Suffix
		if n.Negated {
			return fmt.Sprintf("(-int %s)", raw)
		}
		return raw
	case *ast.FloatLit:
		return n.Raw + n.Suffix
	case *ast.BoolLit:
		if n.Value {
			return "true"
		}
		return "false"
	case *ast.StringLit:
		return fmt.Sprintf("%q", n.Value)
	case *ast.IdentExpr:
		return n.Name
	case *ast.UnaryExpr:
		return fmt.Sprintf("(%s %s)", n.Op.String(), formatExpr(n.Operand))
	case *ast.BinaryExpr:
		return fmt.Sprintf("(%s %s %s)", n.Op.String(), formatExpr(n.Left), formatExpr(n.Right))
	case *ast.CastExpr:
		return fmt.Sprintf("(as %s %s)", formatExpr(n.Value), formatType(n.Target))
	case *ast.CallExpr:
		args := make([]string, len(n.Args))
		for i, a := range n.Args {
			args[i] = formatExpr(a)
		}
		return fmt.Sprintf("(call %s %s)", n.Callee, strings.Join(args, " "))
	case *ast.MemberCallExpr:
		args := make([]string, len(n.Args))
		for i, a := range n.Args {
			args[i] = formatExpr(a)
		}
		return fmt.Sprintf("(mcall %s.%s %s)", formatExpr(n.Object), n.Name, strings.Join(args, " "))
	case *ast.FieldExpr:
		return fmt.Sprintf("(. %s %s)", formatExpr(n.Object), n.Field)
	case *ast.IndexExpr:
		return fmt.Sprintf("(index %s %s)", formatExpr(n.Object), formatExpr(n.Index))
	case *ast.SliceExpr:
		if n.Start == nil && n.End == nil {
			return fmt.Sprintf("(slice %s ..)", formatExpr(n.Object))
		}
		return fmt.Sprintf("(slice %s %s..%s)", formatExpr(n.Object), formatExpr(n.Start), formatExpr(n.End))
	case *ast.ArrayLit:
		elems := make([]string, len(n.Elems))
		for i, el := range n.Elems {
			elems[i] = formatExpr(el)
		}
		return fmt.Sprintf("[%s]", strings.Join(elems, ", "))
	case *ast.ArrayRepeatLit:
		return fmt.Sprintf("[%s; %s]", formatExpr(n.Value), n.CountRaw)
	case *ast.ListNewExpr:
		return fmt.Sprintf("(list-new %s)", formatType(n.Elem))
	case *ast.TryExpr:
		return fmt.Sprintf("(? %s)", formatExpr(n.Value))
	case *ast.StructLit:
		fields := make([]string, len(n.Fields))
		for i, f := range n.Fields {
			fields[i] = fmt.Sprintf("%s: %s", f.Name, formatExpr(f.Value))
		}
		return fmt.Sprintf("(struct %s {%s})", n.TypeName, strings.Join(fields, ", "))
	case *ast.MatchExpr:
		return fmt.Sprintf("(match %s %d-arms)", formatExpr(n.Subject), len(n.Arms))
	default:
		return fmt.Sprintf("<unknown %T>", e)
	}
}

func hasDiagCode(diags *diag.Bag, code string) bool {
	for _, d := range diags.All() {
		if d.Code == code {
			return true
		}
	}
	return false
}

func TestParserFunctionsAndPrecedence(t *testing.T) {
	src := `fn main(x: i64, y: f64) -> bool {
	let r = a + b * c as f64 == d and not e
	return r
}
fn helper() {
	let mut z: i64 = 1
	z = z + 2
}
`
	prog, diags := parseSrc(t, src)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics:\n%s", diags.FormatHuman(src))
	}
	if len(prog.Funcs) != 2 {
		t.Fatalf("expected 2 funcs, got %d", len(prog.Funcs))
	}

	mainFn := prog.Funcs[0]
	if mainFn.Name != "main" {
		t.Fatalf("expected func name 'main', got %q", mainFn.Name)
	}
	if len(mainFn.Params) != 2 {
		t.Fatalf("expected 2 params, got %d", len(mainFn.Params))
	}
	if mainFn.Params[0].Name != "x" || formatType(mainFn.Params[0].Type) != "i64" || mainFn.Params[0].Mutable {
		t.Fatalf("unexpected param 0: %+v", mainFn.Params[0])
	}
	if mainFn.Params[1].Name != "y" || formatType(mainFn.Params[1].Type) != "f64" || mainFn.Params[1].Mutable {
		t.Fatalf("unexpected param 1: %+v", mainFn.Params[1])
	}
	if formatType(mainFn.ReturnType) != "bool" {
		t.Fatalf("expected return type 'bool', got %q", formatType(mainFn.ReturnType))
	}
	if len(mainFn.Body.Stmts) != 2 {
		t.Fatalf("expected 2 stmts in main, got %d", len(mainFn.Body.Stmts))
	}

	letStmt, ok := mainFn.Body.Stmts[0].(*ast.LetStmt)
	if !ok {
		t.Fatalf("expected LetStmt, got %T", mainFn.Body.Stmts[0])
	}
	if letStmt.Name != "r" || letStmt.Mutable || letStmt.Type != nil {
		t.Fatalf("unexpected LetStmt header: %+v", letStmt)
	}
	want := "(and (== (+ a (* b (as c f64))) d) (not e))"
	if got := formatExpr(letStmt.Init); got != want {
		t.Fatalf("precedence mismatch:\n got: %s\nwant: %s", got, want)
	}

	helperFn := prog.Funcs[1]
	if helperFn.ReturnType != nil {
		t.Fatalf("expected implicit void return type nil, got %q", formatType(helperFn.ReturnType))
	}
	letMut, ok := helperFn.Body.Stmts[0].(*ast.LetStmt)
	if !ok || !letMut.Mutable || formatType(letMut.Type) != "i64" || letMut.Name != "z" {
		t.Fatalf("unexpected let mut stmt: %#v", helperFn.Body.Stmts[0])
	}
	assign, ok := helperFn.Body.Stmts[1].(*ast.AssignStmt)
	if !ok || formatExpr(assign.Target) != "z" || formatExpr(assign.Value) != "(+ z 2)" {
		t.Fatalf("unexpected assign stmt: %#v", helperFn.Body.Stmts[1])
	}
}

func TestParserPrecedenceExtra(t *testing.T) {
	cases := []struct {
		expr string
		want string
	}{
		{"not a and b", "(and (not a) b)"},
		{"a or b and c", "(or a (and b c))"},
		{"a as f64 + b as f64", "(+ (as a f64) (as b f64))"},
		{"-a as f64", "(as (- a) f64)"},
		{"-f(1, 2)", "(- (call f 1 2))"},
		{"a < b == c >= d", "(== (< a b) (>= c d))"},
		{"a <= b != c > d", "(!= (<= a b) (> c d))"},
		{"a - b - c", "(- (- a b) c)"},
		{"a / b * c % d", "(% (* (/ a b) c) d)"},
		{"--5", "(- (-int 5))"},
		{"-(5)", "(- 5)"},
		{"-5 as f64", "(as (-int 5) f64)"},
		{"-a.b", "(- (. a b))"},
		{"-a[0]", "(- (index a 0))"},
		{"not f()?.ok", "(not (. (? (call f )) ok))"},
		{"foo(a[i])?.field", "(. (? (call foo (index a i))) field)"},
	}
	for _, tc := range cases {
		src := fmt.Sprintf("fn f() {\n\tlet x = %s\n}\n", tc.expr)
		prog, diags := parseSrc(t, src)
		if diags.HasErrors() {
			t.Fatalf("expr %q produced diagnostics:\n%s", tc.expr, diags.FormatHuman(src))
		}
		ls := prog.Funcs[0].Body.Stmts[0].(*ast.LetStmt)
		if got := formatExpr(ls.Init); got != tc.want {
			t.Errorf("expr %q:\n got: %s\nwant: %s", tc.expr, got, tc.want)
		}
	}
}

func TestParserForRangeAndControlFlow(t *testing.T) {
	src := `fn f() {
	if a {
		x = 1
	} else if b {
		x = 2
	} else {
		x = 3
	}
	while a < 10 {
		continue
	}
	for i in 0..5 {
		if i == 3 {
			break
		}
	}
}
`
	prog, diags := parseSrc(t, src)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics:\n%s", diags.FormatHuman(src))
	}
	stmts := prog.Funcs[0].Body.Stmts
	if len(stmts) != 3 {
		t.Fatalf("expected 3 stmts, got %d", len(stmts))
	}

	ifStmt, ok := stmts[0].(*ast.IfStmt)
	if !ok {
		t.Fatalf("expected IfStmt, got %T", stmts[0])
	}
	if formatExpr(ifStmt.Cond) != "a" {
		t.Fatalf("unexpected if cond: %s", formatExpr(ifStmt.Cond))
	}
	elseIf, ok := ifStmt.Else.(*ast.IfStmt)
	if !ok {
		t.Fatalf("expected else-if *ast.IfStmt, got %T", ifStmt.Else)
	}
	if formatExpr(elseIf.Cond) != "b" {
		t.Fatalf("unexpected else-if cond: %s", formatExpr(elseIf.Cond))
	}
	if _, ok := elseIf.Else.(*ast.BlockStmt); !ok {
		t.Fatalf("expected final else *ast.BlockStmt, got %T", elseIf.Else)
	}

	whileStmt, ok := stmts[1].(*ast.WhileStmt)
	if !ok {
		t.Fatalf("expected WhileStmt, got %T", stmts[1])
	}
	if formatExpr(whileStmt.Cond) != "(< a 10)" {
		t.Fatalf("unexpected while cond: %s", formatExpr(whileStmt.Cond))
	}
	if _, ok := whileStmt.Body.Stmts[0].(*ast.ContinueStmt); !ok {
		t.Fatalf("expected ContinueStmt, got %T", whileStmt.Body.Stmts[0])
	}

	forStmt, ok := stmts[2].(*ast.ForStmt)
	if !ok {
		t.Fatalf("expected ForStmt, got %T", stmts[2])
	}
	if forStmt.Var != "i" {
		t.Fatalf("expected loop var 'i', got %q", forStmt.Var)
	}
	if formatExpr(forStmt.Start) != "0" || formatExpr(forStmt.End) != "5" {
		t.Fatalf("unexpected for range: %s..%s", formatExpr(forStmt.Start), formatExpr(forStmt.End))
	}
	innerIf, ok := forStmt.Body.Stmts[0].(*ast.IfStmt)
	if !ok {
		t.Fatalf("expected inner IfStmt, got %T", forStmt.Body.Stmts[0])
	}
	if _, ok := innerIf.Then.Stmts[0].(*ast.BreakStmt); !ok {
		t.Fatalf("expected BreakStmt, got %T", innerIf.Then.Stmts[0])
	}
}

func TestParserASIEdges(t *testing.T) {
	src := "fn f() {\n\treturn\n\t42\n\ta\n\t-b\n\tlet x = (1 +\n\t\t2)\n\t;;\n}\n"
	prog, diags := parseSrc(t, src)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics:\n%s", diags.FormatHuman(src))
	}
	stmts := prog.Funcs[0].Body.Stmts
	if len(stmts) != 5 {
		t.Fatalf("expected 5 stmts, got %d: %#v", len(stmts), stmts)
	}

	ret, ok := stmts[0].(*ast.ReturnStmt)
	if !ok || ret.Value != nil {
		t.Fatalf("expected bare ReturnStmt, got %#v", stmts[0])
	}
	es1, ok := stmts[1].(*ast.ExprStmt)
	if !ok || formatExpr(es1.Value) != "42" {
		t.Fatalf("expected ExprStmt(42), got %#v", stmts[1])
	}
	es2, ok := stmts[2].(*ast.ExprStmt)
	if !ok || formatExpr(es2.Value) != "a" {
		t.Fatalf("expected ExprStmt(a), got %#v", stmts[2])
	}
	es3, ok := stmts[3].(*ast.ExprStmt)
	if !ok || formatExpr(es3.Value) != "(- b)" {
		t.Fatalf("expected ExprStmt(-b), got %#v", stmts[3])
	}
	ls, ok := stmts[4].(*ast.LetStmt)
	if !ok || formatExpr(ls.Init) != "(+ 1 2)" {
		t.Fatalf("expected LetStmt(x = (+ 1 2)), got %#v", stmts[4])
	}
}

func TestParserInt64MinLiteralAndSuffixes(t *testing.T) {
	src := `fn f() -> i64 {
	let a = -128i8
	let b = 42u32
	let c = 1.5f32
	let d = -2.5f64
	return -9223372036854775808
}
`
	prog, diags := parseSrc(t, src)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics:\n%s", diags.FormatHuman(src))
	}
	stmts := prog.Funcs[0].Body.Stmts

	a := stmts[0].(*ast.LetStmt).Init.(*ast.IntLit)
	if a.Raw != "128" || !a.Negated || a.Suffix != "i8" {
		t.Fatalf("unexpected -128i8: %+v", a)
	}
	if src[a.Span.Offset:a.Span.EndOffset] != "-128i8" {
		t.Fatalf("unexpected span for -128i8: %q", src[a.Span.Offset:a.Span.EndOffset])
	}

	b := stmts[1].(*ast.LetStmt).Init.(*ast.IntLit)
	if b.Raw != "42" || b.Negated || b.Suffix != "u32" {
		t.Fatalf("unexpected 42u32: %+v", b)
	}

	c := stmts[2].(*ast.LetStmt).Init.(*ast.FloatLit)
	if c.Raw != "1.5" || c.Value != 1.5 || c.Suffix != "f32" {
		t.Fatalf("unexpected 1.5f32: %+v", c)
	}

	d := stmts[3].(*ast.LetStmt).Init.(*ast.UnaryExpr)
	df := d.Operand.(*ast.FloatLit)
	if d.Op != lexer.Minus || df.Raw != "2.5" || df.Suffix != "f64" {
		t.Fatalf("unexpected -2.5f64: %#v", d)
	}

	ret := stmts[4].(*ast.ReturnStmt)
	lit := ret.Value.(*ast.IntLit)
	if lit.Raw != "9223372036854775808" || !lit.Negated || lit.Suffix != "" {
		t.Fatalf("unexpected IntLit: %+v", lit)
	}
	if gotSlice := src[lit.Span.Offset:lit.Span.EndOffset]; gotSlice != "-9223372036854775808" {
		t.Fatalf("unexpected span slice: %q", gotSlice)
	}
}

func TestParserStructsEnumsAndTopLevelOrder(t *testing.T) {
	src := `struct Cmd {
	torque: f32
	enabled: bool,
}

fn make_cmd(t: f32) -> Cmd {
	let c = Cmd {
		torque: t,
		enabled: true
	}
	return c
}

enum SensorState {
	Idle
	Reading(f32),
	Fault(i32)
}

struct Pair { a: i32, b: i32, }

fn check() -> SensorState {
	let s = SensorState.Idle
	let r = SensorState.Reading(3.3)
	let p = Pair { a: 1, b: 2 }
	let x = Pair { a: 3, b: 4 }.a
	return r
}
`
	prog, diags := parseSrc(t, src)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics:\n%s", diags.FormatHuman(src))
	}
	if len(prog.Structs) != 2 || len(prog.Enums) != 1 || len(prog.Funcs) != 2 {
		t.Fatalf("unexpected counts: structs=%d enums=%d funcs=%d", len(prog.Structs), len(prog.Enums), len(prog.Funcs))
	}

	cmd := prog.Structs[0]
	if cmd.Name != "Cmd" || len(cmd.Fields) != 2 {
		t.Fatalf("unexpected Cmd struct: %+v", cmd)
	}
	if cmd.Fields[0].Name != "torque" || formatType(cmd.Fields[0].Type) != "f32" {
		t.Fatalf("unexpected Cmd.torque: %+v", cmd.Fields[0])
	}
	if cmd.Fields[1].Name != "enabled" || formatType(cmd.Fields[1].Type) != "bool" {
		t.Fatalf("unexpected Cmd.enabled: %+v", cmd.Fields[1])
	}

	en := prog.Enums[0]
	if en.Name != "SensorState" || len(en.Variants) != 3 {
		t.Fatalf("unexpected enum: %+v", en)
	}
	if en.Variants[0].Name != "Idle" || en.Variants[0].Payload != nil {
		t.Fatalf("unexpected Idle variant: %+v", en.Variants[0])
	}
	if en.Variants[1].Name != "Reading" || formatType(en.Variants[1].Payload) != "f32" {
		t.Fatalf("unexpected Reading variant: %+v", en.Variants[1])
	}
	if en.Variants[2].Name != "Fault" || formatType(en.Variants[2].Payload) != "i32" {
		t.Fatalf("unexpected Fault variant: %+v", en.Variants[2])
	}

	checkStmts := prog.Funcs[1].Body.Stmts
	if got := formatExpr(checkStmts[0].(*ast.LetStmt).Init); got != "(. SensorState Idle)" {
		t.Fatalf("unexpected unit variant expr: %s", got)
	}
	if got := formatExpr(checkStmts[1].(*ast.LetStmt).Init); got != "(mcall SensorState.Reading 3.3)" {
		t.Fatalf("unexpected payload variant expr: %s", got)
	}
	if got := formatExpr(checkStmts[2].(*ast.LetStmt).Init); got != "(struct Pair {a: 1, b: 2})" {
		t.Fatalf("unexpected struct lit: %s", got)
	}
	if got := formatExpr(checkStmts[3].(*ast.LetStmt).Init); got != "(. (struct Pair {a: 3, b: 4}) a)" {
		t.Fatalf("unexpected field on struct lit: %s", got)
	}
}

func TestParserHeaderStructLitDisambiguation(t *testing.T) {
	src := `fn f(cmd: bool, s: i32) {
	if cmd {
		let a = 1
	}
	while cmd {
		let b = 2
	}
	for i in start..end {
		let c = i
	}
	match s {
		_ => 0
	}
	if (Cmd { torque: 1.0 }).torque > 0.0 {
		let d = 3
	}
	let x = Cmd { torque: 2.0 }
}
`
	prog, diags := parseSrc(t, src)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics:\n%s", diags.FormatHuman(src))
	}
	stmts := prog.Funcs[0].Body.Stmts
	if len(stmts) != 6 {
		t.Fatalf("expected 6 stmts, got %d", len(stmts))
	}
	ifStmt := stmts[0].(*ast.IfStmt)
	if _, ok := ifStmt.Cond.(*ast.IdentExpr); !ok {
		t.Fatalf("expected IdentExpr in if cond, got %T", ifStmt.Cond)
	}
	whileStmt := stmts[1].(*ast.WhileStmt)
	if _, ok := whileStmt.Cond.(*ast.IdentExpr); !ok {
		t.Fatalf("expected IdentExpr in while cond, got %T", whileStmt.Cond)
	}
	forStmt := stmts[2].(*ast.ForStmt)
	if _, ok := forStmt.Start.(*ast.IdentExpr); !ok {
		t.Fatalf("expected IdentExpr in for start, got %T", forStmt.Start)
	}
	if _, ok := forStmt.End.(*ast.IdentExpr); !ok {
		t.Fatalf("expected IdentExpr in for end, got %T", forStmt.End)
	}
	matchExpr := stmts[3].(*ast.ExprStmt).Value.(*ast.MatchExpr)
	if _, ok := matchExpr.Subject.(*ast.IdentExpr); !ok {
		t.Fatalf("expected IdentExpr in match subject, got %T", matchExpr.Subject)
	}
	ifParen := stmts[4].(*ast.IfStmt)
	if got := formatExpr(ifParen.Cond); got != "(> (. (struct Cmd {torque: 1.0}) torque) 0.0)" {
		t.Fatalf("unexpected parenthesized struct lit in if: %s", got)
	}
	letStruct := stmts[5].(*ast.LetStmt)
	if got := formatExpr(letStruct.Init); got != "(struct Cmd {torque: 2.0})" {
		t.Fatalf("unexpected struct lit in let: %s", got)
	}
}

func TestParserArraysSlicesAndMutParams(t *testing.T) {
	src := `fn sum_and_scale(mut xs: []i32, arr: [i32; 4], mat: [[i32; 3]; 2]) -> i32 {
	let a = [1, 2, 3,]
	let z = [0; 4]
	let full = a[..]
	let sub = a[1..3]
	let n = full.len
	return sub[0] + n
}
`
	prog, diags := parseSrc(t, src)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics:\n%s", diags.FormatHuman(src))
	}
	fn := prog.Funcs[0]
	if len(fn.Params) != 3 {
		t.Fatalf("expected 3 params, got %d", len(fn.Params))
	}
	if !fn.Params[0].Mutable || fn.Params[0].Name != "xs" || formatType(fn.Params[0].Type) != "[]i32" {
		t.Fatalf("unexpected mut slice param: %+v", fn.Params[0])
	}
	if fn.Params[1].Mutable || formatType(fn.Params[1].Type) != "[i32; 4]" {
		t.Fatalf("unexpected array param: %+v", fn.Params[1])
	}
	if formatType(fn.Params[2].Type) != "[[i32; 3]; 2]" {
		t.Fatalf("unexpected nested array param: %+v", fn.Params[2])
	}

	stmts := fn.Body.Stmts
	if got := formatExpr(stmts[0].(*ast.LetStmt).Init); got != "[1, 2, 3]" {
		t.Fatalf("unexpected array lit: %s", got)
	}
	if got := formatExpr(stmts[1].(*ast.LetStmt).Init); got != "[0; 4]" {
		t.Fatalf("unexpected array repeat lit: %s", got)
	}
	if got := formatExpr(stmts[2].(*ast.LetStmt).Init); got != "(slice a ..)" {
		t.Fatalf("unexpected full slice: %s", got)
	}
	if got := formatExpr(stmts[3].(*ast.LetStmt).Init); got != "(slice a 1..3)" {
		t.Fatalf("unexpected range slice: %s", got)
	}
	if got := formatExpr(stmts[4].(*ast.LetStmt).Init); got != "(. full len)" {
		t.Fatalf("unexpected len field expr: %s", got)
	}
}

func TestParserArrayAndSliceErrors(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{"empty_array", "fn f() {\n\tlet a = []\n}\n"},
		{"half_open_start", "fn f(a: []i32) {\n\tlet s = a[1..]\n}\n"},
		{"half_open_end", "fn f(a: []i32) {\n\tlet s = a[..3]\n}\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, diags := parseSrc(t, tc.src)
			if !diags.HasErrors() {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestParserResultNestedAndTry(t *testing.T) {
	src := `fn nested(a: Result<Result<i32, str>, i32>, b: Result<i32, Result<i32, str>>) -> Result<i32, str> {
	let v = foo(a[i])?.field
	return Ok(v)
}
`
	prog, diags := parseSrc(t, src)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics:\n%s", diags.FormatHuman(src))
	}
	fn := prog.Funcs[0]
	if got := formatType(fn.Params[0].Type); got != "Result<Result<i32, str>, i32>" {
		t.Fatalf("unexpected param 0 type: %s", got)
	}
	if got := formatType(fn.Params[1].Type); got != "Result<i32, Result<i32, str>>" {
		t.Fatalf("unexpected param 1 type: %s", got)
	}
	if got := formatType(fn.ReturnType); got != "Result<i32, str>" {
		t.Fatalf("unexpected return type: %s", got)
	}
	if got := formatExpr(fn.Body.Stmts[0].(*ast.LetStmt).Init); got != "(. (? (call foo (index a i))) field)" {
		t.Fatalf("unexpected try chain: %s", got)
	}
}

func TestParserMatchExprAndPatterns(t *testing.T) {
	src := `fn classify(s: SensorState, r: Result<i32, str>, b: bool) -> i32 {
	let x = match s {
		SensorState.Idle => 0
		SensorState.Reading(v) => {
			let scaled = v * 2.0
			scaled as i32
		},
		_ => -1
	}
	let y = match r {
		Ok(val) => val
		Err(_) => {
			log();
		}
	}
	match b {
		true => { return x }
		false => { return 0 }
	}
	match b {
		true => log(x)
		false => log(0)
	}
	return y
}
`
	prog, diags := parseSrc(t, src)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics:\n%s", diags.FormatHuman(src))
	}
	stmts := prog.Funcs[0].Body.Stmts

	m1 := stmts[0].(*ast.LetStmt).Init.(*ast.MatchExpr)
	if len(m1.Arms) != 3 {
		t.Fatalf("expected 3 arms in m1, got %d", len(m1.Arms))
	}
	p0 := m1.Arms[0].Pattern
	if p0.Kind != ast.PatternEnumVariant || p0.EnumName != "SensorState" || p0.Variant != "Idle" || p0.Binding != "" {
		t.Fatalf("unexpected arm 0 pattern: %+v", p0)
	}
	if formatExpr(m1.Arms[0].Value) != "0" || m1.Arms[0].Block != nil {
		t.Fatalf("unexpected arm 0 body: %+v", m1.Arms[0])
	}
	p1 := m1.Arms[1].Pattern
	if p1.Kind != ast.PatternEnumVariant || p1.EnumName != "SensorState" || p1.Variant != "Reading" || p1.Binding != "v" {
		t.Fatalf("unexpected arm 1 pattern: %+v", p1)
	}
	if m1.Arms[1].Block == nil || len(m1.Arms[1].Block.Stmts) != 1 || formatExpr(m1.Arms[1].Tail) != "(as scaled i32)" {
		t.Fatalf("unexpected arm 1 block/tail: block=%v tail=%s", m1.Arms[1].Block, formatExpr(m1.Arms[1].Tail))
	}
	if m1.Arms[2].Pattern.Kind != ast.PatternWildcard || formatExpr(m1.Arms[2].Value) != "(-int 1)" {
		t.Fatalf("unexpected arm 2: %+v", m1.Arms[2])
	}

	m2 := stmts[1].(*ast.LetStmt).Init.(*ast.MatchExpr)
	if m2.Arms[0].Pattern.Kind != ast.PatternResultOk || m2.Arms[0].Pattern.Binding != "val" {
		t.Fatalf("unexpected Ok pattern: %+v", m2.Arms[0].Pattern)
	}
	if m2.Arms[1].Pattern.Kind != ast.PatternResultErr || m2.Arms[1].Pattern.Binding != "" {
		t.Fatalf("unexpected Err(_) pattern: %+v", m2.Arms[1].Pattern)
	}
	if m2.Arms[1].Block == nil || len(m2.Arms[1].Block.Stmts) != 1 || m2.Arms[1].Tail != nil {
		t.Fatalf("explicit ';' should keep ExprStmt in block instead of Tail: block=%d tail=%v", len(m2.Arms[1].Block.Stmts), m2.Arms[1].Tail)
	}

	m3 := stmts[2].(*ast.ExprStmt).Value.(*ast.MatchExpr)
	if m3.Arms[0].Pattern.Kind != ast.PatternBool || !m3.Arms[0].Pattern.BoolVal {
		t.Fatalf("unexpected true pattern: %+v", m3.Arms[0].Pattern)
	}
	if m3.Arms[0].Block == nil || len(m3.Arms[0].Block.Stmts) != 1 || m3.Arms[0].Tail != nil {
		t.Fatalf("unexpected block return arm: %+v", m3.Arms[0])
	}
	if _, ok := m3.Arms[0].Block.Stmts[0].(*ast.ReturnStmt); !ok {
		t.Fatalf("expected ReturnStmt in true arm, got %T", m3.Arms[0].Block.Stmts[0])
	}
	if m3.Arms[1].Pattern.Kind != ast.PatternBool || m3.Arms[1].Pattern.BoolVal {
		t.Fatalf("unexpected false pattern: %+v", m3.Arms[1].Pattern)
	}
	if m3.Arms[1].Block == nil || len(m3.Arms[1].Block.Stmts) != 1 || m3.Arms[1].Tail != nil {
		t.Fatalf("unexpected block return arm: %+v", m3.Arms[1])
	}
	m4 := stmts[3].(*ast.ExprStmt).Value.(*ast.MatchExpr)
	if formatExpr(m4.Arms[0].Value) != "(call log x)" || formatExpr(m4.Arms[1].Value) != "(call log 0)" {
		t.Fatalf("unexpected stmt-position match expr arms: %s, %s", formatExpr(m4.Arms[0].Value), formatExpr(m4.Arms[1].Value))
	}
}

func TestParserMatchBareControlFlowArms(t *testing.T) {
	src := `fn f(r: Result<i32, str>, b: bool) -> Result<i32, str> {
	let v1 = match r { Ok(x) => x, Err(e) => return Err(e) }
	let v2 = match r {
		Ok(x) => x
		Err(e) => return Err(e)
	}
	match b { true => return, false => return }
	match b {
		true => return
		false => return
	}
	while b {
		match r { Ok(_) => break, Err(_) => continue }
		match r {
			Ok(_) => continue
			Err(_) => break
		}
	}
	return Ok(v1 + v2)
}
`
	prog, diags := parseSrc(t, src)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics:\n%s", diags.FormatHuman(src))
	}
	stmts := prog.Funcs[0].Body.Stmts

	assertReturnArm := func(name string, arm ast.MatchArm, wantVal string) {
		t.Helper()
		if arm.Block == nil || arm.Tail != nil || arm.Value != nil || len(arm.Block.Stmts) != 1 {
			t.Fatalf("%s: expected single-stmt Block with nil Tail/Value, got %+v", name, arm)
		}
		ret, ok := arm.Block.Stmts[0].(*ast.ReturnStmt)
		if !ok {
			t.Fatalf("%s: expected *ast.ReturnStmt, got %T", name, arm.Block.Stmts[0])
		}
		if wantVal == "" {
			if ret.Value != nil {
				t.Fatalf("%s: expected bare return, got %s", name, formatExpr(ret.Value))
			}
		} else if got := formatExpr(ret.Value); got != wantVal {
			t.Fatalf("%s: return value mismatch: got %s, want %s", name, got, wantVal)
		}
	}

	m1 := stmts[0].(*ast.LetStmt).Init.(*ast.MatchExpr)
	assertReturnArm("v1 Err arm (comma, trailing)", m1.Arms[1], "(call Err e)")

	m2 := stmts[1].(*ast.LetStmt).Init.(*ast.MatchExpr)
	assertReturnArm("v2 Err arm (newline, trailing)", m2.Arms[1], "(call Err e)")

	m3 := stmts[2].(*ast.ExprStmt).Value.(*ast.MatchExpr)
	assertReturnArm("m3 true bare return (comma)", m3.Arms[0], "")
	assertReturnArm("m3 false bare return (trailing)", m3.Arms[1], "")

	m4 := stmts[3].(*ast.ExprStmt).Value.(*ast.MatchExpr)
	assertReturnArm("m4 true bare return (newline)", m4.Arms[0], "")
	assertReturnArm("m4 false bare return (trailing)", m4.Arms[1], "")

	whileBody := stmts[4].(*ast.WhileStmt).Body.Stmts
	m5 := whileBody[0].(*ast.ExprStmt).Value.(*ast.MatchExpr)
	if m5.Arms[0].Block == nil || m5.Arms[0].Tail != nil || m5.Arms[0].Value != nil || len(m5.Arms[0].Block.Stmts) != 1 {
		t.Fatalf("m5 break arm: expected single-stmt Block, got %+v", m5.Arms[0])
	}
	if _, ok := m5.Arms[0].Block.Stmts[0].(*ast.BreakStmt); !ok {
		t.Fatalf("m5 break arm: expected BreakStmt, got %T", m5.Arms[0].Block.Stmts[0])
	}
	if m5.Arms[1].Block == nil || m5.Arms[1].Tail != nil || m5.Arms[1].Value != nil || len(m5.Arms[1].Block.Stmts) != 1 {
		t.Fatalf("m5 continue arm: expected single-stmt Block, got %+v", m5.Arms[1])
	}
	if _, ok := m5.Arms[1].Block.Stmts[0].(*ast.ContinueStmt); !ok {
		t.Fatalf("m5 continue arm: expected ContinueStmt, got %T", m5.Arms[1].Block.Stmts[0])
	}

	m6 := whileBody[1].(*ast.ExprStmt).Value.(*ast.MatchExpr)
	if _, ok := m6.Arms[0].Block.Stmts[0].(*ast.ContinueStmt); !ok {
		t.Fatalf("m6 continue arm (newline): expected ContinueStmt, got %T", m6.Arms[0].Block.Stmts[0])
	}
	if _, ok := m6.Arms[1].Block.Stmts[0].(*ast.BreakStmt); !ok {
		t.Fatalf("m6 break arm (newline, trailing): expected BreakStmt, got %T", m6.Arms[1].Block.Stmts[0])
	}
}

func TestParserLValueAssignments(t *testing.T) {
	src := `fn f() {
	x = 1
	cmd.torque = 2.0
	a[i] = 3
	a[i].field = v
}
`
	prog, diags := parseSrc(t, src)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics:\n%s", diags.FormatHuman(src))
	}
	wants := []string{
		"x",
		"(. cmd torque)",
		"(index a i)",
		"(. (index a i) field)",
	}
	stmts := prog.Funcs[0].Body.Stmts
	if len(stmts) != len(wants) {
		t.Fatalf("expected %d stmts, got %d", len(wants), len(stmts))
	}
	for i, want := range wants {
		asgn, ok := stmts[i].(*ast.AssignStmt)
		if !ok {
			t.Fatalf("stmt %d: expected AssignStmt, got %T", i, stmts[i])
		}
		if got := formatExpr(asgn.Target); got != want {
			t.Fatalf("stmt %d target: got %s, want %s", i, got, want)
		}
	}
}

func TestParserRejectsInvalidAssignTargets(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{"call", "fn f() {\n\tfoo() = 1\n}\n"},
		{"binary", "fn f() {\n\t(a + b) = 1\n}\n"},
		{"slice", "fn f(a: []i32) {\n\ta[0..2] = 1\n}\n"},
		{"try", "fn f() {\n\tr? = 1\n}\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, diags := parseSrc(t, tc.src)
			if !hasDiagCode(diags, "E1106") {
				t.Fatalf("expected E1106 for %s, got:\n%s", tc.name, diags.FormatHuman(tc.src))
			}
		})
	}
}

func TestParserRejectsBareRangeExpr(t *testing.T) {
	src := "fn f() {\n\tlet r = 0..5\n}\n"
	_, diags := parseSrc(t, src)
	if !diags.HasErrors() {
		t.Fatalf("expected error for bare range expression")
	}
	if !hasDiagCode(diags, "E1105") {
		t.Fatalf("expected diagnostic E1105, got:\n%s", diags.FormatHuman(src))
	}
}

func TestParserRejectsExtraRangeInFor(t *testing.T) {
	src := "fn f() {\n\tfor i in 0..5..10 {\n\t}\n}\n"
	_, diags := parseSrc(t, src)
	if !hasDiagCode(diags, "E1105") {
		t.Fatalf("expected diagnostic E1105 for chained range in for, got:\n%s", diags.FormatHuman(src))
	}
}

func TestParserOpeningBraceMustBeSameLine(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{"if", "fn f() {\n\tif true\n\t{\n\t}\n}\n"},
		{"fn", "fn f()\n{\n}\n"},
		{"while", "fn f() {\n\twhile true\n\t{\n\t}\n}\n"},
		{"for", "fn f() {\n\tfor i in 0..5\n\t{\n\t}\n}\n"},
		{"else", "fn f() {\n\tif true {\n\t} else\n\t{\n\t}\n}\n"},
		{"struct", "struct S\n{\n\tx: i32\n}\n"},
		{"enum", "enum E\n{\n\tA\n}\n"},
		{"match", "fn f(x: bool) {\n\tmatch x\n\t{\n\t\t_ => 0\n\t}\n}\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, diags := parseSrc(t, tc.src)
			if !diags.HasErrors() {
				t.Fatalf("expected diagnostic for opening brace on next line")
			}
			foundSuggestion := false
			for _, d := range diags.All() {
				if strings.Contains(strings.ToLower(d.Suggestion), "same line") {
					foundSuggestion = true
				}
			}
			if !foundSuggestion {
				t.Fatalf("expected suggestion mentioning same line, got:\n%s", diags.FormatHuman(tc.src))
			}
		})
	}
}

func TestParserStringFloatCallAndSpans(t *testing.T) {
	src := `fn f() {
	let s = "hi\0!"
	let pi = 3.14
	let c = foo(1, 2,)
}
`
	prog, diags := parseSrc(t, src)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics:\n%s", diags.FormatHuman(src))
	}
	stmts := prog.Funcs[0].Body.Stmts

	sLit := stmts[0].(*ast.LetStmt).Init.(*ast.StringLit)
	if sLit.Value != "hi\x00!" {
		t.Fatalf("expected decoded NUL in string, got %q", sLit.Value)
	}
	if src[sLit.Span.Offset:sLit.Span.EndOffset] != `"hi\0!"` {
		t.Fatalf("unexpected string span: %q", src[sLit.Span.Offset:sLit.Span.EndOffset])
	}

	fLit := stmts[1].(*ast.LetStmt).Init.(*ast.FloatLit)
	if fLit.Raw != "3.14" || fLit.Value != 3.14 {
		t.Fatalf("unexpected float lit: %+v", fLit)
	}

	call := stmts[2].(*ast.LetStmt).Init.(*ast.CallExpr)
	if call.Callee != "foo" || len(call.Args) != 2 {
		t.Fatalf("unexpected call expr: %+v", call)
	}
	if src[call.Span.Offset:call.Span.EndOffset] != "foo(1, 2,)" {
		t.Fatalf("unexpected call span: %q", src[call.Span.Offset:call.Span.EndOffset])
	}
}

func TestParserMultipleErrorsAndNoLoop(t *testing.T) {
	src := `fn bad1( {
	let = 1
}
fn bad2() {
	let r = 0..5
	let y = @
}
fn good() -> i64 {
	return 7
}
`
	prog, diags := parseSrc(t, src)
	if !diags.HasErrors() {
		t.Fatalf("expected errors")
	}
	if len(diags.All()) < 2 {
		t.Fatalf("expected multiple diagnostics, got:\n%s", diags.FormatHuman(src))
	}
	foundGood := false
	for _, fn := range prog.Funcs {
		if fn.Name == "good" {
			foundGood = true
		}
	}
	if !foundGood {
		t.Fatalf("expected recovery to parse fn good; funcs=%d diags:\n%s", len(prog.Funcs), diags.FormatHuman(src))
	}
}

func TestParserUnaryExprOpKind(t *testing.T) {
	src := "fn f() {\n\tlet a = not true\n\tlet b = -x\n}\n"
	prog, diags := parseSrc(t, src)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics:\n%s", diags.FormatHuman(src))
	}
	u1 := prog.Funcs[0].Body.Stmts[0].(*ast.LetStmt).Init.(*ast.UnaryExpr)
	if u1.Op != lexer.Not {
		t.Fatalf("expected lexer.Not, got %v", u1.Op)
	}
	u2 := prog.Funcs[0].Body.Stmts[1].(*ast.LetStmt).Init.(*ast.UnaryExpr)
	if u2.Op != lexer.Minus {
		t.Fatalf("expected lexer.Minus, got %v", u2.Op)
	}
}

func TestParserPassModeParams(t *testing.T) {
	src := `fn transfer(r: int, mut m: List<int>, take t: String) -> int {
	return r
}
`
	prog, diags := parseSrc(t, src)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics:\n%s", diags.FormatHuman(src))
	}
	params := prog.Funcs[0].Params
	if len(params) != 3 {
		t.Fatalf("expected 3 params, got %d", len(params))
	}

	if params[0].Name != "r" || params[0].Mode != ast.PassRead || params[0].Mode.String() != "read" || params[0].Mutable {
		t.Fatalf("unexpected read param: %+v", params[0])
	}
	if got := src[params[0].Span.Offset:params[0].Span.EndOffset]; got != "r: int" {
		t.Fatalf("unexpected read param span: %q", got)
	}

	if params[1].Name != "m" || params[1].Mode != ast.PassMut || params[1].Mode.String() != "mut" || !params[1].Mutable {
		t.Fatalf("unexpected mut param: %+v", params[1])
	}
	if got := src[params[1].Span.Offset:params[1].Span.EndOffset]; got != "mut m: List<int>" {
		t.Fatalf("unexpected mut param span: %q", got)
	}

	if params[2].Name != "t" || params[2].Mode != ast.PassTake || params[2].Mode.String() != "take" || params[2].Mutable {
		t.Fatalf("unexpected take param: %+v", params[2])
	}
	if got := src[params[2].Span.Offset:params[2].Span.EndOffset]; got != "take t: String" {
		t.Fatalf("unexpected take param span: %q", got)
	}

	badCases := []struct {
		name string
		src  string
	}{
		{"mut_take", "fn f(mut take x: int) {}\n"},
		{"take_mut", "fn f(take mut x: int) {}\n"},
		{"mut_mut", "fn f(mut mut x: int) {}\n"},
		{"take_take", "fn f(take take x: int) {}\n"},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			_, badDiags := parseSrc(t, tc.src)
			if !hasDiagCode(badDiags, "E1102") {
				t.Fatalf("expected E1102 for %s, got:\n%s", tc.name, badDiags.FormatHuman(tc.src))
			}
		})
	}
}

func TestParserListTypesAndConstructors(t *testing.T) {
	src := `fn lists(
	a: List<int>,
	b: List<List<int>>,
	c: List<Result<int, str>>,
	d: Result<List<String>, str>,
	e: [List<int>; 4],
	f: []List<int>,
	g: Result<int, List<str>>,
) -> List<int> {
	let x = List<int>()
	let y = List<List<int>>()
	let z = List<Result<int, str>>()
	let n = List<int>().len
	let w = consume(List<int>())
	return x
}
`
	prog, diags := parseSrc(t, src)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics:\n%s", diags.FormatHuman(src))
	}
	fn := prog.Funcs[0]
	wantTypes := []string{
		"List<int>",
		"List<List<int>>",
		"List<Result<int, str>>",
		"Result<List<String>, str>",
		"[List<int>; 4]",
		"[]List<int>",
		"Result<int, List<str>>",
	}
	if len(fn.Params) != len(wantTypes) {
		t.Fatalf("expected %d params, got %d", len(wantTypes), len(fn.Params))
	}
	for i, want := range wantTypes {
		if got := formatType(fn.Params[i].Type); got != want {
			t.Fatalf("param %d type: got %s, want %s", i, got, want)
		}
	}
	if got := formatType(fn.ReturnType); got != "List<int>" {
		t.Fatalf("return type: got %s, want List<int>", got)
	}

	stmts := fn.Body.Stmts
	if got := formatExpr(stmts[0].(*ast.LetStmt).Init); got != "(list-new int)" {
		t.Fatalf("x init: got %s", got)
	}
	if got := formatExpr(stmts[1].(*ast.LetStmt).Init); got != "(list-new List<int>)" {
		t.Fatalf("y init: got %s", got)
	}
	if got := formatExpr(stmts[2].(*ast.LetStmt).Init); got != "(list-new Result<int, str>)" {
		t.Fatalf("z init: got %s", got)
	}
	if got := formatExpr(stmts[3].(*ast.LetStmt).Init); got != "(. (list-new int) len)" {
		t.Fatalf("n init: got %s", got)
	}
	if got := formatExpr(stmts[4].(*ast.LetStmt).Init); got != "(call consume (list-new int))" {
		t.Fatalf("w init: got %s", got)
	}

	listNew := stmts[0].(*ast.LetStmt).Init.(*ast.ListNewExpr)
	if got := src[listNew.Span.Offset:listNew.Span.EndOffset]; got != "List<int>()" {
		t.Fatalf("unexpected ListNewExpr span: %q", got)
	}

	errCases := []struct {
		name string
		src  string
	}{
		{"single_arg", "fn f() {\n\tlet x = List<int>(1)\n}\n"},
		{"multi_arg", "fn f() {\n\tlet x = List<int>(1, 2)\n}\n"},
		{"missing_parens", "fn f() {\n\tlet x = List<int>\n}\n"},
		{"extra_type_arg", "fn f() {\n\tlet x = List<int, str>()\n}\n"},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			_, badDiags := parseSrc(t, tc.src)
			if !hasDiagCode(badDiags, "E1102") {
				t.Fatalf("expected E1102 for %s, got:\n%s", tc.name, badDiags.FormatHuman(tc.src))
			}
		})
	}
}

func TestParserArenaStmt(t *testing.T) {
	src := `fn work(pool: Pool, s: State) {
	arena pool {
		let xs = List<int>()
	}
	arena s.pool {
		let ys = List<str>()
	}
	arena get_pool() {
		let zs = List<bool>()
	}
	for i in 0..4 {
		arena pool {
			let item = List<int>()
		}
	}
	while true {
		arena (Pool { cap: 16 }) {
			break
		}
	}
}
`
	prog, diags := parseSrc(t, src)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics:\n%s", diags.FormatHuman(src))
	}
	stmts := prog.Funcs[0].Body.Stmts
	if len(stmts) != 5 {
		t.Fatalf("expected 5 stmts, got %d", len(stmts))
	}

	a0, ok := stmts[0].(*ast.ArenaStmt)
	if !ok {
		t.Fatalf("expected ArenaStmt, got %T", stmts[0])
	}
	if got := formatExpr(a0.Pool); got != "pool" {
		t.Fatalf("arena 0 pool: got %s, want pool", got)
	}
	if len(a0.Body.Stmts) != 1 {
		t.Fatalf("arena 0 body stmts: got %d, want 1", len(a0.Body.Stmts))
	}

	a1 := stmts[1].(*ast.ArenaStmt)
	if got := formatExpr(a1.Pool); got != "(. s pool)" {
		t.Fatalf("arena 1 pool: got %s, want (. s pool)", got)
	}

	a2 := stmts[2].(*ast.ArenaStmt)
	if got := formatExpr(a2.Pool); got != "(call get_pool )" {
		t.Fatalf("arena 2 pool: got %s, want (call get_pool )", got)
	}

	forStmt := stmts[3].(*ast.ForStmt)
	if _, ok := forStmt.Body.Stmts[0].(*ast.ArenaStmt); !ok {
		t.Fatalf("expected ArenaStmt inside for loop, got %T", forStmt.Body.Stmts[0])
	}

	whileStmt := stmts[4].(*ast.WhileStmt)
	aWhile, ok := whileStmt.Body.Stmts[0].(*ast.ArenaStmt)
	if !ok {
		t.Fatalf("expected ArenaStmt inside while loop, got %T", whileStmt.Body.Stmts[0])
	}
	if got := formatExpr(aWhile.Pool); got != "(struct Pool {cap: 16})" {
		t.Fatalf("arena while pool: got %s", got)
	}

	// Next-line '{' must fail with E1103 and same-line suggestion.
	badSrc := "fn f(pool: Pool) {\n\tarena pool\n\t{\n\t}\n}\n"
	_, badDiags := parseSrc(t, badSrc)
	if !hasDiagCode(badDiags, "E1103") {
		t.Fatalf("expected E1103 for next-line '{' after arena, got:\n%s", badDiags.FormatHuman(badSrc))
	}
	foundSuggestion := false
	for _, d := range badDiags.All() {
		if d.Code == "E1103" && strings.Contains(strings.ToLower(d.Suggestion), "same line") {
			foundSuggestion = true
		}
	}
	if !foundSuggestion {
		t.Fatalf("expected E1103 suggestion mentioning same line, got:\n%s", badDiags.FormatHuman(badSrc))
	}
}

func TestParserV04BitwiseAndShiftPrecedence(t *testing.T) {
	cases := []struct {
		expr string
		want string
	}{
		{"1 | 2 ^ 3 & 4 << 1 == 5 and ~6 != 7", "(and (== (| 1 (^ 2 (& 3 (<< 4 1)))) 5) (!= (~ 6) 7))"},
		{"a >> b >> c", "(>> (>> a b) c)"},
		{"a >> 1 > 0", "(> (>> a 1) 0)"},
		{"a & b + c << 2", "(& a (<< (+ b c) 2))"},
		{"~0xFFu8", "(~ 0xFFu8)"},
		{"-0x80i8", "(-int 0x80i8)"},
		{"-0x8000000000000000", "(-int 0x8000000000000000)"},
		{"-0b1000i8", "(-int 0b1000i8)"},
		{"~a as u32", "(as (~ a) u32)"},
		{"1 | 2 == 3", "(== (| 1 2) 3)"},
		{"1 < 2 | 3", "(< 1 (| 2 3))"},
		{"1 | 2 & 3 ^ 4", "(| 1 (^ (& 2 3) 4))"},
	}
	for _, tc := range cases {
		src := fmt.Sprintf("fn f() {\n\tlet x = %s\n}\n", tc.expr)
		prog, diags := parseSrc(t, src)
		if diags.HasErrors() {
			t.Fatalf("expr %q produced diagnostics:\n%s", tc.expr, diags.FormatHuman(src))
		}
		ls := prog.Funcs[0].Body.Stmts[0].(*ast.LetStmt)
		if got := formatExpr(ls.Init); got != tc.want {
			t.Errorf("expr %q:\n got: %s\nwant: %s", tc.expr, got, tc.want)
		}
	}

	// Spaced '> >' must NOT parse as Shr.
	badSrc := "fn f(a: i32, b: i32) {\n\tlet x = a > > b\n}\n"
	_, badDiags := parseSrc(t, badSrc)
	if !badDiags.HasErrors() {
		t.Fatalf("expected parse error for spaced '> >'")
	}

	// Range with shift: 0..1 << 4 parses as 0..(1 << 4).
	forSrc := "fn f() {\n\tfor i in 0..1 << 4 {\n\t}\n}\n"
	forProg, forDiags := parseSrc(t, forSrc)
	if forDiags.HasErrors() {
		t.Fatalf("unexpected diagnostics for shift in for range:\n%s", forDiags.FormatHuman(forSrc))
	}
	fs := forProg.Funcs[0].Body.Stmts[0].(*ast.ForStmt)
	if got := formatExpr(fs.Start); got != "0" {
		t.Fatalf("for start: got %s, want 0", got)
	}
	if got := formatExpr(fs.End); got != "(<< 1 4)" {
		t.Fatalf("for end: got %s, want (<< 1 4)", got)
	}
}

func TestParserV04NestedGenericsStillWork(t *testing.T) {
	src := `fn f(xs: List<List<i32>>, r: Result<i32, Result<i32, str>>) -> List<List<i32>> {
	let ys = List<List<i32>>()
	return ys
}
`
	prog, diags := parseSrc(t, src)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics:\n%s", diags.FormatHuman(src))
	}
	fn := prog.Funcs[0]
	if got := formatType(fn.Params[0].Type); got != "List<List<i32>>" {
		t.Fatalf("param 0 type: got %q", got)
	}
	if got := formatType(fn.Params[1].Type); got != "Result<i32, Result<i32, str>>" {
		t.Fatalf("param 1 type: got %q", got)
	}
	if got := formatType(fn.ReturnType); got != "List<List<i32>>" {
		t.Fatalf("return type: got %q", got)
	}
}

func TestParserV04ExternAndAttributes(t *testing.T) {
	src := `@no_heap
extern fn read_reg(addr: u32) -> u32
extern fn write_reg(addr: u32, val: u32)

@no_heap
fn tick(dt: f64) -> f64 {
	return dt
}

@unknown
fn marked() {
}

@no_heap extern fn inline_ext() -> i32
`
	prog, diags := parseSrc(t, src)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics:\n%s", diags.FormatHuman(src))
	}
	if len(prog.Externs) != 3 {
		t.Fatalf("expected 3 externs, got %d", len(prog.Externs))
	}
	if prog.Externs[0].Name != "read_reg" || !prog.Externs[0].NoHeap || len(prog.Externs[0].Attrs) != 1 || prog.Externs[0].Attrs[0].Name != "no_heap" {
		t.Fatalf("unexpected extern 0: %+v", prog.Externs[0])
	}
	if prog.Externs[1].Name != "write_reg" || prog.Externs[1].NoHeap || prog.Externs[1].ReturnType != nil || len(prog.Externs[1].Params) != 2 {
		t.Fatalf("unexpected extern 1: %+v", prog.Externs[1])
	}
	if prog.Externs[2].Name != "inline_ext" || !prog.Externs[2].NoHeap || formatType(prog.Externs[2].ReturnType) != "i32" {
		t.Fatalf("unexpected extern 2: %+v", prog.Externs[2])
	}
	if len(prog.Funcs) != 2 {
		t.Fatalf("expected 2 funcs, got %d", len(prog.Funcs))
	}
	if !prog.Funcs[0].NoHeap || prog.Funcs[0].AttrSpan.Line != 5 || len(prog.Funcs[0].Attrs) != 1 {
		t.Fatalf("unexpected func 0 attrs: %+v", prog.Funcs[0])
	}
	if prog.Funcs[1].NoHeap || len(prog.Funcs[1].Attrs) != 1 || prog.Funcs[1].Attrs[0].Name != "unknown" {
		t.Fatalf("expected @unknown stored on func 1 Attrs without parser error: %+v", prog.Funcs[1])
	}

	// Reject extern fn with body.
	bodySrc := "extern fn bad() -> i32 {\n\treturn 1\n}\n"
	_, bodyDiags := parseSrc(t, bodySrc)
	if !hasDiagCode(bodyDiags, "E1102") {
		t.Fatalf("expected E1102 for extern fn with body, got:\n%s", bodyDiags.FormatHuman(bodySrc))
	}

	// Reject @attr before struct and enum.
	structAttrSrc := "@no_heap\nstruct S { x: i32 }\n"
	_, saDiags := parseSrc(t, structAttrSrc)
	if !hasDiagCode(saDiags, "E1102") {
		t.Fatalf("expected E1102 for @no_heap on struct, got:\n%s", saDiags.FormatHuman(structAttrSrc))
	}
	enumAttrSrc := "@no_heap\nenum E { A }\n"
	_, eaDiags := parseSrc(t, enumAttrSrc)
	if !hasDiagCode(eaDiags, "E1102") {
		t.Fatalf("expected E1102 for @no_heap on enum, got:\n%s", eaDiags.FormatHuman(enumAttrSrc))
	}

	// Reject duplicate @no_heap.
	dupSrc := "@no_heap\n@no_heap\nfn dup() {}\n"
	_, dupDiags := parseSrc(t, dupSrc)
	if !hasDiagCode(dupDiags, "E2020") {
		t.Fatalf("expected E2020 for duplicate @no_heap, got:\n%s", dupDiags.FormatHuman(dupSrc))
	}
}
