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
// translation unit containing the embedded runtime, topological type
// declarations, forward function declarations, function definitions, #line
// directives, and a C main entry point.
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
		b:            &b,
		sourceFile:   sourceFile,
		registry:     mod.Registry,
		emittedTypes: make(map[string]bool),
		visiting:     make(map[string]bool),
	}

	// Emit composite type declarations in topological dependency order.
	e.emitModuleTypes(mod)
	if len(e.emittedTypes) > 0 {
		b.WriteByte('\n')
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
	b            *strings.Builder
	sourceFile   string
	registry     *types.Registry
	emittedTypes map[string]bool
	visiting     map[string]bool
	tempTypes    map[ir.TempID]*types.Type
}

func (e *emitter) emitModuleTypes(mod *ir.Module) {
	if mod.Registry != nil {
		decls, ok := mod.Registry.TopoOrder()
		if !ok {
			panic("c11: cannot emit cyclic by-value type definitions")
		}
		for _, d := range decls {
			switch d.Kind {
			case types.Struct:
				e.emitTypeDecl(types.NewStruct(d.Struct.Name))
			case types.Enum:
				e.emitTypeDecl(types.NewEnum(d.Enum.Name))
			}
		}
	}
	for _, fn := range mod.Funcs {
		if fn == nil {
			continue
		}
		e.emitTypeDecl(fn.Return)
		for _, p := range fn.Params {
			e.emitTypeDecl(p.Type)
		}
		for _, loc := range fn.Locals {
			e.emitTypeDecl(loc.Type)
		}
		e.collectBlockTypes(fn.Body)
	}
}

func (e *emitter) collectBlockTypes(blk *ir.Block) {
	if blk == nil {
		return
	}
	for _, stmt := range blk.Stmts {
		switch s := stmt.(type) {
		case *ir.Block:
			e.collectBlockTypes(s)
		case *ir.AssignStmt:
			e.emitTypeDecl(s.Value.Type)
			e.emitTypeDecl(s.Value.SrcType)
		case *ir.IfStmt:
			e.collectBlockTypes(s.Then)
			e.collectBlockTypes(s.Else)
		case *ir.WhileStmt:
			e.collectBlockTypes(s.CondBlock)
			e.collectBlockTypes(s.Body)
		case *ir.CallStmt:
			e.emitTypeDecl(s.Value.Type)
			e.emitTypeDecl(s.Value.SrcType)
		}
	}
}

func (e *emitter) emitTypeDecl(t *types.Type) {
	if t == nil {
		return
	}
	switch t.Kind {
	case types.Struct, types.Enum, types.Array, types.Slice, types.Result:
	default:
		return
	}

	key := t.Key()
	if e.emittedTypes[key] {
		return
	}
	if e.visiting[key] {
		panic(fmt.Sprintf("c11: cyclic type dependency detected for %s", t.String()))
	}
	e.visiting[key] = true
	defer delete(e.visiting, key)

	switch t.Kind {
	case types.Struct:
		def, ok := e.registry.LookupStruct(t.Name)
		if !ok {
			panic(fmt.Sprintf("c11: unknown struct type %q", t.Name))
		}
		if len(def.Fields) == 0 {
			panic(fmt.Sprintf("c11: empty struct %q is illegal in ISO C11", t.Name))
		}
		for _, f := range def.Fields {
			e.emitTypeDecl(f.Type)
		}
		e.b.WriteString("typedef struct {\n")
		for _, f := range def.Fields {
			fmt.Fprintf(e.b, "    %s f_%s;\n", cType(f.Type), f.Name)
		}
		fmt.Fprintf(e.b, "} %s;\n", cType(t))

	case types.Enum:
		def, ok := e.registry.LookupEnum(t.Name)
		if !ok {
			panic(fmt.Sprintf("c11: unknown enum type %q", t.Name))
		}
		if def.IsUnitOnly() {
			fmt.Fprintf(e.b, "typedef struct { int32_t tag; } %s;\n", cType(t))
		} else {
			for _, v := range def.Variants {
				if v.Payload != nil {
					e.emitTypeDecl(v.Payload)
				}
			}
			e.b.WriteString("typedef struct {\n")
			e.b.WriteString("    int32_t tag;\n")
			e.b.WriteString("    union {\n")
			for _, v := range def.Variants {
				if v.Payload != nil {
					fmt.Fprintf(e.b, "        %s v_%d;\n", cType(v.Payload), v.Tag)
				}
			}
			e.b.WriteString("    } data;\n")
			fmt.Fprintf(e.b, "} %s;\n", cType(t))
		}

	case types.Array:
		e.emitTypeDecl(t.Elem)
		fmt.Fprintf(e.b, "typedef struct { %s data[%d]; } %s;\n", cType(t.Elem), t.Len, cType(t))

	case types.Slice:
		e.emitTypeDecl(t.Elem)
		fmt.Fprintf(e.b, "typedef struct { %s *data; size_t len; } %s;\n", cType(t.Elem), cType(t))

	case types.Result:
		e.emitTypeDecl(t.Ok)
		e.emitTypeDecl(t.Err)
		e.b.WriteString("typedef struct {\n")
		e.b.WriteString("    int32_t tag;\n")
		e.b.WriteString("    union {\n")
		fmt.Fprintf(e.b, "        %s ok;\n", cType(t.Ok))
		fmt.Fprintf(e.b, "        %s err;\n", cType(t.Err))
		e.b.WriteString("    } data;\n")
		fmt.Fprintf(e.b, "} %s;\n", cType(t))
	}

	e.emittedTypes[key] = true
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
	e.tempTypes = make(map[ir.TempID]*types.Type, len(fn.Params)+len(fn.Locals))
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
		e.emitAssign(s, indent)

	case *ir.AssignPlaceStmt:
		placeExpr, _ := e.formatPlace(s.Target)
		e.emitIndent(indent)
		fmt.Fprintf(e.b, "%s = kora_v%d;\n", placeExpr, s.Value)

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
		if s.Value.Op == ir.OpCall && s.Value.Type != nil && s.Value.Type.Kind != types.Void {
			e.b.WriteString("(void)")
		}
		e.emitValue(s.Value)
		e.b.WriteString(";\n")

	default:
		panic(fmt.Sprintf("c11: unsupported IR stmt %T", stmt))
	}
}

func (e *emitter) emitAssign(s *ir.AssignStmt, indent int) {
	switch s.Value.Op {
	case ir.OpArrayRepeat:
		e.emitIndent(indent)
		fmt.Fprintf(e.b, "for (size_t kora_ri = 0; kora_ri < (size_t)%d; kora_ri++) {\n", s.Value.IntVal)
		e.emitIndent(indent + 1)
		fmt.Fprintf(e.b, "kora_v%d.data[kora_ri] = kora_v%d;\n", s.Target, s.Value.Left)
		e.emitIndent(indent)
		e.b.WriteString("}\n")

	case ir.OpSliceFromArr:
		var placeExpr string
		var placeType *types.Type
		if s.Value.HasPlace {
			placeExpr, placeType = e.formatPlace(s.Value.SrcPlace)
		} else {
			placeExpr = fmt.Sprintf("kora_v%d", s.Value.Left)
			placeType = e.tempTypes[s.Value.Left]
		}
		arrCType := cType(placeType)
		sliceCType := cType(s.Value.Type)
		arrLen := placeType.Len
		e.emitIndent(indent)
		e.b.WriteString("{\n")
		e.emitIndent(indent + 1)
		fmt.Fprintf(e.b, "%s *kora_sp = &%s;\n", arrCType, placeExpr)
		if s.Value.HasBounds {
			startT := s.Value.Args[0]
			endT := s.Value.Args[1]
			e.emitIndent(indent + 1)
			fmt.Fprintf(e.b, "kora_check_slice(kora_v%d, kora_v%d, (size_t)%d);\n", startT, endT, arrLen)
			e.emitIndent(indent + 1)
			fmt.Fprintf(e.b, "kora_v%d = (%s){ .data = kora_sp->data + (size_t)kora_v%d, .len = (size_t)kora_v%d - (size_t)kora_v%d };\n",
				s.Target, sliceCType, startT, endT, startT)
		} else {
			e.emitIndent(indent + 1)
			fmt.Fprintf(e.b, "kora_v%d = (%s){ .data = kora_sp->data, .len = (size_t)%d };\n",
				s.Target, sliceCType, arrLen)
		}
		e.emitIndent(indent)
		e.b.WriteString("}\n")

	case ir.OpSliceFromSlice:
		sliceCType := cType(s.Value.Type)
		if s.Value.HasBounds {
			startT := s.Value.Args[0]
			endT := s.Value.Args[1]
			e.emitIndent(indent)
			fmt.Fprintf(e.b, "kora_check_slice(kora_v%d, kora_v%d, kora_v%d.len);\n", startT, endT, s.Value.Left)
			e.emitIndent(indent)
			fmt.Fprintf(e.b, "kora_v%d = (%s){ .data = kora_v%d.data + (size_t)kora_v%d, .len = (size_t)kora_v%d - (size_t)kora_v%d };\n",
				s.Target, sliceCType, s.Value.Left, startT, endT, startT)
		} else {
			e.emitIndent(indent)
			fmt.Fprintf(e.b, "kora_v%d = kora_v%d;\n", s.Target, s.Value.Left)
		}

	default:
		e.emitIndent(indent)
		fmt.Fprintf(e.b, "kora_v%d = ", s.Target)
		e.emitValue(s.Value)
		e.b.WriteString(";\n")
	}
}

func (e *emitter) formatPlace(p ir.Place) (string, *types.Type) {
	cur := fmt.Sprintf("kora_v%d", p.Root)
	curType := e.tempTypes[p.Root]
	if curType == nil {
		panic(fmt.Sprintf("c11: unknown temp type for place root %d", p.Root))
	}
	for _, step := range p.Steps {
		switch step.Kind {
		case ir.StepField:
			if curType.Kind != types.Struct {
				panic(fmt.Sprintf("c11: field projection %q on non-struct type %s", step.Field, curType))
			}
			def, ok := e.registry.LookupStruct(curType.Name)
			if !ok {
				panic(fmt.Sprintf("c11: unknown struct %q", curType.Name))
			}
			f, ok := def.Field(step.Field)
			if !ok {
				panic(fmt.Sprintf("c11: unknown field %q on struct %q", step.Field, curType.Name))
			}
			cur = fmt.Sprintf("%s.f_%s", cur, step.Field)
			curType = f.Type

		case ir.StepIndex:
			switch curType.Kind {
			case types.Array:
				cur = fmt.Sprintf("%s.data[kora_check_index(kora_v%d, (size_t)%d)]", cur, step.Index, curType.Len)
				curType = curType.Elem
			case types.Slice:
				cur = fmt.Sprintf("%s.data[kora_check_index(kora_v%d, %s.len)]", cur, step.Index, cur)
				curType = curType.Elem
			default:
				panic(fmt.Sprintf("c11: index projection on non-array/slice type %s", curType))
			}

		default:
			panic(fmt.Sprintf("c11: unsupported place step kind %v", step.Kind))
		}
	}
	return cur, curType
}

func (e *emitter) emitValue(v ir.Value) {
	switch v.Op {
	case ir.OpConstInt:
		e.b.WriteString(formatInt(v))

	case ir.OpConstFloat:
		if v.Type != nil && v.Type.Kind == types.F32 {
			e.b.WriteString(formatFloat32(float32(v.FloatVal)))
		} else {
			e.b.WriteString(formatFloat64(v.FloatVal))
		}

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
		if v.Type.IsInt() {
			fmt.Fprintf(e.b, "kora_%s_add(kora_v%d, kora_v%d)", v.Type.Kind.String(), v.Left, v.Right)
		} else {
			fmt.Fprintf(e.b, "(kora_v%d + kora_v%d)", v.Left, v.Right)
		}

	case ir.OpSub:
		if v.Type.IsInt() {
			fmt.Fprintf(e.b, "kora_%s_sub(kora_v%d, kora_v%d)", v.Type.Kind.String(), v.Left, v.Right)
		} else {
			fmt.Fprintf(e.b, "(kora_v%d - kora_v%d)", v.Left, v.Right)
		}

	case ir.OpMul:
		if v.Type.IsInt() {
			fmt.Fprintf(e.b, "kora_%s_mul(kora_v%d, kora_v%d)", v.Type.Kind.String(), v.Left, v.Right)
		} else {
			fmt.Fprintf(e.b, "(kora_v%d * kora_v%d)", v.Left, v.Right)
		}

	case ir.OpDiv:
		if v.Type.IsInt() {
			fmt.Fprintf(e.b, "kora_%s_div(kora_v%d, kora_v%d)", v.Type.Kind.String(), v.Left, v.Right)
		} else {
			fmt.Fprintf(e.b, "(kora_v%d / kora_v%d)", v.Left, v.Right)
		}

	case ir.OpMod:
		if v.Type.IsInt() {
			fmt.Fprintf(e.b, "kora_%s_mod(kora_v%d, kora_v%d)", v.Type.Kind.String(), v.Left, v.Right)
		} else {
			panic(fmt.Sprintf("c11: modulo unsupported for type %s", v.Type))
		}

	case ir.OpNeg:
		if v.Type.IsSignedInt() {
			fmt.Fprintf(e.b, "kora_%s_neg(kora_v%d)", v.Type.Kind.String(), v.Left)
		} else if v.Type.IsFloat() {
			fmt.Fprintf(e.b, "(-kora_v%d)", v.Left)
		} else {
			panic(fmt.Sprintf("c11: negation unsupported for type %s", v.Type))
		}

	case ir.OpNot:
		fmt.Fprintf(e.b, "(!kora_v%d)", v.Left)

	case ir.OpEq:
		lt := e.tempTypes[v.Left]
		if lt != nil && lt.Kind == types.Str {
			fmt.Fprintf(e.b, "kora_str_eq(kora_v%d, kora_v%d)", v.Left, v.Right)
		} else if lt != nil && lt.Kind == types.Enum {
			fmt.Fprintf(e.b, "(kora_v%d.tag == kora_v%d.tag)", v.Left, v.Right)
		} else {
			fmt.Fprintf(e.b, "(kora_v%d == kora_v%d)", v.Left, v.Right)
		}

	case ir.OpNe:
		lt := e.tempTypes[v.Left]
		if lt != nil && lt.Kind == types.Str {
			fmt.Fprintf(e.b, "!kora_str_eq(kora_v%d, kora_v%d)", v.Left, v.Right)
		} else if lt != nil && lt.Kind == types.Enum {
			fmt.Fprintf(e.b, "(kora_v%d.tag != kora_v%d.tag)", v.Left, v.Right)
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

	case ir.OpStructLit:
		fmt.Fprintf(e.b, "(%s){ ", cType(v.Type))
		for i, name := range v.FieldNames {
			if i > 0 {
				e.b.WriteString(", ")
			}
			fmt.Fprintf(e.b, ".f_%s = kora_v%d", name, v.Args[i])
		}
		e.b.WriteString(" }")

	case ir.OpArrayLit:
		fmt.Fprintf(e.b, "(%s){ .data = { ", cType(v.Type))
		for i, arg := range v.Args {
			if i > 0 {
				e.b.WriteString(", ")
			}
			fmt.Fprintf(e.b, "kora_v%d", arg)
		}
		e.b.WriteString(" } }")

	case ir.OpFieldGet:
		fmt.Fprintf(e.b, "kora_v%d.f_%s", v.Left, v.FieldName)

	case ir.OpIndexGet:
		lt := e.tempTypes[v.Left]
		if lt == nil {
			panic(fmt.Sprintf("c11: unknown temp type for index target %d", v.Left))
		}
		switch lt.Kind {
		case types.Array:
			fmt.Fprintf(e.b, "kora_v%d.data[kora_check_index(kora_v%d, (size_t)%d)]", v.Left, v.Right, lt.Len)
		case types.Slice:
			fmt.Fprintf(e.b, "kora_v%d.data[kora_check_index(kora_v%d, kora_v%d.len)]", v.Left, v.Right, v.Left)
		default:
			panic(fmt.Sprintf("c11: OpIndexGet on non-array/slice type %s", lt))
		}

	case ir.OpLen:
		lt := e.tempTypes[v.Left]
		if lt == nil {
			panic(fmt.Sprintf("c11: unknown temp type for len target %d", v.Left))
		}
		switch lt.Kind {
		case types.Array:
			fmt.Fprintf(e.b, "((int64_t)%d)", lt.Len)
		case types.Slice:
			fmt.Fprintf(e.b, "((int64_t)(kora_v%d.len))", v.Left)
		default:
			panic(fmt.Sprintf("c11: OpLen on non-array/slice type %s", lt))
		}

	case ir.OpEnumLit:
		def, ok := e.registry.LookupEnum(v.Type.Name)
		if !ok {
			panic(fmt.Sprintf("c11: unknown enum %q", v.Type.Name))
		}
		if def.IsUnitOnly() || !v.HasPayload {
			fmt.Fprintf(e.b, "(%s){ .tag = %d }", cType(v.Type), v.Tag)
		} else {
			fmt.Fprintf(e.b, "(%s){ .tag = %d, .data = { .v_%d = kora_v%d } }", cType(v.Type), v.Tag, v.Tag, v.Left)
		}

	case ir.OpResultOk:
		fmt.Fprintf(e.b, "(%s){ .tag = 0, .data = { .ok = kora_v%d } }", cType(v.Type), v.Left)

	case ir.OpResultErr:
		fmt.Fprintf(e.b, "(%s){ .tag = 1, .data = { .err = kora_v%d } }", cType(v.Type), v.Left)

	case ir.OpTag:
		fmt.Fprintf(e.b, "kora_v%d.tag", v.Left)

	case ir.OpPayload:
		lt := e.tempTypes[v.Left]
		if lt == nil {
			panic(fmt.Sprintf("c11: unknown temp type for payload target %d", v.Left))
		}
		switch lt.Kind {
		case types.Result:
			if v.Tag == 0 {
				fmt.Fprintf(e.b, "kora_v%d.data.ok", v.Left)
			} else {
				fmt.Fprintf(e.b, "kora_v%d.data.err", v.Left)
			}
		case types.Enum:
			fmt.Fprintf(e.b, "kora_v%d.data.v_%d", v.Left, v.Tag)
		default:
			panic(fmt.Sprintf("c11: OpPayload on non-enum/Result type %s", lt))
		}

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
	if v.SrcType.Equal(v.Type) {
		fmt.Fprintf(e.b, "kora_v%d", v.Left)
		return
	}
	src := v.SrcType
	dst := v.Type
	switch {
	case src.IsInt() && dst.IsInt():
		if src.IsSignedInt() == dst.IsSignedInt() && dst.IntBitWidth() >= src.IntBitWidth() {
			fmt.Fprintf(e.b, "(%s)(kora_v%d)", cType(dst), v.Left)
		} else if src.IsSignedInt() {
			fmt.Fprintf(e.b, "kora_i64_to_%s((int64_t)(kora_v%d))", dst.Kind.String(), v.Left)
		} else {
			fmt.Fprintf(e.b, "kora_u64_to_%s((uint64_t)(kora_v%d))", dst.Kind.String(), v.Left)
		}
	case src.IsFloat() && dst.IsInt():
		fmt.Fprintf(e.b, "kora_f64_to_%s((double)(kora_v%d))", dst.Kind.String(), v.Left)
	case src.IsInt() && dst.IsFloat():
		fmt.Fprintf(e.b, "(%s)(kora_v%d)", cType(dst), v.Left)
	case src.IsFloat() && dst.IsFloat():
		fmt.Fprintf(e.b, "(%s)(kora_v%d)", cType(dst), v.Left)
	default:
		panic(fmt.Sprintf("c11: unsupported cast from %s to %s", src, dst))
	}
}

func (e *emitter) emitPrint(prefix string, args []ir.TempID) {
	if len(args) != 1 {
		panic(fmt.Sprintf("c11: %s expects 1 argument, got %d", prefix, len(args)))
	}
	arg := args[0]
	typ := e.tempTypes[arg]
	if typ == nil {
		panic(fmt.Sprintf("c11: unknown %s argument type for temp %d", prefix, arg))
	}
	switch typ.Kind {
	case types.I8, types.I16, types.I32:
		fmt.Fprintf(e.b, "%si64((int64_t)kora_v%d)", prefix, arg)
	case types.I64:
		fmt.Fprintf(e.b, "%si64(kora_v%d)", prefix, arg)
	case types.U8, types.U16, types.U32:
		fmt.Fprintf(e.b, "%su64((uint64_t)kora_v%d)", prefix, arg)
	case types.U64:
		fmt.Fprintf(e.b, "%su64(kora_v%d)", prefix, arg)
	case types.F32:
		fmt.Fprintf(e.b, "%sf32(kora_v%d)", prefix, arg)
	case types.F64:
		fmt.Fprintf(e.b, "%sf64(kora_v%d)", prefix, arg)
	case types.Bool:
		fmt.Fprintf(e.b, "%sbool(kora_v%d)", prefix, arg)
	case types.Str:
		fmt.Fprintf(e.b, "%sstr(kora_v%d)", prefix, arg)
	default:
		panic(fmt.Sprintf("c11: unsupported %s argument type %s", prefix, typ))
	}
}

func cType(t *types.Type) string {
	if t == nil {
		panic("c11: nil type")
	}
	switch t.Kind {
	case types.Void:
		return "void"
	case types.I8:
		return "int8_t"
	case types.I16:
		return "int16_t"
	case types.I32:
		return "int32_t"
	case types.I64:
		return "int64_t"
	case types.U8:
		return "uint8_t"
	case types.U16:
		return "uint16_t"
	case types.U32:
		return "uint32_t"
	case types.U64:
		return "uint64_t"
	case types.F32:
		return "float"
	case types.F64:
		return "double"
	case types.Bool:
		return "bool"
	case types.Str:
		return "kora_str"
	case types.Struct, types.Enum, types.Array, types.Slice:
		return "kora_" + t.Key()
	case types.Result:
		okKey := t.Ok.Key()
		errKey := t.Err.Key()
		return "kora_result_" + strconv.Itoa(len(okKey)) + "_" + okKey + "_" + errKey
	default:
		panic(fmt.Sprintf("c11: unsupported type %s", t))
	}
}

func cZero(t *types.Type) string {
	if t == nil {
		panic("c11: cannot zero-initialize nil type")
	}
	switch t.Kind {
	case types.I8, types.I16, types.I32, types.I64,
		types.U8, types.U16, types.U32, types.U64:
		return "0"
	case types.F32:
		return "0.0f"
	case types.F64:
		return "0.0"
	case types.Bool:
		return "false"
	case types.Str:
		return `{ "", 0 }`
	case types.Struct, types.Array, types.Slice, types.Enum, types.Result:
		return "{0}"
	default:
		panic(fmt.Sprintf("c11: cannot zero-initialize type %s", t))
	}
}

func formatInt(v ir.Value) string {
	if v.Type == nil {
		return formatInt64(v.IntVal)
	}
	switch v.Type.Kind {
	case types.I8:
		return fmt.Sprintf("((int8_t)%d)", v.IntVal)
	case types.I16:
		return fmt.Sprintf("((int16_t)%d)", v.IntVal)
	case types.I32:
		if v.IntVal == math.MinInt32 {
			return "((int32_t)(-2147483647L - 1L))"
		}
		return fmt.Sprintf("((int32_t)%d)", v.IntVal)
	case types.I64:
		return formatInt64(v.IntVal)
	case types.U8:
		return fmt.Sprintf("((uint8_t)%dU)", v.UintVal)
	case types.U16:
		return fmt.Sprintf("((uint16_t)%dU)", v.UintVal)
	case types.U32:
		return fmt.Sprintf("((uint32_t)%dU)", v.UintVal)
	case types.U64:
		return strconv.FormatUint(v.UintVal, 10) + "ULL"
	default:
		return formatInt64(v.IntVal)
	}
}

func formatInt64(v int64) string {
	if v == math.MinInt64 {
		return "(-9223372036854775807LL - 1LL)"
	}
	return strconv.FormatInt(v, 10) + "LL"
}

func formatFloat32(v float32) string {
	f64 := float64(v)
	switch {
	case math.IsNaN(f64):
		return "NAN"
	case math.IsInf(f64, 1):
		return "INFINITY"
	case math.IsInf(f64, -1):
		return "(-INFINITY)"
	case v == 0 && math.Signbit(f64):
		return "-0.0f"
	}
	s := strconv.FormatFloat(f64, 'g', -1, 32)
	if !strings.ContainsAny(s, ".eE") {
		s += ".0"
	}
	return s + "f"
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
