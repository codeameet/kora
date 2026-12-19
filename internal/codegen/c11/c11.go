// Package c11 emits pure portable ISO C11 code from Kora's typed IR.
package c11

import (
	_ "embed"
	"fmt"
	"math"
	"strconv"
	"strings"

	"kora/internal/diag"
	"kora/internal/ir"
	"kora/internal/types"
)

// RuntimeHeader contains the embedded freestanding-ready C11 runtime header.
//
//go:embed kora_rt.h
var RuntimeHeader string

// Emit translates a lowered IR module into a complete standalone ISO C11
// translation unit containing the embedded runtime, forward declarations,
// function definitions, #line directives, and a C main entry point.
func Emit(mod *ir.Module, sourceFile string) string {
	var b strings.Builder
	// When embedding kora_rt.h directly into a standalone single-.c translation
	// unit, drop `static inline` so unused runtime helpers never trigger
	// -Wunused-function under -Wall -Wextra -Werror without GCC extensions.
	// kora_rt.h itself retains `static inline` for header inclusion.
	b.WriteString(strings.ReplaceAll(RuntimeHeader, "static inline ", ""))
	b.WriteByte('\n')

	if mod == nil {
		return b.String()
	}

	e := &emitter{
		b:          &b,
		sourceFile: sourceFile,
	}

	// Forward declarations for all Kora functions.
	for _, fn := range mod.Funcs {
		if fn == nil {
			continue
		}
		e.emitSignature(fn)
		b.WriteString(";\n")
	}
	if len(mod.Funcs) > 0 {
		b.WriteByte('\n')
	}

	// Function definitions.
	for _, fn := range mod.Funcs {
		if fn == nil {
			continue
		}
		e.emitFunc(fn)
		b.WriteByte('\n')
	}

	// Hosted entry point.
	b.WriteString("int main(void) {\n")
	b.WriteString("    kora_fn_main();\n")
	b.WriteString("    return 0;\n")
	b.WriteString("}\n")

	return b.String()
}

type emitter struct {
	b          *strings.Builder
	sourceFile string
	tempTypes  map[ir.TempID]types.Kind
}

func (e *emitter) emitSignature(fn *ir.Function) {
	e.b.WriteString(cType(fn.Return))
	e.b.WriteString(" kora_fn_")
	e.b.WriteString(fn.Name)
	e.b.WriteByte('(')
	if len(fn.Params) == 0 {
		e.b.WriteString("void")
	} else {
		for i, p := range fn.Params {
			if i > 0 {
				e.b.WriteString(", ")
			}
			fmt.Fprintf(e.b, "%s kora_v%d", cType(p.Type), p.ID)
		}
	}
	e.b.WriteByte(')')
}

func (e *emitter) emitFunc(fn *ir.Function) {
	e.tempTypes = make(map[ir.TempID]types.Kind, len(fn.Params)+len(fn.Locals))
	for _, p := range fn.Params {
		e.tempTypes[p.ID] = p.Type
	}
	for _, loc := range fn.Locals {
		e.tempTypes[loc.ID] = loc.Type
	}

	e.emitSignature(fn)
	e.b.WriteString(" {\n")

	// Zero-initialize all locals at function top.
	for _, loc := range fn.Locals {
		fmt.Fprintf(e.b, "    %s kora_v%d = %s;\n", cType(loc.Type), loc.ID, cZero(loc.Type))
	}

	// Suppress unused-parameter / unused-variable warnings under -Wall -Wextra -Werror.
	for _, p := range fn.Params {
		fmt.Fprintf(e.b, "    (void)kora_v%d;\n", p.ID)
	}
	for _, loc := range fn.Locals {
		fmt.Fprintf(e.b, "    (void)kora_v%d;\n", loc.ID)
	}

	if fn.Body != nil {
		e.emitBlockStmts(fn.Body, 1)
	}

	e.b.WriteString("}\n")
}

func (e *emitter) emitIndent(indent int) {
	for i := 0; i < indent; i++ {
		e.b.WriteString("    ")
	}
}

func (e *emitter) emitLineDirective(span diag.Span) {
	if span.Line <= 0 {
		return
	}
	file := e.sourceFile
	if file == "" {
		file = span.File
	}
	fmt.Fprintf(e.b, "#line %d \"%s\"\n", span.Line, escapeLineFile(file))
}

func (e *emitter) emitBlockStmts(blk *ir.Block, indent int) {
	if blk == nil {
		return
	}
	for _, stmt := range blk.Stmts {
		e.emitStmt(stmt, indent)
	}
}

func (e *emitter) emitStmt(stmt ir.Stmt, indent int) {
	if stmt == nil {
		return
	}
	e.emitLineDirective(stmt.NodeSpan())
	switch s := stmt.(type) {
	case *ir.Block:
		e.emitIndent(indent)
		e.b.WriteString("{\n")
		e.emitBlockStmts(s, indent+1)
		e.emitIndent(indent)
		e.b.WriteString("}\n")

	case *ir.AssignStmt:
		e.emitIndent(indent)
		fmt.Fprintf(e.b, "kora_v%d = ", s.Target)
		e.emitValue(s.Value)
		e.b.WriteString(";\n")

	case *ir.IfStmt:
		e.emitIndent(indent)
		fmt.Fprintf(e.b, "if (kora_v%d) {\n", s.Cond)
		e.emitBlockStmts(s.Then, indent+1)
		if s.Else != nil {
			e.emitIndent(indent)
			e.b.WriteString("} else {\n")
			e.emitBlockStmts(s.Else, indent+1)
		}
		e.emitIndent(indent)
		e.b.WriteString("}\n")

	case *ir.WhileStmt:
		e.emitIndent(indent)
		e.b.WriteString("while (1) {\n")
		e.emitBlockStmts(s.CondBlock, indent+1)
		e.emitIndent(indent + 1)
		fmt.Fprintf(e.b, "if (!kora_v%d) { break; }\n", s.Cond)
		e.emitBlockStmts(s.Body, indent+1)
		e.emitIndent(indent)
		e.b.WriteString("}\n")

	case *ir.BreakStmt:
		e.emitIndent(indent)
		e.b.WriteString("break;\n")

	case *ir.ContinueStmt:
		e.emitIndent(indent)
		e.b.WriteString("continue;\n")

	case *ir.ReturnStmt:
		e.emitIndent(indent)
		if s.HasValue {
			fmt.Fprintf(e.b, "return kora_v%d;\n", s.Value)
		} else {
			e.b.WriteString("return;\n")
		}

	case *ir.CallStmt:
		e.emitIndent(indent)
		if s.Value.Op == ir.OpCall && s.Value.Type != types.Void {
			e.b.WriteString("(void)")
		}
		e.emitValue(s.Value)
		e.b.WriteString(";\n")

	default:
		panic(fmt.Sprintf("c11: unsupported IR stmt %T", stmt))
	}
}

func (e *emitter) emitValue(v ir.Value) {
	switch v.Op {
	case ir.OpConstInt:
		e.b.WriteString(formatInt64(v.IntVal))

	case ir.OpConstFloat:
		e.b.WriteString(formatFloat64(v.FloatVal))

	case ir.OpConstBool:
		if v.BoolVal {
			e.b.WriteString("true")
		} else {
			e.b.WriteString("false")
		}

	case ir.OpConstStr:
		fmt.Fprintf(e.b, "(kora_str){ %s, (size_t)%d }", formatCString(v.StrVal), len(v.StrVal))

	case ir.OpCopy:
		fmt.Fprintf(e.b, "kora_v%d", v.Left)

	case ir.OpAdd:
		if v.Type == types.I64 {
			fmt.Fprintf(e.b, "kora_i64_add(kora_v%d, kora_v%d)", v.Left, v.Right)
		} else {
			fmt.Fprintf(e.b, "(kora_v%d + kora_v%d)", v.Left, v.Right)
		}

	case ir.OpSub:
		if v.Type == types.I64 {
			fmt.Fprintf(e.b, "kora_i64_sub(kora_v%d, kora_v%d)", v.Left, v.Right)
		} else {
			fmt.Fprintf(e.b, "(kora_v%d - kora_v%d)", v.Left, v.Right)
		}

	case ir.OpMul:
		if v.Type == types.I64 {
			fmt.Fprintf(e.b, "kora_i64_mul(kora_v%d, kora_v%d)", v.Left, v.Right)
		} else {
			fmt.Fprintf(e.b, "(kora_v%d * kora_v%d)", v.Left, v.Right)
		}

	case ir.OpDiv:
		if v.Type == types.I64 {
			fmt.Fprintf(e.b, "kora_i64_div(kora_v%d, kora_v%d)", v.Left, v.Right)
		} else {
			fmt.Fprintf(e.b, "(kora_v%d / kora_v%d)", v.Left, v.Right)
		}

	case ir.OpMod:
		fmt.Fprintf(e.b, "kora_i64_mod(kora_v%d, kora_v%d)", v.Left, v.Right)

	case ir.OpNeg:
		if v.Type == types.I64 {
			fmt.Fprintf(e.b, "kora_i64_neg(kora_v%d)", v.Left)
		} else {
			fmt.Fprintf(e.b, "(-kora_v%d)", v.Left)
		}

	case ir.OpNot:
		fmt.Fprintf(e.b, "(!kora_v%d)", v.Left)

	case ir.OpEq:
		if e.tempTypes[v.Left] == types.Str {
			fmt.Fprintf(e.b, "kora_str_eq(kora_v%d, kora_v%d)", v.Left, v.Right)
		} else {
			fmt.Fprintf(e.b, "(kora_v%d == kora_v%d)", v.Left, v.Right)
		}

	case ir.OpNe:
		if e.tempTypes[v.Left] == types.Str {
			fmt.Fprintf(e.b, "!kora_str_eq(kora_v%d, kora_v%d)", v.Left, v.Right)
		} else {
			fmt.Fprintf(e.b, "(kora_v%d != kora_v%d)", v.Left, v.Right)
		}

	case ir.OpLt:
		fmt.Fprintf(e.b, "(kora_v%d < kora_v%d)", v.Left, v.Right)

	case ir.OpLe:
		fmt.Fprintf(e.b, "(kora_v%d <= kora_v%d)", v.Left, v.Right)

	case ir.OpGt:
		fmt.Fprintf(e.b, "(kora_v%d > kora_v%d)", v.Left, v.Right)

	case ir.OpGe:
		fmt.Fprintf(e.b, "(kora_v%d >= kora_v%d)", v.Left, v.Right)

	case ir.OpAnd:
		fmt.Fprintf(e.b, "(kora_v%d && kora_v%d)", v.Left, v.Right)

	case ir.OpOr:
		fmt.Fprintf(e.b, "(kora_v%d || kora_v%d)", v.Left, v.Right)

	case ir.OpCast:
		e.emitCast(v)

	case ir.OpCall:
		e.b.WriteString("kora_fn_")
		e.b.WriteString(v.Callee)
		e.b.WriteByte('(')
		for i, arg := range v.Args {
			if i > 0 {
				e.b.WriteString(", ")
			}
			fmt.Fprintf(e.b, "kora_v%d", arg)
		}
		e.b.WriteByte(')')

	case ir.OpPrint:
		e.emitPrint("kora_print_", v.Args)

	case ir.OpPrintln:
		e.emitPrint("kora_println_", v.Args)

	default:
		panic(fmt.Sprintf("c11: unsupported IR op %v", v.Op))
	}
}

func (e *emitter) emitCast(v ir.Value) {
	if v.SrcType == v.Type {
		fmt.Fprintf(e.b, "kora_v%d", v.Left)
		return
	}
	switch {
	case v.SrcType == types.I64 && v.Type == types.F64:
		fmt.Fprintf(e.b, "(double)(kora_v%d)", v.Left)
	case v.SrcType == types.F64 && v.Type == types.I64:
		fmt.Fprintf(e.b, "kora_f64_to_i64(kora_v%d)", v.Left)
	default:
		panic(fmt.Sprintf("c11: unsupported cast from %s to %s", v.SrcType, v.Type))
	}
}

func (e *emitter) emitPrint(prefix string, args []ir.TempID) {
	if len(args) != 1 {
		panic(fmt.Sprintf("c11: %s expects 1 argument, got %d", prefix, len(args)))
	}
	arg := args[0]
	typ := e.tempTypes[arg]
	var suffix string
	switch typ {
	case types.I64:
		suffix = "i64"
	case types.F64:
		suffix = "f64"
	case types.Bool:
		suffix = "bool"
	case types.Str:
		suffix = "str"
	default:
		panic(fmt.Sprintf("c11: unsupported %s argument type %s", prefix, typ))
	}
	fmt.Fprintf(e.b, "%s%s(kora_v%d)", prefix, suffix, arg)
}

func cType(k types.Kind) string {
	switch k {
	case types.Void:
		return "void"
	case types.I64:
		return "int64_t"
	case types.F64:
		return "double"
	case types.Bool:
		return "bool"
	case types.Str:
		return "kora_str"
	default:
		panic(fmt.Sprintf("c11: unsupported type kind %s", k))
	}
}

func cZero(k types.Kind) string {
	switch k {
	case types.I64:
		return "0"
	case types.F64:
		return "0.0"
	case types.Bool:
		return "false"
	case types.Str:
		return `{ "", 0 }`
	default:
		panic(fmt.Sprintf("c11: cannot zero-initialize type kind %s", k))
	}
}

func formatInt64(v int64) string {
	if v == math.MinInt64 {
		return "(-9223372036854775807LL - 1LL)"
	}
	return strconv.FormatInt(v, 10) + "LL"
}

func formatFloat64(v float64) string {
	switch {
	case math.IsNaN(v):
		return "NAN"
	case math.IsInf(v, 1):
		return "INFINITY"
	case math.IsInf(v, -1):
		return "(-INFINITY)"
	case v == 0 && math.Signbit(v):
		return "-0.0"
	}
	s := strconv.FormatFloat(v, 'g', -1, 64)
	if !strings.ContainsAny(s, ".eE") {
		s += ".0"
	}
	return s
}

func formatCString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '?':
			if i > 0 && s[i-1] == '?' {
				b.WriteString(`\?`)
			} else {
				b.WriteByte('?')
			}
		default:
			if c < 0x20 || c == 0x7f {
				fmt.Fprintf(&b, `\%03o`, c)
			} else {
				b.WriteByte(c)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func escapeLineFile(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n', '\r':
			b.WriteByte(' ')
		case '?':
			if i > 0 && s[i-1] == '?' {
				b.WriteString(`\?`)
			} else {
				b.WriteByte('?')
			}
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}
