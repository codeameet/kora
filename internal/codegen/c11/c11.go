// Package c11 emits pure portable ISO C11 code from Kora's typed IR.
package c11

import (
	_ "embed"
	"fmt"
	"math"
	"regexp"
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
// declarations, recursive drop helpers, forward function declarations,
// function definitions, #line directives, and a C main entry point.
func Emit(mod *ir.Module, sourceFile string) string {
	var body strings.Builder
	if mod != nil {
		e := &emitter{
			b:            &body,
			sourceFile:   sourceFile,
			registry:     mod.Registry,
			emittedTypes: make(map[string]bool),
			fwdDeclared:  make(map[string]bool),
			visiting:     make(map[string]bool),
			dropSeen:     make(map[string]bool),
		}

		// Emit composite type declarations (forward-declaring named structs and
		// payload enums so recursive types like `struct Node { kids: List<Node> }`
		// compile cleanly in ISO C11).
		e.emitModuleTypes(mod)
		if len(e.emittedTypes) > 0 {
			body.WriteByte('\n')
		}

		// Emit unmangled C11 forward declarations for extern functions after types.
		hasExtern := false
		for _, ext := range mod.Externs {
			if ext == nil {
				continue
			}
			e.emitExternDecl(ext)
			hasExtern = true
		}
		if hasExtern {
			body.WriteByte('\n')
		}

		// Emit recursive drop helpers for owning composite types used by the module.
		e.collectModuleDrops(mod)
		e.emitModuleDrops()

		// Emit optional Kora v1.1 practical stdlib helpers.
		e.emitStdlibHelpers(mod)

		// Forward declarations for all Kora functions.
		for _, fn := range mod.Funcs {
			if fn == nil {
				continue
			}
			e.emitSignature(fn)
			body.WriteString(";\n")
		}
		if len(mod.Funcs) > 0 {
			body.WriteByte('\n')
		}

		// Emit spawn trampoline helpers for any functions launched via `spawn`.
		if mod.UsesThreads {
			e.emitSpawnHelpers(mod)
		}

		// Function definitions.
		hasMain := false
		for _, fn := range mod.Funcs {
			if fn == nil {
				continue
			}
			if fn.Name == "main" {
				hasMain = true
			}
			e.emitFunc(fn)
			body.WriteByte('\n')
		}

		// Hosted entry point (omitted in freestanding builds or library modules without main).
		if hasMain {
			body.WriteString("#ifndef KORA_FREESTANDING\n")
			if mod.UsesArgs {
				body.WriteString("int main(int argc, char **argv) {\n")
				body.WriteString("    kora_argc = argc;\n")
				body.WriteString("    kora_argv = argv;\n")
				body.WriteString("    kora_fn_main();\n")
				body.WriteString("    return 0;\n")
				body.WriteString("}\n")
			} else {
				body.WriteString("int main(void) {\n")
				body.WriteString("    kora_fn_main();\n")
				body.WriteString("    return 0;\n")
				body.WriteString("}\n")
			}
			body.WriteString("#endif\n")
		}
	}

	bodyStr := body.String()
	var b strings.Builder
	if mod != nil && mod.Freestanding {
		b.WriteString("#ifndef KORA_FREESTANDING\n")
		b.WriteString("#define KORA_FREESTANDING 1\n")
		b.WriteString("#endif\n")
	}
	if mod != nil && mod.UsesAlloc {
		b.WriteString("#define KORA_USE_ALLOC 1\n")
	}
	if mod != nil && mod.UsesThreads {
		b.WriteString("#define KORA_USE_THREADS 1\n")
	}
	// Preserve `static inline` linkage so linking multiple freestanding Kora .o
	// files produces zero duplicate kora_* symbols, while emitting only the
	// transitive closure of helpers referenced by bodyStr so Clang/GCC stay
	// completely clean under -std=c11 -Wall -Wextra -Werror with zero extensions.
	b.WriteString(filterRuntimeHeader(RuntimeHeader, bodyStr))
	if bodyStr != "" {
		b.WriteByte('\n')
		b.WriteString(bodyStr)
	}
	return b.String()
}

var (
	reKoraIdent   = regexp.MustCompile(`\bkora_[A-Za-z0-9_]+\b`)
	reInlineStart = regexp.MustCompile(`^static inline .*\b(kora_[A-Za-z0-9_]+)\s*\(`)
)

type rtChunk struct {
	name   string // non-empty for static inline helper definitions
	text   string
	refs   []string
	isFunc bool
}

func parseRuntimeChunks(hdr string) []rtChunk {
	lines := strings.SplitAfter(hdr, "\n")
	var chunks []rtChunk
	var rawBuf strings.Builder
	flushRaw := func() {
		if rawBuf.Len() > 0 {
			chunks = append(chunks, rtChunk{text: rawBuf.String()})
			rawBuf.Reset()
		}
	}

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		m := reInlineStart.FindStringSubmatch(line)
		if m == nil {
			rawBuf.WriteString(line)
			continue
		}
		flushRaw()
		name := m[1]
		var fnBuf strings.Builder
		fnBuf.WriteString(line)
		// Single-line helper closes on the same line; multi-line helper closes at column-0 `}`.
		if !strings.Contains(line, "}") {
			for i+1 < len(lines) {
				i++
				fnBuf.WriteString(lines[i])
				trimmed := strings.TrimRight(lines[i], "\r\n")
				if trimmed == "}" {
					break
				}
			}
		}
		fnText := fnBuf.String()
		var refs []string
		for _, id := range reKoraIdent.FindAllString(fnText, -1) {
			if id != name {
				refs = append(refs, id)
			}
		}
		chunks = append(chunks, rtChunk{
			name:   name,
			text:   fnText,
			refs:   refs,
			isFunc: true,
		})
	}
	flushRaw()
	return chunks
}

func stripLineDirectivesAndStrings(src string) string {
	var out strings.Builder
	out.Grow(len(src))
	atLineStart := true
	for i := 0; i < len(src); {
		ch := src[i]
		if atLineStart && ch == '#' && strings.HasPrefix(src[i:], "#line ") {
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		if ch == '"' {
			i++
			for i < len(src) {
				if src[i] == '\\' && i+1 < len(src) {
					i += 2
					continue
				}
				if src[i] == '"' {
					i++
					break
				}
				if src[i] == '\n' {
					out.WriteByte('\n')
					atLineStart = true
				}
				i++
			}
			continue
		}
		out.WriteByte(ch)
		atLineStart = (ch == '\n')
		i++
	}
	return out.String()
}

func filterRuntimeHeader(hdr, body string) string {
	chunks := parseRuntimeChunks(hdr)
	refsByName := make(map[string][]string)
	for _, ch := range chunks {
		if ch.isFunc && len(ch.refs) > 0 {
			refsByName[ch.name] = append(refsByName[ch.name], ch.refs...)
		}
	}

	used := make(map[string]bool)
	var queue []string
	enqueue := func(id string) {
		if !used[id] {
			used[id] = true
			queue = append(queue, id)
		}
	}
	for _, id := range reKoraIdent.FindAllString(stripLineDirectivesAndStrings(body), -1) {
		enqueue(id)
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, ref := range refsByName[cur] {
			enqueue(ref)
		}
	}

	var out strings.Builder
	out.Grow(len(hdr))
	for _, ch := range chunks {
		if !ch.isFunc || used[ch.name] {
			out.WriteString(ch.text)
		}
	}
	return out.String()
}

type emitter struct {
	b             *strings.Builder
	sourceFile    string
	registry      *types.Registry
	emittedTypes  map[string]bool
	fwdDeclared   map[string]bool
	visiting      map[string]bool
	deferredTypes []*types.Type
	dropSeen      map[string]bool
	dropOrder     []*types.Type
	tempTypes     map[ir.TempID]*types.Type
	paramIsPtr    map[ir.TempID]bool
	hasAlive      map[ir.TempID]bool
}

func (e *emitter) isOwning(t *types.Type) bool {
	if e.registry != nil {
		return e.registry.IsOwning(t)
	}
	var reg *types.Registry
	return reg.IsOwning(t)
}

func (e *emitter) tempExpr(id ir.TempID) string {
	if e.paramIsPtr[id] {
		return fmt.Sprintf("(*kora_v%d)", id)
	}
	return fmt.Sprintf("kora_v%d", id)
}

func (e *emitter) tempAddrExpr(id ir.TempID) string {
	if e.paramIsPtr[id] {
		return fmt.Sprintf("kora_v%d", id)
	}
	return fmt.Sprintf("&kora_v%d", id)
}

func (e *emitter) emitModuleTypes(mod *ir.Module) {
	var decls []types.TypeDecl
	if mod.Registry != nil {
		var ok bool
		decls, ok = mod.Registry.TopoOrder()
		if !ok {
			panic("c11: cannot emit cyclic by-value type definitions")
		}
		// Forward-declare all named structs and payload enums so List<T>/Slice<T>
		// can reference them by pointer before their full definitions appear.
		for _, d := range decls {
			switch d.Kind {
			case types.Struct:
				e.ensureForwardDecl(types.NewStruct(d.Struct.Name))
			case types.Enum:
				if !d.Enum.IsUnitOnly() {
					e.ensureForwardDecl(types.NewEnum(d.Enum.Name))
				}
			}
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
	for _, ext := range mod.Externs {
		if ext == nil {
			continue
		}
		e.emitTypeDecl(ext.Return)
		for _, pt := range ext.Params {
			e.emitTypeDecl(pt)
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
	for len(e.deferredTypes) > 0 {
		t := e.deferredTypes[0]
		e.deferredTypes = e.deferredTypes[1:]
		e.emitTypeDecl(t)
	}
}

func (e *emitter) ensureForwardDecl(t *types.Type) {
	if t == nil {
		return
	}
	switch t.Kind {
	case types.Struct:
		key := t.Key()
		if !e.fwdDeclared[key] && !e.emittedTypes[key] {
			ct := cType(t)
			fmt.Fprintf(e.b, "typedef struct %s %s;\n", ct, ct)
			e.fwdDeclared[key] = true
		}
	case types.Enum:
		def, ok := e.registry.LookupEnum(t.Name)
		if !ok {
			panic(fmt.Sprintf("c11: unknown enum type %q", t.Name))
		}
		if def.IsUnitOnly() {
			e.emitTypeDecl(t)
			return
		}
		key := t.Key()
		if !e.fwdDeclared[key] && !e.emittedTypes[key] {
			ct := cType(t)
			fmt.Fprintf(e.b, "typedef struct %s %s;\n", ct, ct)
			e.fwdDeclared[key] = true
		}
	case types.Array, types.Slice, types.List, types.Deque, types.Map, types.Tensor, types.Task, types.Result:
		key := t.Key()
		if !e.fwdDeclared[key] && !e.emittedTypes[key] {
			ct := cType(t)
			fmt.Fprintf(e.b, "typedef struct %s %s;\n", ct, ct)
			e.fwdDeclared[key] = true
		}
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
		case *ir.DropStmt:
			e.emitTypeDecl(s.Type)
		case *ir.DropPlaceStmt:
			e.emitTypeDecl(s.Type)
		case *ir.ArenaScopeStmt:
			e.collectBlockTypes(s.Body)
		}
	}
}

func (e *emitter) emitTypeDecl(t *types.Type) {
	if t == nil {
		return
	}
	switch t.Kind {
	case types.Struct, types.Enum, types.Array, types.Slice, types.List, types.Deque, types.Map, types.Tensor, types.Task, types.Result:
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

	ct := cType(t)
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
		if e.fwdDeclared[key] {
			fmt.Fprintf(e.b, "typedef struct %s {\n", ct)
		} else {
			e.b.WriteString("typedef struct {\n")
		}
		for _, f := range def.Fields {
			fmt.Fprintf(e.b, "    %s f_%s;\n", cType(f.Type), f.Name)
		}
		fmt.Fprintf(e.b, "} %s;\n", ct)

	case types.Enum:
		def, ok := e.registry.LookupEnum(t.Name)
		if !ok {
			panic(fmt.Sprintf("c11: unknown enum type %q", t.Name))
		}
		if def.IsUnitOnly() {
			fmt.Fprintf(e.b, "typedef struct { int32_t tag; } %s;\n", ct)
		} else {
			for _, v := range def.Variants {
				if v.Payload != nil {
					e.emitTypeDecl(v.Payload)
				}
			}
			if e.fwdDeclared[key] {
				fmt.Fprintf(e.b, "typedef struct %s {\n", ct)
			} else {
				e.b.WriteString("typedef struct {\n")
			}
			e.b.WriteString("    int32_t tag;\n")
			e.b.WriteString("    union {\n")
			for _, v := range def.Variants {
				if v.Payload != nil {
					fmt.Fprintf(e.b, "        %s v_%d;\n", cType(v.Payload), v.Tag)
				}
			}
			e.b.WriteString("    } data;\n")
			fmt.Fprintf(e.b, "} %s;\n", ct)
		}

	case types.Array:
		e.emitTypeDecl(t.Elem)
		if e.fwdDeclared[key] {
			fmt.Fprintf(e.b, "typedef struct %s { %s data[%d]; } %s;\n", ct, cType(t.Elem), t.Len, ct)
		} else {
			fmt.Fprintf(e.b, "typedef struct { %s data[%d]; } %s;\n", cType(t.Elem), t.Len, ct)
		}

	case types.Slice:
		e.ensureForwardDecl(t.Elem)
		e.deferredTypes = append(e.deferredTypes, t.Elem)
		if e.fwdDeclared[key] {
			fmt.Fprintf(e.b, "typedef struct %s { %s *data; size_t len; } %s;\n", ct, cType(t.Elem), ct)
		} else {
			fmt.Fprintf(e.b, "typedef struct { %s *data; size_t len; } %s;\n", cType(t.Elem), ct)
		}

	case types.Task:
		if e.fwdDeclared[key] {
			fmt.Fprintf(e.b, "typedef struct %s { void *state; kora_thread thread; void (*drop_fn)(void *); } %s;\n", ct, ct)
		} else {
			fmt.Fprintf(e.b, "typedef struct { void *state; kora_thread thread; void (*drop_fn)(void *); } %s;\n", ct)
		}

	case types.Deque:
		e.ensureForwardDecl(t.Elem)
		e.deferredTypes = append(e.deferredTypes, t.Elem)
		if e.fwdDeclared[key] {
			fmt.Fprintf(e.b, "typedef struct %s { %s *data; size_t head; size_t len; size_t cap; kora_arena *arena; } %s;\n", ct, cType(t.Elem), ct)
		} else {
			fmt.Fprintf(e.b, "typedef struct { %s *data; size_t head; size_t len; size_t cap; kora_arena *arena; } %s;\n", cType(t.Elem), ct)
		}

	case types.Map:
		e.emitTypeDecl(t.KeyType)
		e.emitTypeDecl(t.ValType)
		if e.fwdDeclared[key] {
			fmt.Fprintf(e.b, "typedef struct %s { uint8_t *states; %s *keys; %s *vals; size_t len; size_t tombstones; size_t cap; kora_arena *arena; } %s;\n", ct, cType(t.KeyType), cType(t.ValType), ct)
		} else {
			fmt.Fprintf(e.b, "typedef struct { uint8_t *states; %s *keys; %s *vals; size_t len; size_t tombstones; size_t cap; kora_arena *arena; } %s;\n", cType(t.KeyType), cType(t.ValType), ct)
		}

	case types.Tensor:
		e.emitTypeDecl(t.Elem)
		if e.fwdDeclared[key] {
			fmt.Fprintf(e.b, "typedef struct %s { %s *data; int64_t rows; int64_t cols; int64_t len; kora_arena *arena; } %s;\n", ct, cType(t.Elem), ct)
		} else {
			fmt.Fprintf(e.b, "typedef struct { %s *data; int64_t rows; int64_t cols; int64_t len; kora_arena *arena; } %s;\n", cType(t.Elem), ct)
		}
		e.emitTensorHelpers(t)

	case types.List:
		e.ensureForwardDecl(t.Elem)
		e.deferredTypes = append(e.deferredTypes, t.Elem)
		if e.fwdDeclared[key] {
			fmt.Fprintf(e.b, "typedef struct %s { %s *data; size_t len; size_t cap; kora_arena *arena; } %s;\n", ct, cType(t.Elem), ct)
		} else {
			fmt.Fprintf(e.b, "typedef struct { %s *data; size_t len; size_t cap; kora_arena *arena; } %s;\n", cType(t.Elem), ct)
		}

	case types.Result:
		e.emitTypeDecl(t.Ok)
		e.emitTypeDecl(t.Err)
		if e.fwdDeclared[key] {
			fmt.Fprintf(e.b, "typedef struct %s {\n", ct)
		} else {
			e.b.WriteString("typedef struct {\n")
		}
		e.b.WriteString("    int32_t tag;\n")
		e.b.WriteString("    union {\n")
		fmt.Fprintf(e.b, "        %s ok;\n", cType(t.Ok))
		fmt.Fprintf(e.b, "        %s err;\n", cType(t.Err))
		e.b.WriteString("    } data;\n")
		fmt.Fprintf(e.b, "} %s;\n", ct)
	}

	e.emittedTypes[key] = true
}

func dropFuncName(t *types.Type) string {
	switch t.Kind {
	case types.String:
		return "kora_drop_String"
	case types.Arena:
		return "kora_drop_Arena"
	default:
		return "kora_drop_" + t.Key()
	}
}

func (e *emitter) collectModuleDrops(mod *ir.Module) {
	for _, fn := range mod.Funcs {
		if fn == nil {
			continue
		}
		e.tempTypes = make(map[ir.TempID]*types.Type, len(fn.Params)+len(fn.Locals))
		for _, p := range fn.Params {
			e.tempTypes[p.ID] = p.Type
		}
		for _, loc := range fn.Locals {
			e.tempTypes[loc.ID] = loc.Type
		}
		e.collectBlockDrops(fn.Body)
	}
}

func (e *emitter) collectBlockDrops(blk *ir.Block) {
	if blk == nil {
		return
	}
	for _, stmt := range blk.Stmts {
		switch s := stmt.(type) {
		case *ir.Block:
			e.collectBlockDrops(s)
		case *ir.IfStmt:
			e.collectBlockDrops(s.Then)
			e.collectBlockDrops(s.Else)
		case *ir.WhileStmt:
			e.collectBlockDrops(s.CondBlock)
			e.collectBlockDrops(s.Body)
		case *ir.ArenaScopeStmt:
			e.collectBlockDrops(s.Body)
		case *ir.DropStmt:
			e.registerDropType(s.Type)
		case *ir.DropPlaceStmt:
			e.registerDropType(s.Type)
		case *ir.CallStmt:
			if s.Value.Op == ir.OpListClear || s.Value.Op == ir.OpListPop {
				if s.Value.HasPlace {
					pt := e.resolvePlaceType(s.Value.SrcPlace)
					if pt != nil && pt.Kind == types.List && e.isOwning(pt.Elem) {
						e.registerDropType(pt.Elem)
					}
				}
			}
		case *ir.AssignStmt:
			if s.Value.Op == ir.OpListClear {
				if s.Value.HasPlace {
					pt := e.resolvePlaceType(s.Value.SrcPlace)
					if pt != nil && pt.Kind == types.List && e.isOwning(pt.Elem) {
						e.registerDropType(pt.Elem)
					}
				}
			}
		}
	}
}

func (e *emitter) resolvePlaceType(p ir.Place) *types.Type {
	curType := e.tempTypes[p.Root]
	if curType == nil {
		return nil
	}
	for _, step := range p.Steps {
		switch step.Kind {
		case ir.StepField:
			if curType.Kind != types.Struct {
				return nil
			}
			def, ok := e.registry.LookupStruct(curType.Name)
			if !ok {
				return nil
			}
			f, ok := def.Field(step.Field)
			if !ok {
				return nil
			}
			curType = f.Type
		case ir.StepIndex:
			if curType.Kind == types.Array || curType.Kind == types.Slice || curType.Kind == types.List {
				curType = curType.Elem
			} else {
				return nil
			}
		default:
			return nil
		}
	}
	return curType
}

func (e *emitter) registerDropType(t *types.Type) {
	if t == nil || !e.isOwning(t) {
		return
	}
	// kora_drop_String and kora_drop_Arena are already defined in kora_rt.h.
	if t.Kind == types.String || t.Kind == types.Arena {
		return
	}
	key := t.Key()
	if e.dropSeen[key] {
		return
	}
	e.dropSeen[key] = true
	e.dropOrder = append(e.dropOrder, t)

	switch t.Kind {
	case types.Task:
		// Task drop_fn only frees the control block; no nested element drop needed for Copy T.
	case types.List, types.Deque:
		if e.isOwning(t.Elem) {
			e.registerDropType(t.Elem)
		}
	case types.Map:
	case types.Array:
		if e.isOwning(t.Elem) {
			e.registerDropType(t.Elem)
		}
	case types.Struct:
		def, ok := e.registry.LookupStruct(t.Name)
		if !ok {
			panic(fmt.Sprintf("c11: unknown struct %q for drop", t.Name))
		}
		for _, f := range def.Fields {
			if e.isOwning(f.Type) {
				e.registerDropType(f.Type)
			}
		}
	case types.Enum:
		def, ok := e.registry.LookupEnum(t.Name)
		if !ok {
			panic(fmt.Sprintf("c11: unknown enum %q for drop", t.Name))
		}
		for _, v := range def.Variants {
			if v.Payload != nil && e.isOwning(v.Payload) {
				e.registerDropType(v.Payload)
			}
		}
	case types.Result:
		if e.isOwning(t.Ok) {
			e.registerDropType(t.Ok)
		}
		if e.isOwning(t.Err) {
			e.registerDropType(t.Err)
		}
	}
}

func (e *emitter) emitModuleDrops() {
	if len(e.dropOrder) == 0 {
		return
	}
	for _, t := range e.dropOrder {
		fmt.Fprintf(e.b, "static void %s(%s *p);\n", dropFuncName(t), cType(t))
	}
	e.b.WriteByte('\n')
	for _, t := range e.dropOrder {
		e.emitDropFunc(t)
		e.b.WriteByte('\n')
	}
}

func (e *emitter) emitDropFunc(t *types.Type) {
	fmt.Fprintf(e.b, "static void %s(%s *p) {\n", dropFuncName(t), cType(t))
	switch t.Kind {
	case types.Task:
		e.b.WriteString("    if (p->state != NULL) {\n")
		e.b.WriteString("        kora_thread_join(p->thread);\n")
		e.b.WriteString("        if (p->drop_fn != NULL) { p->drop_fn(p->state); }\n")
		e.b.WriteString("        p->state = NULL;\n")
		e.b.WriteString("    }\n")

	case types.Tensor:
		e.b.WriteString("    if (p->data != NULL && p->arena == NULL) {\n")
		e.b.WriteString("        kora_free(p->data);\n")
		e.b.WriteString("    }\n")
		e.b.WriteString("    p->data = NULL;\n")
		e.b.WriteString("    p->rows = 0;\n")
		e.b.WriteString("    p->cols = 0;\n")
		e.b.WriteString("    p->len = 0;\n")
		e.b.WriteString("    p->arena = NULL;\n")

	case types.Deque:
		e.b.WriteString("    if (p->data != NULL) {\n")
		if e.isOwning(t.Elem) {
			e.b.WriteString("        for (size_t i = 0; i < p->len; i++) {\n")
			e.b.WriteString("            size_t idx = (p->head + i) % p->cap;\n")
			fmt.Fprintf(e.b, "            %s(&p->data[idx]);\n", dropFuncName(t.Elem))
			e.b.WriteString("        }\n")
		}
		e.b.WriteString("        if (p->arena == NULL) {\n")
		e.b.WriteString("            kora_free(p->data);\n")
		e.b.WriteString("        }\n")
		e.b.WriteString("    }\n")
		e.b.WriteString("    p->data = NULL;\n")
		e.b.WriteString("    p->head = 0;\n")
		e.b.WriteString("    p->len = 0;\n")
		e.b.WriteString("    p->cap = 0;\n")
		e.b.WriteString("    p->arena = NULL;\n")

	case types.Map:
		e.b.WriteString("    if (p->states != NULL) {\n")
		if t.KeyType.Kind == types.Str {
			e.b.WriteString("        if (p->arena == NULL) {\n")
			e.b.WriteString("            for (size_t i = 0; i < p->cap; i++) {\n")
			e.b.WriteString("                if (p->states[i] == 1 && p->keys[i].data != NULL) {\n")
			e.b.WriteString("                    kora_free((void *)p->keys[i].data);\n")
			e.b.WriteString("                }\n")
			e.b.WriteString("            }\n")
			e.b.WriteString("        }\n")
		}
		e.b.WriteString("        if (p->arena == NULL) {\n")
		e.b.WriteString("            kora_free(p->states);\n")
		e.b.WriteString("            kora_free(p->keys);\n")
		e.b.WriteString("            kora_free(p->vals);\n")
		e.b.WriteString("        }\n")
		e.b.WriteString("    }\n")
		e.b.WriteString("    p->states = NULL;\n")
		e.b.WriteString("    p->keys = NULL;\n")
		e.b.WriteString("    p->vals = NULL;\n")
		e.b.WriteString("    p->len = 0;\n")
		e.b.WriteString("    p->tombstones = 0;\n")
		e.b.WriteString("    p->cap = 0;\n")
		e.b.WriteString("    p->arena = NULL;\n")

	case types.List:
		e.b.WriteString("    if (p->data != NULL) {\n")
		if e.isOwning(t.Elem) {
			e.b.WriteString("        for (size_t i = 0; i < p->len; i++) {\n")
			fmt.Fprintf(e.b, "            %s(&p->data[i]);\n", dropFuncName(t.Elem))
			e.b.WriteString("        }\n")
		}
		e.b.WriteString("        if (p->arena == NULL) {\n")
		e.b.WriteString("            kora_free(p->data);\n")
		e.b.WriteString("        }\n")
		e.b.WriteString("    }\n")
		e.b.WriteString("    p->data = NULL;\n")
		e.b.WriteString("    p->len = 0;\n")
		e.b.WriteString("    p->cap = 0;\n")
		e.b.WriteString("    p->arena = NULL;\n")

	case types.Array:
		e.b.WriteString("    for (size_t i = 0; i < (size_t)")
		e.b.WriteString(strconv.Itoa(t.Len))
		e.b.WriteString("; i++) {\n")
		fmt.Fprintf(e.b, "        %s(&p->data[i]);\n", dropFuncName(t.Elem))
		e.b.WriteString("    }\n")

	case types.Struct:
		def, _ := e.registry.LookupStruct(t.Name)
		for _, f := range def.Fields {
			if e.isOwning(f.Type) {
				fmt.Fprintf(e.b, "    %s(&p->f_%s);\n", dropFuncName(f.Type), f.Name)
			}
		}

	case types.Enum:
		def, _ := e.registry.LookupEnum(t.Name)
		e.b.WriteString("    switch (p->tag) {\n")
		for _, v := range def.Variants {
			if v.Payload != nil && e.isOwning(v.Payload) {
				fmt.Fprintf(e.b, "    case %d:\n", v.Tag)
				fmt.Fprintf(e.b, "        %s(&p->data.v_%d);\n", dropFuncName(v.Payload), v.Tag)
				e.b.WriteString("        break;\n")
			}
		}
		e.b.WriteString("    default:\n")
		e.b.WriteString("        break;\n")
		e.b.WriteString("    }\n")

	case types.Result:
		e.b.WriteString("    switch (p->tag) {\n")
		if e.isOwning(t.Ok) {
			e.b.WriteString("    case 0:\n")
			fmt.Fprintf(e.b, "        %s(&p->data.ok);\n", dropFuncName(t.Ok))
			e.b.WriteString("        break;\n")
		}
		if e.isOwning(t.Err) {
			e.b.WriteString("    case 1:\n")
			fmt.Fprintf(e.b, "        %s(&p->data.err);\n", dropFuncName(t.Err))
			e.b.WriteString("        break;\n")
		}
		e.b.WriteString("    default:\n")
		e.b.WriteString("        break;\n")
		e.b.WriteString("    }\n")
	}
	e.b.WriteString("}\n")
}

func (e *emitter) emitParamDecl(p ir.Param) (string, bool) {
	ct := cType(p.Type)
	switch p.Mode {
	case ir.PassRead:
		if e.isOwning(p.Type) {
			return fmt.Sprintf("const %s *kora_v%d", ct, p.ID), true
		}
		return fmt.Sprintf("%s kora_v%d", ct, p.ID), false
	case ir.PassMut:
		if p.Type != nil && p.Type.Kind == types.Slice {
			return fmt.Sprintf("%s kora_v%d", ct, p.ID), false
		}
		return fmt.Sprintf("%s *kora_v%d", ct, p.ID), true
	case ir.PassTake:
		return fmt.Sprintf("%s kora_v%d", ct, p.ID), false
	default:
		panic(fmt.Sprintf("c11: unsupported pass mode %v", p.Mode))
	}
}

func (e *emitter) emitExternDecl(ext *ir.ExternFunc) {
	e.b.WriteString("extern ")
	e.b.WriteString(cType(ext.Return))
	e.b.WriteByte(' ')
	e.b.WriteString(ext.Name)
	e.b.WriteByte('(')
	if len(ext.Params) == 0 {
		e.b.WriteString("void")
	} else {
		for i, pt := range ext.Params {
			if i > 0 {
				e.b.WriteString(", ")
			}
			e.b.WriteString(cExternType(pt))
		}
	}
	e.b.WriteString(");\n")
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
			decl, _ := e.emitParamDecl(p)
			e.b.WriteString(decl)
		}
	}
	e.b.WriteByte(')')
}

func (e *emitter) emitFunc(fn *ir.Function) {
	e.tempTypes = make(map[ir.TempID]*types.Type, len(fn.Params)+len(fn.Locals))
	e.paramIsPtr = make(map[ir.TempID]bool, len(fn.Params))
	e.hasAlive = make(map[ir.TempID]bool, len(fn.Params)+len(fn.Locals))
	for _, p := range fn.Params {
		e.tempTypes[p.ID] = p.Type
		_, isPtr := e.emitParamDecl(p)
		if isPtr {
			e.paramIsPtr[p.ID] = true
		}
		if p.Mode == ir.PassTake && e.isOwning(p.Type) {
			e.hasAlive[p.ID] = true
		}
	}
	for _, loc := range fn.Locals {
		e.tempTypes[loc.ID] = loc.Type
		if loc.Owning {
			e.hasAlive[loc.ID] = true
		}
	}

	if fn.IsKernel {
		fmt.Fprintf(e.b, "/* @kernel: %s (pure compute, no_heap, auto-vectorized) */\n", fn.Name)
	}
	e.emitSignature(fn)
	e.b.WriteString(" {\n")

	// Alive flags for PassTake owning params start true.
	for _, p := range fn.Params {
		if e.hasAlive[p.ID] {
			fmt.Fprintf(e.b, "    bool kora_alive_%d = true;\n", p.ID)
		}
	}

	// Zero-initialize all locals (and owning alive flags starting false) at function top.
	for _, loc := range fn.Locals {
		fmt.Fprintf(e.b, "    %s kora_v%d = %s;\n", cType(loc.Type), loc.ID, cZero(loc.Type))
		if e.hasAlive[loc.ID] {
			fmt.Fprintf(e.b, "    bool kora_alive_%d = false;\n", loc.ID)
		}
	}

	// Suppress unused-parameter / unused-variable warnings under -Wall -Wextra -Werror.
	for _, p := range fn.Params {
		fmt.Fprintf(e.b, "    (void)kora_v%d;\n", p.ID)
		if e.hasAlive[p.ID] {
			fmt.Fprintf(e.b, "    (void)kora_alive_%d;\n", p.ID)
		}
	}
	for _, loc := range fn.Locals {
		fmt.Fprintf(e.b, "    (void)kora_v%d;\n", loc.ID)
		if e.hasAlive[loc.ID] {
			fmt.Fprintf(e.b, "    (void)kora_alive_%d;\n", loc.ID)
		}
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

	case *ir.ContractStmt:
		e.emitIndent(indent)
		e.b.WriteString("#ifndef KORA_NO_CONTRACTS\n")
		e.emitIndent(indent)
		fmt.Fprintf(e.b, "if (!(%s)) { kora_trap(%s); }\n", e.tempExpr(s.Cond), formatCString(s.Msg))
		e.emitIndent(indent)
		e.b.WriteString("#endif\n")

	case *ir.AssignPlaceStmt:
		placeExpr, _ := e.formatPlace(s.Target)
		e.emitIndent(indent)
		fmt.Fprintf(e.b, "%s = %s;\n", placeExpr, e.tempExpr(s.Value))

	case *ir.IfStmt:
		e.emitIndent(indent)
		fmt.Fprintf(e.b, "if (%s) {\n", e.tempExpr(s.Cond))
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
		fmt.Fprintf(e.b, "if (!%s) { break; }\n", e.tempExpr(s.Cond))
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
			fmt.Fprintf(e.b, "return %s;\n", e.tempExpr(s.Value))
		} else {
			e.b.WriteString("return;\n")
		}

	case *ir.CallStmt:
		e.emitCallStmt(s, indent)

	case *ir.DropStmt:
		e.emitIndent(indent)
		if e.hasAlive[s.Target] {
			fmt.Fprintf(e.b, "if (kora_alive_%d) { %s(&kora_v%d); kora_alive_%d = false; }\n",
				s.Target, dropFuncName(s.Type), s.Target, s.Target)
		} else {
			fmt.Fprintf(e.b, "%s(%s);\n", dropFuncName(s.Type), e.tempAddrExpr(s.Target))
		}

	case *ir.DropPlaceStmt:
		placeExpr, _ := e.formatPlace(s.Target)
		e.emitIndent(indent)
		fmt.Fprintf(e.b, "%s(&%s);\n", dropFuncName(s.Type), placeExpr)

	case *ir.MarkDeadStmt:
		if e.hasAlive[s.Target] {
			e.emitIndent(indent)
			fmt.Fprintf(e.b, "kora_alive_%d = false;\n", s.Target)
		}

	case *ir.ArenaScopeStmt:
		poolExpr, _ := e.formatPlace(s.Pool)
		e.emitIndent(indent)
		fmt.Fprintf(e.b, "kora_v%d = (uint64_t)((%s).used);\n", s.Watermark, poolExpr)
		e.emitBlockStmts(s.Body, indent)
		e.emitIndent(indent)
		fmt.Fprintf(e.b, "(%s).used = (size_t)kora_v%d;\n", poolExpr, s.Watermark)

	case *ir.ArenaRestoreStmt:
		poolExpr, _ := e.formatPlace(s.Pool)
		e.emitIndent(indent)
		fmt.Fprintf(e.b, "(%s).used = (size_t)kora_v%d;\n", poolExpr, s.Watermark)

	default:
		panic(fmt.Sprintf("c11: unsupported IR stmt %T", stmt))
	}
}

func (e *emitter) emitCallStmt(s *ir.CallStmt, indent int) {
	switch s.Value.Op {
	case ir.OpListPush:
		placeExpr, placeType := e.formatPlace(s.Value.SrcPlace)
		listCType := cType(placeType)
		elemCType := cType(placeType.Elem)
		e.emitIndent(indent)
		e.b.WriteString("{\n")
		e.emitIndent(indent + 1)
		fmt.Fprintf(e.b, "%s *kora_lp = &%s;\n", listCType, placeExpr)
		e.emitIndent(indent + 1)
		e.b.WriteString("if (kora_lp->len >= kora_lp->cap) {\n")
		e.emitIndent(indent + 2)
		e.b.WriteString("size_t kora_new_cap = (kora_lp->cap == 0) ? 4 : kora_checked_mul_size(kora_lp->cap, 2);\n")
		e.emitIndent(indent + 2)
		fmt.Fprintf(e.b, "size_t kora_bytes = kora_checked_mul_size(kora_new_cap, sizeof(%s));\n", elemCType)
		e.emitIndent(indent + 2)
		e.b.WriteString("if (kora_lp->arena != NULL) {\n")
		e.emitIndent(indent + 3)
		fmt.Fprintf(e.b, "%s *kora_nd = (%s *)kora_arena_alloc_bytes(kora_lp->arena, kora_bytes);\n", elemCType, elemCType)
		e.emitIndent(indent + 3)
		e.b.WriteString("if (kora_lp->data != NULL && kora_lp->len > 0) {\n")
		e.emitIndent(indent + 4)
		fmt.Fprintf(e.b, "kora_memcpy(kora_nd, kora_lp->data, kora_checked_mul_size(kora_lp->len, sizeof(%s)));\n", elemCType)
		e.emitIndent(indent + 3)
		e.b.WriteString("}\n")
		e.emitIndent(indent + 3)
		e.b.WriteString("kora_lp->data = kora_nd;\n")
		e.emitIndent(indent + 2)
		e.b.WriteString("} else {\n")
		e.emitIndent(indent + 3)
		fmt.Fprintf(e.b, "kora_lp->data = (%s *)kora_realloc(kora_lp->data, kora_bytes);\n", elemCType)
		e.emitIndent(indent + 2)
		e.b.WriteString("}\n")
		e.emitIndent(indent + 2)
		e.b.WriteString("kora_lp->cap = kora_new_cap;\n")
		e.emitIndent(indent + 1)
		e.b.WriteString("}\n")
		e.emitIndent(indent + 1)
		fmt.Fprintf(e.b, "kora_lp->data[kora_lp->len] = %s;\n", e.tempExpr(s.Value.Left))
		e.emitIndent(indent + 1)
		e.b.WriteString("kora_lp->len += 1;\n")
		e.emitIndent(indent)
		e.b.WriteString("}\n")

	case ir.OpDequePushBack, ir.OpDequePushFront:
		placeExpr, placeType := e.formatPlace(s.Value.SrcPlace)
		dCType := cType(placeType)
		elemCType := cType(placeType.Elem)
		e.emitIndent(indent)
		e.b.WriteString("{\n")
		e.emitIndent(indent + 1)
		fmt.Fprintf(e.b, "%s *kora_dp = &%s;\n", dCType, placeExpr)
		e.emitDequeGrow(elemCType, indent+1)
		if s.Value.Op == ir.OpDequePushBack {
			e.emitIndent(indent + 1)
			e.b.WriteString("size_t kora_di = (kora_dp->head + kora_dp->len) % kora_dp->cap;\n")
			e.emitIndent(indent + 1)
			fmt.Fprintf(e.b, "kora_dp->data[kora_di] = %s;\n", e.tempExpr(s.Value.Left))
		} else {
			e.emitIndent(indent + 1)
			e.b.WriteString("kora_dp->head = (kora_dp->head + kora_dp->cap - 1) % kora_dp->cap;\n")
			e.emitIndent(indent + 1)
			fmt.Fprintf(e.b, "kora_dp->data[kora_dp->head] = %s;\n", e.tempExpr(s.Value.Left))
		}
		e.emitIndent(indent + 1)
		e.b.WriteString("kora_dp->len += 1;\n")
		e.emitIndent(indent)
		e.b.WriteString("}\n")

	case ir.OpDequeClear:
		placeExpr, placeType := e.formatPlace(s.Value.SrcPlace)
		dCType := cType(placeType)
		e.emitIndent(indent)
		e.b.WriteString("{\n")
		e.emitIndent(indent + 1)
		fmt.Fprintf(e.b, "%s *kora_dp = &%s;\n", dCType, placeExpr)
		if e.isOwning(placeType.Elem) {
			e.emitIndent(indent + 1)
			e.b.WriteString("for (size_t kora_ci = 0; kora_ci < kora_dp->len; kora_ci++) {\n")
			e.emitIndent(indent + 2)
			e.b.WriteString("size_t kora_idx = (kora_dp->head + kora_ci) % kora_dp->cap;\n")
			e.emitIndent(indent + 2)
			fmt.Fprintf(e.b, "%s(&kora_dp->data[kora_idx]);\n", dropFuncName(placeType.Elem))
			e.emitIndent(indent + 1)
			e.b.WriteString("}\n")
		}
		e.emitIndent(indent + 1)
		e.b.WriteString("kora_dp->head = 0;\n")
		e.emitIndent(indent + 1)
		e.b.WriteString("kora_dp->len = 0;\n")
		e.emitIndent(indent)
		e.b.WriteString("}\n")

	case ir.OpDequePopBack, ir.OpDequePopFront:
		placeExpr, placeType := e.formatPlace(s.Value.SrcPlace)
		dCType := cType(placeType)
		e.emitIndent(indent)
		e.b.WriteString("{\n")
		e.emitIndent(indent + 1)
		fmt.Fprintf(e.b, "%s *kora_dp = &%s;\n", dCType, placeExpr)
		e.emitIndent(indent + 1)
		e.b.WriteString("if (kora_dp->len > 0) {\n")
		if s.Value.Op == ir.OpDequePopBack {
			e.emitIndent(indent + 2)
			e.b.WriteString("kora_dp->len -= 1;\n")
			e.emitIndent(indent + 2)
			e.b.WriteString("size_t kora_idx = (kora_dp->head + kora_dp->len) % kora_dp->cap;\n")
		} else {
			e.emitIndent(indent + 2)
			e.b.WriteString("size_t kora_idx = kora_dp->head;\n")
			e.emitIndent(indent + 2)
			e.b.WriteString("kora_dp->head = (kora_dp->head + 1) % kora_dp->cap;\n")
			e.emitIndent(indent + 2)
			e.b.WriteString("kora_dp->len -= 1;\n")
		}
		if e.isOwning(placeType.Elem) {
			e.emitIndent(indent + 2)
			fmt.Fprintf(e.b, "%s(&kora_dp->data[kora_idx]);\n", dropFuncName(placeType.Elem))
		} else {
			e.emitIndent(indent + 2)
			e.b.WriteString("(void)kora_idx;\n")
		}
		e.emitIndent(indent + 1)
		e.b.WriteString("}\n")
		e.emitIndent(indent)
		e.b.WriteString("}\n")

	case ir.OpMapSet:
		e.emitMapSet(s.Value, indent)

	case ir.OpMapClear:
		placeExpr, placeType := e.formatPlace(s.Value.SrcPlace)
		mCType := cType(placeType)
		e.emitIndent(indent)
		e.b.WriteString("{\n")
		e.emitIndent(indent + 1)
		fmt.Fprintf(e.b, "%s *kora_mp = &%s;\n", mCType, placeExpr)
		e.emitIndent(indent + 1)
		e.b.WriteString("if (kora_mp->states != NULL) {\n")
		if placeType.KeyType.Kind == types.Str {
			e.emitIndent(indent + 2)
			e.b.WriteString("if (kora_mp->arena == NULL) {\n")
			e.emitIndent(indent + 3)
			e.b.WriteString("for (size_t kora_ci = 0; kora_ci < kora_mp->cap; kora_ci++) {\n")
			e.emitIndent(indent + 4)
			e.b.WriteString("if (kora_mp->states[kora_ci] == 1 && kora_mp->keys[kora_ci].data != NULL) {\n")
			e.emitIndent(indent + 5)
			e.b.WriteString("kora_free((void *)kora_mp->keys[kora_ci].data);\n")
			e.emitIndent(indent + 4)
			e.b.WriteString("}\n")
			e.emitIndent(indent + 3)
			e.b.WriteString("}\n")
			e.emitIndent(indent + 2)
			e.b.WriteString("}\n")
		}
		e.emitIndent(indent + 2)
		e.b.WriteString("for (size_t kora_ci = 0; kora_ci < kora_mp->cap; kora_ci++) { kora_mp->states[kora_ci] = 0; }\n")
		e.emitIndent(indent + 1)
		e.b.WriteString("}\n")
		e.emitIndent(indent + 1)
		e.b.WriteString("kora_mp->len = 0;\n")
		e.emitIndent(indent + 1)
		e.b.WriteString("kora_mp->tombstones = 0;\n")
		e.emitIndent(indent)
		e.b.WriteString("}\n")

	case ir.OpTensorSet:
		placeExpr, placeType := e.formatPlace(s.Value.SrcPlace)
		pfx := tensorHelperPrefix(placeType)
		e.emitIndent(indent)
		fmt.Fprintf(e.b, "%s_set(&%s, %s, %s, %s);\n", pfx, placeExpr, e.tempExpr(s.Value.Args[0]), e.tempExpr(s.Value.Args[1]), e.tempExpr(s.Value.Args[2]))

	case ir.OpTensorFill:
		placeExpr, placeType := e.formatPlace(s.Value.SrcPlace)
		pfx := tensorHelperPrefix(placeType)
		e.emitIndent(indent)
		fmt.Fprintf(e.b, "%s_fill(&%s, %s);\n", pfx, placeExpr, e.tempExpr(s.Value.Left))

	case ir.OpMapRemove:
		e.emitMapRemove(s.Value, 0, false, indent)

	case ir.OpListClear:
		placeExpr, placeType := e.formatPlace(s.Value.SrcPlace)
		listCType := cType(placeType)
		e.emitIndent(indent)
		e.b.WriteString("{\n")
		e.emitIndent(indent + 1)
		fmt.Fprintf(e.b, "%s *kora_lp = &%s;\n", listCType, placeExpr)
		if e.isOwning(placeType.Elem) {
			e.emitIndent(indent + 1)
			e.b.WriteString("for (size_t kora_ci = 0; kora_ci < kora_lp->len; kora_ci++) {\n")
			e.emitIndent(indent + 2)
			fmt.Fprintf(e.b, "%s(&kora_lp->data[kora_ci]);\n", dropFuncName(placeType.Elem))
			e.emitIndent(indent + 1)
			e.b.WriteString("}\n")
		}
		e.emitIndent(indent + 1)
		e.b.WriteString("kora_lp->len = 0;\n")
		e.emitIndent(indent)
		e.b.WriteString("}\n")

	case ir.OpListPop:
		placeExpr, placeType := e.formatPlace(s.Value.SrcPlace)
		listCType := cType(placeType)
		e.emitIndent(indent)
		e.b.WriteString("{\n")
		e.emitIndent(indent + 1)
		fmt.Fprintf(e.b, "%s *kora_lp = &%s;\n", listCType, placeExpr)
		e.emitIndent(indent + 1)
		e.b.WriteString("if (kora_lp->len > 0) {\n")
		e.emitIndent(indent + 2)
		e.b.WriteString("kora_lp->len -= 1;\n")
		if e.isOwning(placeType.Elem) {
			e.emitIndent(indent + 2)
			fmt.Fprintf(e.b, "%s(&kora_lp->data[kora_lp->len]);\n", dropFuncName(placeType.Elem))
		}
		e.emitIndent(indent + 1)
		e.b.WriteString("}\n")
		e.emitIndent(indent)
		e.b.WriteString("}\n")

	case ir.OpStringPush:
		placeExpr, _ := e.formatPlace(s.Value.SrcPlace)
		e.emitIndent(indent)
		fmt.Fprintf(e.b, "kora_string_push_str(&%s, %s);\n", placeExpr, e.tempExpr(s.Value.Left))

	case ir.OpStringClear:
		placeExpr, _ := e.formatPlace(s.Value.SrcPlace)
		e.emitIndent(indent)
		fmt.Fprintf(e.b, "kora_string_clear(&%s);\n", placeExpr)

	case ir.OpArenaReset:
		placeExpr, _ := e.formatPlace(s.Value.SrcPlace)
		e.emitIndent(indent)
		fmt.Fprintf(e.b, "kora_arena_reset(&%s);\n", placeExpr)

	default:
		e.emitIndent(indent)
		if s.Value.Op == ir.OpCall && s.Value.Type != nil && s.Value.Type.Kind != types.Void {
			e.b.WriteString("(void)")
		}
		e.emitValue(s.Value)
		e.b.WriteString(";\n")
	}
}

func (e *emitter) emitAssign(s *ir.AssignStmt, indent int) {
	switch s.Value.Op {
	case ir.OpMove:
		if e.hasAlive[s.Value.Left] && s.Value.Left != s.Target {
			e.emitIndent(indent)
			fmt.Fprintf(e.b, "kora_alive_%d = false;\n", s.Value.Left)
		}
		e.emitIndent(indent)
		fmt.Fprintf(e.b, "kora_v%d = %s;\n", s.Target, e.tempExpr(s.Value.Left))
		if e.hasAlive[s.Target] {
			e.emitIndent(indent)
			fmt.Fprintf(e.b, "kora_alive_%d = true;\n", s.Target)
		}

	case ir.OpSpawn:
		calleeCType := "kora_fn_" + s.Value.Callee
		taskCType := cType(s.Value.Type)
		retType := s.Value.Type.Elem
		e.emitIndent(indent)
		e.b.WriteString("{\n")
		e.emitIndent(indent + 1)
		fmt.Fprintf(e.b, "kora_tstate_%s *kora_st = (kora_tstate_%s *)kora_alloc(sizeof(kora_tstate_%s));\n", calleeCType, calleeCType, calleeCType)
		if retType != nil && retType.Kind != types.Void {
			e.emitIndent(indent + 1)
			fmt.Fprintf(e.b, "kora_st->result = (%s)%s;\n", cType(retType), cZero(retType))
		}
		for i, arg := range s.Value.Args {
			e.emitIndent(indent + 1)
			fmt.Fprintf(e.b, "kora_st->a%d = %s;\n", i, e.tempExpr(arg))
		}
		e.emitIndent(indent + 1)
		fmt.Fprintf(e.b, "kora_thread kora_th = kora_thread_spawn(kora_ttramp_%s, kora_st);\n", calleeCType)
		e.emitIndent(indent + 1)
		fmt.Fprintf(e.b, "kora_v%d = (%s){ kora_st, kora_th, kora_tdrop_%s };\n", s.Target, taskCType, calleeCType)
		if e.hasAlive[s.Target] {
			e.emitIndent(indent + 1)
			fmt.Fprintf(e.b, "kora_alive_%d = true;\n", s.Target)
		}
		e.emitIndent(indent)
		e.b.WriteString("}\n")

	case ir.OpJoin:
		taskT := s.Value.Left
		taskType := e.tempTypes[taskT]
		retType := s.Value.Type
		e.emitIndent(indent)
		e.b.WriteString("{\n")
		if e.hasAlive[taskT] {
			e.emitIndent(indent + 1)
			fmt.Fprintf(e.b, "kora_alive_%d = false;\n", taskT)
		}
		e.emitIndent(indent + 1)
		fmt.Fprintf(e.b, "%s *kora_tp = &kora_v%d;\n", cType(taskType), taskT)
		e.emitIndent(indent + 1)
		e.b.WriteString("kora_thread_join(kora_tp->thread);\n")
		if retType != nil && retType.Kind != types.Void {
			e.emitIndent(indent + 1)
			fmt.Fprintf(e.b, "kora_v%d = *(%s *)kora_tp->state;\n", s.Target, cType(retType))
		}
		e.emitIndent(indent + 1)
		e.b.WriteString("if (kora_tp->drop_fn != NULL && kora_tp->state != NULL) { kora_tp->drop_fn(kora_tp->state); }\n")
		e.emitIndent(indent + 1)
		e.b.WriteString("kora_tp->state = NULL;\n")
		e.emitIndent(indent)
		e.b.WriteString("}\n")

	case ir.OpDequePopBack, ir.OpDequePopFront:
		placeExpr, placeType := e.formatPlace(s.Value.SrcPlace)
		dCType := cType(placeType)
		resCType := cType(s.Value.Type)
		e.emitIndent(indent)
		e.b.WriteString("{\n")
		e.emitIndent(indent + 1)
		fmt.Fprintf(e.b, "%s *kora_dp = &%s;\n", dCType, placeExpr)
		e.emitIndent(indent + 1)
		e.b.WriteString("if (kora_dp->len == 0) {\n")
		e.emitIndent(indent + 2)
		fmt.Fprintf(e.b, "kora_v%d = (%s){ .tag = 1, .data = { .err = (kora_str){ \"deque is empty\", (size_t)14 } } };\n", s.Target, resCType)
		e.emitIndent(indent + 1)
		e.b.WriteString("} else {\n")
		if s.Value.Op == ir.OpDequePopBack {
			e.emitIndent(indent + 2)
			e.b.WriteString("kora_dp->len -= 1;\n")
			e.emitIndent(indent + 2)
			e.b.WriteString("size_t kora_idx = (kora_dp->head + kora_dp->len) % kora_dp->cap;\n")
		} else {
			e.emitIndent(indent + 2)
			e.b.WriteString("size_t kora_idx = kora_dp->head;\n")
			e.emitIndent(indent + 2)
			e.b.WriteString("kora_dp->head = (kora_dp->head + 1) % kora_dp->cap;\n")
			e.emitIndent(indent + 2)
			e.b.WriteString("kora_dp->len -= 1;\n")
		}
		e.emitIndent(indent + 2)
		fmt.Fprintf(e.b, "kora_v%d = (%s){ .tag = 0, .data = { .ok = kora_dp->data[kora_idx] } };\n", s.Target, resCType)
		e.emitIndent(indent + 1)
		e.b.WriteString("}\n")
		e.emitIndent(indent)
		e.b.WriteString("}\n")

	case ir.OpMapGet:
		e.emitMapGet(s.Value, s.Target, indent)

	case ir.OpMapHas:
		e.emitMapHas(s.Value, s.Target, indent)

	case ir.OpTensorSet:
		placeExpr, placeType := e.formatPlace(s.Value.SrcPlace)
		pfx := tensorHelperPrefix(placeType)
		e.emitIndent(indent)
		fmt.Fprintf(e.b, "%s_set(&%s, %s, %s, %s);\n", pfx, placeExpr, e.tempExpr(s.Value.Args[0]), e.tempExpr(s.Value.Args[1]), e.tempExpr(s.Value.Args[2]))

	case ir.OpTensorFill:
		placeExpr, placeType := e.formatPlace(s.Value.SrcPlace)
		pfx := tensorHelperPrefix(placeType)
		e.emitIndent(indent)
		fmt.Fprintf(e.b, "%s_fill(&%s, %s);\n", pfx, placeExpr, e.tempExpr(s.Value.Left))

	case ir.OpMapRemove:
		e.emitMapRemove(s.Value, s.Target, true, indent)

	case ir.OpListPop:
		placeExpr, placeType := e.formatPlace(s.Value.SrcPlace)
		listCType := cType(placeType)
		resCType := cType(s.Value.Type)
		e.emitIndent(indent)
		e.b.WriteString("{\n")
		e.emitIndent(indent + 1)
		fmt.Fprintf(e.b, "%s *kora_lp = &%s;\n", listCType, placeExpr)
		e.emitIndent(indent + 1)
		e.b.WriteString("if (kora_lp->len == 0) {\n")
		e.emitIndent(indent + 2)
		fmt.Fprintf(e.b, "kora_v%d = (%s){ .tag = 1, .data = { .err = (kora_str){ \"list is empty\", (size_t)13 } } };\n", s.Target, resCType)
		e.emitIndent(indent + 1)
		e.b.WriteString("} else {\n")
		e.emitIndent(indent + 2)
		e.b.WriteString("kora_lp->len -= 1;\n")
		e.emitIndent(indent + 2)
		fmt.Fprintf(e.b, "kora_v%d = (%s){ .tag = 0, .data = { .ok = kora_lp->data[kora_lp->len] } };\n", s.Target, resCType)
		e.emitIndent(indent + 1)
		e.b.WriteString("}\n")
		e.emitIndent(indent)
		e.b.WriteString("}\n")
		if e.hasAlive[s.Target] {
			e.emitIndent(indent)
			fmt.Fprintf(e.b, "kora_alive_%d = true;\n", s.Target)
		}

	case ir.OpArrayRepeat:
		e.emitIndent(indent)
		fmt.Fprintf(e.b, "for (size_t kora_ri = 0; kora_ri < (size_t)%d; kora_ri++) {\n", s.Value.IntVal)
		e.emitIndent(indent + 1)
		fmt.Fprintf(e.b, "kora_v%d.data[kora_ri] = %s;\n", s.Target, e.tempExpr(s.Value.Left))
		e.emitIndent(indent)
		e.b.WriteString("}\n")
		if e.hasAlive[s.Target] {
			e.emitIndent(indent)
			fmt.Fprintf(e.b, "kora_alive_%d = true;\n", s.Target)
		}

	case ir.OpSliceFromArr:
		var placeExpr string
		var placeType *types.Type
		if s.Value.HasPlace {
			placeExpr, placeType = e.formatPlace(s.Value.SrcPlace)
		} else {
			placeExpr = e.tempExpr(s.Value.Left)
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
			fmt.Fprintf(e.b, "kora_check_slice(%s, %s, (size_t)%d);\n", e.tempExpr(startT), e.tempExpr(endT), arrLen)
			e.emitIndent(indent + 1)
			fmt.Fprintf(e.b, "kora_v%d = (%s){ .data = kora_sp->data + (size_t)%s, .len = (size_t)%s - (size_t)%s };\n",
				s.Target, sliceCType, e.tempExpr(startT), e.tempExpr(endT), e.tempExpr(startT))
		} else {
			e.emitIndent(indent + 1)
			fmt.Fprintf(e.b, "kora_v%d = (%s){ .data = kora_sp->data, .len = (size_t)%d };\n",
				s.Target, sliceCType, arrLen)
		}
		e.emitIndent(indent)
		e.b.WriteString("}\n")

	case ir.OpSliceFromList:
		placeExpr, placeType := e.formatPlace(s.Value.SrcPlace)
		listCType := cType(placeType)
		sliceCType := cType(s.Value.Type)
		e.emitIndent(indent)
		e.b.WriteString("{\n")
		e.emitIndent(indent + 1)
		fmt.Fprintf(e.b, "%s *kora_sp = &%s;\n", listCType, placeExpr)
		if s.Value.HasBounds {
			startE := e.tempExpr(s.Value.Args[0])
			endE := e.tempExpr(s.Value.Args[1])
			e.emitIndent(indent + 1)
			fmt.Fprintf(e.b, "kora_check_slice(%s, %s, kora_sp->len);\n", startE, endE)
			e.emitIndent(indent + 1)
			e.b.WriteString("if (kora_sp->data == NULL || kora_sp->len == 0) {\n")
			e.emitIndent(indent + 2)
			fmt.Fprintf(e.b, "kora_v%d = (%s){ .data = NULL, .len = 0 };\n", s.Target, sliceCType)
			e.emitIndent(indent + 1)
			e.b.WriteString("} else {\n")
			e.emitIndent(indent + 2)
			fmt.Fprintf(e.b, "size_t kora_ss = (size_t)%s;\n", startE)
			e.emitIndent(indent + 2)
			fmt.Fprintf(e.b, "size_t kora_se = (size_t)%s;\n", endE)
			e.emitIndent(indent + 2)
			e.b.WriteString("if (kora_ss == kora_se) {\n")
			e.emitIndent(indent + 3)
			fmt.Fprintf(e.b, "kora_v%d = (%s){ .data = NULL, .len = 0 };\n", s.Target, sliceCType)
			e.emitIndent(indent + 2)
			e.b.WriteString("} else {\n")
			e.emitIndent(indent + 3)
			fmt.Fprintf(e.b, "kora_v%d = (%s){ .data = kora_sp->data + kora_ss, .len = kora_se - kora_ss };\n", s.Target, sliceCType)
			e.emitIndent(indent + 2)
			e.b.WriteString("}\n")
			e.emitIndent(indent + 1)
			e.b.WriteString("}\n")
		} else {
			e.emitIndent(indent + 1)
			e.b.WriteString("if (kora_sp->data == NULL || kora_sp->len == 0) {\n")
			e.emitIndent(indent + 2)
			fmt.Fprintf(e.b, "kora_v%d = (%s){ .data = NULL, .len = 0 };\n", s.Target, sliceCType)
			e.emitIndent(indent + 1)
			e.b.WriteString("} else {\n")
			e.emitIndent(indent + 2)
			fmt.Fprintf(e.b, "kora_v%d = (%s){ .data = kora_sp->data, .len = kora_sp->len };\n", s.Target, sliceCType)
			e.emitIndent(indent + 1)
			e.b.WriteString("}\n")
		}
		e.emitIndent(indent)
		e.b.WriteString("}\n")

	case ir.OpSliceFromSlice:
		sliceCType := cType(s.Value.Type)
		srcE := e.tempExpr(s.Value.Left)
		if s.Value.HasBounds {
			startE := e.tempExpr(s.Value.Args[0])
			endE := e.tempExpr(s.Value.Args[1])
			e.emitIndent(indent)
			e.b.WriteString("{\n")
			e.emitIndent(indent + 1)
			fmt.Fprintf(e.b, "kora_check_slice(%s, %s, %s.len);\n", startE, endE, srcE)
			e.emitIndent(indent + 1)
			fmt.Fprintf(e.b, "if (%s.data == NULL || %s.len == 0) {\n", srcE, srcE)
			e.emitIndent(indent + 2)
			fmt.Fprintf(e.b, "kora_v%d = (%s){ .data = NULL, .len = 0 };\n", s.Target, sliceCType)
			e.emitIndent(indent + 1)
			e.b.WriteString("} else {\n")
			e.emitIndent(indent + 2)
			fmt.Fprintf(e.b, "size_t kora_ss = (size_t)%s;\n", startE)
			e.emitIndent(indent + 2)
			fmt.Fprintf(e.b, "size_t kora_se = (size_t)%s;\n", endE)
			e.emitIndent(indent + 2)
			e.b.WriteString("if (kora_ss == kora_se) {\n")
			e.emitIndent(indent + 3)
			fmt.Fprintf(e.b, "kora_v%d = (%s){ .data = NULL, .len = 0 };\n", s.Target, sliceCType)
			e.emitIndent(indent + 2)
			e.b.WriteString("} else {\n")
			e.emitIndent(indent + 3)
			fmt.Fprintf(e.b, "kora_v%d = (%s){ .data = %s.data + kora_ss, .len = kora_se - kora_ss };\n", s.Target, sliceCType, srcE)
			e.emitIndent(indent + 2)
			e.b.WriteString("}\n")
			e.emitIndent(indent + 1)
			e.b.WriteString("}\n")
			e.emitIndent(indent)
			e.b.WriteString("}\n")
		} else {
			e.emitIndent(indent)
			fmt.Fprintf(e.b, "kora_v%d = %s;\n", s.Target, srcE)
		}

	default:
		e.emitIndent(indent)
		fmt.Fprintf(e.b, "kora_v%d = ", s.Target)
		e.emitValue(s.Value)
		e.b.WriteString(";\n")
		if e.hasAlive[s.Target] {
			e.emitIndent(indent)
			fmt.Fprintf(e.b, "kora_alive_%d = true;\n", s.Target)
		}
	}
}

func (e *emitter) formatPlace(p ir.Place) (string, *types.Type) {
	cur := e.tempExpr(p.Root)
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
				cur = fmt.Sprintf("%s.data[kora_check_index(%s, (size_t)%d)]", cur, e.tempExpr(step.Index), curType.Len)
				curType = curType.Elem
			case types.Slice, types.List:
				cur = fmt.Sprintf("%s.data[kora_check_index(%s, %s.len)]", cur, e.tempExpr(step.Index), cur)
				curType = curType.Elem
			default:
				panic(fmt.Sprintf("c11: index projection on non-array/slice/list type %s", curType))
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

	case ir.OpCopy, ir.OpMove:
		e.b.WriteString(e.tempExpr(v.Left))

	case ir.OpAddrOf:
		if v.HasPlace {
			placeExpr, _ := e.formatPlace(v.SrcPlace)
			fmt.Fprintf(e.b, "&%s", placeExpr)
		} else {
			e.b.WriteString(e.tempAddrExpr(v.Left))
		}

	case ir.OpAdd:
		if v.Type.IsInt() {
			fmt.Fprintf(e.b, "kora_%s_add(%s, %s)", v.Type.Kind.String(), e.tempExpr(v.Left), e.tempExpr(v.Right))
		} else {
			fmt.Fprintf(e.b, "(%s + %s)", e.tempExpr(v.Left), e.tempExpr(v.Right))
		}

	case ir.OpSub:
		if v.Type.IsInt() {
			fmt.Fprintf(e.b, "kora_%s_sub(%s, %s)", v.Type.Kind.String(), e.tempExpr(v.Left), e.tempExpr(v.Right))
		} else {
			fmt.Fprintf(e.b, "(%s - %s)", e.tempExpr(v.Left), e.tempExpr(v.Right))
		}

	case ir.OpMul:
		if v.Type.IsInt() {
			fmt.Fprintf(e.b, "kora_%s_mul(%s, %s)", v.Type.Kind.String(), e.tempExpr(v.Left), e.tempExpr(v.Right))
		} else {
			fmt.Fprintf(e.b, "(%s * %s)", e.tempExpr(v.Left), e.tempExpr(v.Right))
		}

	case ir.OpDiv:
		if v.Type.IsInt() {
			fmt.Fprintf(e.b, "kora_%s_div(%s, %s)", v.Type.Kind.String(), e.tempExpr(v.Left), e.tempExpr(v.Right))
		} else {
			fmt.Fprintf(e.b, "(%s / %s)", e.tempExpr(v.Left), e.tempExpr(v.Right))
		}

	case ir.OpMod:
		if v.Type.IsInt() {
			fmt.Fprintf(e.b, "kora_%s_mod(%s, %s)", v.Type.Kind.String(), e.tempExpr(v.Left), e.tempExpr(v.Right))
		} else {
			panic(fmt.Sprintf("c11: modulo unsupported for type %s", v.Type))
		}

	case ir.OpNeg:
		if v.Type.IsSignedInt() {
			fmt.Fprintf(e.b, "kora_%s_neg(%s)", v.Type.Kind.String(), e.tempExpr(v.Left))
		} else if v.Type.IsFloat() {
			fmt.Fprintf(e.b, "(-%s)", e.tempExpr(v.Left))
		} else {
			panic(fmt.Sprintf("c11: negation unsupported for type %s", v.Type))
		}

	case ir.OpNot:
		fmt.Fprintf(e.b, "(!%s)", e.tempExpr(v.Left))

	case ir.OpBitAnd:
		fmt.Fprintf(e.b, "kora_%s_bitand(%s, %s)", v.Type.Kind.String(), e.tempExpr(v.Left), e.tempExpr(v.Right))

	case ir.OpBitOr:
		fmt.Fprintf(e.b, "kora_%s_bitor(%s, %s)", v.Type.Kind.String(), e.tempExpr(v.Left), e.tempExpr(v.Right))

	case ir.OpBitXor:
		fmt.Fprintf(e.b, "kora_%s_bitxor(%s, %s)", v.Type.Kind.String(), e.tempExpr(v.Left), e.tempExpr(v.Right))

	case ir.OpBitNot:
		fmt.Fprintf(e.b, "kora_%s_bitnot(%s)", v.Type.Kind.String(), e.tempExpr(v.Left))

	case ir.OpShl:
		fmt.Fprintf(e.b, "kora_%s_shl(%s, %s)", v.Type.Kind.String(), e.tempExpr(v.Left), e.tempExpr(v.Right))

	case ir.OpShr:
		fmt.Fprintf(e.b, "kora_%s_shr(%s, %s)", v.Type.Kind.String(), e.tempExpr(v.Left), e.tempExpr(v.Right))

	case ir.OpWrappingAdd:
		fmt.Fprintf(e.b, "kora_%s_wadd(%s, %s)", v.Type.Kind.String(), e.tempExpr(v.Left), e.tempExpr(v.Right))

	case ir.OpWrappingSub:
		fmt.Fprintf(e.b, "kora_%s_wsub(%s, %s)", v.Type.Kind.String(), e.tempExpr(v.Left), e.tempExpr(v.Right))

	case ir.OpWrappingMul:
		fmt.Fprintf(e.b, "kora_%s_wmul(%s, %s)", v.Type.Kind.String(), e.tempExpr(v.Left), e.tempExpr(v.Right))

	case ir.OpSaturatingAdd:
		fmt.Fprintf(e.b, "kora_%s_sadd(%s, %s)", v.Type.Kind.String(), e.tempExpr(v.Left), e.tempExpr(v.Right))

	case ir.OpSaturatingSub:
		fmt.Fprintf(e.b, "kora_%s_ssub(%s, %s)", v.Type.Kind.String(), e.tempExpr(v.Left), e.tempExpr(v.Right))

	case ir.OpSaturatingMul:
		fmt.Fprintf(e.b, "kora_%s_smul(%s, %s)", v.Type.Kind.String(), e.tempExpr(v.Left), e.tempExpr(v.Right))

	case ir.OpMmioRead:
		fmt.Fprintf(e.b, "kora_mmio_read_%s(%s)", v.Type.Kind.String(), e.tempExpr(v.Left))

	case ir.OpMmioWrite:
		fmt.Fprintf(e.b, "kora_mmio_write_%s(%s, %s)", v.SrcType.Kind.String(), e.tempExpr(v.Left), e.tempExpr(v.Right))

	case ir.OpAssert:
		fmt.Fprintf(e.b, "if (!(%s)) { kora_trap(%s); }", e.tempExpr(v.Left), formatCString(v.StrVal))

	case ir.OpSort:
		placeExpr, placeType := e.formatPlace(v.SrcPlace)
		if placeType != nil && placeType.Kind == types.Array {
			fmt.Fprintf(e.b, "kora_sort_%s(%s.data, (size_t)%d)", v.SrcType.Kind.String(), placeExpr, placeType.Len)
		} else {
			fmt.Fprintf(e.b, "kora_sort_%s(%s.data, %s.len)", v.SrcType.Kind.String(), placeExpr, placeExpr)
		}

	case ir.OpEq:
		lt := e.tempTypes[v.Left]
		if lt != nil && lt.Kind == types.Str {
			fmt.Fprintf(e.b, "kora_str_eq(%s, %s)", e.tempExpr(v.Left), e.tempExpr(v.Right))
		} else if lt != nil && lt.Kind == types.String {
			fmt.Fprintf(e.b, "kora_string_eq(%s, %s)", e.tempExpr(v.Left), e.tempExpr(v.Right))
		} else if lt != nil && lt.Kind == types.Enum {
			fmt.Fprintf(e.b, "(%s.tag == %s.tag)", e.tempExpr(v.Left), e.tempExpr(v.Right))
		} else {
			fmt.Fprintf(e.b, "(%s == %s)", e.tempExpr(v.Left), e.tempExpr(v.Right))
		}

	case ir.OpNe:
		lt := e.tempTypes[v.Left]
		if lt != nil && lt.Kind == types.Str {
			fmt.Fprintf(e.b, "!kora_str_eq(%s, %s)", e.tempExpr(v.Left), e.tempExpr(v.Right))
		} else if lt != nil && lt.Kind == types.String {
			fmt.Fprintf(e.b, "!kora_string_eq(%s, %s)", e.tempExpr(v.Left), e.tempExpr(v.Right))
		} else if lt != nil && lt.Kind == types.Enum {
			fmt.Fprintf(e.b, "(%s.tag != %s.tag)", e.tempExpr(v.Left), e.tempExpr(v.Right))
		} else {
			fmt.Fprintf(e.b, "(%s != %s)", e.tempExpr(v.Left), e.tempExpr(v.Right))
		}

	case ir.OpLt:
		fmt.Fprintf(e.b, "(%s < %s)", e.tempExpr(v.Left), e.tempExpr(v.Right))

	case ir.OpLe:
		fmt.Fprintf(e.b, "(%s <= %s)", e.tempExpr(v.Left), e.tempExpr(v.Right))

	case ir.OpGt:
		fmt.Fprintf(e.b, "(%s > %s)", e.tempExpr(v.Left), e.tempExpr(v.Right))

	case ir.OpGe:
		fmt.Fprintf(e.b, "(%s >= %s)", e.tempExpr(v.Left), e.tempExpr(v.Right))

	case ir.OpAnd:
		fmt.Fprintf(e.b, "(%s && %s)", e.tempExpr(v.Left), e.tempExpr(v.Right))

	case ir.OpOr:
		fmt.Fprintf(e.b, "(%s || %s)", e.tempExpr(v.Left), e.tempExpr(v.Right))

	case ir.OpCast:
		e.emitCast(v)

	case ir.OpStructLit:
		fmt.Fprintf(e.b, "(%s){ ", cType(v.Type))
		for i, name := range v.FieldNames {
			if i > 0 {
				e.b.WriteString(", ")
			}
			fmt.Fprintf(e.b, ".f_%s = %s", name, e.tempExpr(v.Args[i]))
		}
		e.b.WriteString(" }")

	case ir.OpArrayLit:
		fmt.Fprintf(e.b, "(%s){ .data = { ", cType(v.Type))
		for i, arg := range v.Args {
			if i > 0 {
				e.b.WriteString(", ")
			}
			e.b.WriteString(e.tempExpr(arg))
		}
		e.b.WriteString(" } }")

	case ir.OpFieldGet:
		if v.HasPlace {
			placeExpr, placeType := e.formatPlace(v.SrcPlace)
			if placeType != nil && placeType.Kind == types.Tensor {
				fmt.Fprintf(e.b, "%s.%s", placeExpr, v.FieldName)
			} else {
				fmt.Fprintf(e.b, "%s.f_%s", placeExpr, v.FieldName)
			}
		} else {
			lt := e.tempTypes[v.Left]
			if lt != nil && lt.Kind == types.Tensor {
				fmt.Fprintf(e.b, "%s.%s", e.tempExpr(v.Left), v.FieldName)
			} else {
				fmt.Fprintf(e.b, "%s.f_%s", e.tempExpr(v.Left), v.FieldName)
			}
		}

	case ir.OpIndexGet:
		lt := e.tempTypes[v.Left]
		if lt == nil {
			panic(fmt.Sprintf("c11: unknown temp type for index target %d", v.Left))
		}
		target := e.tempExpr(v.Left)
		switch lt.Kind {
		case types.Array:
			fmt.Fprintf(e.b, "%s.data[kora_check_index(%s, (size_t)%d)]", target, e.tempExpr(v.Right), lt.Len)
		case types.Slice, types.List:
			fmt.Fprintf(e.b, "%s.data[kora_check_index(%s, %s.len)]", target, e.tempExpr(v.Right), target)
		default:
			panic(fmt.Sprintf("c11: OpIndexGet on non-array/slice/list type %s", lt))
		}

	case ir.OpLen:
		var target string
		var lt *types.Type
		if v.HasPlace {
			target, lt = e.formatPlace(v.SrcPlace)
		} else {
			lt = e.tempTypes[v.Left]
			target = e.tempExpr(v.Left)
		}
		if lt == nil {
			panic(fmt.Sprintf("c11: unknown temp type for len target %d", v.Left))
		}
		switch lt.Kind {
		case types.Array:
			fmt.Fprintf(e.b, "((int64_t)%d)", lt.Len)
		case types.Slice, types.List, types.Deque, types.Map, types.Tensor, types.String:
			fmt.Fprintf(e.b, "((int64_t)(%s.len))", target)
		default:
			panic(fmt.Sprintf("c11: OpLen on non-array/slice/list/string type %s", lt))
		}

	case ir.OpTensorNew:
		arenaPtr := "NULL"
		if v.HasPlace {
			poolExpr, _ := e.formatPlace(v.SrcPlace)
			arenaPtr = "&" + poolExpr
		}
		fmt.Fprintf(e.b, "%s_new(%s, %s, %s)", tensorHelperPrefix(v.Type), e.tempExpr(v.Left), e.tempExpr(v.Right), arenaPtr)

	case ir.OpTensorGet:
		lt := e.tempTypes[v.Args[0]]
		fmt.Fprintf(e.b, "%s_get(%s, %s, %s)", tensorHelperPrefix(lt), e.tempAddrExpr(v.Args[0]), e.tempExpr(v.Args[1]), e.tempExpr(v.Args[2]))

	case ir.OpTensorAdd:
		fmt.Fprintf(e.b, "%s_add(%s, %s)", tensorHelperPrefix(v.Type), e.tempAddrExpr(v.Left), e.tempAddrExpr(v.Right))

	case ir.OpTensorSub:
		fmt.Fprintf(e.b, "%s_sub(%s, %s)", tensorHelperPrefix(v.Type), e.tempAddrExpr(v.Left), e.tempAddrExpr(v.Right))

	case ir.OpTensorMul:
		fmt.Fprintf(e.b, "%s_mul(%s, %s)", tensorHelperPrefix(v.Type), e.tempAddrExpr(v.Left), e.tempAddrExpr(v.Right))

	case ir.OpTensorScale:
		fmt.Fprintf(e.b, "%s_scale(%s, %s)", tensorHelperPrefix(v.Type), e.tempAddrExpr(v.Left), e.tempExpr(v.Right))

	case ir.OpTensorDot:
		lt := e.tempTypes[v.Left]
		fmt.Fprintf(e.b, "%s_dot(%s, %s)", tensorHelperPrefix(lt), e.tempAddrExpr(v.Left), e.tempAddrExpr(v.Right))

	case ir.OpTensorMatmul:
		fmt.Fprintf(e.b, "%s_matmul(%s, %s)", tensorHelperPrefix(v.Type), e.tempAddrExpr(v.Left), e.tempAddrExpr(v.Right))

	case ir.OpTensorMatmulPar:
		fmt.Fprintf(e.b, "%s_matmul_par(%s, %s)", tensorHelperPrefix(v.Type), e.tempAddrExpr(v.Left), e.tempAddrExpr(v.Right))

	case ir.OpTensorTranspose:
		fmt.Fprintf(e.b, "%s_transpose(%s)", tensorHelperPrefix(v.Type), e.tempAddrExpr(v.Left))

	case ir.OpTensorRelu:
		fmt.Fprintf(e.b, "%s_relu(%s)", tensorHelperPrefix(v.Type), e.tempAddrExpr(v.Left))

	case ir.OpTensorSigmoid:
		fmt.Fprintf(e.b, "%s_sigmoid(%s)", tensorHelperPrefix(v.Type), e.tempAddrExpr(v.Left))

	case ir.OpTensorTanh:
		fmt.Fprintf(e.b, "%s_tanh(%s)", tensorHelperPrefix(v.Type), e.tempAddrExpr(v.Left))

	case ir.OpTensorSoftmax:
		fmt.Fprintf(e.b, "%s_softmax(%s)", tensorHelperPrefix(v.Type), e.tempAddrExpr(v.Left))

	case ir.OpTensorSum:
		lt := e.tempTypes[v.Left]
		fmt.Fprintf(e.b, "%s_sum(%s)", tensorHelperPrefix(lt), e.tempAddrExpr(v.Left))

	case ir.OpTensorArgmax:
		lt := e.tempTypes[v.Left]
		fmt.Fprintf(e.b, "%s_argmax(%s)", tensorHelperPrefix(lt), e.tempAddrExpr(v.Left))

	case ir.OpStdlib:
		e.emitStdlibExpr(v)

	case ir.OpDequeNew:
		arenaPtr := "NULL"
		if v.HasPlace {
			poolExpr, _ := e.formatPlace(v.SrcPlace)
			arenaPtr = "&" + poolExpr
		}
		fmt.Fprintf(e.b, "(%s){ NULL, 0, 0, 0, %s }", cType(v.Type), arenaPtr)

	case ir.OpMapNew:
		arenaPtr := "NULL"
		if v.HasPlace {
			poolExpr, _ := e.formatPlace(v.SrcPlace)
			arenaPtr = "&" + poolExpr
		}
		fmt.Fprintf(e.b, "(%s){ NULL, NULL, NULL, 0, 0, 0, %s }", cType(v.Type), arenaPtr)

	case ir.OpListNew:
		arenaPtr := "NULL"
		if v.HasPlace {
			poolExpr, _ := e.formatPlace(v.SrcPlace)
			arenaPtr = "&" + poolExpr
		}
		fmt.Fprintf(e.b, "(%s){ NULL, 0, 0, %s }", cType(v.Type), arenaPtr)

	case ir.OpStringNew:
		arenaPtr := "NULL"
		if v.HasPlace {
			poolExpr, _ := e.formatPlace(v.SrcPlace)
			arenaPtr = "&" + poolExpr
		}
		fmt.Fprintf(e.b, "kora_string_new(%s)", arenaPtr)

	case ir.OpStringFromStr:
		arenaPtr := "NULL"
		if v.HasPlace {
			poolExpr, _ := e.formatPlace(v.SrcPlace)
			arenaPtr = "&" + poolExpr
		}
		fmt.Fprintf(e.b, "kora_string_from_str(%s, %s)", e.tempExpr(v.Left), arenaPtr)

	case ir.OpStringView:
		if v.HasPlace {
			placeExpr, _ := e.formatPlace(v.SrcPlace)
			fmt.Fprintf(e.b, "kora_string_view(&%s)", placeExpr)
		} else {
			fmt.Fprintf(e.b, "kora_string_view(%s)", e.tempAddrExpr(v.Left))
		}

	case ir.OpArenaNew:
		fmt.Fprintf(e.b, "kora_arena_new(%s)", e.tempExpr(v.Left))

	case ir.OpArenaUsed:
		if v.HasPlace {
			placeExpr, _ := e.formatPlace(v.SrcPlace)
			fmt.Fprintf(e.b, "kora_arena_used(&%s)", placeExpr)
		} else {
			fmt.Fprintf(e.b, "kora_arena_used(%s)", e.tempAddrExpr(v.Left))
		}

	case ir.OpArenaCap:
		if v.HasPlace {
			placeExpr, _ := e.formatPlace(v.SrcPlace)
			fmt.Fprintf(e.b, "kora_arena_cap(&%s)", placeExpr)
		} else {
			fmt.Fprintf(e.b, "kora_arena_cap(%s)", e.tempAddrExpr(v.Left))
		}

	case ir.OpEnumLit:
		def, ok := e.registry.LookupEnum(v.Type.Name)
		if !ok {
			panic(fmt.Sprintf("c11: unknown enum %q", v.Type.Name))
		}
		if def.IsUnitOnly() || !v.HasPayload {
			fmt.Fprintf(e.b, "(%s){ .tag = %d }", cType(v.Type), v.Tag)
		} else {
			fmt.Fprintf(e.b, "(%s){ .tag = %d, .data = { .v_%d = %s } }", cType(v.Type), v.Tag, v.Tag, e.tempExpr(v.Left))
		}

	case ir.OpResultOk:
		fmt.Fprintf(e.b, "(%s){ .tag = 0, .data = { .ok = %s } }", cType(v.Type), e.tempExpr(v.Left))

	case ir.OpResultErr:
		fmt.Fprintf(e.b, "(%s){ .tag = 1, .data = { .err = %s } }", cType(v.Type), e.tempExpr(v.Left))

	case ir.OpTag:
		fmt.Fprintf(e.b, "%s.tag", e.tempExpr(v.Left))

	case ir.OpPayload:
		lt := e.tempTypes[v.Left]
		if lt == nil {
			panic(fmt.Sprintf("c11: unknown temp type for payload target %d", v.Left))
		}
		target := e.tempExpr(v.Left)
		switch lt.Kind {
		case types.Result:
			if v.Tag == 0 {
				fmt.Fprintf(e.b, "%s.data.ok", target)
			} else {
				fmt.Fprintf(e.b, "%s.data.err", target)
			}
		case types.Enum:
			fmt.Fprintf(e.b, "%s.data.v_%d", target, v.Tag)
		default:
			panic(fmt.Sprintf("c11: OpPayload on non-enum/Result type %s", lt))
		}

	case ir.OpCall:
		if v.IsExtern {
			e.b.WriteString(v.Callee)
		} else {
			e.b.WriteString("kora_fn_")
			e.b.WriteString(v.Callee)
		}
		e.b.WriteByte('(')
		for i, arg := range v.Args {
			if i > 0 {
				e.b.WriteString(", ")
			}
			argType := e.tempTypes[arg]
			if v.IsExtern {
				if argType != nil && argType.Kind == types.Str {
					fmt.Fprintf(e.b, "%s.data", e.tempExpr(arg))
				} else {
					e.b.WriteString(e.tempExpr(arg))
				}
				continue
			}
			if i < len(v.ArgHasPlace) && v.ArgHasPlace[i] {
				placeExpr, _ := e.formatPlace(v.ArgPlaces[i])
				fmt.Fprintf(e.b, "&%s", placeExpr)
				continue
			}
			mode := ir.PassRead
			if i < len(v.ArgModes) {
				mode = v.ArgModes[i]
			}
			if mode == ir.PassRead && e.isOwning(argType) {
				e.b.WriteString(e.tempAddrExpr(arg))
			} else if mode == ir.PassMut && (argType == nil || argType.Kind != types.Slice) {
				e.b.WriteString(e.tempAddrExpr(arg))
			} else {
				e.b.WriteString(e.tempExpr(arg))
			}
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
	srcE := e.tempExpr(v.Left)
	if v.SrcType.Equal(v.Type) {
		e.b.WriteString(srcE)
		return
	}
	src := v.SrcType
	dst := v.Type
	switch {
	case src.IsInt() && dst.IsInt():
		if src.IsSignedInt() == dst.IsSignedInt() && dst.IntBitWidth() >= src.IntBitWidth() {
			fmt.Fprintf(e.b, "(%s)(%s)", cType(dst), srcE)
		} else if src.IsSignedInt() {
			fmt.Fprintf(e.b, "kora_i64_to_%s((int64_t)(%s))", dst.Kind.String(), srcE)
		} else {
			fmt.Fprintf(e.b, "kora_u64_to_%s((uint64_t)(%s))", dst.Kind.String(), srcE)
		}
	case src.IsFloat() && dst.IsInt():
		fmt.Fprintf(e.b, "kora_f64_to_%s((double)(%s))", dst.Kind.String(), srcE)
	case src.IsInt() && dst.IsFloat():
		fmt.Fprintf(e.b, "(%s)(%s)", cType(dst), srcE)
	case src.IsFloat() && dst.IsFloat():
		fmt.Fprintf(e.b, "(%s)(%s)", cType(dst), srcE)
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
		fmt.Fprintf(e.b, "%si64((int64_t)%s)", prefix, e.tempExpr(arg))
	case types.I64:
		fmt.Fprintf(e.b, "%si64(%s)", prefix, e.tempExpr(arg))
	case types.U8, types.U16, types.U32:
		fmt.Fprintf(e.b, "%su64((uint64_t)%s)", prefix, e.tempExpr(arg))
	case types.U64:
		fmt.Fprintf(e.b, "%su64(%s)", prefix, e.tempExpr(arg))
	case types.F32:
		fmt.Fprintf(e.b, "%sf32(%s)", prefix, e.tempExpr(arg))
	case types.F64:
		fmt.Fprintf(e.b, "%sf64(%s)", prefix, e.tempExpr(arg))
	case types.Bool:
		fmt.Fprintf(e.b, "%sbool(%s)", prefix, e.tempExpr(arg))
	case types.Str:
		fmt.Fprintf(e.b, "%sstr(%s)", prefix, e.tempExpr(arg))
	case types.String:
		fmt.Fprintf(e.b, "%sstr(kora_string_view(%s))", prefix, e.tempAddrExpr(arg))
	default:
		panic(fmt.Sprintf("c11: unsupported %s argument type %s", prefix, typ))
	}
}

func cExternType(t *types.Type) string {
	if t != nil && t.Kind == types.Str {
		return "const char *"
	}
	return cType(t)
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
	case types.String:
		return "kora_string"
	case types.Arena:
		return "kora_arena"
	case types.Struct, types.Enum, types.Array, types.Slice, types.List, types.Deque, types.Map, types.Tensor, types.Task:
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
	case types.String, types.List:
		return "{ NULL, 0, 0, NULL }"
	case types.Tensor:
		return "{ NULL, 0, 0, 0, NULL }"
	case types.Deque:
		return "{ NULL, 0, 0, 0, NULL }"
	case types.Map:
		return "{ NULL, NULL, NULL, 0, 0, 0, NULL }"
	case types.Task:
		return "{ NULL, { 0 }, NULL }"
	case types.Arena:
		return "{ NULL, 0, 0 }"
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
		return "((float)kora_nan_f64())"
	case math.IsInf(f64, 1):
		return "((float)kora_inf_f64())"
	case math.IsInf(f64, -1):
		return "((float)(-kora_inf_f64()))"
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
		return "kora_nan_f64()"
	case math.IsInf(v, 1):
		return "kora_inf_f64()"
	case math.IsInf(v, -1):
		return "(-kora_inf_f64())"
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

func (e *emitter) emitDequeGrow(elemCType string, indent int) {
	e.emitIndent(indent)
	e.b.WriteString("if (kora_dp->len == kora_dp->cap) {\n")
	e.emitIndent(indent + 1)
	e.b.WriteString("size_t kora_new_cap = kora_dp->cap == 0 ? 8 : kora_dp->cap * 2;\n")
	e.emitIndent(indent + 1)
	fmt.Fprintf(e.b, "%s *kora_new_data = (%s *)(kora_dp->arena != NULL ? kora_arena_alloc_bytes(kora_dp->arena, kora_new_cap * sizeof(%s)) : kora_alloc(kora_new_cap * sizeof(%s)));\n", elemCType, elemCType, elemCType, elemCType)
	e.emitIndent(indent + 1)
	e.b.WriteString("for (size_t kora_gi = 0; kora_gi < kora_dp->len; kora_gi++) {\n")
	e.emitIndent(indent + 2)
	e.b.WriteString("kora_new_data[kora_gi] = kora_dp->data[(kora_dp->head + kora_gi) % kora_dp->cap];\n")
	e.emitIndent(indent + 1)
	e.b.WriteString("}\n")
	e.emitIndent(indent + 1)
	e.b.WriteString("if (kora_dp->data != NULL && kora_dp->arena == NULL) { kora_free(kora_dp->data); }\n")
	e.emitIndent(indent + 1)
	e.b.WriteString("kora_dp->data = kora_new_data;\n")
	e.emitIndent(indent + 1)
	e.b.WriteString("kora_dp->head = 0;\n")
	e.emitIndent(indent + 1)
	e.b.WriteString("kora_dp->cap = kora_new_cap;\n")
	e.emitIndent(indent)
	e.b.WriteString("}\n")
}

func (e *emitter) emitMapHashStmt(keyType *types.Type, keyExpr, hashVar string, indent int) {
	e.emitIndent(indent)
	if keyType.Kind == types.Str {
		fmt.Fprintf(e.b, "uint64_t %s = (uint64_t)14695981039346656037ULL;\n", hashVar)
		e.emitIndent(indent)
		fmt.Fprintf(e.b, "for (size_t kora_hi = 0; kora_hi < (%s).len; kora_hi++) { %s ^= (uint64_t)(unsigned char)(%s).data[kora_hi]; %s *= (uint64_t)1099511628211ULL; }\n", keyExpr, hashVar, keyExpr, hashVar)
		return
	}
	fmt.Fprintf(e.b, "uint64_t %s = (uint64_t)(%s);\n", hashVar, keyExpr)
	e.emitIndent(indent)
	fmt.Fprintf(e.b, "%s ^= %s >> 30; %s *= (uint64_t)0xbf58476d1ce4e5b9ULL; %s ^= %s >> 27; %s *= (uint64_t)0x94d049bb133111ebULL; %s ^= %s >> 31;\n", hashVar, hashVar, hashVar, hashVar, hashVar, hashVar, hashVar, hashVar)
}

func mapKeyEqExpr(keyType *types.Type, a, b string) string {
	if keyType.Kind == types.Str {
		return fmt.Sprintf("kora_str_eq(%s, %s)", a, b)
	}
	return fmt.Sprintf("%s == %s", a, b)
}

func (e *emitter) emitMapGrow(mapType *types.Type, indent int) {
	kCType := cType(mapType.KeyType)
	vCType := cType(mapType.ValType)
	e.emitIndent(indent)
	e.b.WriteString("if ((kora_mp->len + kora_mp->tombstones + 1) * 4 >= kora_mp->cap * 3) {\n")
	e.emitIndent(indent + 1)
	e.b.WriteString("size_t kora_new_cap = kora_mp->cap == 0 ? 16 : kora_mp->cap * 2;\n")
	e.emitIndent(indent + 1)
	e.b.WriteString("uint8_t *kora_ns = (uint8_t *)(kora_mp->arena != NULL ? kora_arena_alloc_bytes(kora_mp->arena, kora_new_cap) : kora_alloc(kora_new_cap));\n")
	e.emitIndent(indent + 1)
	fmt.Fprintf(e.b, "%s *kora_nk = (%s *)(kora_mp->arena != NULL ? kora_arena_alloc_bytes(kora_mp->arena, kora_new_cap * sizeof(%s)) : kora_alloc(kora_new_cap * sizeof(%s)));\n", kCType, kCType, kCType, kCType)
	e.emitIndent(indent + 1)
	fmt.Fprintf(e.b, "%s *kora_nv = (%s *)(kora_mp->arena != NULL ? kora_arena_alloc_bytes(kora_mp->arena, kora_new_cap * sizeof(%s)) : kora_alloc(kora_new_cap * sizeof(%s)));\n", vCType, vCType, vCType, vCType)
	e.emitIndent(indent + 1)
	e.b.WriteString("for (size_t kora_ri = 0; kora_ri < kora_new_cap; kora_ri++) { kora_ns[kora_ri] = 0; }\n")
	e.emitIndent(indent + 1)
	e.b.WriteString("if (kora_mp->states != NULL) {\n")
	e.emitIndent(indent + 2)
	e.b.WriteString("for (size_t kora_ri = 0; kora_ri < kora_mp->cap; kora_ri++) {\n")
	e.emitIndent(indent + 3)
	e.b.WriteString("if (kora_mp->states[kora_ri] == 1) {\n")
	e.emitMapHashStmt(mapType.KeyType, "kora_mp->keys[kora_ri]", "kora_rh", indent+4)
	e.emitIndent(indent + 4)
	e.b.WriteString("size_t kora_rp = (size_t)(kora_rh % (uint64_t)kora_new_cap);\n")
	e.emitIndent(indent + 4)
	e.b.WriteString("while (kora_ns[kora_rp] == 1) { kora_rp = (kora_rp + 1) % kora_new_cap; }\n")
	e.emitIndent(indent + 4)
	e.b.WriteString("kora_ns[kora_rp] = 1; kora_nk[kora_rp] = kora_mp->keys[kora_ri]; kora_nv[kora_rp] = kora_mp->vals[kora_ri];\n")
	e.emitIndent(indent + 3)
	e.b.WriteString("}\n")
	e.emitIndent(indent + 2)
	e.b.WriteString("}\n")
	e.emitIndent(indent + 2)
	e.b.WriteString("if (kora_mp->arena == NULL) { kora_free(kora_mp->states); kora_free(kora_mp->keys); kora_free(kora_mp->vals); }\n")
	e.emitIndent(indent + 1)
	e.b.WriteString("}\n")
	e.emitIndent(indent + 1)
	e.b.WriteString("kora_mp->states = kora_ns; kora_mp->keys = kora_nk; kora_mp->vals = kora_nv; kora_mp->cap = kora_new_cap; kora_mp->tombstones = 0;\n")
	e.emitIndent(indent)
	e.b.WriteString("}\n")
}

func (e *emitter) emitMapSet(v ir.Value, indent int) {
	placeExpr, placeType := e.formatPlace(v.SrcPlace)
	mCType := cType(placeType)
	kCType := cType(placeType.KeyType)
	vCType := cType(placeType.ValType)
	e.emitIndent(indent)
	e.b.WriteString("{\n")
	e.emitIndent(indent + 1)
	fmt.Fprintf(e.b, "%s *kora_mp = &%s;\n", mCType, placeExpr)
	e.emitIndent(indent + 1)
	fmt.Fprintf(e.b, "%s kora_mk = %s;\n", kCType, e.tempExpr(v.Left))
	e.emitIndent(indent + 1)
	fmt.Fprintf(e.b, "%s kora_mv = %s;\n", vCType, e.tempExpr(v.Right))
	e.emitMapGrow(placeType, indent+1)
	e.emitMapHashStmt(placeType.KeyType, "kora_mk", "kora_mh", indent+1)
	e.emitIndent(indent + 1)
	e.b.WriteString("size_t kora_pos = (size_t)(kora_mh % (uint64_t)kora_mp->cap);\n")
	e.emitIndent(indent + 1)
	e.b.WriteString("size_t kora_first_tomb = kora_mp->cap;\n")
	e.emitIndent(indent + 1)
	e.b.WriteString("bool kora_found = false;\n")
	e.emitIndent(indent + 1)
	e.b.WriteString("for (size_t kora_step = 0; kora_step < kora_mp->cap; kora_step++) {\n")
	e.emitIndent(indent + 2)
	e.b.WriteString("if (kora_mp->states[kora_pos] == 0) { break; }\n")
	e.emitIndent(indent + 2)
	e.b.WriteString("if (kora_mp->states[kora_pos] == 2) { if (kora_first_tomb == kora_mp->cap) { kora_first_tomb = kora_pos; } }\n")
	e.emitIndent(indent + 2)
	fmt.Fprintf(e.b, "else if (%s) { kora_mp->vals[kora_pos] = kora_mv; kora_found = true; break; }\n", mapKeyEqExpr(placeType.KeyType, "kora_mp->keys[kora_pos]", "kora_mk"))
	e.emitIndent(indent + 2)
	e.b.WriteString("kora_pos = (kora_pos + 1) % kora_mp->cap;\n")
	e.emitIndent(indent + 1)
	e.b.WriteString("}\n")
	e.emitIndent(indent + 1)
	e.b.WriteString("if (!kora_found) {\n")
	e.emitIndent(indent + 2)
	e.b.WriteString("if (kora_first_tomb < kora_mp->cap) { kora_pos = kora_first_tomb; kora_mp->tombstones -= 1; }\n")
	if placeType.KeyType.Kind == types.Str {
		e.emitIndent(indent + 2)
		e.b.WriteString("char *kora_kcopy = (char *)(kora_mp->arena != NULL ? kora_arena_alloc_bytes(kora_mp->arena, kora_mk.len + 1) : kora_alloc(kora_mk.len + 1));\n")
		e.emitIndent(indent + 2)
		e.b.WriteString("if (kora_mk.len > 0) { kora_memcpy(kora_kcopy, kora_mk.data, kora_mk.len); }\n")
		e.emitIndent(indent + 2)
		e.b.WriteString("kora_kcopy[kora_mk.len] = '\\0';\n")
		e.emitIndent(indent + 2)
		e.b.WriteString("kora_mp->keys[kora_pos] = (kora_str){ kora_kcopy, kora_mk.len };\n")
	} else {
		e.emitIndent(indent + 2)
		e.b.WriteString("kora_mp->keys[kora_pos] = kora_mk;\n")
	}
	e.emitIndent(indent + 2)
	e.b.WriteString("kora_mp->vals[kora_pos] = kora_mv;\n")
	e.emitIndent(indent + 2)
	e.b.WriteString("kora_mp->states[kora_pos] = 1;\n")
	e.emitIndent(indent + 2)
	e.b.WriteString("kora_mp->len += 1;\n")
	e.emitIndent(indent + 1)
	e.b.WriteString("}\n")
	e.emitIndent(indent)
	e.b.WriteString("}\n")
}

func (e *emitter) emitMapGet(v ir.Value, target ir.TempID, indent int) {
	placeExpr, placeType := e.formatPlace(v.SrcPlace)
	mCType := cType(placeType)
	kCType := cType(placeType.KeyType)
	resCType := cType(v.Type)
	e.emitIndent(indent)
	e.b.WriteString("{\n")
	e.emitIndent(indent + 1)
	fmt.Fprintf(e.b, "%s *kora_mp = &%s;\n", mCType, placeExpr)
	e.emitIndent(indent + 1)
	fmt.Fprintf(e.b, "%s kora_mk = %s;\n", kCType, e.tempExpr(v.Left))
	e.emitIndent(indent + 1)
	fmt.Fprintf(e.b, "kora_v%d = (%s){ .tag = 1, .data = { .err = (kora_str){ \"key not found\", (size_t)13 } } };\n", target, resCType)
	e.emitIndent(indent + 1)
	e.b.WriteString("if (kora_mp->cap > 0) {\n")
	e.emitMapHashStmt(placeType.KeyType, "kora_mk", "kora_mh", indent+2)
	e.emitIndent(indent + 2)
	e.b.WriteString("size_t kora_pos = (size_t)(kora_mh % (uint64_t)kora_mp->cap);\n")
	e.emitIndent(indent + 2)
	e.b.WriteString("for (size_t kora_step = 0; kora_step < kora_mp->cap; kora_step++) {\n")
	e.emitIndent(indent + 3)
	e.b.WriteString("if (kora_mp->states[kora_pos] == 0) { break; }\n")
	e.emitIndent(indent + 3)
	fmt.Fprintf(e.b, "if (kora_mp->states[kora_pos] == 1 && %s) { kora_v%d = (%s){ .tag = 0, .data = { .ok = kora_mp->vals[kora_pos] } }; break; }\n", mapKeyEqExpr(placeType.KeyType, "kora_mp->keys[kora_pos]", "kora_mk"), target, resCType)
	e.emitIndent(indent + 3)
	e.b.WriteString("kora_pos = (kora_pos + 1) % kora_mp->cap;\n")
	e.emitIndent(indent + 2)
	e.b.WriteString("}\n")
	e.emitIndent(indent + 1)
	e.b.WriteString("}\n")
	e.emitIndent(indent)
	e.b.WriteString("}\n")
}

func (e *emitter) emitMapHas(v ir.Value, target ir.TempID, indent int) {
	placeExpr, placeType := e.formatPlace(v.SrcPlace)
	mCType := cType(placeType)
	kCType := cType(placeType.KeyType)
	e.emitIndent(indent)
	e.b.WriteString("{\n")
	e.emitIndent(indent + 1)
	fmt.Fprintf(e.b, "%s *kora_mp = &%s;\n", mCType, placeExpr)
	e.emitIndent(indent + 1)
	fmt.Fprintf(e.b, "%s kora_mk = %s;\n", kCType, e.tempExpr(v.Left))
	e.emitIndent(indent + 1)
	fmt.Fprintf(e.b, "kora_v%d = false;\n", target)
	e.emitIndent(indent + 1)
	e.b.WriteString("if (kora_mp->cap > 0) {\n")
	e.emitMapHashStmt(placeType.KeyType, "kora_mk", "kora_mh", indent+2)
	e.emitIndent(indent + 2)
	e.b.WriteString("size_t kora_pos = (size_t)(kora_mh % (uint64_t)kora_mp->cap);\n")
	e.emitIndent(indent + 2)
	e.b.WriteString("for (size_t kora_step = 0; kora_step < kora_mp->cap; kora_step++) {\n")
	e.emitIndent(indent + 3)
	e.b.WriteString("if (kora_mp->states[kora_pos] == 0) { break; }\n")
	e.emitIndent(indent + 3)
	fmt.Fprintf(e.b, "if (kora_mp->states[kora_pos] == 1 && %s) { kora_v%d = true; break; }\n", mapKeyEqExpr(placeType.KeyType, "kora_mp->keys[kora_pos]", "kora_mk"), target)
	e.emitIndent(indent + 3)
	e.b.WriteString("kora_pos = (kora_pos + 1) % kora_mp->cap;\n")
	e.emitIndent(indent + 2)
	e.b.WriteString("}\n")
	e.emitIndent(indent + 1)
	e.b.WriteString("}\n")
	e.emitIndent(indent)
	e.b.WriteString("}\n")
}

func (e *emitter) emitMapRemove(v ir.Value, target ir.TempID, assign bool, indent int) {
	placeExpr, placeType := e.formatPlace(v.SrcPlace)
	mCType := cType(placeType)
	kCType := cType(placeType.KeyType)
	e.emitIndent(indent)
	e.b.WriteString("{\n")
	e.emitIndent(indent + 1)
	fmt.Fprintf(e.b, "%s *kora_mp = &%s;\n", mCType, placeExpr)
	e.emitIndent(indent + 1)
	fmt.Fprintf(e.b, "%s kora_mk = %s;\n", kCType, e.tempExpr(v.Left))
	if assign {
		e.emitIndent(indent + 1)
		fmt.Fprintf(e.b, "kora_v%d = false;\n", target)
	}
	e.emitIndent(indent + 1)
	e.b.WriteString("if (kora_mp->cap > 0) {\n")
	e.emitMapHashStmt(placeType.KeyType, "kora_mk", "kora_mh", indent+2)
	e.emitIndent(indent + 2)
	e.b.WriteString("size_t kora_pos = (size_t)(kora_mh % (uint64_t)kora_mp->cap);\n")
	e.emitIndent(indent + 2)
	e.b.WriteString("for (size_t kora_step = 0; kora_step < kora_mp->cap; kora_step++) {\n")
	e.emitIndent(indent + 3)
	e.b.WriteString("if (kora_mp->states[kora_pos] == 0) { break; }\n")
	e.emitIndent(indent + 3)
	fmt.Fprintf(e.b, "if (kora_mp->states[kora_pos] == 1 && %s) {\n", mapKeyEqExpr(placeType.KeyType, "kora_mp->keys[kora_pos]", "kora_mk"))
	if placeType.KeyType.Kind == types.Str {
		e.emitIndent(indent + 4)
		e.b.WriteString("if (kora_mp->arena == NULL && kora_mp->keys[kora_pos].data != NULL) { kora_free((void *)kora_mp->keys[kora_pos].data); }\n")
	}
	e.emitIndent(indent + 4)
	e.b.WriteString("kora_mp->states[kora_pos] = 2;\n")
	e.emitIndent(indent + 4)
	e.b.WriteString("kora_mp->len -= 1;\n")
	e.emitIndent(indent + 4)
	e.b.WriteString("kora_mp->tombstones += 1;\n")
	if assign {
		e.emitIndent(indent + 4)
		fmt.Fprintf(e.b, "kora_v%d = true;\n", target)
	}
	e.emitIndent(indent + 4)
	e.b.WriteString("break;\n")
	e.emitIndent(indent + 3)
	e.b.WriteString("}\n")
	e.emitIndent(indent + 3)
	e.b.WriteString("kora_pos = (kora_pos + 1) % kora_mp->cap;\n")
	e.emitIndent(indent + 2)
	e.b.WriteString("}\n")
	e.emitIndent(indent + 1)
	e.b.WriteString("}\n")
	e.emitIndent(indent)
	e.b.WriteString("}\n")
}

func (e *emitter) emitSpawnHelpers(mod *ir.Module) {
	seen := make(map[string]bool)
	funcsByName := make(map[string]*ir.Function, len(mod.Funcs))
	for _, fn := range mod.Funcs {
		if fn != nil {
			funcsByName[fn.Name] = fn
		}
	}
	var walk func(blk *ir.Block)
	walk = func(blk *ir.Block) {
		if blk == nil {
			return
		}
		for _, stmt := range blk.Stmts {
			switch s := stmt.(type) {
			case *ir.Block:
				walk(s)
			case *ir.IfStmt:
				walk(s.Then)
				walk(s.Else)
			case *ir.WhileStmt:
				walk(s.CondBlock)
				walk(s.Body)
			case *ir.ArenaScopeStmt:
				walk(s.Body)
			case *ir.AssignStmt:
				if s.Value.Op != ir.OpSpawn {
					continue
				}
				callee := s.Value.Callee
				if seen[callee] {
					continue
				}
				seen[callee] = true
				fn := funcsByName[callee]
				if fn == nil {
					continue
				}
				cname := "kora_fn_" + callee
				hasRet := fn.Return != nil && fn.Return.Kind != types.Void
				fmt.Fprintf(e.b, "typedef struct {\n")
				if hasRet {
					fmt.Fprintf(e.b, "    %s result;\n", cType(fn.Return))
				}
				for i, p := range fn.Params {
					fmt.Fprintf(e.b, "    %s a%d;\n", cType(p.Type), i)
				}
				if !hasRet && len(fn.Params) == 0 {
					e.b.WriteString("    int _unused;\n")
				}
				fmt.Fprintf(e.b, "} kora_tstate_%s;\n", cname)
				fmt.Fprintf(e.b, "static void kora_ttramp_%s(void *raw) {\n", cname)
				fmt.Fprintf(e.b, "    kora_tstate_%s *st = (kora_tstate_%s *)raw;\n", cname, cname)
				if len(fn.Params) == 0 && !hasRet {
					e.b.WriteString("    (void)st;\n")
				}
				e.b.WriteString("    ")
				if hasRet {
					e.b.WriteString("st->result = ")
				}
				fmt.Fprintf(e.b, "%s(", cname)
				for i := range fn.Params {
					if i > 0 {
						e.b.WriteString(", ")
					}
					fmt.Fprintf(e.b, "st->a%d", i)
				}
				e.b.WriteString(");\n}\n")
				fmt.Fprintf(e.b, "static void kora_tdrop_%s(void *raw) { kora_free(raw); }\n\n", cname)
			}
		}
	}
	for _, fn := range mod.Funcs {
		if fn != nil {
			walk(fn.Body)
		}
	}
}
