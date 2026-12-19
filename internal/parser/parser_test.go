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

func formatExpr(e ast.Expr) string {
	if e == nil {
		return "<nil>"
	}
	switch n := e.(type) {
	case *ast.IntLit:
		if n.Negated {
			return fmt.Sprintf("(-int %s)", n.Raw)
		}
		return n.Raw
	case *ast.FloatLit:
		return n.Raw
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
		return fmt.Sprintf("(as %s %s)", formatExpr(n.Value), n.TargetType)
	case *ast.CallExpr:
		args := make([]string, len(n.Args))
		for i, a := range n.Args {
			args[i] = formatExpr(a)
		}
		return fmt.Sprintf("(call %s %s)", n.Callee, strings.Join(args, " "))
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
	if mainFn.Params[0].Name != "x" || mainFn.Params[0].TypeName != "i64" {
		t.Fatalf("unexpected param 0: %+v", mainFn.Params[0])
	}
	if mainFn.Params[1].Name != "y" || mainFn.Params[1].TypeName != "f64" {
		t.Fatalf("unexpected param 1: %+v", mainFn.Params[1])
	}
	if mainFn.ReturnType != "bool" {
		t.Fatalf("expected return type 'bool', got %q", mainFn.ReturnType)
	}
	if len(mainFn.Body.Stmts) != 2 {
		t.Fatalf("expected 2 stmts in main, got %d", len(mainFn.Body.Stmts))
	}

	letStmt, ok := mainFn.Body.Stmts[0].(*ast.LetStmt)
	if !ok {
		t.Fatalf("expected LetStmt, got %T", mainFn.Body.Stmts[0])
	}
	if letStmt.Name != "r" || letStmt.Mutable || letStmt.TypeName != "" {
		t.Fatalf("unexpected LetStmt header: %+v", letStmt)
	}
	want := "(and (== (+ a (* b (as c f64))) d) (not e))"
	if got := formatExpr(letStmt.Init); got != want {
		t.Fatalf("precedence mismatch:\n got: %s\nwant: %s", got, want)
	}

	helperFn := prog.Funcs[1]
	if helperFn.ReturnType != "" {
		t.Fatalf("expected implicit void return type \"\", got %q", helperFn.ReturnType)
	}
	letMut, ok := helperFn.Body.Stmts[0].(*ast.LetStmt)
	if !ok || !letMut.Mutable || letMut.TypeName != "i64" || letMut.Name != "z" {
		t.Fatalf("unexpected let mut stmt: %#v", helperFn.Body.Stmts[0])
	}
	assign, ok := helperFn.Body.Stmts[1].(*ast.AssignStmt)
	if !ok || assign.Name != "z" || formatExpr(assign.Value) != "(+ z 2)" {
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

func TestParserInt64MinLiteral(t *testing.T) {
	src := "fn f() -> i64 {\n\treturn -9223372036854775808\n}\n"
	prog, diags := parseSrc(t, src)
	if diags.HasErrors() {
		t.Fatalf("unexpected diagnostics:\n%s", diags.FormatHuman(src))
	}
	ret := prog.Funcs[0].Body.Stmts[0].(*ast.ReturnStmt)
	lit, ok := ret.Value.(*ast.IntLit)
	if !ok {
		t.Fatalf("expected *ast.IntLit, got %T", ret.Value)
	}
	if lit.Raw != "9223372036854775808" || !lit.Negated {
		t.Fatalf("unexpected IntLit: %+v", lit)
	}
	gotSlice := src[lit.Span.Offset:lit.Span.EndOffset]
	if gotSlice != "-9223372036854775808" {
		t.Fatalf("unexpected span slice: %q", gotSlice)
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
	// Ensure recovery reaches `good`.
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
