// Package checker performs semantic analysis, bidirectional type checking,
// slice safety validation, match exhaustiveness checking, pass-mode &
// exclusivity checks, move tracking, arena escape analysis, @no_heap
// enforcement, extern fn C ABI validation, bitwise/shift ops,
// wrapping/saturating math, and MMIO builtins for Kora v0.4.
package checker

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"kora/internal/ast"
	"kora/internal/diag"
	"kora/internal/lexer"
	"kora/internal/types"
)

// ParamInfo describes a single parameter in a function signature.
type ParamInfo struct {
	Type    *types.Type
	Mutable bool
}

// FuncSig describes a resolved top-level function or extern function signature.
// Params and ParamModes have identical lengths; ParamModes[i] records the
// parameter passing mode (PassRead, PassMut, or PassTake).
type FuncSig struct {
	Name       string
	Params     []*types.Type
	ParamModes []ast.PassMode
	Return     *types.Type
	NoHeap     bool
	IsKernel   bool
	IsExtern   bool
	Span       diag.Span
}

// CheckOptions configures optional semantic checking behavior.
type CheckOptions struct {
	Freestanding bool
	TestMode     bool
}

// Info holds resolved type information produced by Check / CheckWithOptions.
// VarTypes maps *ast.Param, *ast.LetStmt, *ast.ForStmt, and *ast.MatchArm
// pointers to their resolved types.
// Externs holds declared extern fn signatures (which are also present in Funcs
// with IsExtern == true so call checking reuses the same path).
type Info struct {
	Registry         *types.Registry
	ExprTypes        map[ast.Expr]*types.Type
	VarTypes         map[ast.Node]*types.Type
	Funcs            map[string]*FuncSig
	Externs          map[string]*FuncSig
	SliceAutoCoerce  map[ast.Expr]bool
	RvalueSliceTemps map[ast.Expr]*types.Type
	StringAutoBorrow map[ast.Expr]bool
	ArenaOrigins     map[ast.Expr]*ast.ArenaStmt
	MatchArmValues   map[*ast.MatchExpr]bool
	UsesAlloc        bool
	UsesThreads      bool
	UsesArgs         bool
	UsesStdlib       bool
	Freestanding     bool
	TestMode         bool
}

type binding struct {
	name       string
	typ        *types.Type
	mutable    bool
	isParam    bool
	paramMode  ast.PassMode
	node       ast.Node
	span       diag.Span
	moved      bool
	movedAt    diag.Span
	arenaDepth int
	slicePins  int
	pinnedList *binding
}

func (b *binding) isBorrowedParam() bool {
	return b != nil && b.isParam && b.paramMode != ast.PassTake
}

type scope struct {
	parent      *scope
	vars        map[string]*binding
	pinnedLists []*binding
}

func newScope(parent *scope) *scope {
	return &scope{
		parent: parent,
		vars:   make(map[string]*binding),
	}
}

func (s *scope) lookup(name string) (*binding, bool) {
	for cur := s; cur != nil; cur = cur.parent {
		if b, ok := cur.vars[name]; ok {
			return b, true
		}
	}
	return nil, false
}

type moveEntry struct {
	moved   bool
	movedAt diag.Span
}

type activeArena struct {
	poolBinding *binding
	stmt        *ast.ArenaStmt
	depth       int
}

type loopState struct {
	entryMoved map[*binding]moveEntry
	contMoved  map[*binding]moveEntry
	breakMoved map[*binding]moveEntry
}

type callArgAccess struct {
	arg  ast.Expr
	mode ast.PassMode
	root *binding
}

type funcEntry struct {
	decl *ast.FuncDecl
	sig  *FuncSig
}

type flowResult struct {
	returns  bool
	diverges bool
}

type checker struct {
	diags      *diag.Bag
	info       *Info
	scope      *scope
	curFunc    *FuncSig
	loopDepth  int
	loopStack  []*loopState
	arenaStack []activeArena
	arenaDepth map[ast.Expr]int
}

// Check type-checks prog using default hosted options and records diagnostics in diags.
func Check(prog *ast.Program, diags *diag.Bag) *Info {
	return CheckWithOptions(prog, diags, CheckOptions{})
}

// CheckWithOptions type-checks prog using a three-pass semantic check (type
// declarations, function & extern signatures, function bodies) configured by
// opts, and records diagnostics in diags.
func CheckWithOptions(prog *ast.Program, diags *diag.Bag, opts CheckOptions) *Info {
	info := &Info{
		Registry:         types.NewRegistry(),
		ExprTypes:        make(map[ast.Expr]*types.Type),
		VarTypes:         make(map[ast.Node]*types.Type),
		Funcs:            make(map[string]*FuncSig),
		Externs:          make(map[string]*FuncSig),
		SliceAutoCoerce:  make(map[ast.Expr]bool),
		RvalueSliceTemps: make(map[ast.Expr]*types.Type),
		StringAutoBorrow: make(map[ast.Expr]bool),
		ArenaOrigins:     make(map[ast.Expr]*ast.ArenaStmt),
		MatchArmValues:   make(map[*ast.MatchExpr]bool),
		Freestanding:     opts.Freestanding,
		TestMode:         opts.TestMode,
	}
	if prog == nil {
		return info
	}
	c := &checker{
		diags:      diags,
		info:       info,
		arenaDepth: make(map[ast.Expr]int),
	}

	// Pass 1: collect and validate struct/enum declarations and check cycles.
	c.collectTypes(prog)

	// Pass 2: collect top-level function and extern signatures and validate main.
	entries := c.collectFuncs(prog)
	c.collectExternFuncs(prog)
	c.checkMain(prog)

	// Pass 3: check function bodies.
	for _, entry := range entries {
		c.checkFunc(entry.decl, entry.sig)
	}

	return info
}

func (c *checker) error(span diag.Span, code, msg, suggestion string) {
	if c.diags != nil {
		c.diags.Add(span, code, msg, suggestion)
	}
}

func isReservedTypeName(name string) bool {
	switch name {
	case "i8", "i16", "i32", "i64", "int",
		"u8", "u16", "u32", "u64", "byte",
		"f32", "f64", "float",
		"bool", "str", "void", "never",
		"Result", "Ok", "Err",
		"List", "String", "Arena":
		return true
	default:
		return false
	}
}

func isReservedFuncName(name string) bool {
	switch name {
	case "print", "println", "Ok", "Err", "Result",
		"List", "String", "Arena",
		"push", "pop", "clear",
		"to_string", "push_str", "clear_str",
		"arena_reset", "arena_used", "arena_cap",
		"wrapping_add", "wrapping_sub", "wrapping_mul",
		"saturating_add", "saturating_sub", "saturating_mul",
		"mmio_read_u8", "mmio_write_u8",
		"mmio_read_u16", "mmio_write_u16",
		"mmio_read_u32", "mmio_write_u32",
		"assert", "assert_eq", "sort",
		"Deque", "Map", "Tensor",
		"push_back", "push_front", "pop_back", "pop_front", "clear_deque",
		"map_set", "map_get", "map_has", "map_remove", "clear_map",
		"tensor_get", "tensor_set", "tensor_fill",
		"tensor_add", "tensor_sub", "tensor_mul", "tensor_scale",
		"tensor_dot", "tensor_matmul", "tensor_matmul_par", "tensor_transpose", "tensor_relu",
		"tensor_sigmoid", "tensor_tanh", "tensor_softmax",
		"tensor_sum", "tensor_argmax",
		"join":
		return true
	default:
		return IsV11StdlibBuiltin(name)
	}
}

func (c *checker) inNoHeap() bool {
	return c.curFunc != nil && c.curFunc.NoHeap
}

func (c *checker) markAllocIfNeeded(t *types.Type) {
	if t != nil && c.info.Registry.UsesAllocType(t) {
		c.info.UsesAlloc = true
	}
}

func (c *checker) isActiveArenaPool(b *binding) bool {
	if b == nil {
		return false
	}
	for _, a := range c.arenaStack {
		if a.poolBinding == b {
			return true
		}
	}
	return false
}

func (c *checker) currentArenaDepth() int {
	return len(c.arenaStack)
}

func (c *checker) setExprArenaDepth(expr ast.Expr, depth int) {
	if expr != nil && depth > 0 {
		c.arenaDepth[expr] = depth
	}
}

func (c *checker) exprArenaDepth(expr ast.Expr) int {
	if expr == nil {
		return 0
	}
	if d, ok := c.arenaDepth[expr]; ok {
		return d
	}
	switch e := expr.(type) {
	case *ast.IdentExpr:
		if b, ok := c.scope.lookup(e.Name); ok && c.info.Registry.IsOwning(b.typ) {
			return b.arenaDepth
		}
	case *ast.FieldExpr:
		if !c.isEnumUnitOrPayloadRef(e) {
			return c.exprArenaDepth(e.Object)
		}
	case *ast.IndexExpr:
		return c.exprArenaDepth(e.Object)
	case *ast.TryExpr:
		return c.exprArenaDepth(e.Value)
	}
	return 0
}

func (c *checker) snapshotMoved() map[*binding]moveEntry {
	snap := make(map[*binding]moveEntry)
	for cur := c.scope; cur != nil; cur = cur.parent {
		for _, b := range cur.vars {
			snap[b] = moveEntry{moved: b.moved, movedAt: b.movedAt}
		}
	}
	return snap
}

func (c *checker) restoreMoved(snap map[*binding]moveEntry) {
	for b, st := range snap {
		b.moved = st.moved
		b.movedAt = st.movedAt
	}
}

func (c *checker) applyMoved(snap map[*binding]moveEntry) {
	c.restoreMoved(snap)
}

func copyMoved(snap map[*binding]moveEntry) map[*binding]moveEntry {
	out := make(map[*binding]moveEntry, len(snap))
	for k, v := range snap {
		out[k] = v
	}
	return out
}

func mergeMovedInto(dst, src map[*binding]moveEntry) {
	for b, st := range src {
		if !st.moved {
			continue
		}
		if cur, ok := dst[b]; !ok || !cur.moved {
			dst[b] = st
		}
	}
}

func mergeExistingMovedInto(dst, src, tracked map[*binding]moveEntry) {
	for b := range tracked {
		st := src[b]
		if !st.moved {
			continue
		}
		if cur, ok := dst[b]; !ok || !cur.moved {
			dst[b] = st
		}
	}
}

func isPlaceProjection(expr ast.Expr) bool {
	switch expr.(type) {
	case *ast.FieldExpr, *ast.IndexExpr:
		return true
	default:
		return false
	}
}

func conflictMode(a, b ast.PassMode) string {
	if a == ast.PassTake || b == ast.PassTake {
		return "take"
	}
	return "mut"
}

func isPrintBuiltin(name string) bool {
	return name == "print" || name == "println"
}

// --- Pass 1: Type declarations ---

func (c *checker) collectTypes(prog *ast.Program) {
	var validStructs []*ast.StructDecl
	var validEnums []*ast.EnumDecl

	// Pass 1a: register names first so forward references resolve cleanly.
	for _, sd := range prog.Structs {
		if sd == nil {
			continue
		}
		if isReservedTypeName(sd.Name) {
			c.error(
				sd.Span,
				"E2002",
				fmt.Sprintf("cannot declare struct with reserved name '%s'", sd.Name),
				fmt.Sprintf("rename struct '%s' to a non-reserved identifier", sd.Name),
			)
			continue
		}
		if !c.info.Registry.DefineStruct(&types.StructDef{Name: sd.Name}) {
			c.error(
				sd.Span,
				"E2002",
				fmt.Sprintf("duplicate type declaration '%s'", sd.Name),
				fmt.Sprintf("rename or remove the duplicate definition of '%s'", sd.Name),
			)
			continue
		}
		validStructs = append(validStructs, sd)
	}

	for _, ed := range prog.Enums {
		if ed == nil {
			continue
		}
		if isReservedTypeName(ed.Name) {
			c.error(
				ed.Span,
				"E2002",
				fmt.Sprintf("cannot declare enum with reserved name '%s'", ed.Name),
				fmt.Sprintf("rename enum '%s' to a non-reserved identifier", ed.Name),
			)
			continue
		}
		if !c.info.Registry.DefineEnum(&types.EnumDef{Name: ed.Name}) {
			c.error(
				ed.Span,
				"E2002",
				fmt.Sprintf("duplicate type declaration '%s'", ed.Name),
				fmt.Sprintf("rename or remove the duplicate definition of '%s'", ed.Name),
			)
			continue
		}
		validEnums = append(validEnums, ed)
	}

	// Pass 1b: resolve struct fields and enum variant payloads.
	for _, sd := range validStructs {
		def, _ := c.info.Registry.LookupStruct(sd.Name)
		if len(sd.Fields) == 0 {
			c.error(
				sd.Span,
				"E2003",
				fmt.Sprintf("empty struct '%s' is not allowed in v0.2", sd.Name),
				"add at least one field to the struct",
			)
			continue
		}
		seen := make(map[string]bool, len(sd.Fields))
		for _, f := range sd.Fields {
			if seen[f.Name] {
				c.error(
					f.Span,
					"E2002",
					fmt.Sprintf("duplicate field '%s' in struct '%s'", f.Name, sd.Name),
					fmt.Sprintf("rename the duplicate field '%s'", f.Name),
				)
				continue
			}
			seen[f.Name] = true
			ft := c.resolveType(f.Type, f.Span)
			if ft.Kind == types.Void {
				c.error(
					f.Span,
					"E2003",
					fmt.Sprintf("struct field '%s.%s' cannot have type 'void'", sd.Name, f.Name),
					"use a concrete value type",
				)
				ft = types.TypeUnknown
			} else if ft.Kind != types.Unknown && c.info.Registry.TypeContainsSlice(ft) {
				c.error(
					f.Span,
					"E2013",
					fmt.Sprintf("struct field '%s.%s' cannot contain slice type '%s' in v0.2", sd.Name, f.Name, ft.String()),
					"use a fixed-size array '[T; N]' instead of a slice inside structs",
				)
				ft = types.TypeUnknown
			}
			def.Fields = append(def.Fields, types.StructField{Name: f.Name, Type: ft})
		}
	}

	for _, ed := range validEnums {
		def, _ := c.info.Registry.LookupEnum(ed.Name)
		if len(ed.Variants) == 0 {
			c.error(
				ed.Span,
				"E2003",
				fmt.Sprintf("empty enum '%s' is not allowed in v0.2", ed.Name),
				"add at least one variant to the enum",
			)
			continue
		}
		seen := make(map[string]bool, len(ed.Variants))
		for i, v := range ed.Variants {
			if seen[v.Name] {
				c.error(
					v.Span,
					"E2002",
					fmt.Sprintf("duplicate variant '%s' in enum '%s'", v.Name, ed.Name),
					fmt.Sprintf("rename the duplicate variant '%s'", v.Name),
				)
				continue
			}
			seen[v.Name] = true
			var payload *types.Type
			if v.Payload != nil {
				pt := c.resolveType(v.Payload, v.Span)
				if pt.Kind == types.Void {
					c.error(
						v.Span,
						"E2003",
						fmt.Sprintf("enum variant '%s.%s' payload cannot have type 'void'", ed.Name, v.Name),
						"omit the payload parentheses for a unit variant",
					)
					pt = types.TypeUnknown
				} else if pt.Kind != types.Unknown && c.info.Registry.TypeContainsSlice(pt) {
					c.error(
						v.Span,
						"E2013",
						fmt.Sprintf("enum variant '%s.%s' cannot contain slice type '%s' in v0.2", ed.Name, v.Name, pt.String()),
						"use a fixed-size array '[T; N]' instead of a slice inside enums",
					)
					pt = types.TypeUnknown
				}
				payload = pt
			}
			def.Variants = append(def.Variants, types.EnumVariant{
				Name:    v.Name,
				Tag:     int32(i),
				Payload: payload,
			})
		}
	}

	// Pass 1c: detect by-value cycles across structs/enums.
	cycles := c.info.Registry.DetectCycles()
	for _, cyc := range cycles {
		span := diag.Span{Line: 1, Col: 1}
		if len(cyc) > 0 {
			name := cyc[0]
			for _, sd := range validStructs {
				if sd.Name == name {
					span = sd.Span
					break
				}
			}
			for _, ed := range validEnums {
				if ed.Name == name {
					span = ed.Span
					break
				}
			}
		}
		c.error(
			span,
			"E2003",
			fmt.Sprintf("recursive by-value type cycle: %s", strings.Join(cyc, " -> ")),
			"break the cycle; recursive by-value structs and enums are not allowed in v0.2",
		)
	}
}

func (c *checker) resolveType(te ast.TypeExpr, fallback diag.Span) *types.Type {
	if te == nil {
		return types.TypeUnknown
	}
	switch t := te.(type) {
	case *ast.NamedType:
		if pt, ok := types.LookupPrimitive(t.Name); ok {
			c.markAllocIfNeeded(pt)
			return pt
		}
		if _, ok := c.info.Registry.LookupStruct(t.Name); ok {
			return types.NewStruct(t.Name)
		}
		if _, ok := c.info.Registry.LookupEnum(t.Name); ok {
			return types.NewEnum(t.Name)
		}
		c.error(
			t.Span,
			"E2003",
			fmt.Sprintf("unknown type '%s'", t.Name),
			"use a primitive type (i8..i64, u8..u64, f32, f64, bool, str, String, Arena), List<T>, Result<T, E>, or a declared struct/enum",
		)
		return types.TypeUnknown

	case *ast.ArrayType:
		elem := c.resolveType(t.Elem, t.Span)
		n, ok := c.parsePositiveLen(t.LenRaw, t.Span, "array length")
		if elem.Kind == types.Void {
			c.error(
				t.Span,
				"E2003",
				"array element type cannot be 'void'",
				"use a concrete value type as the array element",
			)
			return types.TypeUnknown
		}
		if elem.Kind != types.Unknown && c.info.Registry.TypeContainsSlice(elem) {
			c.error(
				t.Span,
				"E2013",
				fmt.Sprintf("arrays cannot contain slice type '%s' in v0.2", elem.String()),
				"arrays of slices ([[]T; N]) are forbidden in v0.2",
			)
			return types.TypeUnknown
		}
		if elem.Kind == types.Unknown || !ok {
			return types.TypeUnknown
		}
		return types.NewArray(elem, n)

	case *ast.SliceType:
		elem := c.resolveType(t.Elem, t.Span)
		if elem.Kind == types.Void {
			c.error(
				t.Span,
				"E2003",
				"slice element type cannot be 'void'",
				"use a concrete value type as the slice element",
			)
			return types.TypeUnknown
		}
		if elem.Kind != types.Unknown && c.info.Registry.TypeContainsSlice(elem) {
			c.error(
				t.Span,
				"E2013",
				fmt.Sprintf("nested slices are not allowed in v0.2 ('[]%s')", elem.String()),
				"slice elements cannot be or contain slices in v0.2",
			)
			return types.TypeUnknown
		}
		if elem.Kind == types.Unknown {
			return types.TypeUnknown
		}
		return types.NewSlice(elem)

	case *ast.ResultType:
		okT := c.resolveType(t.Ok, t.Span)
		errT := c.resolveType(t.Err, t.Span)
		bad := false
		if okT.Kind == types.Void {
			c.error(t.Span, "E2003", "Result 'Ok' type cannot be 'void'", "use a concrete value type for Result<T, E>")
			bad = true
		} else if okT.Kind != types.Unknown && c.info.Registry.TypeContainsSlice(okT) {
			c.error(t.Span, "E2013", fmt.Sprintf("Result 'Ok' type cannot contain slice type '%s' in v0.2", okT.String()), "Result cannot carry slices in v0.2")
			bad = true
		}
		if errT.Kind == types.Void {
			c.error(t.Span, "E2003", "Result 'Err' type cannot be 'void'", "use a concrete value type for Result<T, E>")
			bad = true
		} else if errT.Kind != types.Unknown && c.info.Registry.TypeContainsSlice(errT) {
			c.error(t.Span, "E2013", fmt.Sprintf("Result 'Err' type cannot contain slice type '%s' in v0.2", errT.String()), "Result cannot carry slices in v0.2")
			bad = true
		}
		if bad || okT.Kind == types.Unknown || errT.Kind == types.Unknown {
			return types.TypeUnknown
		}
		return types.NewResult(okT, errT)

	case *ast.TaskType:
		c.info.UsesAlloc = true
		c.info.UsesThreads = true
		elem := c.resolveType(t.Elem, t.Span)
		if elem.Kind != types.Unknown && elem.Kind != types.Void && !c.info.Registry.IsCopy(elem) {
			c.error(t.Span, "E2004", fmt.Sprintf("Task result type must be Copy or void, got '%s'", elem.String()), "return a Copy type or void from spawned functions")
			return types.TypeUnknown
		}
		return types.NewTask(elem)

	case *ast.DequeType:
		c.info.UsesAlloc = true
		elem := c.resolveType(t.Elem, t.Span)
		if elem.Kind == types.Void {
			c.error(t.Span, "E2003", "Deque element type cannot be 'void'", "use a concrete value type as the Deque element")
			return types.TypeUnknown
		}
		if elem.Kind != types.Unknown && c.info.Registry.TypeContainsSlice(elem) {
			c.error(t.Span, "E2013", fmt.Sprintf("Deque cannot contain slice type '%s'", elem.String()), "use an owning type or fixed-size array '[T; N]' inside Deque<T>")
			return types.TypeUnknown
		}
		if elem.Kind == types.Unknown {
			return types.TypeUnknown
		}
		return types.NewDeque(elem)

	case *ast.MapType:
		c.info.UsesAlloc = true
		key := c.resolveType(t.Key, t.Span)
		val := c.resolveType(t.Val, t.Span)
		bad := false
		if key.Kind != types.Unknown && !key.IsInt() && key.Kind != types.Str {
			c.error(t.Span, "E2004", fmt.Sprintf("Map key type must be an integer or 'str', got '%s'", key.String()), "use i8..i64, u8..u64, or str as the Map key type")
			bad = true
		}
		if val.Kind == types.Void {
			c.error(t.Span, "E2003", "Map value type cannot be 'void'", "use a Copy value type for Map<K, V>")
			bad = true
		} else if val.Kind != types.Unknown && c.info.Registry.IsOwning(val) {
			c.error(t.Span, "E2004", fmt.Sprintf("Map value type must be Copy in v0.5b, got '%s'", val.String()), "use a non-owning Copy type as the Map value")
			bad = true
		}
		if bad || key.Kind == types.Unknown || val.Kind == types.Unknown {
			return types.TypeUnknown
		}
		return types.NewMap(key, val)

	case *ast.TensorType:
		c.info.UsesAlloc = true
		elem := c.resolveType(t.Elem, t.Span)
		if elem.Kind != types.Unknown && !elem.IsNumeric() {
			c.error(t.Span, "E2004", fmt.Sprintf("Tensor element type must be numeric, got '%s'", elem.String()), "use f32, f64, i32, i64, or u8 as the Tensor element type")
			return types.TypeUnknown
		}
		if elem.Kind == types.Unknown {
			return types.TypeUnknown
		}
		return types.NewTensor(elem)

	case *ast.ListType:
		c.info.UsesAlloc = true
		elem := c.resolveType(t.Elem, t.Span)
		if elem.Kind == types.Void {
			c.error(
				t.Span,
				"E2003",
				"List element type cannot be 'void'",
				"use a concrete value type as the List element",
			)
			return types.TypeUnknown
		}
		if elem.Kind != types.Unknown && c.info.Registry.TypeContainsSlice(elem) {
			c.error(
				t.Span,
				"E2013",
				fmt.Sprintf("List cannot contain slice type '%s'", elem.String()),
				"use an owning type or fixed-size array '[T; N]' inside List<T>",
			)
			return types.TypeUnknown
		}
		if elem.Kind == types.Unknown {
			return types.TypeUnknown
		}
		return types.NewList(elem)

	default:
		_ = fallback
		return types.TypeUnknown
	}
}

func (c *checker) parsePositiveLen(raw string, span diag.Span, what string) (int, bool) {
	val, err := ast.ParseIntRaw(raw)
	if err != nil || val < 1 || val > uint64(math.MaxInt) {
		c.error(
			span,
			"E2003",
			fmt.Sprintf("%s must be a positive integer constant (>= 1), got '%s'", what, raw),
			"use a positive integer literal such as 1, 4, or 16",
		)
		return 0, false
	}
	return int(val), true
}

// --- Pass 2: Function & extern signatures ---

func (c *checker) checkAttrs(attrs []ast.Attr, declName string) {
	for _, attr := range attrs {
		if attr.Name != "no_heap" && attr.Name != "test" && attr.Name != "kernel" {
			c.error(
				attr.Span,
				"E2020",
				fmt.Sprintf("unknown attribute '@%s' on '%s'", attr.Name, declName),
				"only '@no_heap', '@test', and '@kernel' are supported",
			)
		}
		// Duplicate attributes are already reported by the parser with E2020.
	}
}

func (c *checker) collectFuncs(prog *ast.Program) []funcEntry {
	entries := make([]funcEntry, 0, len(prog.Funcs))
	for _, fn := range prog.Funcs {
		if fn == nil {
			continue
		}
		c.checkAttrs(fn.Attrs, fn.Name)
		if fn.IsTest {
			if len(fn.Params) != 0 {
				c.error(
					fn.Span,
					"E2020",
					fmt.Sprintf("@test function '%s' must take no parameters", fn.Name),
					"remove all parameters from the '@test' function",
				)
			}
			if fn.ReturnType != nil {
				c.error(
					fn.ReturnType.NodeSpan(),
					"E2020",
					fmt.Sprintf("@test function '%s' must have void return type", fn.Name),
					"remove the return type from the '@test' function",
				)
			}
		}
		if isReservedFuncName(fn.Name) {
			c.error(
				fn.Span,
				"E2002",
				fmt.Sprintf("cannot redefine builtin or reserved function '%s'", fn.Name),
				fmt.Sprintf("rename function '%s' to a non-reserved identifier", fn.Name),
			)
			continue
		}
		if _, exists := c.info.Funcs[fn.Name]; exists {
			c.error(
				fn.Span,
				"E2002",
				fmt.Sprintf("duplicate function declaration '%s'", fn.Name),
				fmt.Sprintf("rename or remove the duplicate definition of '%s'", fn.Name),
			)
			continue
		}

		paramTypes := make([]*types.Type, len(fn.Params))
		paramModes := make([]ast.PassMode, len(fn.Params))
		for i := range fn.Params {
			p := &fn.Params[i]
			pt := c.resolveType(p.Type, p.Span)
			if pt.Kind == types.Void {
				c.error(
					p.Span,
					"E2003",
					fmt.Sprintf("parameter '%s' cannot have type 'void'", p.Name),
					"use a value type for function parameters",
				)
				pt = types.TypeUnknown
			}
			mode := p.Mode
			if p.Mutable && mode == ast.PassRead {
				mode = ast.PassMut
			}
			allowKernelTensor := fn.IsKernel && pt.Kind == types.Tensor && mode != ast.PassTake
			if fn.NoHeap && pt.Kind != types.Unknown && c.info.Registry.IsOwning(pt) && !allowKernelTensor {
				c.error(
					p.Span,
					"E2020",
					fmt.Sprintf("@no_heap function '%s' parameter '%s' cannot have owning type '%s'", fn.Name, p.Name, pt.String()),
					"use a Copy type or remove '@no_heap' from this function",
				)
			}
			c.markAllocIfNeeded(pt)
			paramTypes[i] = pt
			paramModes[i] = mode
			c.info.VarTypes[p] = pt
		}

		retType := types.TypeVoid
		if fn.ReturnType != nil {
			retType = c.resolveType(fn.ReturnType, fn.Span)
			if retType.Kind != types.Unknown && c.info.Registry.TypeContainsSlice(retType) {
				c.error(
					fn.ReturnType.NodeSpan(),
					"E2013",
					fmt.Sprintf("function '%s' cannot return slice type '%s' in v0.2", fn.Name, retType.String()),
					"return a fixed-size array '[T; N]' or struct instead of a slice",
				)
				retType = types.TypeUnknown
			}
			if fn.NoHeap && retType.Kind != types.Unknown && c.info.Registry.IsOwning(retType) {
				c.error(
					fn.ReturnType.NodeSpan(),
					"E2020",
					fmt.Sprintf("@no_heap function '%s' cannot return owning type '%s'", fn.Name, retType.String()),
					"return a Copy type or remove '@no_heap' from this function",
				)
			}
			c.markAllocIfNeeded(retType)
		}

		sig := &FuncSig{
			Name:       fn.Name,
			Params:     paramTypes,
			ParamModes: paramModes,
			Return:     retType,
			NoHeap:     fn.NoHeap || fn.IsKernel,
			IsKernel:   fn.IsKernel,
			Span:       fn.Span,
		}
		if fn.IsKernel {
			for i, pt := range paramTypes {
				if pt == nil || pt.Kind == types.Unknown {
					continue
				}
				if paramModes[i] == ast.PassTake && c.info.Registry.IsOwning(pt) {
					c.error(
						fn.Params[i].Span,
						"E2020",
						fmt.Sprintf("@kernel function '%s' cannot take ownership of '%s' parameter '%s'", fn.Name, pt.String(), fn.Params[i].Name),
						"pass Copy scalars or borrow Tensor/slice views with read or 'mut'",
					)
				}
			}
		}
		c.info.Funcs[fn.Name] = sig
		entries = append(entries, funcEntry{decl: fn, sig: sig})
	}
	return entries
}

// externValueTypeError returns "" if t is a C-ABI-safe numeric primitive, bool,
// or Copy struct whose fields transitively satisfy the same rule. Otherwise it
// returns a human-readable explanation of the offending type or nested field.
func (c *checker) externValueTypeError(t *types.Type, visiting map[string]bool) string {
	if t == nil || t.Kind == types.Unknown {
		return ""
	}
	if t.IsNumeric() || t.Kind == types.Bool {
		return ""
	}
	if t.Kind == types.Struct {
		if visiting[t.Name] {
			return ""
		}
		def, ok := c.info.Registry.LookupStruct(t.Name)
		if !ok {
			return ""
		}
		visiting[t.Name] = true
		defer delete(visiting, t.Name)
		for _, f := range def.Fields {
			if reason := c.externValueTypeError(f.Type, visiting); reason != "" {
				return fmt.Sprintf("struct '%s' field '%s' (%s)", t.Name, f.Name, reason)
			}
		}
		return ""
	}
	return fmt.Sprintf("type '%s' is not C-ABI-safe", t.String())
}

func (c *checker) collectExternFuncs(prog *ast.Program) {
	for _, ext := range prog.Externs {
		if ext == nil {
			continue
		}
		c.checkAttrs(ext.Attrs, ext.Name)
		if ext.Name == "main" {
			c.error(
				ext.Span,
				"E2002",
				"cannot declare extern function 'main'",
				"rename the extern function; 'main' is reserved for the Kora entry point",
			)
			continue
		}
		if strings.HasPrefix(ext.Name, "kora_") {
			c.error(
				ext.Span,
				"E2002",
				fmt.Sprintf("cannot declare extern function '%s' with reserved 'kora_' prefix", ext.Name),
				"rename the extern function to avoid colliding with Kora runtime or generated C symbols",
			)
			continue
		}
		if isReservedFuncName(ext.Name) {
			c.error(
				ext.Span,
				"E2002",
				fmt.Sprintf("cannot redefine builtin or reserved function '%s'", ext.Name),
				fmt.Sprintf("rename extern function '%s' to a non-reserved identifier", ext.Name),
			)
			continue
		}
		if _, exists := c.info.Funcs[ext.Name]; exists {
			c.error(
				ext.Span,
				"E2002",
				fmt.Sprintf("duplicate function declaration '%s'", ext.Name),
				fmt.Sprintf("rename or remove the conflicting declaration of '%s'", ext.Name),
			)
			continue
		}

		paramTypes := make([]*types.Type, len(ext.Params))
		paramModes := make([]ast.PassMode, len(ext.Params))
		seenParams := make(map[string]bool, len(ext.Params))
		for i := range ext.Params {
			p := &ext.Params[i]
			if seenParams[p.Name] {
				c.error(
					p.Span,
					"E2002",
					fmt.Sprintf("duplicate parameter '%s' in extern function '%s'", p.Name, ext.Name),
					fmt.Sprintf("rename the duplicate parameter '%s'", p.Name),
				)
			}
			seenParams[p.Name] = true
			pt := c.resolveType(p.Type, p.Span)
			if pt.Kind == types.Void {
				c.error(
					p.Span,
					"E2003",
					fmt.Sprintf("parameter '%s' cannot have type 'void'", p.Name),
					"use a C-ABI-safe value type for extern function parameters",
				)
				pt = types.TypeUnknown
			} else if pt.Kind != types.Unknown && pt.Kind != types.Str {
				if reason := c.externValueTypeError(pt, make(map[string]bool)); reason != "" {
					c.error(
						p.Span,
						"E2021",
						fmt.Sprintf("extern function '%s' parameter '%s' is not C-ABI-safe: %s", ext.Name, p.Name, reason),
						"extern fn parameters only allow numeric primitives, bool, str, and plain C-layout structs",
					)
				}
			}
			mode := p.Mode
			if p.Mutable && mode == ast.PassRead {
				mode = ast.PassMut
			}
			if mode == ast.PassMut || mode == ast.PassTake {
				c.error(
					p.Span,
					"E2008",
					fmt.Sprintf("extern function '%s' parameter '%s' cannot use '%s' pass mode in v0.4", ext.Name, p.Name, mode.String()),
					"pass extern function parameters by value (omit 'mut' and 'take')",
				)
				mode = ast.PassRead
			}
			paramTypes[i] = pt
			paramModes[i] = mode
			c.info.VarTypes[p] = pt
		}

		retType := types.TypeVoid
		if ext.ReturnType != nil {
			retType = c.resolveType(ext.ReturnType, ext.Span)
			if retType.Kind != types.Unknown && retType.Kind != types.Void {
				if reason := c.externValueTypeError(retType, make(map[string]bool)); reason != "" {
					c.error(
						ext.ReturnType.NodeSpan(),
						"E2021",
						fmt.Sprintf("extern function '%s' return type is not C-ABI-safe: %s", ext.Name, reason),
						"extern fn return types only allow void, numeric primitives, bool, and plain C-layout structs",
					)
				}
			}
		}

		sig := &FuncSig{
			Name:       ext.Name,
			Params:     paramTypes,
			ParamModes: paramModes,
			Return:     retType,
			NoHeap:     ext.NoHeap,
			IsExtern:   true,
			Span:       ext.Span,
		}
		c.info.Funcs[ext.Name] = sig
		c.info.Externs[ext.Name] = sig
	}
}

func (c *checker) checkMain(prog *ast.Program) {
	mainSig, ok := c.info.Funcs["main"]
	if !ok {
		if c.info.Freestanding {
			return
		}
		span := diag.Span{Line: 1, Col: 1}
		if len(prog.Funcs) > 0 && prog.Funcs[0] != nil {
			span.File = prog.Funcs[0].Span.File
		}
		c.error(
			span,
			"E2011",
			"missing entry-point function 'main'",
			"define 'fn main() { ... }'",
		)
		return
	}
	if len(mainSig.Params) != 0 {
		c.error(
			mainSig.Span,
			"E2011",
			"function 'main' must not declare parameters",
			"change signature to 'fn main()'",
		)
	}
	if mainSig.Return.Kind != types.Void && mainSig.Return.Kind != types.Unknown {
		c.error(
			mainSig.Span,
			"E2011",
			fmt.Sprintf("function 'main' must have void return type, got '%s'", mainSig.Return.String()),
			"remove the return type annotation or use '-> void'",
		)
	}
}

// --- Pass 3: Function bodies & statements ---

func (c *checker) checkFunc(fn *ast.FuncDecl, sig *FuncSig) {
	prevFunc := c.curFunc
	prevScope := c.scope
	prevLoop := c.loopDepth
	prevLoopStack := c.loopStack
	prevArenaStack := c.arenaStack

	c.curFunc = sig
	c.loopDepth = 0
	c.loopStack = nil
	c.arenaStack = nil
	fnScope := newScope(nil)
	c.scope = fnScope

	for i := range fn.Params {
		p := &fn.Params[i]
		if _, dup := fnScope.vars[p.Name]; dup {
			c.error(
				p.Span,
				"E2002",
				fmt.Sprintf("duplicate parameter '%s' in function '%s'", p.Name, fn.Name),
				fmt.Sprintf("rename the duplicate parameter '%s'", p.Name),
			)
			continue
		}
		mode := sig.ParamModes[i]
		fnScope.vars[p.Name] = &binding{
			name:      p.Name,
			typ:       sig.Params[i],
			mutable:   mode == ast.PassMut,
			isParam:   true,
			paramMode: mode,
			node:      p,
			span:      p.Span,
		}
	}

	for _, req := range fn.Requires {
		rt := c.checkExpr(req, types.TypeBool)
		if rt.Kind != types.Unknown && rt.Kind != types.Bool {
			c.error(req.NodeSpan(), "E2004", fmt.Sprintf("requires contract must be 'bool', got '%s'", rt.String()), "write a boolean precondition expression")
		}
	}

	bodyFlow := flowResult{}
	if fn.Body != nil {
		bodyFlow = c.checkBlockFlow(fn.Body)
	}

	if len(fn.Ensures) > 0 {
		ensScope := newScope(fnScope)
		prevScope2 := c.scope
		c.scope = ensScope
		if sig.Return.Kind != types.Void && sig.Return.Kind != types.Unknown {
			ensScope.vars["result"] = &binding{
				name:    "result",
				typ:     sig.Return,
				mutable: false,
				span:    fn.Span,
			}
		}
		for _, ens := range fn.Ensures {
			et := c.checkExpr(ens, types.TypeBool)
			if et.Kind != types.Unknown && et.Kind != types.Bool {
				c.error(ens.NodeSpan(), "E2004", fmt.Sprintf("ensures contract must be 'bool', got '%s'", et.String()), "write a boolean postcondition expression")
			}
		}
		c.popScope(prevScope2)
	}

	if sig.Return.Kind != types.Void && sig.Return.Kind != types.Unknown && !bodyFlow.returns {
		c.error(
			fn.Span,
			"E2006",
			fmt.Sprintf("missing return statement in function '%s' returning '%s'", fn.Name, sig.Return.String()),
			fmt.Sprintf("ensure every control-flow path returns a '%s' value", sig.Return.String()),
		)
	}

	c.curFunc = prevFunc
	c.popScope(prevScope)
	c.loopDepth = prevLoop
	c.loopStack = prevLoopStack
	c.arenaStack = prevArenaStack
}

func (c *checker) popScope(prev *scope) {
	if c.scope != nil {
		for _, b := range c.scope.pinnedLists {
			if b.slicePins > 0 {
				b.slicePins--
			}
		}
	}
	c.scope = prev
}

func (c *checker) checkBlockFlow(block *ast.BlockStmt) flowResult {
	if block == nil {
		return flowResult{}
	}
	prev := c.scope
	c.scope = newScope(prev)
	defer func() { c.popScope(prev) }()
	return c.checkStmtsFlow(block.Stmts)
}

func (c *checker) checkStmtsFlow(stmts []ast.Stmt) flowResult {
	var res flowResult
	for _, stmt := range stmts {
		sr := c.checkStmtFlow(stmt)
		if sr.returns {
			res.returns = true
		}
		if sr.diverges {
			res.diverges = true
		}
	}
	return res
}

func (c *checker) checkStmtFlow(stmt ast.Stmt) flowResult {
	if stmt == nil {
		return flowResult{}
	}
	switch s := stmt.(type) {
	case *ast.BlockStmt:
		return c.checkBlockFlow(s)

	case *ast.LetStmt:
		var annotType *types.Type
		var expected *types.Type
		if s.Type != nil {
			annotType = c.resolveType(s.Type, s.Span)
			if annotType.Kind == types.Void {
				c.error(
					s.Span,
					"E2003",
					fmt.Sprintf("variable '%s' cannot have type 'void'", s.Name),
					"use a concrete value type",
				)
				annotType = types.TypeUnknown
			} else if annotType.Kind != types.Unknown {
				expected = annotType
			}
		}

		initType, initFlow := c.checkValueExprFlow(s.Init, expected)
		varType := types.TypeUnknown

		var pinnedList *binding
		if s.Type != nil {
			varType = annotType
			if varType.Kind != types.Unknown && initType.Kind != types.Unknown && initType.Kind != types.Never {
				if varType.Kind == types.Slice && (initType.Kind == types.Array || initType.Kind == types.List) && varType.Elem.Equal(initType.Elem) {
					c.info.SliceAutoCoerce[s.Init] = true
					c.checkSliceSource(s.Init, s.Mutable, s.Span)
					pinnedList = c.findPinnedListRoot(s.Init)
				} else if varType.Kind == types.Slice && initType.Kind == types.Slice && varType.Elem.Equal(initType.Elem) {
					c.checkSliceSource(s.Init, s.Mutable, s.Span)
					pinnedList = c.findPinnedListRoot(s.Init)
				} else if !varType.Equal(initType) {
					c.error(
						s.Span,
						"E2004",
						fmt.Sprintf("cannot initialize variable '%s' of type '%s' with '%s'", s.Name, varType.String(), initType.String()),
						expectedMismatchSuggestion(varType, initType),
					)
				} else {
					c.moveValue(s.Init, initType)
				}
			}
		} else {
			if initType.Kind == types.Void {
				c.error(
					s.Span,
					"E2004",
					fmt.Sprintf("cannot bind 'void' expression to variable '%s'", s.Name),
					"call a function that returns a value",
				)
			} else {
				varType = initType
				if varType.Kind == types.Slice {
					c.checkSliceSource(s.Init, s.Mutable, s.Span)
					pinnedList = c.findPinnedListRoot(s.Init)
				} else if varType.Kind != types.Unknown && varType.Kind != types.Never {
					c.moveValue(s.Init, initType)
				}
			}
		}
		c.markAllocIfNeeded(varType)
		if c.inNoHeap() && varType.Kind != types.Unknown && c.info.Registry.IsOwning(varType) {
			c.error(
				s.Span,
				"E2020",
				fmt.Sprintf("@no_heap function '%s' local variable '%s' cannot have owning type '%s'", c.curFunc.Name, s.Name, varType.String()),
				"use a Copy type or remove '@no_heap' from this function",
			)
		}

		if _, dup := c.scope.vars[s.Name]; dup {
			c.error(
				s.Span,
				"E2002",
				fmt.Sprintf("duplicate variable '%s' in the same scope", s.Name),
				fmt.Sprintf("choose a different name or shadow '%s' in an inner block", s.Name),
			)
		}
		arenaDepth := 0
		if c.info.Registry.IsOwning(varType) {
			arenaDepth = c.currentArenaDepth()
			// An Arena created inside an arena block owns its own buffer (not bump-allocated).
			if varType.Kind == types.Arena && c.exprArenaDepth(s.Init) == 0 {
				arenaDepth = 0
			}
		}
		c.scope.vars[s.Name] = &binding{
			name:       s.Name,
			typ:        varType,
			mutable:    s.Mutable,
			node:       s,
			span:       s.Span,
			arenaDepth: arenaDepth,
			pinnedList: pinnedList,
		}
		if pinnedList != nil {
			pinnedList.slicePins++
			c.scope.pinnedLists = append(c.scope.pinnedLists, pinnedList)
		}
		c.info.VarTypes[s] = varType
		return initFlow

	case *ast.AssignStmt:
		root, targetType, ok := c.checkAssignTarget(s.Target, s.Span)
		var expected *types.Type
		if targetType.Kind != types.Unknown {
			expected = targetType
		}
		valType, valFlow := c.checkValueExprFlow(s.Value, expected)
		if ok && targetType.Kind != types.Unknown && valType.Kind != types.Unknown && valType.Kind != types.Never {
			if !targetType.Equal(valType) {
				c.error(
					s.Span,
					"E2004",
					fmt.Sprintf("cannot assign '%s' value to target of type '%s'", valType.String(), targetType.String()),
					expectedMismatchSuggestion(targetType, valType),
				)
			} else {
				if root != nil && c.info.Registry.IsOwning(valType) {
					valDepth := c.exprArenaDepth(s.Value)
					if valDepth > root.arenaDepth {
						c.error(
							s.Span,
							"E2019",
							fmt.Sprintf("arena-allocated value cannot escape into outer variable '%s'", root.name),
							"keep arena-allocated values within the enclosing 'arena' block",
						)
					}
				}
				c.moveValue(s.Value, valType)
			}
		}
		// Overwrite order: value was evaluated while target was still live.
		// If assigning to a bare variable identifier, it is now re-initialized.
		if ident, isIdent := s.Target.(*ast.IdentExpr); isIdent && ok && root != nil {
			_ = ident
			root.moved = false
			root.movedAt = diag.Span{}
		}
		return valFlow

	case *ast.IfStmt:
		condType := c.checkExpr(s.Cond, types.TypeBool)
		if condType.Kind != types.Unknown && condType.Kind != types.Bool {
			c.error(
				s.Cond.NodeSpan(),
				"E2004",
				fmt.Sprintf("if condition must be 'bool', got '%s'", condType.String()),
				"use a boolean expression or comparison",
			)
		}
		base := c.snapshotMoved()
		thenRes := c.checkBlockFlow(s.Then)
		thenMoved := c.snapshotMoved()

		c.restoreMoved(base)
		var elseRes flowResult
		elseMoved := base
		if s.Else != nil {
			elseRes = c.checkStmtFlow(s.Else)
			elseMoved = c.snapshotMoved()
		}

		merged := copyMoved(base)
		if !thenRes.diverges {
			mergeExistingMovedInto(merged, thenMoved, base)
		}
		if !elseRes.diverges {
			mergeExistingMovedInto(merged, elseMoved, base)
		}
		if thenRes.diverges && elseRes.diverges {
			mergeExistingMovedInto(merged, thenMoved, base)
			mergeExistingMovedInto(merged, elseMoved, base)
		}
		c.applyMoved(merged)

		return flowResult{
			returns:  s.Else != nil && thenRes.returns && elseRes.returns,
			diverges: s.Else != nil && thenRes.diverges && elseRes.diverges,
		}

	case *ast.WhileStmt:
		entryMoved := c.snapshotMoved()
		ls := &loopState{
			entryMoved: entryMoved,
			contMoved:  make(map[*binding]moveEntry),
			breakMoved: make(map[*binding]moveEntry),
		}
		c.loopStack = append(c.loopStack, ls)
		c.loopDepth++

		condType := c.checkExpr(s.Cond, types.TypeBool)
		if condType.Kind != types.Unknown && condType.Kind != types.Bool {
			c.error(
				s.Cond.NodeSpan(),
				"E2004",
				fmt.Sprintf("while condition must be 'bool', got '%s'", condType.String()),
				"use a boolean expression or comparison",
			)
		}
		condMoved := c.snapshotMoved()
		bodyFlow := c.checkBlockFlow(s.Body)
		if !bodyFlow.diverges {
			mergeExistingMovedInto(ls.contMoved, c.snapshotMoved(), ls.entryMoved)
		}

		c.loopDepth--
		c.loopStack = c.loopStack[:len(c.loopStack)-1]

		c.reportLoopMoves(ls)
		post := copyMoved(ls.entryMoved)
		mergeExistingMovedInto(post, condMoved, ls.entryMoved)
		mergeExistingMovedInto(post, ls.contMoved, ls.entryMoved)
		mergeExistingMovedInto(post, ls.breakMoved, ls.entryMoved)
		c.applyMoved(post)
		return flowResult{}

	case *ast.ForStmt:
		startType := c.checkExpr(s.Start, types.TypeI64)
		if startType.Kind != types.Unknown && startType.Kind != types.I64 {
			c.error(
				s.Start.NodeSpan(),
				"E2004",
				fmt.Sprintf("for-loop start bound must be 'i64', got '%s'", startType.String()),
				expectedMismatchSuggestion(types.TypeI64, startType),
			)
		}
		endType := c.checkExpr(s.End, types.TypeI64)
		if endType.Kind != types.Unknown && endType.Kind != types.I64 {
			c.error(
				s.End.NodeSpan(),
				"E2004",
				fmt.Sprintf("for-loop end bound must be 'i64', got '%s'", endType.String()),
				expectedMismatchSuggestion(types.TypeI64, endType),
			)
		}
		entryMoved := c.snapshotMoved()
		ls := &loopState{
			entryMoved: entryMoved,
			contMoved:  make(map[*binding]moveEntry),
			breakMoved: make(map[*binding]moveEntry),
		}
		prev := c.scope
		loopScope := newScope(prev)
		if s.Var != "_" {
			loopScope.vars[s.Var] = &binding{
				name:    s.Var,
				typ:     types.TypeI64,
				mutable: false,
				node:    s,
				span:    s.Span,
			}
		}
		c.info.VarTypes[s] = types.TypeI64
		c.scope = loopScope
		c.loopStack = append(c.loopStack, ls)
		c.loopDepth++
		var bodyFlow flowResult
		if s.Body != nil {
			bodyFlow = c.checkStmtsFlow(s.Body.Stmts)
		}
		if !bodyFlow.diverges {
			mergeExistingMovedInto(ls.contMoved, c.snapshotMoved(), ls.entryMoved)
		}
		c.loopDepth--
		c.loopStack = c.loopStack[:len(c.loopStack)-1]
		c.popScope(prev)

		c.reportLoopMoves(ls)
		post := copyMoved(ls.entryMoved)
		mergeExistingMovedInto(post, ls.contMoved, ls.entryMoved)
		mergeExistingMovedInto(post, ls.breakMoved, ls.entryMoved)
		c.applyMoved(post)
		return flowResult{}

	case *ast.ArenaStmt:
		if c.inNoHeap() {
			c.error(
				s.Span,
				"E2020",
				fmt.Sprintf("@no_heap function '%s' cannot use an 'arena' block", c.curFunc.Name),
				"remove the 'arena' block or remove '@no_heap' from this function",
			)
		}
		c.info.UsesAlloc = true
		poolRoot, poolType, addr := c.checkPlaceBase(s.Pool)
		pushed := false
		if addr && poolType.Kind != types.Unknown {
			if poolType.Kind != types.Arena {
				c.error(
					s.Pool.NodeSpan(),
					"E2004",
					fmt.Sprintf("arena pool must have type 'Arena', got '%s'", poolType.String()),
					"declare a pool with 'let mut pool = Arena(cap_bytes)'",
				)
			} else if !poolRoot.mutable {
				c.error(
					s.Pool.NodeSpan(),
					"E2008",
					fmt.Sprintf("arena pool '%s' must be mutable", poolRoot.name),
					immutabilitySuggestion(*poolRoot),
				)
			} else if c.isActiveArenaPool(poolRoot) {
				c.error(
					s.Pool.NodeSpan(),
					"E2019",
					fmt.Sprintf("arena pool '%s' is already active in an enclosing 'arena' block", poolRoot.name),
					"use a different Arena variable for the nested 'arena' block",
				)
			} else {
				c.arenaStack = append(c.arenaStack, activeArena{
					poolBinding: poolRoot,
					stmt:        s,
					depth:       len(c.arenaStack) + 1,
				})
				pushed = true
			}
		}
		fl := c.checkBlockFlow(s.Body)
		if pushed {
			c.arenaStack = c.arenaStack[:len(c.arenaStack)-1]
		}
		return fl

	case *ast.ReturnStmt:
		if s.Value == nil {
			if c.curFunc.Return.Kind != types.Void && c.curFunc.Return.Kind != types.Unknown {
				c.error(
					s.Span,
					"E2004",
					fmt.Sprintf("expected return value of type '%s'", c.curFunc.Return.String()),
					fmt.Sprintf("return a value of type '%s'", c.curFunc.Return.String()),
				)
			}
			return flowResult{returns: true, diverges: true}
		}
		var expected *types.Type
		if c.curFunc.Return.Kind != types.Void && c.curFunc.Return.Kind != types.Unknown {
			expected = c.curFunc.Return
		}
		valType := c.checkExpr(s.Value, expected)
		if c.curFunc.Return.Kind == types.Void {
			c.error(
				s.Span,
				"E2004",
				"void function cannot return a value",
				"use a bare 'return' or add a return type to the function signature",
			)
		} else if c.curFunc.Return.Kind != types.Unknown && valType.Kind != types.Unknown && valType.Kind != types.Never {
			if !valType.Equal(c.curFunc.Return) {
				c.error(
					s.Span,
					"E2004",
					fmt.Sprintf("return type mismatch: expected '%s', got '%s'", c.curFunc.Return.String(), valType.String()),
					expectedMismatchSuggestion(c.curFunc.Return, valType),
				)
			} else {
				if c.info.Registry.IsOwning(valType) && c.exprArenaDepth(s.Value) > 0 {
					c.error(
						s.Span,
						"E2019",
						"cannot return arena-allocated value from function",
						"allocate the returned value outside any 'arena' block",
					)
				}
				c.moveValue(s.Value, valType)
			}
		}
		return flowResult{returns: true, diverges: true}

	case *ast.BreakStmt:
		if c.loopDepth == 0 {
			c.error(s.Span, "E2007", "'break' statement outside loop", "move 'break' inside a 'while' or 'for' loop")
		} else if len(c.loopStack) > 0 {
			ls := c.loopStack[len(c.loopStack)-1]
			mergeExistingMovedInto(ls.breakMoved, c.snapshotMoved(), ls.entryMoved)
		}
		return flowResult{diverges: true}

	case *ast.ContinueStmt:
		if c.loopDepth == 0 {
			c.error(s.Span, "E2007", "'continue' statement outside loop", "move 'continue' inside a 'while' or 'for' loop")
		} else if len(c.loopStack) > 0 {
			ls := c.loopStack[len(c.loopStack)-1]
			mergeExistingMovedInto(ls.contMoved, c.snapshotMoved(), ls.entryMoved)
		}
		return flowResult{diverges: true}

	case *ast.ExprStmt:
		if m, ok := s.Value.(*ast.MatchExpr); ok {
			t, fl := c.checkMatch(m, false, nil)
			c.info.ExprTypes[m] = t
			return fl
		}
		c.checkExpr(s.Value, nil)
		return flowResult{}

	default:
		return flowResult{}
	}
}

// --- Lvalue, Ownership & Slice Mutability Helpers ---

func (c *checker) reportLoopMoves(ls *loopState) {
	for b, entry := range ls.entryMoved {
		if !entry.moved {
			if st := ls.contMoved[b]; st.moved {
				c.error(
					st.movedAt,
					"E2017",
					fmt.Sprintf("cannot move '%s' inside loop without reassigning it on every iteration", b.name),
					fmt.Sprintf("reassign '%s' before the end of the loop or borrow it with 'read'/'mut'", b.name),
				)
			}
		}
	}
}

func (c *checker) moveValue(expr ast.Expr, typ *types.Type) {
	if expr == nil || typ == nil || typ.Kind == types.Unknown || typ.Kind == types.Never {
		return
	}
	if !c.info.Registry.IsOwning(typ) {
		return
	}
	switch e := expr.(type) {
	case *ast.IdentExpr:
		b, ok := c.scope.lookup(e.Name)
		if !ok {
			return
		}
		if b.moved {
			// Already diagnosed by checkExpr.
			return
		}
		if b.isBorrowedParam() {
			c.error(
				e.Span,
				"E2017",
				fmt.Sprintf("cannot move out of '%s' parameter '%s'", b.paramMode.String(), b.name),
				fmt.Sprintf("declare parameter '%s' as 'take %s: %s' if ownership transfer is intended", b.name, b.name, b.typ.String()),
			)
			return
		}
		if c.isActiveArenaPool(b) {
			c.error(
				e.Span,
				"E2019",
				fmt.Sprintf("cannot move arena '%s' while it is active in an 'arena' block", b.name),
				"move the arena only outside its active 'arena' block",
			)
			return
		}
		if !c.checkListNotPinned(b, e.Span) {
			return
		}
		b.moved = true
		b.movedAt = e.Span
	case *ast.FieldExpr:
		if !c.isEnumUnitOrPayloadRef(e) {
			c.error(
				e.Span,
				"E2017",
				fmt.Sprintf("cannot move owning value of type '%s' out of struct field '%s'", typ.String(), e.Field),
				"borrow the field at a 'read'/'mut' call site instead of moving it",
			)
		}
	case *ast.IndexExpr:
		c.error(
			e.Span,
			"E2017",
			fmt.Sprintf("cannot move owning value of type '%s' out of container", typ.String()),
			"borrow the element at a 'read'/'mut' call site or use 'pop(xs)' for List<T>",
		)
	}
}

func (c *checker) checkCallExclusivity(callee string, args []callArgAccess) {
	for i := 0; i < len(args); i++ {
		if args[i].root == nil {
			continue
		}
		for j := i + 1; j < len(args); j++ {
			if args[j].root != args[i].root {
				continue
			}
			if args[i].mode != ast.PassRead || args[j].mode != ast.PassRead {
				c.error(
					args[j].arg.NodeSpan(),
					"E2018",
					fmt.Sprintf("conflicting borrow of '%s' in call to '%s': cannot alias a '%s' argument", args[i].root.name, callee, conflictMode(args[i].mode, args[j].mode)),
					fmt.Sprintf("pass a separate variable instead of aliasing '%s'", args[i].root.name),
				)
			}
		}
	}
}

func (c *checker) checkMutCallArg(arg ast.Expr, argType *types.Type, what string) *binding {
	if fe, ok := arg.(*ast.FieldExpr); ok && fe.Field == "len" {
		if ot := c.info.ExprTypes[fe.Object]; ot != nil && (ot.Kind == types.Array || ot.Kind == types.Slice || ot.Kind == types.List || ot.Kind == types.String) {
			c.error(arg.NodeSpan(), "E2008", "cannot pass read-only '.len' as 'mut'", "copy '.len' into a 'let mut' variable first")
			return nil
		}
	}
	root, ok := c.findSliceRoot(arg)
	if !ok {
		c.error(
			arg.NodeSpan(),
			"E2008",
			fmt.Sprintf("'mut' argument %s requires an addressable 'let mut' variable or 'mut' parameter", what),
			"bind the value to a 'let mut' variable before passing it as 'mut'",
		)
		return nil
	}
	if !root.mutable {
		c.error(
			arg.NodeSpan(),
			"E2008",
			fmt.Sprintf("cannot pass immutable binding '%s' as 'mut'", root.name),
			immutabilitySuggestion(*root),
		)
	}
	if c.isActiveArenaPool(root) {
		c.error(
			arg.NodeSpan(),
			"E2019",
			fmt.Sprintf("cannot pass arena '%s' as 'mut' while it is active in an 'arena' block", root.name),
			"mutate the arena only outside its active 'arena' block",
		)
	}
	c.checkListNotPinned(root, arg.NodeSpan())
	_ = argType
	return root
}

func (c *checker) checkAssignTarget(target ast.Expr, stmtSpan diag.Span) (*binding, *types.Type, bool) {
	if target == nil {
		return nil, types.TypeUnknown, false
	}
	switch t := target.(type) {
	case *ast.IdentExpr:
		b, ok := c.scope.lookup(t.Name)
		if !ok {
			c.error(
				t.Span,
				"E2001",
				fmt.Sprintf("undefined variable '%s'", t.Name),
				fmt.Sprintf("declare '%s' with 'let mut %s = ...' before assigning", t.Name, t.Name),
			)
			return nil, types.TypeUnknown, false
		}
		c.info.ExprTypes[t] = b.typ
		if b.typ.Kind == types.Slice {
			c.error(
				stmtSpan,
				"E2008",
				fmt.Sprintf("slice binding '%s' cannot be rebound in v0.2", t.Name),
				"mutate elements with 's[i] = val' instead of rebinding the slice",
			)
			return b, b.typ, false
		}
		if !b.mutable {
			c.error(
				stmtSpan,
				"E2008",
				fmt.Sprintf("cannot assign to immutable variable '%s'", t.Name),
				immutabilitySuggestion(*b),
			)
		}
		if c.isActiveArenaPool(b) {
			c.error(
				stmtSpan,
				"E2019",
				fmt.Sprintf("cannot reassign arena '%s' while it is active in an 'arena' block", t.Name),
				"reassign the arena only outside its active 'arena' block",
			)
		}
		c.checkListNotPinned(b, stmtSpan)
		return b, b.typ, true

	case *ast.FieldExpr:
		if c.isEnumUnitOrPayloadRef(t) {
			c.error(stmtSpan, "E2008", "cannot assign to an enum variant", "assign to a mutable variable or struct field instead")
			return nil, types.TypeUnknown, false
		}
		root, objType, addr := c.checkPlaceBase(t.Object)
		if !addr {
			return nil, types.TypeUnknown, false
		}
		if objType.Kind == types.Tensor {
			if t.Field == "len" || t.Field == "rows" || t.Field == "cols" {
				c.error(stmtSpan, "E2008", fmt.Sprintf("cannot assign to '.%s'; tensor dimensions are read-only", t.Field), "construct a new Tensor<T>(rows, cols) instead")
				return root, types.TypeI64, false
			}
			c.error(t.Span, "E2014", fmt.Sprintf("type '%s' has no field '%s'", objType.String(), t.Field), fmt.Sprintf("'%s' exposes '.rows', '.cols', and '.len'", objType.String()))
			return root, types.TypeUnknown, false
		}
		if objType.Kind == types.Array || objType.Kind == types.Slice || objType.Kind == types.List || objType.Kind == types.Deque || objType.Kind == types.Map || objType.Kind == types.String {
			if t.Field == "len" {
				c.error(stmtSpan, "E2008", "cannot assign to '.len'; lengths are read-only", "use a slice expression or a separate variable instead")
				return root, types.TypeI64, false
			}
			c.error(t.Span, "E2014", fmt.Sprintf("type '%s' has no field '%s'", objType.String(), t.Field), fmt.Sprintf("'%s' only exposes '.len'", objType.String()))
			return root, types.TypeUnknown, false
		}
		if objType.Kind == types.Struct {
			def, _ := c.info.Registry.LookupStruct(objType.Name)
			sf, ok := def.Field(t.Field)
			if !ok {
				c.error(t.Span, "E2014", fmt.Sprintf("struct '%s' has no field '%s'", objType.Name, t.Field), "check the field name in the struct declaration")
				return root, types.TypeUnknown, false
			}
			c.info.ExprTypes[t] = sf.Type
			if !root.mutable {
				c.error(
					stmtSpan,
					"E2008",
					fmt.Sprintf("cannot mutate field '%s' of immutable binding '%s'", t.Field, root.name),
					immutabilitySuggestion(*root),
				)
			}
			if c.isActiveArenaPool(root) {
				c.error(stmtSpan, "E2019", fmt.Sprintf("cannot mutate '%s' while it is active in an 'arena' block", root.name), "mutate it only outside its active 'arena' block")
			}
			c.checkListNotPinned(root, stmtSpan)
			return root, sf.Type, true
		}
		if objType.Kind != types.Unknown {
			c.error(t.Span, "E2014", fmt.Sprintf("cannot assign field '%s' on type '%s'", t.Field, objType.String()), "only struct fields can be assigned")
		}
		return root, types.TypeUnknown, false

	case *ast.IndexExpr:
		root, objType, addr := c.checkPlaceBase(t.Object)
		idxType := c.checkExpr(t.Index, types.TypeI64)
		if idxType.Kind != types.Unknown && idxType.Kind != types.I64 {
			c.error(
				t.Index.NodeSpan(),
				"E2004",
				fmt.Sprintf("index must be 'i64', got '%s'", idxType.String()),
				expectedMismatchSuggestion(types.TypeI64, idxType),
			)
		}
		if !addr {
			return nil, types.TypeUnknown, false
		}
		if objType.Kind != types.Array && objType.Kind != types.Slice && objType.Kind != types.List {
			if objType.Kind != types.Unknown {
				c.error(t.Span, "E2004", fmt.Sprintf("cannot index into type '%s'", objType.String()), "indexing is only supported on arrays '[T; N]', slices '[]T', and List<T>")
			}
			return root, types.TypeUnknown, false
		}
		c.info.ExprTypes[t] = objType.Elem
		if !root.mutable {
			c.error(
				stmtSpan,
				"E2008",
				fmt.Sprintf("cannot mutate element of immutable binding '%s'", root.name),
				immutabilitySuggestion(*root),
			)
		}
		if c.isActiveArenaPool(root) {
			c.error(stmtSpan, "E2019", fmt.Sprintf("cannot mutate '%s' while it is active in an 'arena' block", root.name), "mutate it only outside its active 'arena' block")
		}
		c.checkListNotPinned(root, stmtSpan)
		return root, objType.Elem, true

	default:
		c.error(stmtSpan, "E2008", "invalid assignment target", "assign to a mutable variable, struct field, or array/slice/list element")
		return nil, types.TypeUnknown, false
	}
}

func (c *checker) checkPlaceBase(expr ast.Expr) (*binding, *types.Type, bool) {
	if expr == nil {
		return nil, types.TypeUnknown, false
	}
	switch e := expr.(type) {
	case *ast.IdentExpr:
		b, ok := c.scope.lookup(e.Name)
		if !ok {
			c.error(
				e.Span,
				"E2001",
				fmt.Sprintf("undefined variable '%s'", e.Name),
				fmt.Sprintf("declare '%s' with 'let mut %s = ...' before using it", e.Name, e.Name),
			)
			return nil, types.TypeUnknown, false
		}
		if b.moved {
			c.error(
				e.Span,
				"E2017",
				fmt.Sprintf("use of moved value '%s'", e.Name),
				fmt.Sprintf("avoid moving '%s' before this use or reassign it if 'let mut'", e.Name),
			)
		}
		c.info.ExprTypes[e] = b.typ
		return b, b.typ, true

	case *ast.FieldExpr:
		if c.isEnumUnitOrPayloadRef(e) {
			c.error(e.Span, "E2008", "cannot assign through an enum variant", "assign to a mutable variable, struct field, or array/slice/list element")
			return nil, types.TypeUnknown, false
		}
		root, objType, addr := c.checkPlaceBase(e.Object)
		if !addr {
			return nil, types.TypeUnknown, false
		}
		if objType.Kind == types.Tensor {
			if e.Field == "len" || e.Field == "rows" || e.Field == "cols" {
				c.error(e.Span, "E2008", fmt.Sprintf("cannot assign through '.%s'", e.Field), "tensor dimensions are read-only")
			} else {
				c.error(e.Span, "E2014", fmt.Sprintf("type '%s' has no field '%s'", objType.String(), e.Field), fmt.Sprintf("'%s' exposes '.rows', '.cols', and '.len'", objType.String()))
			}
			return root, types.TypeUnknown, false
		}
		if objType.Kind == types.Array || objType.Kind == types.Slice || objType.Kind == types.List || objType.Kind == types.Deque || objType.Kind == types.Map || objType.Kind == types.String {
			if e.Field == "len" {
				c.error(e.Span, "E2008", "cannot assign through '.len'", "lengths are read-only")
			} else {
				c.error(e.Span, "E2014", fmt.Sprintf("type '%s' has no field '%s'", objType.String(), e.Field), fmt.Sprintf("'%s' only exposes '.len'", objType.String()))
			}
			return root, types.TypeUnknown, false
		}
		if objType.Kind == types.Struct {
			def, _ := c.info.Registry.LookupStruct(objType.Name)
			sf, ok := def.Field(e.Field)
			if !ok {
				c.error(e.Span, "E2014", fmt.Sprintf("struct '%s' has no field '%s'", objType.Name, e.Field), "check the field name in the struct declaration")
				return root, types.TypeUnknown, false
			}
			c.info.ExprTypes[e] = sf.Type
			return root, sf.Type, true
		}
		if objType.Kind != types.Unknown {
			c.error(e.Span, "E2014", fmt.Sprintf("cannot access field '%s' on type '%s'", e.Field, objType.String()), "only structs have assignable fields")
		}
		return root, types.TypeUnknown, false

	case *ast.IndexExpr:
		root, objType, addr := c.checkPlaceBase(e.Object)
		idxType := c.checkExpr(e.Index, types.TypeI64)
		if idxType.Kind != types.Unknown && idxType.Kind != types.I64 {
			c.error(
				e.Index.NodeSpan(),
				"E2004",
				fmt.Sprintf("index must be 'i64', got '%s'", idxType.String()),
				expectedMismatchSuggestion(types.TypeI64, idxType),
			)
		}
		if !addr {
			return nil, types.TypeUnknown, false
		}
		if objType.Kind != types.Array && objType.Kind != types.Slice && objType.Kind != types.List {
			if objType.Kind != types.Unknown {
				c.error(e.Span, "E2004", fmt.Sprintf("cannot index into type '%s'", objType.String()), "indexing is only supported on arrays '[T; N]', slices '[]T', and List<T>")
			}
			return root, types.TypeUnknown, false
		}
		c.info.ExprTypes[e] = objType.Elem
		return root, objType.Elem, true

	default:
		c.checkExpr(expr, nil)
		c.error(
			expr.NodeSpan(),
			"E2008",
			"cannot assign to a non-addressable expression",
			"store the value in a 'let mut' variable before mutating its fields or elements",
		)
		return nil, types.TypeUnknown, false
	}
}

func (c *checker) isEnumUnitOrPayloadRef(fe *ast.FieldExpr) bool {
	ident, ok := fe.Object.(*ast.IdentExpr)
	if !ok {
		return false
	}
	if _, inScope := c.scope.lookup(ident.Name); inScope {
		return false
	}
	_, isEnum := c.info.Registry.LookupEnum(ident.Name)
	return isEnum
}

// findSliceRoot walks an already-type-checked expression to find its root
// addressable binding, if any.
func (c *checker) findSliceRoot(expr ast.Expr) (*binding, bool) {
	switch e := expr.(type) {
	case *ast.IdentExpr:
		return c.scope.lookup(e.Name)
	case *ast.SliceExpr:
		return c.findSliceRoot(e.Object)
	case *ast.FieldExpr:
		if c.isEnumUnitOrPayloadRef(e) {
			return nil, false
		}
		return c.findSliceRoot(e.Object)
	case *ast.IndexExpr:
		return c.findSliceRoot(e.Object)
	default:
		return nil, false
	}
}

// checkListNotPinned reports E2018 if b is currently pinned by a live slice.
func (c *checker) checkListNotPinned(b *binding, span diag.Span) bool {
	if b == nil || b.slicePins <= 0 {
		return true
	}
	c.error(
		span,
		"E2018",
		fmt.Sprintf("cannot mutate, resize, or move list '%s' while a slice derived from it is still in scope", b.name),
		"finish using the slice inside an inner block or copy needed values first",
	)
	return false
}

// findPinnedListRoot returns the root binding of a named List<T> (or a slice
// derived from one) when expr is used to initialize a slice binding.
func (c *checker) findPinnedListRoot(expr ast.Expr) *binding {
	target := expr
	for {
		if se, ok := target.(*ast.SliceExpr); ok {
			target = se.Object
			continue
		}
		break
	}
	root, ok := c.findSliceRoot(target)
	if !ok || root == nil {
		return nil
	}
	if t := c.info.ExprTypes[target]; t != nil && t.Kind == types.List {
		return root
	}
	if root.pinnedList != nil {
		return root.pinnedList
	}
	return nil
}

// checkSliceSource validates mutability and rvalue-temp handling when binding
// or passing an expression as a slice (either direct []T or auto-coerced [T; N] / List<T>).
func (c *checker) checkSliceSource(expr ast.Expr, needMut bool, span diag.Span) {
	if expr == nil {
		return
	}
	// If it's a slice expression a[..] / a[start..end], inspect its underlying object.
	target := expr
	for {
		if se, ok := target.(*ast.SliceExpr); ok {
			target = se.Object
			continue
		}
		break
	}

	root, addressable := c.findSliceRoot(target)
	if addressable {
		if needMut && !root.mutable {
			c.error(
				span,
				"E2008",
				fmt.Sprintf("cannot create mutable slice from immutable binding '%s'", root.name),
				immutabilitySuggestion(*root),
			)
		}
		if needMut && c.isActiveArenaPool(root) {
			c.error(
				span,
				"E2019",
				fmt.Sprintf("cannot create mutable slice from active arena '%s'", root.name),
				"mutate it only outside its active 'arena' block",
			)
		}
		if needMut {
			c.checkListNotPinned(root, span)
		}
		return
	}

	// Non-addressable rvalue source.
	if needMut {
		c.error(
			span,
			"E2013",
			"mutable slice requires an addressable 'let mut' array/list or 'mut' slice root",
			"bind the array or list to a 'let mut' variable before taking a mutable slice",
		)
		return
	}
	if t := c.info.ExprTypes[target]; t != nil && t.Kind == types.Array {
		c.info.RvalueSliceTemps[target] = t
	}
}

func immutabilitySuggestion(b binding) string {
	switch b.node.(type) {
	case *ast.ForStmt:
		return "for-loop variables are immutable; copy it to a 'let mut' variable instead"
	case *ast.Param:
		if b.paramMode == ast.PassRead {
			return fmt.Sprintf("mark parameter '%s' as 'mut %s: %s' if mutation is intended", b.name, b.name, b.typ.String())
		}
		if b.paramMode == ast.PassTake {
			return fmt.Sprintf("bind '%s' to a 'let mut' local variable if mutation is intended", b.name)
		}
		return "function parameters are immutable; copy it to a 'let mut' local variable instead"
	case *ast.MatchArm:
		return "match pattern bindings are immutable; copy it to a 'let mut' variable instead"
	default:
		return fmt.Sprintf("declare '%s' with 'let mut' if mutation is intended", b.name)
	}
}

// --- Expressions (Bidirectional) ---

func (c *checker) checkValueExprFlow(expr ast.Expr, expected *types.Type) (*types.Type, flowResult) {
	if m, ok := expr.(*ast.MatchExpr); ok {
		t, fl := c.checkMatch(m, true, expected)
		c.info.ExprTypes[m] = t
		return t, fl
	}
	t := c.checkExpr(expr, expected)
	var fl flowResult
	if t.Kind == types.Never {
		fl.diverges = true
	}
	return t, fl
}

func (c *checker) checkExpr(expr ast.Expr, expected *types.Type) *types.Type {
	if expr == nil {
		return types.TypeUnknown
	}
	typ := c.inferExpr(expr, expected)
	c.markAllocIfNeeded(typ)
	c.info.ExprTypes[expr] = typ
	return typ
}

func isUnsuffixedNumLit(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.IntLit:
		return e.Suffix == ""
	case *ast.FloatLit:
		return e.Suffix == ""
	default:
		return false
	}
}

func isUnsuffixedIntLit(expr ast.Expr) bool {
	il, ok := expr.(*ast.IntLit)
	return ok && il.Suffix == ""
}

func (c *checker) inferExpr(expr ast.Expr, expected *types.Type) *types.Type {
	switch e := expr.(type) {
	case *ast.IntLit:
		return c.checkIntLit(e, expected)

	case *ast.FloatLit:
		return c.checkFloatLit(e, expected)

	case *ast.BoolLit:
		return types.TypeBool

	case *ast.StringLit:
		return types.TypeStr

	case *ast.IdentExpr:
		b, ok := c.scope.lookup(e.Name)
		if !ok {
			c.error(
				e.Span,
				"E2001",
				fmt.Sprintf("undefined variable '%s'", e.Name),
				fmt.Sprintf("declare '%s' with 'let' before using it", e.Name),
			)
			return types.TypeUnknown
		}
		if b.moved {
			c.error(
				e.Span,
				"E2017",
				fmt.Sprintf("use of moved value '%s'", e.Name),
				fmt.Sprintf("avoid moving '%s' before this use or reassign it if 'let mut'", e.Name),
			)
		}
		return b.typ

	case *ast.UnaryExpr:
		var opExpected *types.Type
		switch e.Op {
		case lexer.Minus:
			if expected != nil && expected.IsNumeric() {
				opExpected = expected
			}
		case lexer.Tilde:
			if expected != nil && expected.IsInt() {
				opExpected = expected
			}
		case lexer.Not:
			opExpected = types.TypeBool
		}
		opType := c.checkExpr(e.Operand, opExpected)
		if opType.Kind == types.Unknown {
			return types.TypeUnknown
		}
		switch e.Op {
		case lexer.Minus:
			if opType.IsUnsignedInt() {
				c.error(
					e.Span,
					"E2012",
					fmt.Sprintf("unary '-' cannot be applied to unsigned integer type '%s'", opType.String()),
					"cast to a signed integer type (e.g. 'as i64') before negating",
				)
				return types.TypeUnknown
			}
			if opType.IsSignedInt() || opType.IsFloat() {
				return opType
			}
			c.error(
				e.Span,
				"E2004",
				fmt.Sprintf("unary '-' requires a signed numeric operand, got '%s'", opType.String()),
				"apply unary '-' only to signed integer or floating-point values",
			)
			return types.TypeUnknown
		case lexer.Tilde:
			if opType.IsInt() {
				return opType
			}
			c.error(
				e.Span,
				"E2012",
				fmt.Sprintf("unary '~' requires an integer operand, got '%s'", opType.String()),
				"apply unary '~' only to integer values (i8..i64 or u8..u64)",
			)
			return types.TypeUnknown
		case lexer.Not:
			if opType.Kind == types.Bool {
				return types.TypeBool
			}
			c.error(
				e.Span,
				"E2004",
				fmt.Sprintf("unary 'not' requires 'bool', got '%s'", opType.String()),
				"apply 'not' only to boolean expressions",
			)
			return types.TypeUnknown
		default:
			return types.TypeUnknown
		}

	case *ast.BinaryExpr:
		return c.checkBinaryExpr(e, expected)

	case *ast.CastExpr:
		srcType := c.checkExpr(e.Value, nil)
		if e.Target == nil {
			return types.TypeUnknown
		}
		dstType := c.resolveType(e.Target, e.Span)
		if dstType.Kind == types.Unknown {
			return types.TypeUnknown
		}
		if dstType.Kind == types.Void {
			c.error(e.Span, "E2003", "cannot cast expression to 'void'", "cast numeric values to a numeric type (i8..i64, u8..u64, f32, f64)")
			return types.TypeUnknown
		}
		if srcType.Kind == types.Unknown {
			return dstType
		}
		if srcType.IsNumeric() && dstType.IsNumeric() {
			return dstType
		}
		c.error(
			e.Span,
			"E2005",
			fmt.Sprintf("cannot cast '%s' to '%s'", srcType.String(), dstType.String()),
			"only numeric casts between i8..i64, u8..u64, f32, and f64 are supported",
		)
		return types.TypeUnknown

	case *ast.CallExpr:
		return c.checkCallExpr(e, expected)

	case *ast.MemberCallExpr:
		return c.checkMemberCallExpr(e)

	case *ast.StructLit:
		return c.checkStructLit(e)

	case *ast.FieldExpr:
		return c.checkFieldExpr(e)

	case *ast.IndexExpr:
		objType := c.checkExpr(e.Object, nil)
		idxType := c.checkExpr(e.Index, types.TypeI64)
		if idxType.Kind != types.Unknown && idxType.Kind != types.I64 {
			c.error(
				e.Index.NodeSpan(),
				"E2004",
				fmt.Sprintf("index must be 'i64', got '%s'", idxType.String()),
				expectedMismatchSuggestion(types.TypeI64, idxType),
			)
		}
		if objType.Kind == types.Unknown {
			return types.TypeUnknown
		}
		if objType.Kind != types.Array && objType.Kind != types.Slice && objType.Kind != types.List {
			c.error(
				e.Span,
				"E2004",
				fmt.Sprintf("cannot index into type '%s'", objType.String()),
				"indexing is only supported on arrays '[T; N]', slices '[]T', and List<T>",
			)
			return types.TypeUnknown
		}
		return objType.Elem

	case *ast.SliceExpr:
		objType := c.checkExpr(e.Object, nil)
		if e.Start != nil {
			st := c.checkExpr(e.Start, types.TypeI64)
			if st.Kind != types.Unknown && st.Kind != types.I64 {
				c.error(e.Start.NodeSpan(), "E2004", fmt.Sprintf("slice start index must be 'i64', got '%s'", st.String()), expectedMismatchSuggestion(types.TypeI64, st))
			}
		}
		if e.End != nil {
			et := c.checkExpr(e.End, types.TypeI64)
			if et.Kind != types.Unknown && et.Kind != types.I64 {
				c.error(e.End.NodeSpan(), "E2004", fmt.Sprintf("slice end index must be 'i64', got '%s'", et.String()), expectedMismatchSuggestion(types.TypeI64, et))
			}
		}
		if objType.Kind == types.Unknown {
			return types.TypeUnknown
		}
		if objType.Kind != types.Array && objType.Kind != types.Slice && objType.Kind != types.List {
			c.error(
				e.Span,
				"E2004",
				fmt.Sprintf("cannot slice value of type '%s'", objType.String()),
				"slicing is only supported on arrays '[T; N]', slices '[]T', and List<T>",
			)
			return types.TypeUnknown
		}
		if objType.Kind == types.Array {
			if _, addressable := c.findSliceRoot(e.Object); !addressable {
				c.info.RvalueSliceTemps[e.Object] = objType
			}
		}
		return types.NewSlice(objType.Elem)

	case *ast.SpawnExpr:
		if c.info.Freestanding {
			c.error(e.Span, "E2021", "'spawn' is not supported in --freestanding mode", "compile for a hosted target to use OS threads")
		}
		if c.inNoHeap() {
			c.error(e.Span, "E2020", fmt.Sprintf("@no_heap function '%s' cannot use 'spawn'", c.curFunc.Name), "remove 'spawn' or remove '@no_heap'")
		}
		c.info.UsesAlloc = true
		c.info.UsesThreads = true
		if e.Call == nil {
			return types.TypeUnknown
		}
		sig, ok := c.info.Funcs[e.Call.Callee]
		if !ok || sig.IsExtern {
			for _, a := range e.Call.Args {
				c.checkExpr(a, nil)
			}
			c.error(e.Span, "E2001", fmt.Sprintf("cannot spawn unknown or extern function '%s'", e.Call.Callee), "spawn a named Kora 'fn' taking Copy arguments")
			return types.TypeUnknown
		}
		if len(e.Call.Args) != len(sig.Params) {
			for _, a := range e.Call.Args {
				c.checkExpr(a, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("spawn '%s' expects %d argument(s), got %d", e.Call.Callee, len(sig.Params), len(e.Call.Args)), "pass matching arguments to the spawned function")
			return types.NewTask(sig.Return)
		}
		for i, a := range e.Call.Args {
			pt := sig.Params[i]
			if sig.ParamModes[i] != ast.PassRead {
				c.error(a.NodeSpan(), "E2008", fmt.Sprintf("spawned function '%s' parameter %d cannot use '%s' pass mode", e.Call.Callee, i+1, sig.ParamModes[i].String()), "pass Copy parameters by value to spawned functions")
			}
			if !c.info.Registry.IsCopy(pt) {
				c.error(a.NodeSpan(), "E2004", fmt.Sprintf("spawned function '%s' argument %d must be Copy, got '%s'", e.Call.Callee, i+1, pt.String()), "only Copy values may cross thread boundaries in v0.5c")
			}
			at := c.checkExpr(a, pt)
			if at.Kind != types.Unknown && !at.Equal(pt) {
				c.error(a.NodeSpan(), "E2004", fmt.Sprintf("argument %d of spawn '%s': expected '%s', got '%s'", i+1, e.Call.Callee, pt.String(), at.String()), expectedMismatchSuggestion(pt, at))
			}
		}
		if sig.Return.Kind != types.Void && sig.Return.Kind != types.Unknown && !c.info.Registry.IsCopy(sig.Return) {
			c.error(e.Span, "E2004", fmt.Sprintf("spawned function '%s' return type must be Copy or void, got '%s'", e.Call.Callee, sig.Return.String()), "return a Copy type or void from spawned functions")
		}
		return types.NewTask(sig.Return)

	case *ast.TensorNewExpr:
		if c.inNoHeap() {
			c.error(e.Span, "E2020", fmt.Sprintf("@no_heap/@kernel function '%s' cannot construct 'Tensor<T>(rows, cols)'", c.curFunc.Name), "allocate tensors outside '@no_heap'/'@kernel' functions")
		}
		c.info.UsesAlloc = true
		elem := c.resolveType(e.Elem, e.Span)
		if elem.Kind != types.Unknown && !elem.IsNumeric() {
			c.error(e.Span, "E2004", fmt.Sprintf("Tensor element type must be numeric, got '%s'", elem.String()), "use f32, f64, i32, i64, or u8 as the Tensor element type")
		}
		if e.Rows != nil {
			rt := c.checkExpr(e.Rows, types.TypeI64)
			if rt.Kind != types.Unknown && rt.Kind != types.I64 {
				c.error(e.Rows.NodeSpan(), "E2004", fmt.Sprintf("Tensor rows must be 'i64', got '%s'", rt.String()), expectedMismatchSuggestion(types.TypeI64, rt))
			}
		}
		if e.Cols != nil {
			ct := c.checkExpr(e.Cols, types.TypeI64)
			if ct.Kind != types.Unknown && ct.Kind != types.I64 {
				c.error(e.Cols.NodeSpan(), "E2004", fmt.Sprintf("Tensor cols must be 'i64', got '%s'", ct.String()), expectedMismatchSuggestion(types.TypeI64, ct))
			}
		}
		if elem.Kind == types.Unknown || !elem.IsNumeric() {
			return types.TypeUnknown
		}
		if len(c.arenaStack) > 0 {
			top := c.arenaStack[len(c.arenaStack)-1]
			c.info.ArenaOrigins[e] = top.stmt
			c.setExprArenaDepth(e, top.depth)
		}
		return types.NewTensor(elem)

	case *ast.DequeNewExpr:
		if c.inNoHeap() {
			c.error(e.Span, "E2020", fmt.Sprintf("@no_heap function '%s' cannot construct 'Deque<T>()'", c.curFunc.Name), "remove the heap allocation or remove '@no_heap' from this function")
		}
		c.info.UsesAlloc = true
		elem := c.resolveType(e.Elem, e.Span)
		if elem.Kind == types.Void {
			c.error(e.Span, "E2003", "Deque element type cannot be 'void'", "use a concrete value type as the Deque element")
			return types.TypeUnknown
		}
		if elem.Kind != types.Unknown && c.info.Registry.TypeContainsSlice(elem) {
			c.error(e.Span, "E2013", fmt.Sprintf("Deque cannot contain slice type '%s'", elem.String()), "use an owning type or fixed-size array '[T; N]' inside Deque<T>")
			return types.TypeUnknown
		}
		if elem.Kind == types.Unknown {
			return types.TypeUnknown
		}
		if len(c.arenaStack) > 0 {
			top := c.arenaStack[len(c.arenaStack)-1]
			c.info.ArenaOrigins[e] = top.stmt
			c.setExprArenaDepth(e, top.depth)
		}
		return types.NewDeque(elem)

	case *ast.MapNewExpr:
		if c.inNoHeap() {
			c.error(e.Span, "E2020", fmt.Sprintf("@no_heap function '%s' cannot construct 'Map<K, V>()'", c.curFunc.Name), "remove the heap allocation or remove '@no_heap' from this function")
		}
		c.info.UsesAlloc = true
		key := c.resolveType(e.Key, e.Span)
		val := c.resolveType(e.Val, e.Span)
		bad := false
		if key.Kind != types.Unknown && !key.IsInt() && key.Kind != types.Str {
			c.error(e.Span, "E2004", fmt.Sprintf("Map key type must be an integer or 'str', got '%s'", key.String()), "use i8..i64, u8..u64, or str as the Map key type")
			bad = true
		}
		if val.Kind == types.Void {
			c.error(e.Span, "E2003", "Map value type cannot be 'void'", "use a Copy value type for Map<K, V>")
			bad = true
		} else if val.Kind != types.Unknown && c.info.Registry.IsOwning(val) {
			c.error(e.Span, "E2004", fmt.Sprintf("Map value type must be Copy in v0.5b, got '%s'", val.String()), "use a non-owning Copy type as the Map value")
			bad = true
		}
		if bad || key.Kind == types.Unknown || val.Kind == types.Unknown {
			return types.TypeUnknown
		}
		if len(c.arenaStack) > 0 {
			top := c.arenaStack[len(c.arenaStack)-1]
			c.info.ArenaOrigins[e] = top.stmt
			c.setExprArenaDepth(e, top.depth)
		}
		return types.NewMap(key, val)

	case *ast.ListNewExpr:
		if c.inNoHeap() {
			c.error(
				e.Span,
				"E2020",
				fmt.Sprintf("@no_heap function '%s' cannot construct 'List<T>()'", c.curFunc.Name),
				"remove the heap allocation or remove '@no_heap' from this function",
			)
		}
		c.info.UsesAlloc = true
		elem := c.resolveType(e.Elem, e.Span)
		if elem.Kind == types.Void {
			c.error(e.Span, "E2003", "List element type cannot be 'void'", "use a concrete value type as the List element")
			return types.TypeUnknown
		}
		if elem.Kind != types.Unknown && c.info.Registry.TypeContainsSlice(elem) {
			c.error(e.Span, "E2013", fmt.Sprintf("List cannot contain slice type '%s'", elem.String()), "use an owning type or fixed-size array '[T; N]' inside List<T>")
			return types.TypeUnknown
		}
		if elem.Kind == types.Unknown {
			return types.TypeUnknown
		}
		if len(c.arenaStack) > 0 {
			top := c.arenaStack[len(c.arenaStack)-1]
			c.info.ArenaOrigins[e] = top.stmt
			c.setExprArenaDepth(e, top.depth)
		}
		return types.NewList(elem)

	case *ast.ArrayLit:
		return c.checkArrayLit(e, expected)

	case *ast.ArrayRepeatLit:
		return c.checkArrayRepeatLit(e, expected)

	case *ast.TryExpr:
		return c.checkTryExpr(e)

	case *ast.MatchExpr:
		t, _ := c.checkMatch(e, true, expected)
		return t

	default:
		return types.TypeUnknown
	}
}

func (c *checker) checkIntLit(e *ast.IntLit, expected *types.Type) *types.Type {
	if e.Suffix != "" {
		st, ok := types.LookupPrimitive(e.Suffix)
		if !ok || !st.IsNumeric() {
			c.error(
				e.Span,
				"E2009",
				fmt.Sprintf("invalid numeric literal suffix '%s'", e.Suffix),
				"use one of: i8, i16, i32, i64, u8, u16, u32, u64, f32, f64",
			)
			return types.TypeUnknown
		}
		if st.IsFloat() {
			raw := strings.ReplaceAll(e.Raw, "_", "")
			if e.Negated {
				raw = "-" + raw
			}
			bitSize := 64
			if st.Kind == types.F32 {
				bitSize = 32
			}
			if _, err := strconv.ParseFloat(raw, bitSize); err != nil {
				c.error(e.Span, "E2009", fmt.Sprintf("float literal out of %s range", st.String()), "use a representable floating-point value")
				return types.TypeUnknown
			}
			return st
		}
		if !c.checkIntRange(e.Raw, e.Negated, st, e.Span) {
			return types.TypeUnknown
		}
		return st
	}

	target := types.TypeI64
	if expected != nil && expected.IsInt() {
		target = expected
	}
	if !c.checkIntRange(e.Raw, e.Negated, target, e.Span) {
		return types.TypeUnknown
	}
	return target
}

func (c *checker) checkIntRange(raw string, negated bool, target *types.Type, span diag.Span) bool {
	if target.IsUnsignedInt() {
		if negated {
			c.error(
				span,
				"E2009",
				fmt.Sprintf("negative integer literal out of %s range", target.String()),
				fmt.Sprintf("use a non-negative value for unsigned type '%s'", target.String()),
			)
			return false
		}
		var maxVal uint64
		switch target.Kind {
		case types.U8:
			maxVal = math.MaxUint8
		case types.U16:
			maxVal = math.MaxUint16
		case types.U32:
			maxVal = math.MaxUint32
		case types.U64:
			maxVal = math.MaxUint64
		}
		val, err := ast.ParseIntRaw(raw)
		if err != nil || val > maxVal {
			c.error(
				span,
				"E2009",
				fmt.Sprintf("integer literal out of %s range", target.String()),
				fmt.Sprintf("use a value between 0 and %d", maxVal),
			)
			return false
		}
		return true
	}

	var maxPos uint64
	var minNeg uint64
	var minStr string
	switch target.Kind {
	case types.I8:
		maxPos = math.MaxInt8
		minNeg = uint64(math.MaxInt8) + 1
		minStr = "-128"
	case types.I16:
		maxPos = math.MaxInt16
		minNeg = uint64(math.MaxInt16) + 1
		minStr = "-32768"
	case types.I32:
		maxPos = math.MaxInt32
		minNeg = uint64(math.MaxInt32) + 1
		minStr = "-2147483648"
	case types.I64:
		maxPos = math.MaxInt64
		minNeg = uint64(math.MaxInt64) + 1
		minStr = "-9223372036854775808"
	default:
		return false
	}
	maxMag := maxPos
	if negated {
		maxMag = minNeg
	}
	val, err := ast.ParseIntRaw(raw)
	if err != nil || val > maxMag {
		c.error(
			span,
			"E2009",
			fmt.Sprintf("integer literal out of %s range", target.String()),
			fmt.Sprintf("use a value between %s and %d", minStr, maxPos),
		)
		return false
	}
	return true
}

func (c *checker) checkFloatLit(e *ast.FloatLit, expected *types.Type) *types.Type {
	if e.Suffix != "" {
		if e.Suffix == "f32" {
			return types.TypeF32
		}
		if e.Suffix == "f64" {
			return types.TypeF64
		}
		c.error(
			e.Span,
			"E2009",
			fmt.Sprintf("invalid float literal suffix '%s'", e.Suffix),
			"use 'f32' or 'f64' as a float literal suffix",
		)
		return types.TypeUnknown
	}
	if expected != nil && expected.IsFloat() {
		return expected
	}
	return types.TypeF64
}

func (c *checker) checkBinaryExpr(e *ast.BinaryExpr, expected *types.Type) *types.Type {
	var lt, rt *types.Type

	switch e.Op {
	case lexer.Plus, lexer.Minus, lexer.Star, lexer.Slash, lexer.Percent:
		if expected != nil && expected.IsNumeric() {
			lt = c.checkExpr(e.Left, expected)
			rt = c.checkExpr(e.Right, expected)
		} else if isUnsuffixedNumLit(e.Left) && !isUnsuffixedNumLit(e.Right) {
			rt = c.checkExpr(e.Right, nil)
			var lexp *types.Type
			if rt.IsNumeric() {
				lexp = rt
			}
			lt = c.checkExpr(e.Left, lexp)
		} else {
			lt = c.checkExpr(e.Left, nil)
			var rexp *types.Type
			if lt.IsNumeric() {
				rexp = lt
			}
			rt = c.checkExpr(e.Right, rexp)
		}
	case lexer.Amp, lexer.Pipe, lexer.Caret, lexer.Shl, lexer.Shr:
		if expected != nil && expected.IsInt() {
			lt = c.checkExpr(e.Left, expected)
			rt = c.checkExpr(e.Right, expected)
		} else if isUnsuffixedIntLit(e.Left) && !isUnsuffixedIntLit(e.Right) {
			rt = c.checkExpr(e.Right, nil)
			var lexp *types.Type
			if rt.IsInt() {
				lexp = rt
			}
			lt = c.checkExpr(e.Left, lexp)
		} else {
			lt = c.checkExpr(e.Left, nil)
			var rexp *types.Type
			if lt.IsInt() {
				rexp = lt
			}
			rt = c.checkExpr(e.Right, rexp)
		}
	case lexer.EqEq, lexer.BangEq, lexer.Lt, lexer.LtEq, lexer.Gt, lexer.GtEq:
		if isUnsuffixedNumLit(e.Left) && !isUnsuffixedNumLit(e.Right) {
			rt = c.checkExpr(e.Right, nil)
			var lexp *types.Type
			if rt.IsNumeric() {
				lexp = rt
			}
			lt = c.checkExpr(e.Left, lexp)
		} else {
			lt = c.checkExpr(e.Left, nil)
			var rexp *types.Type
			if lt.IsNumeric() {
				rexp = lt
			}
			rt = c.checkExpr(e.Right, rexp)
		}
	case lexer.And, lexer.Or:
		lt = c.checkExpr(e.Left, types.TypeBool)
		rt = c.checkExpr(e.Right, types.TypeBool)
	default:
		lt = c.checkExpr(e.Left, nil)
		rt = c.checkExpr(e.Right, nil)
	}

	if lt.Kind == types.Unknown || rt.Kind == types.Unknown {
		return types.TypeUnknown
	}
	return c.checkBinary(e, lt, rt)
}

func (c *checker) checkBinary(e *ast.BinaryExpr, lt, rt *types.Type) *types.Type {
	switch e.Op {
	case lexer.Plus, lexer.Minus, lexer.Star, lexer.Slash, lexer.Percent:
		if !lt.Equal(rt) {
			c.error(
				e.Span,
				"E2004",
				fmt.Sprintf("mismatched operand types for '%s': '%s' and '%s'", e.Op.String(), lt.String(), rt.String()),
				numericMismatchSuggestion(lt, rt),
			)
			return types.TypeUnknown
		}
		if e.Op == lexer.Percent {
			if !lt.IsInt() {
				c.error(
					e.Span,
					"E2012",
					fmt.Sprintf("operator '%%' is only supported for integer types, got '%s'", lt.String()),
					"use integer operands (i8..i64 or u8..u64) for modulo",
				)
				return types.TypeUnknown
			}
			return lt
		}
		if lt.IsNumeric() {
			return lt
		}
		suggestion := fmt.Sprintf("operator '%s' requires numeric operands", e.Op.String())
		if lt.Kind == types.Str {
			suggestion = "strings only support '==' and '!=' in v0.2"
		}
		c.error(
			e.Span,
			"E2012",
			fmt.Sprintf("operator '%s' is not supported for type '%s'", e.Op.String(), lt.String()),
			suggestion,
		)
		return types.TypeUnknown

	case lexer.Amp, lexer.Pipe, lexer.Caret, lexer.Shl, lexer.Shr:
		if !lt.Equal(rt) {
			c.error(
				e.Span,
				"E2004",
				fmt.Sprintf("mismatched operand types for '%s': '%s' and '%s'", e.Op.String(), lt.String(), rt.String()),
				numericMismatchSuggestion(lt, rt),
			)
			return types.TypeUnknown
		}
		if !lt.IsInt() {
			c.error(
				e.Span,
				"E2012",
				fmt.Sprintf("operator '%s' is only supported for integer types, got '%s'", e.Op.String(), lt.String()),
				"use integer operands (i8..i64 or u8..u64) for bitwise and shift operators",
			)
			return types.TypeUnknown
		}
		return lt

	case lexer.EqEq, lexer.BangEq:
		if !lt.Equal(rt) {
			c.error(
				e.Span,
				"E2004",
				fmt.Sprintf("mismatched operand types for '%s': '%s' and '%s'", e.Op.String(), lt.String(), rt.String()),
				numericMismatchSuggestion(lt, rt),
			)
			return types.TypeUnknown
		}
		if !c.info.Registry.IsEqualityComparable(lt) {
			suggestion := "compare primitive values or unit-only enums"
			if lt.Kind == types.Enum {
				suggestion = "payload enums are not equality-comparable in v0.2; use 'match' instead"
			} else if lt.Kind == types.Result {
				suggestion = "Result is not equality-comparable in v0.2; use 'match' instead"
			} else if lt.Kind == types.Struct || lt.Kind == types.Array || lt.Kind == types.Slice {
				suggestion = fmt.Sprintf("'%s' is not equality-comparable in v0.2; compare its fields or elements explicitly", lt.String())
			}
			c.error(
				e.Span,
				"E2012",
				fmt.Sprintf("cannot compare '%s' values with '%s'", lt.String(), e.Op.String()),
				suggestion,
			)
			return types.TypeUnknown
		}
		return types.TypeBool

	case lexer.Lt, lexer.LtEq, lexer.Gt, lexer.GtEq:
		if !lt.Equal(rt) {
			c.error(
				e.Span,
				"E2004",
				fmt.Sprintf("mismatched operand types for '%s': '%s' and '%s'", e.Op.String(), lt.String(), rt.String()),
				numericMismatchSuggestion(lt, rt),
			)
			return types.TypeUnknown
		}
		if lt.IsNumeric() {
			return types.TypeBool
		}
		suggestion := fmt.Sprintf("operator '%s' requires numeric operands", e.Op.String())
		if lt.Kind == types.Str {
			suggestion = "strings only support '==' and '!=' in v0.2"
		}
		c.error(
			e.Span,
			"E2012",
			fmt.Sprintf("operator '%s' is not supported for type '%s'", e.Op.String(), lt.String()),
			suggestion,
		)
		return types.TypeUnknown

	case lexer.And, lexer.Or:
		if lt.Kind != types.Bool || rt.Kind != types.Bool {
			c.error(
				e.Span,
				"E2004",
				fmt.Sprintf("operator '%s' requires 'bool' operands, got '%s' and '%s'", e.Op.String(), lt.String(), rt.String()),
				"use boolean expressions with 'and' / 'or'",
			)
			return types.TypeUnknown
		}
		return types.TypeBool

	default:
		return types.TypeUnknown
	}
}

func (c *checker) checkCallExpr(e *ast.CallExpr, expected *types.Type) *types.Type {
	// Built-in Result constructors Ok(v) and Err(e).
	if e.Callee == "Ok" || e.Callee == "Err" {
		if len(e.Args) != 1 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(
				e.Span,
				"E2010",
				fmt.Sprintf("'%s' expects exactly 1 argument, got %d", e.Callee, len(e.Args)),
				fmt.Sprintf("call '%s(expr)' with a single payload value", e.Callee),
			)
			return types.TypeUnknown
		}
		if expected == nil || expected.Kind != types.Result {
			c.checkExpr(e.Args[0], nil)
			c.error(
				e.Span,
				"E2016",
				fmt.Sprintf("'%s(...)' requires a contextual Result<T, E> type", e.Callee),
				fmt.Sprintf("add an explicit type annotation such as 'let r: Result<T, E> = %s(...)'", e.Callee),
			)
			return types.TypeUnknown
		}
		payloadExpected := expected.Ok
		if e.Callee == "Err" {
			payloadExpected = expected.Err
		}
		argType := c.checkExpr(e.Args[0], payloadExpected)
		if argType.Kind != types.Unknown && !argType.Equal(payloadExpected) {
			c.error(
				e.Args[0].NodeSpan(),
				"E2004",
				fmt.Sprintf("'%s' payload mismatch: expected '%s', got '%s'", e.Callee, payloadExpected.String(), argType.String()),
				expectedMismatchSuggestion(payloadExpected, argType),
			)
		} else if argType.Kind != types.Unknown {
			c.setExprArenaDepth(e, c.exprArenaDepth(e.Args[0]))
			c.moveValue(e.Args[0], argType)
		}
		return expected
	}

	// Built-in print / println (also accepts String via zero-copy auto-borrow to str).
	if isPrintBuiltin(e.Callee) {
		if c.info.Freestanding {
			c.error(
				e.Span,
				"E2021",
				"print/println are unavailable in freestanding mode",
				"remove 'print'/'println' calls when compiling in freestanding mode",
			)
		}
		argTypes := make([]*types.Type, len(e.Args))
		for i, arg := range e.Args {
			argTypes[i] = c.checkExpr(arg, nil)
		}
		if len(e.Args) != 1 {
			c.error(
				e.Span,
				"E2010",
				fmt.Sprintf("builtin '%s' expects exactly 1 argument, got %d", e.Callee, len(e.Args)),
				fmt.Sprintf("call '%s(expr)' with a single numeric, bool, str, or String argument", e.Callee),
			)
			return types.TypeVoid
		}
		at := argTypes[0]
		if at.Kind == types.String {
			c.info.StringAutoBorrow[e.Args[0]] = true
			return types.TypeVoid
		}
		if at.Kind != types.Unknown && !at.IsNumeric() && at.Kind != types.Bool && at.Kind != types.Str {
			c.error(
				e.Args[0].NodeSpan(),
				"E2004",
				fmt.Sprintf("builtin '%s' cannot print value of type '%s'", e.Callee, at.String()),
				"pass a numeric value (i8..i64, u8..u64, f32, f64), bool, str, or String",
			)
		}
		return types.TypeVoid
	}

	// v0.3 List<T>, String, and Arena built-in functions.
	if ret, handled := c.checkV03BuiltinCall(e); handled {
		return ret
	}

	// v0.4 wrapping/saturating math and MMIO built-in functions (@no_heap-safe).
	if ret, handled := c.checkV04BuiltinCall(e, expected); handled {
		return ret
	}

	sig, ok := c.info.Funcs[e.Callee]
	if !ok {
		for _, arg := range e.Args {
			c.checkExpr(arg, nil)
		}
		c.error(
			e.Span,
			"E2001",
			fmt.Sprintf("undefined function '%s'", e.Callee),
			fmt.Sprintf("define 'fn %s(...)' before calling it", e.Callee),
		)
		return types.TypeUnknown
	}
	if c.inNoHeap() && !sig.NoHeap {
		kind := "function"
		hint := fmt.Sprintf("annotate '%s' with '@no_heap' or remove '@no_heap' from '%s'", e.Callee, c.curFunc.Name)
		if sig.IsExtern {
			kind = "extern function"
			hint = fmt.Sprintf("annotate 'extern fn %s' with '@no_heap' if it does not allocate on the heap", e.Callee)
		}
		c.error(
			e.Span,
			"E2020",
			fmt.Sprintf("@no_heap function '%s' cannot call non-@no_heap %s '%s'", c.curFunc.Name, kind, e.Callee),
			hint,
		)
	}
	if len(e.Args) != len(sig.Params) {
		for _, arg := range e.Args {
			c.checkExpr(arg, nil)
		}
		c.error(
			e.Span,
			"E2010",
			fmt.Sprintf("function '%s' expects %d argument(s), got %d", e.Callee, len(sig.Params), len(e.Args)),
			fmt.Sprintf("pass exactly %d argument(s) to '%s'", len(sig.Params), e.Callee),
		)
		return sig.Return
	}

	argTypes := make([]*types.Type, len(sig.Params))
	accesses := make([]callArgAccess, len(sig.Params))
	for i, paramType := range sig.Params {
		mode := sig.ParamModes[i]
		var pexp *types.Type
		if paramType.Kind != types.Unknown {
			pexp = paramType
		}
		argType := c.checkExpr(e.Args[i], pexp)
		argTypes[i] = argType

		if root, ok := c.findSliceRoot(e.Args[i]); ok {
			accesses[i] = callArgAccess{arg: e.Args[i], mode: mode, root: root}
		} else {
			accesses[i] = callArgAccess{arg: e.Args[i], mode: mode}
		}

		if paramType.Kind == types.Unknown || argType.Kind == types.Unknown {
			continue
		}
		if paramType.Kind == types.Slice && (argType.Kind == types.Array || argType.Kind == types.List) && paramType.Elem.Equal(argType.Elem) {
			c.info.SliceAutoCoerce[e.Args[i]] = true
			c.checkSliceSource(e.Args[i], mode == ast.PassMut, e.Args[i].NodeSpan())
			continue
		}
		if paramType.Kind == types.Slice && argType.Kind == types.Slice && paramType.Elem.Equal(argType.Elem) {
			c.checkSliceSource(e.Args[i], mode == ast.PassMut, e.Args[i].NodeSpan())
			continue
		}
		if paramType.Kind == types.Str && argType.Kind == types.String {
			if mode == ast.PassMut {
				c.error(
					e.Args[i].NodeSpan(),
					"E2008",
					fmt.Sprintf("argument %d of '%s': cannot pass auto-borrowed 'String' to a 'mut str' parameter", i+1, e.Callee),
					"declare the parameter as 'mut s: String' or 's: str' instead",
				)
				continue
			}
			c.info.StringAutoBorrow[e.Args[i]] = true
			continue
		}
		if !argType.Equal(paramType) {
			c.error(
				e.Args[i].NodeSpan(),
				"E2004",
				fmt.Sprintf("argument %d of '%s': expected '%s', got '%s'", i+1, e.Callee, paramType.String(), argType.String()),
				expectedMismatchSuggestion(paramType, argType),
			)
			continue
		}
		if mode == ast.PassMut {
			c.checkMutCallArg(e.Args[i], argType, fmt.Sprintf("argument %d of '%s'", i+1, e.Callee))
		}
	}

	c.checkCallExclusivity(e.Callee, accesses)

	maxMutOrTakeDepth := 0
	for i, paramType := range sig.Params {
		mode := sig.ParamModes[i]
		if mode != ast.PassTake && mode != ast.PassMut {
			continue
		}
		if paramType.Kind == types.Unknown || argTypes[i].Kind == types.Unknown {
			continue
		}
		// Only consider owning parameters (auto-borrowed String->str is Copy).
		if !c.info.Registry.IsOwning(paramType) || !argTypes[i].Equal(paramType) {
			continue
		}
		d := c.exprArenaDepth(e.Args[i])
		if mode == ast.PassMut {
			if root := accesses[i].root; root != nil && root.arenaDepth > d {
				d = root.arenaDepth
			}
		}
		if d > maxMutOrTakeDepth {
			maxMutOrTakeDepth = d
		}
		if mode == ast.PassTake {
			c.moveValue(e.Args[i], paramType)
		}
	}
	if maxMutOrTakeDepth > 0 {
		for i, paramType := range sig.Params {
			if sig.ParamModes[i] != ast.PassMut || !c.info.Registry.IsOwning(paramType) {
				continue
			}
			if root := accesses[i].root; root != nil && root.arenaDepth < maxMutOrTakeDepth {
				c.error(
					e.Args[i].NodeSpan(),
					"E2019",
					"cannot mix arena-allocated owning argument with 'mut' parameter from an outer scope",
					"keep the arena-allocated value inside the arena block or allocate it on the heap instead",
				)
			}
		}
		if c.info.Registry.IsOwning(sig.Return) {
			c.setExprArenaDepth(e, maxMutOrTakeDepth)
		}
	}
	return sig.Return
}

func (c *checker) checkV03BuiltinCall(e *ast.CallExpr) (*types.Type, bool) {
	if rt, ok := c.checkV11StdlibCall(e); ok {
		return rt, true
	}
	switch e.Callee {
	case "String", "to_string", "push_str", "clear_str",
		"push", "pop", "clear",
		"push_back", "push_front", "pop_back", "pop_front", "clear_deque",
		"map_set", "map_get", "map_has", "map_remove", "clear_map",
		"tensor_add", "tensor_sub", "tensor_mul", "tensor_scale",
		"tensor_matmul", "tensor_matmul_par", "tensor_transpose", "tensor_relu",
		"tensor_sigmoid", "tensor_tanh", "tensor_softmax",
		"join",
		"Arena", "arena_reset", "arena_used", "arena_cap":
		if c.inNoHeap() {
			c.error(
				e.Span,
				"E2020",
				fmt.Sprintf("@no_heap function '%s' cannot call heap builtin '%s'", c.curFunc.Name, e.Callee),
				"remove the heap operation or remove '@no_heap' from this function",
			)
		}
	}
	switch e.Callee {
	case "String":
		c.info.UsesAlloc = true
		if len(e.Args) != 0 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'String' expects 0 arguments, got %d", len(e.Args)), "call 'String()' or use 'to_string(s)'")
			return types.TypeString, true
		}
		if len(c.arenaStack) > 0 {
			top := c.arenaStack[len(c.arenaStack)-1]
			c.info.ArenaOrigins[e] = top.stmt
			c.setExprArenaDepth(e, top.depth)
		}
		return types.TypeString, true

	case "to_string":
		c.info.UsesAlloc = true
		if len(e.Args) != 1 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'to_string' expects 1 argument, got %d", len(e.Args)), "call 'to_string(s)' with a 'str' or 'String' argument")
			return types.TypeString, true
		}
		at := c.checkExpr(e.Args[0], types.TypeStr)
		if at.Kind == types.String {
			c.info.StringAutoBorrow[e.Args[0]] = true
		} else if at.Kind != types.Unknown && at.Kind != types.Str {
			c.error(
				e.Args[0].NodeSpan(),
				"E2004",
				fmt.Sprintf("argument 1 of 'to_string': expected 'str', got '%s'", at.String()),
				"pass a 'str' or 'String' value",
			)
		}
		if len(c.arenaStack) > 0 {
			top := c.arenaStack[len(c.arenaStack)-1]
			c.info.ArenaOrigins[e] = top.stmt
			c.setExprArenaDepth(e, top.depth)
		}
		return types.TypeString, true

	case "push_str":
		c.info.UsesAlloc = true
		if len(e.Args) != 2 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'push_str' expects 2 arguments, got %d", len(e.Args)), "call 'push_str(dst, part)'")
			return types.TypeVoid, true
		}
		dstType := c.checkExpr(e.Args[0], types.TypeString)
		dstRoot, _ := c.findSliceRoot(e.Args[0])
		if dstType.Kind != types.Unknown && dstType.Kind != types.String {
			c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of 'push_str': expected 'String', got '%s'", dstType.String()), "pass a mutable 'String' as the destination")
		} else if dstType.Kind == types.String {
			dstRoot = c.checkMutCallArg(e.Args[0], dstType, "argument 1 of 'push_str'")
		}
		partType := c.checkExpr(e.Args[1], types.TypeStr)
		partRoot, _ := c.findSliceRoot(e.Args[1])
		if partType.Kind == types.String {
			c.info.StringAutoBorrow[e.Args[1]] = true
		} else if partType.Kind != types.Unknown && partType.Kind != types.Str {
			c.error(e.Args[1].NodeSpan(), "E2004", fmt.Sprintf("argument 2 of 'push_str': expected 'str', got '%s'", partType.String()), "pass a 'str' or 'String' value")
		}
		c.checkCallExclusivity("push_str", []callArgAccess{
			{arg: e.Args[0], mode: ast.PassMut, root: dstRoot},
			{arg: e.Args[1], mode: ast.PassRead, root: partRoot},
		})
		return types.TypeVoid, true

	case "clear_str":
		c.info.UsesAlloc = true
		if len(e.Args) != 1 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'clear_str' expects 1 argument, got %d", len(e.Args)), "call 'clear_str(dst)'")
			return types.TypeVoid, true
		}
		dstType := c.checkExpr(e.Args[0], types.TypeString)
		if dstType.Kind != types.Unknown && dstType.Kind != types.String {
			c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of 'clear_str': expected 'String', got '%s'", dstType.String()), "pass a mutable 'String'")
		} else if dstType.Kind == types.String {
			c.checkMutCallArg(e.Args[0], dstType, "argument 1 of 'clear_str'")
		}
		return types.TypeVoid, true

	case "push":
		c.info.UsesAlloc = true
		if len(e.Args) != 2 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'push' expects 2 arguments, got %d", len(e.Args)), "call 'push(xs, val)'")
			return types.TypeVoid, true
		}
		xsType := c.checkExpr(e.Args[0], nil)
		var elemExpected *types.Type
		xsRoot, _ := c.findSliceRoot(e.Args[0])
		if xsType.Kind != types.Unknown {
			if xsType.Kind != types.List {
				c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of 'push': expected 'List<T>', got '%s'", xsType.String()), "pass a mutable 'List<T>'")
			} else {
				xsRoot = c.checkMutCallArg(e.Args[0], xsType, "argument 1 of 'push'")
				elemExpected = xsType.Elem
			}
		}
		valType := c.checkExpr(e.Args[1], elemExpected)
		valRoot, _ := c.findSliceRoot(e.Args[1])
		valMode := ast.PassRead
		if elemExpected != nil && c.info.Registry.IsOwning(elemExpected) {
			valMode = ast.PassTake
		}
		c.checkCallExclusivity("push", []callArgAccess{
			{arg: e.Args[0], mode: ast.PassMut, root: xsRoot},
			{arg: e.Args[1], mode: valMode, root: valRoot},
		})
		if elemExpected != nil && valType.Kind != types.Unknown && !valType.Equal(elemExpected) {
			c.error(
				e.Args[1].NodeSpan(),
				"E2004",
				fmt.Sprintf("argument 2 of 'push': expected '%s', got '%s'", elemExpected.String(), valType.String()),
				expectedMismatchSuggestion(elemExpected, valType),
			)
		} else if elemExpected != nil && valType.Kind != types.Unknown {
			if xsRoot != nil && c.info.Registry.IsOwning(elemExpected) {
				if c.exprArenaDepth(e.Args[1]) > xsRoot.arenaDepth {
					c.error(
						e.Args[1].NodeSpan(),
						"E2019",
						fmt.Sprintf("arena-allocated value cannot be pushed into outer List '%s'", xsRoot.name),
						"push arena-allocated values only into a List declared in the same or inner 'arena' block",
					)
				}
			}
			c.moveValue(e.Args[1], elemExpected)
		}
		return types.TypeVoid, true

	case "join":
		if c.info.Freestanding {
			c.error(e.Span, "E2021", "'join' is not supported in --freestanding mode", "compile for a hosted target to use OS threads")
		}
		c.info.UsesAlloc = true
		c.info.UsesThreads = true
		if len(e.Args) != 1 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'join' expects 1 argument, got %d", len(e.Args)), "call 'join(task)'")
			return types.TypeUnknown, true
		}
		tt := c.checkExpr(e.Args[0], nil)
		if tt.Kind == types.Unknown {
			return types.TypeUnknown, true
		}
		if tt.Kind != types.Task {
			c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of 'join': expected 'Task<T>', got '%s'", tt.String()), "pass a Task returned by 'spawn'")
			return types.TypeUnknown, true
		}
		c.moveValue(e.Args[0], tt)
		return tt.Elem, true

	case "push_back", "push_front":
		c.info.UsesAlloc = true
		if len(e.Args) != 2 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin '%s' expects 2 arguments, got %d", e.Callee, len(e.Args)), fmt.Sprintf("call '%s(d, val)'", e.Callee))
			return types.TypeVoid, true
		}
		dType := c.checkExpr(e.Args[0], nil)
		if dType.Kind == types.Unknown {
			c.checkExpr(e.Args[1], nil)
			return types.TypeVoid, true
		}
		if dType.Kind != types.Deque {
			c.checkExpr(e.Args[1], nil)
			c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of '%s': expected 'Deque<T>', got '%s'", e.Callee, dType.String()), "pass a mutable 'Deque<T>'")
			return types.TypeVoid, true
		}
		dRoot := c.checkMutCallArg(e.Args[0], dType, "argument 1 of '"+e.Callee+"'")
		vType := c.checkExpr(e.Args[1], dType.Elem)
		if vType.Kind != types.Unknown && !vType.Equal(dType.Elem) {
			c.error(e.Args[1].NodeSpan(), "E2004", fmt.Sprintf("argument 2 of '%s': expected '%s', got '%s'", e.Callee, dType.Elem.String(), vType.String()), expectedMismatchSuggestion(dType.Elem, vType))
		}
		if c.info.Registry.IsOwning(dType.Elem) {
			if dRoot != nil && c.exprArenaDepth(e.Args[1]) > dRoot.arenaDepth {
				c.error(e.Args[1].NodeSpan(), "E2019", "cannot store arena-scoped value inside longer-lived Deque", "keep the value within the same arena scope")
			}
			c.moveValue(e.Args[1], dType.Elem)
		}
		return types.TypeVoid, true

	case "pop_back", "pop_front":
		c.info.UsesAlloc = true
		if len(e.Args) != 1 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin '%s' expects 1 argument, got %d", e.Callee, len(e.Args)), fmt.Sprintf("call '%s(d)'", e.Callee))
			return types.TypeUnknown, true
		}
		dType := c.checkExpr(e.Args[0], nil)
		if dType.Kind == types.Unknown {
			return types.TypeUnknown, true
		}
		if dType.Kind != types.Deque {
			c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of '%s': expected 'Deque<T>', got '%s'", e.Callee, dType.String()), "pass a mutable 'Deque<T>'")
			return types.TypeUnknown, true
		}
		dRoot := c.checkMutCallArg(e.Args[0], dType, "argument 1 of '"+e.Callee+"'")
		if dRoot != nil && c.info.Registry.IsOwning(dType.Elem) {
			c.setExprArenaDepth(e, dRoot.arenaDepth)
		}
		return types.NewResult(dType.Elem, types.TypeStr), true

	case "clear_deque":
		c.info.UsesAlloc = true
		if len(e.Args) != 1 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'clear_deque' expects 1 argument, got %d", len(e.Args)), "call 'clear_deque(d)'")
			return types.TypeVoid, true
		}
		dType := c.checkExpr(e.Args[0], nil)
		if dType.Kind != types.Unknown && dType.Kind != types.Deque {
			c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of 'clear_deque': expected 'Deque<T>', got '%s'", dType.String()), "pass a mutable 'Deque<T>'")
		} else if dType.Kind == types.Deque {
			c.checkMutCallArg(e.Args[0], dType, "argument 1 of 'clear_deque'")
		}
		return types.TypeVoid, true

	case "map_set":
		c.info.UsesAlloc = true
		if len(e.Args) != 3 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'map_set' expects 3 arguments, got %d", len(e.Args)), "call 'map_set(m, key, val)'")
			return types.TypeVoid, true
		}
		mType := c.checkExpr(e.Args[0], nil)
		if mType.Kind != types.Map {
			c.checkExpr(e.Args[1], nil)
			c.checkExpr(e.Args[2], nil)
			if mType.Kind != types.Unknown {
				c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of 'map_set': expected 'Map<K, V>', got '%s'", mType.String()), "pass a mutable 'Map<K, V>'")
			}
			return types.TypeVoid, true
		}
		c.checkMutCallArg(e.Args[0], mType, "argument 1 of 'map_set'")
		kt := c.checkExpr(e.Args[1], mType.KeyType)
		if kt.Kind != types.Unknown && !kt.Equal(mType.KeyType) {
			c.error(e.Args[1].NodeSpan(), "E2004", fmt.Sprintf("argument 2 of 'map_set': expected '%s', got '%s'", mType.KeyType.String(), kt.String()), expectedMismatchSuggestion(mType.KeyType, kt))
		}
		vt := c.checkExpr(e.Args[2], mType.ValType)
		if vt.Kind != types.Unknown && !vt.Equal(mType.ValType) {
			c.error(e.Args[2].NodeSpan(), "E2004", fmt.Sprintf("argument 3 of 'map_set': expected '%s', got '%s'", mType.ValType.String(), vt.String()), expectedMismatchSuggestion(mType.ValType, vt))
		}
		return types.TypeVoid, true

	case "map_get":
		c.info.UsesAlloc = true
		if len(e.Args) != 2 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'map_get' expects 2 arguments, got %d", len(e.Args)), "call 'map_get(m, key)'")
			return types.TypeUnknown, true
		}
		mType := c.checkExpr(e.Args[0], nil)
		if mType.Kind != types.Map {
			c.checkExpr(e.Args[1], nil)
			if mType.Kind != types.Unknown {
				c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of 'map_get': expected 'Map<K, V>', got '%s'", mType.String()), "pass a 'Map<K, V>'")
			}
			return types.TypeUnknown, true
		}
		kt := c.checkExpr(e.Args[1], mType.KeyType)
		if kt.Kind != types.Unknown && !kt.Equal(mType.KeyType) {
			c.error(e.Args[1].NodeSpan(), "E2004", fmt.Sprintf("argument 2 of 'map_get': expected '%s', got '%s'", mType.KeyType.String(), kt.String()), expectedMismatchSuggestion(mType.KeyType, kt))
		}
		return types.NewResult(mType.ValType, types.TypeStr), true

	case "map_has":
		c.info.UsesAlloc = true
		if len(e.Args) != 2 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'map_has' expects 2 arguments, got %d", len(e.Args)), "call 'map_has(m, key)'")
			return types.TypeBool, true
		}
		mType := c.checkExpr(e.Args[0], nil)
		if mType.Kind != types.Map {
			c.checkExpr(e.Args[1], nil)
			if mType.Kind != types.Unknown {
				c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of 'map_has': expected 'Map<K, V>', got '%s'", mType.String()), "pass a 'Map<K, V>'")
			}
			return types.TypeBool, true
		}
		kt := c.checkExpr(e.Args[1], mType.KeyType)
		if kt.Kind != types.Unknown && !kt.Equal(mType.KeyType) {
			c.error(e.Args[1].NodeSpan(), "E2004", fmt.Sprintf("argument 2 of 'map_has': expected '%s', got '%s'", mType.KeyType.String(), kt.String()), expectedMismatchSuggestion(mType.KeyType, kt))
		}
		return types.TypeBool, true

	case "map_remove":
		c.info.UsesAlloc = true
		if len(e.Args) != 2 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'map_remove' expects 2 arguments, got %d", len(e.Args)), "call 'map_remove(m, key)'")
			return types.TypeBool, true
		}
		mType := c.checkExpr(e.Args[0], nil)
		if mType.Kind != types.Map {
			c.checkExpr(e.Args[1], nil)
			if mType.Kind != types.Unknown {
				c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of 'map_remove': expected 'Map<K, V>', got '%s'", mType.String()), "pass a mutable 'Map<K, V>'")
			}
			return types.TypeBool, true
		}
		c.checkMutCallArg(e.Args[0], mType, "argument 1 of 'map_remove'")
		kt := c.checkExpr(e.Args[1], mType.KeyType)
		if kt.Kind != types.Unknown && !kt.Equal(mType.KeyType) {
			c.error(e.Args[1].NodeSpan(), "E2004", fmt.Sprintf("argument 2 of 'map_remove': expected '%s', got '%s'", mType.KeyType.String(), kt.String()), expectedMismatchSuggestion(mType.KeyType, kt))
		}
		return types.TypeBool, true

	case "clear_map":
		c.info.UsesAlloc = true
		if len(e.Args) != 1 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'clear_map' expects 1 argument, got %d", len(e.Args)), "call 'clear_map(m)'")
			return types.TypeVoid, true
		}
		mType := c.checkExpr(e.Args[0], nil)
		if mType.Kind != types.Unknown && mType.Kind != types.Map {
			c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of 'clear_map': expected 'Map<K, V>', got '%s'", mType.String()), "pass a mutable 'Map<K, V>'")
		} else if mType.Kind == types.Map {
			c.checkMutCallArg(e.Args[0], mType, "argument 1 of 'clear_map'")
		}
		return types.TypeVoid, true

	case "tensor_get":
		if len(e.Args) != 3 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'tensor_get' expects 3 arguments, got %d", len(e.Args)), "call 'tensor_get(t, row, col)'")
			return types.TypeUnknown, true
		}
		tType := c.checkExpr(e.Args[0], nil)
		rt := c.checkExpr(e.Args[1], types.TypeI64)
		ct := c.checkExpr(e.Args[2], types.TypeI64)
		if rt.Kind != types.Unknown && rt.Kind != types.I64 {
			c.error(e.Args[1].NodeSpan(), "E2004", fmt.Sprintf("argument 2 of 'tensor_get': expected 'i64', got '%s'", rt.String()), expectedMismatchSuggestion(types.TypeI64, rt))
		}
		if ct.Kind != types.Unknown && ct.Kind != types.I64 {
			c.error(e.Args[2].NodeSpan(), "E2004", fmt.Sprintf("argument 3 of 'tensor_get': expected 'i64', got '%s'", ct.String()), expectedMismatchSuggestion(types.TypeI64, ct))
		}
		if tType.Kind != types.Tensor {
			if tType.Kind != types.Unknown {
				c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of 'tensor_get': expected 'Tensor<T>', got '%s'", tType.String()), "pass a 'Tensor<T>'")
			}
			return types.TypeUnknown, true
		}
		return tType.Elem, true

	case "tensor_set":
		if len(e.Args) != 4 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'tensor_set' expects 4 arguments, got %d", len(e.Args)), "call 'tensor_set(t, row, col, val)'")
			return types.TypeVoid, true
		}
		tType := c.checkExpr(e.Args[0], nil)
		rt := c.checkExpr(e.Args[1], types.TypeI64)
		ct := c.checkExpr(e.Args[2], types.TypeI64)
		if rt.Kind != types.Unknown && rt.Kind != types.I64 {
			c.error(e.Args[1].NodeSpan(), "E2004", fmt.Sprintf("argument 2 of 'tensor_set': expected 'i64', got '%s'", rt.String()), expectedMismatchSuggestion(types.TypeI64, rt))
		}
		if ct.Kind != types.Unknown && ct.Kind != types.I64 {
			c.error(e.Args[2].NodeSpan(), "E2004", fmt.Sprintf("argument 3 of 'tensor_set': expected 'i64', got '%s'", ct.String()), expectedMismatchSuggestion(types.TypeI64, ct))
		}
		if tType.Kind != types.Tensor {
			c.checkExpr(e.Args[3], nil)
			if tType.Kind != types.Unknown {
				c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of 'tensor_set': expected 'Tensor<T>', got '%s'", tType.String()), "pass a mutable 'Tensor<T>'")
			}
			return types.TypeVoid, true
		}
		c.checkMutCallArg(e.Args[0], tType, "argument 1 of 'tensor_set'")
		vt := c.checkExpr(e.Args[3], tType.Elem)
		if vt.Kind != types.Unknown && !vt.Equal(tType.Elem) {
			c.error(e.Args[3].NodeSpan(), "E2004", fmt.Sprintf("argument 4 of 'tensor_set': expected '%s', got '%s'", tType.Elem.String(), vt.String()), expectedMismatchSuggestion(tType.Elem, vt))
		}
		return types.TypeVoid, true

	case "tensor_fill":
		if len(e.Args) != 2 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'tensor_fill' expects 2 arguments, got %d", len(e.Args)), "call 'tensor_fill(t, val)'")
			return types.TypeVoid, true
		}
		tType := c.checkExpr(e.Args[0], nil)
		if tType.Kind != types.Tensor {
			c.checkExpr(e.Args[1], nil)
			if tType.Kind != types.Unknown {
				c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of 'tensor_fill': expected 'Tensor<T>', got '%s'", tType.String()), "pass a mutable 'Tensor<T>'")
			}
			return types.TypeVoid, true
		}
		c.checkMutCallArg(e.Args[0], tType, "argument 1 of 'tensor_fill'")
		vt := c.checkExpr(e.Args[1], tType.Elem)
		if vt.Kind != types.Unknown && !vt.Equal(tType.Elem) {
			c.error(e.Args[1].NodeSpan(), "E2004", fmt.Sprintf("argument 2 of 'tensor_fill': expected '%s', got '%s'", tType.Elem.String(), vt.String()), expectedMismatchSuggestion(tType.Elem, vt))
		}
		return types.TypeVoid, true

	case "tensor_add", "tensor_sub", "tensor_mul", "tensor_matmul", "tensor_matmul_par":
		c.info.UsesAlloc = true
		if e.Callee == "tensor_matmul_par" {
			c.info.UsesThreads = true
		}
		if len(e.Args) != 2 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin '%s' expects 2 arguments, got %d", e.Callee, len(e.Args)), fmt.Sprintf("call '%s(a, b)'", e.Callee))
			return types.TypeUnknown, true
		}
		aType := c.checkExpr(e.Args[0], nil)
		bType := c.checkExpr(e.Args[1], aType)
		if aType.Kind != types.Tensor {
			if aType.Kind != types.Unknown {
				c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of '%s': expected 'Tensor<T>', got '%s'", e.Callee, aType.String()), "pass a 'Tensor<T>'")
			}
			return types.TypeUnknown, true
		}
		if bType.Kind != types.Unknown && !bType.Equal(aType) {
			c.error(e.Args[1].NodeSpan(), "E2004", fmt.Sprintf("argument 2 of '%s': expected '%s', got '%s'", e.Callee, aType.String(), bType.String()), expectedMismatchSuggestion(aType, bType))
		}
		return aType, true

	case "tensor_scale":
		c.info.UsesAlloc = true
		if len(e.Args) != 2 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'tensor_scale' expects 2 arguments, got %d", len(e.Args)), "call 'tensor_scale(a, scalar)'")
			return types.TypeUnknown, true
		}
		aType := c.checkExpr(e.Args[0], nil)
		if aType.Kind != types.Tensor {
			c.checkExpr(e.Args[1], nil)
			if aType.Kind != types.Unknown {
				c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of 'tensor_scale': expected 'Tensor<T>', got '%s'", aType.String()), "pass a 'Tensor<T>'")
			}
			return types.TypeUnknown, true
		}
		st := c.checkExpr(e.Args[1], aType.Elem)
		if st.Kind != types.Unknown && !st.Equal(aType.Elem) {
			c.error(e.Args[1].NodeSpan(), "E2004", fmt.Sprintf("argument 2 of 'tensor_scale': expected '%s', got '%s'", aType.Elem.String(), st.String()), expectedMismatchSuggestion(aType.Elem, st))
		}
		return aType, true

	case "tensor_dot":
		if len(e.Args) != 2 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'tensor_dot' expects 2 arguments, got %d", len(e.Args)), "call 'tensor_dot(a, b)'")
			return types.TypeUnknown, true
		}
		aType := c.checkExpr(e.Args[0], nil)
		bType := c.checkExpr(e.Args[1], aType)
		if aType.Kind != types.Tensor {
			if aType.Kind != types.Unknown {
				c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of 'tensor_dot': expected 'Tensor<T>', got '%s'", aType.String()), "pass a 'Tensor<T>'")
			}
			return types.TypeUnknown, true
		}
		if bType.Kind != types.Unknown && !bType.Equal(aType) {
			c.error(e.Args[1].NodeSpan(), "E2004", fmt.Sprintf("argument 2 of 'tensor_dot': expected '%s', got '%s'", aType.String(), bType.String()), expectedMismatchSuggestion(aType, bType))
		}
		return aType.Elem, true

	case "tensor_transpose", "tensor_relu", "tensor_sigmoid", "tensor_tanh", "tensor_softmax":
		if e.Callee != "tensor_transpose" && e.Callee != "tensor_relu" && c.info.Freestanding {
			c.error(e.Span, "E2020", fmt.Sprintf("builtin '%s' is not available in freestanding mode", e.Callee), "use 'tensor_relu' in freestanding builds")
		}
		c.info.UsesAlloc = true
		if len(e.Args) != 1 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin '%s' expects 1 argument, got %d", e.Callee, len(e.Args)), fmt.Sprintf("call '%s(a)'", e.Callee))
			return types.TypeUnknown, true
		}
		aType := c.checkExpr(e.Args[0], nil)
		if aType.Kind != types.Tensor {
			if aType.Kind != types.Unknown {
				c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of '%s': expected 'Tensor<T>', got '%s'", e.Callee, aType.String()), "pass a 'Tensor<T>'")
			}
			return types.TypeUnknown, true
		}
		if (e.Callee == "tensor_sigmoid" || e.Callee == "tensor_tanh" || e.Callee == "tensor_softmax") && !aType.Elem.IsFloat() {
			c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of '%s': expected floating-point Tensor<f32|f64>, got '%s'", e.Callee, aType.String()), "use Tensor<f64> or Tensor<f32>")
		}
		return aType, true

	case "tensor_sum":
		if len(e.Args) != 1 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'tensor_sum' expects 1 argument, got %d", len(e.Args)), "call 'tensor_sum(a)'")
			return types.TypeUnknown, true
		}
		aType := c.checkExpr(e.Args[0], nil)
		if aType.Kind != types.Tensor {
			if aType.Kind != types.Unknown {
				c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of 'tensor_sum': expected 'Tensor<T>', got '%s'", aType.String()), "pass a 'Tensor<T>'")
			}
			return types.TypeUnknown, true
		}
		return aType.Elem, true

	case "tensor_argmax":
		if len(e.Args) != 1 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'tensor_argmax' expects 1 argument, got %d", len(e.Args)), "call 'tensor_argmax(a)'")
			return types.TypeI64, true
		}
		aType := c.checkExpr(e.Args[0], nil)
		if aType.Kind != types.Tensor {
			if aType.Kind != types.Unknown {
				c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of 'tensor_argmax': expected 'Tensor<T>', got '%s'", aType.String()), "pass a 'Tensor<T>'")
			}
		}
		return types.TypeI64, true

	case "pop":
		c.info.UsesAlloc = true
		if len(e.Args) != 1 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'pop' expects 1 argument, got %d", len(e.Args)), "call 'pop(xs)'")
			return types.TypeUnknown, true
		}
		xsType := c.checkExpr(e.Args[0], nil)
		if xsType.Kind == types.Unknown {
			return types.TypeUnknown, true
		}
		if xsType.Kind != types.List {
			c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of 'pop': expected 'List<T>', got '%s'", xsType.String()), "pass a mutable 'List<T>'")
			return types.TypeUnknown, true
		}
		xsRoot := c.checkMutCallArg(e.Args[0], xsType, "argument 1 of 'pop'")
		if xsRoot != nil && c.info.Registry.IsOwning(xsType.Elem) {
			c.setExprArenaDepth(e, xsRoot.arenaDepth)
		}
		return types.NewResult(xsType.Elem, types.TypeStr), true

	case "clear":
		c.info.UsesAlloc = true
		if len(e.Args) != 1 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'clear' expects 1 argument, got %d", len(e.Args)), "call 'clear(xs)'")
			return types.TypeVoid, true
		}
		xsType := c.checkExpr(e.Args[0], nil)
		if xsType.Kind != types.Unknown && xsType.Kind != types.List {
			c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of 'clear': expected 'List<T>', got '%s'", xsType.String()), "pass a mutable 'List<T>'")
		} else if xsType.Kind == types.List {
			c.checkMutCallArg(e.Args[0], xsType, "argument 1 of 'clear'")
		}
		return types.TypeVoid, true

	case "Arena":
		c.info.UsesAlloc = true
		if len(e.Args) != 1 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'Arena' expects 1 argument, got %d", len(e.Args)), "call 'Arena(cap_bytes)'")
			return types.TypeArena, true
		}
		capType := c.checkExpr(e.Args[0], types.TypeI64)
		if capType.Kind != types.Unknown && capType.Kind != types.I64 {
			c.error(
				e.Args[0].NodeSpan(),
				"E2004",
				fmt.Sprintf("argument 1 of 'Arena': expected 'i64', got '%s'", capType.String()),
				expectedMismatchSuggestion(types.TypeI64, capType),
			)
		}
		return types.TypeArena, true

	case "arena_reset":
		c.info.UsesAlloc = true
		if len(e.Args) != 1 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'arena_reset' expects 1 argument, got %d", len(e.Args)), "call 'arena_reset(pool)'")
			return types.TypeVoid, true
		}
		aType := c.checkExpr(e.Args[0], types.TypeArena)
		if aType.Kind != types.Unknown && aType.Kind != types.Arena {
			c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of 'arena_reset': expected 'Arena', got '%s'", aType.String()), "pass a mutable 'Arena'")
		} else if aType.Kind == types.Arena {
			c.checkMutCallArg(e.Args[0], aType, "argument 1 of 'arena_reset'")
		}
		return types.TypeVoid, true

	case "arena_used":
		c.info.UsesAlloc = true
		if len(e.Args) != 1 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'arena_used' expects 1 argument, got %d", len(e.Args)), "call 'arena_used(pool)'")
			return types.TypeI64, true
		}
		aType := c.checkExpr(e.Args[0], types.TypeArena)
		if aType.Kind != types.Unknown && aType.Kind != types.Arena {
			c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of 'arena_used': expected 'Arena', got '%s'", aType.String()), "pass an 'Arena'")
		}
		return types.TypeI64, true

	case "arena_cap":
		c.info.UsesAlloc = true
		if len(e.Args) != 1 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(e.Span, "E2010", fmt.Sprintf("builtin 'arena_cap' expects 1 argument, got %d", len(e.Args)), "call 'arena_cap(pool)'")
			return types.TypeI64, true
		}
		aType := c.checkExpr(e.Args[0], types.TypeArena)
		if aType.Kind != types.Unknown && aType.Kind != types.Arena {
			c.error(e.Args[0].NodeSpan(), "E2004", fmt.Sprintf("argument 1 of 'arena_cap': expected 'Arena', got '%s'", aType.String()), "pass an 'Arena'")
		}
		return types.TypeI64, true
	}
	return nil, false
}

func (c *checker) checkV04BuiltinCall(e *ast.CallExpr, expected *types.Type) (*types.Type, bool) {
	switch e.Callee {
	case "wrapping_add", "wrapping_sub", "wrapping_mul",
		"saturating_add", "saturating_sub", "saturating_mul":
		if len(e.Args) != 2 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(
				e.Span,
				"E2010",
				fmt.Sprintf("builtin '%s' expects 2 arguments, got %d", e.Callee, len(e.Args)),
				fmt.Sprintf("call '%s(a, b)' with two integer arguments of the same type", e.Callee),
			)
			if expected != nil && expected.IsInt() {
				return expected, true
			}
			return types.TypeUnknown, true
		}
		var at, bt *types.Type
		if expected != nil && expected.IsInt() {
			at = c.checkExpr(e.Args[0], expected)
			bt = c.checkExpr(e.Args[1], expected)
		} else if isUnsuffixedIntLit(e.Args[0]) && !isUnsuffixedIntLit(e.Args[1]) {
			bt = c.checkExpr(e.Args[1], nil)
			var aexp *types.Type
			if bt.IsInt() {
				aexp = bt
			}
			at = c.checkExpr(e.Args[0], aexp)
		} else {
			at = c.checkExpr(e.Args[0], nil)
			var bexp *types.Type
			if at.IsInt() {
				bexp = at
			}
			bt = c.checkExpr(e.Args[1], bexp)
		}
		if at.Kind == types.Unknown || bt.Kind == types.Unknown {
			return types.TypeUnknown, true
		}
		if !at.Equal(bt) {
			c.error(
				e.Span,
				"E2004",
				fmt.Sprintf("mismatched argument types for '%s': '%s' and '%s'", e.Callee, at.String(), bt.String()),
				numericMismatchSuggestion(at, bt),
			)
			return types.TypeUnknown, true
		}
		if !at.IsInt() {
			c.error(
				e.Span,
				"E2012",
				fmt.Sprintf("builtin '%s' requires integer operands, got '%s'", e.Callee, at.String()),
				"use integer operands (i8..i64 or u8..u64)",
			)
			return types.TypeUnknown, true
		}
		return at, true

	case "sort":
		if len(e.Args) != 1 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(
				e.Span,
				"E2010",
				fmt.Sprintf("builtin 'sort' expects 1 argument, got %d", len(e.Args)),
				"call 'sort(xs)' with a mutable array, slice, or List of numeric values",
			)
			return types.TypeVoid, true
		}
		xt := c.checkExpr(e.Args[0], nil)
		if xt.Kind != types.Unknown {
			var elem *types.Type
			switch xt.Kind {
			case types.Array, types.Slice, types.List:
				elem = xt.Elem
			default:
				c.error(
					e.Args[0].NodeSpan(),
					"E2004",
					fmt.Sprintf("builtin 'sort' expects an array, slice, or List, got '%s'", xt.String()),
					"pass a mutable [T; N], []T, or List<T> of numeric values",
				)
				return types.TypeVoid, true
			}
			if elem == nil || !elem.IsNumeric() {
				c.error(
					e.Args[0].NodeSpan(),
					"E2004",
					fmt.Sprintf("builtin 'sort' only supports numeric element types, got '%s'", xt.String()),
					"use an array, slice, or List of i8..i64, u8..u64, f32, or f64",
				)
			}
			c.checkMutCallArg(e.Args[0], xt, "sort")
		}
		return types.TypeVoid, true

	case "assert":
		if !c.info.TestMode {
			c.error(
				e.Span,
				"E2020",
				"'assert' is only available in 'kora test' mode",
				"move assertions into a '@test' function and run with 'kora test'",
			)
		}
		if len(e.Args) != 1 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(
				e.Span,
				"E2010",
				fmt.Sprintf("builtin 'assert' expects 1 argument, got %d", len(e.Args)),
				"call 'assert(cond)' with a 'bool' expression",
			)
			return types.TypeVoid, true
		}
		condType := c.checkExpr(e.Args[0], types.TypeBool)
		if condType.Kind != types.Unknown && condType.Kind != types.Bool {
			c.error(
				e.Args[0].NodeSpan(),
				"E2004",
				fmt.Sprintf("argument 1 of 'assert': expected 'bool', got '%s'", condType.String()),
				expectedMismatchSuggestion(types.TypeBool, condType),
			)
		}
		return types.TypeVoid, true

	case "assert_eq":
		if !c.info.TestMode {
			c.error(
				e.Span,
				"E2020",
				"'assert_eq' is only available in 'kora test' mode",
				"move assertions into a '@test' function and run with 'kora test'",
			)
		}
		if len(e.Args) != 2 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(
				e.Span,
				"E2010",
				fmt.Sprintf("builtin 'assert_eq' expects 2 arguments, got %d", len(e.Args)),
				"call 'assert_eq(actual, expected)' with two matching values",
			)
			return types.TypeVoid, true
		}
		var lt, rt *types.Type
		if isUnsuffixedNumLit(e.Args[0]) && !isUnsuffixedNumLit(e.Args[1]) {
			rt = c.checkExpr(e.Args[1], nil)
			var lexp *types.Type
			if rt.IsNumeric() {
				lexp = rt
			}
			lt = c.checkExpr(e.Args[0], lexp)
		} else {
			lt = c.checkExpr(e.Args[0], nil)
			var rexp *types.Type
			if lt.IsNumeric() {
				rexp = lt
			}
			rt = c.checkExpr(e.Args[1], rexp)
		}
		if lt.Kind != types.Unknown && rt.Kind != types.Unknown {
			if !lt.Equal(rt) {
				c.error(
					e.Span,
					"E2004",
					fmt.Sprintf("mismatched argument types for 'assert_eq': '%s' and '%s'", lt.String(), rt.String()),
					"pass two values of the same type to 'assert_eq'",
				)
			} else if !c.info.Registry.IsEqualityComparable(lt) {
				c.error(
					e.Span,
					"E2004",
					fmt.Sprintf("type '%s' cannot be compared with 'assert_eq'", lt.String()),
					"compare primitive, str, or equality-comparable struct/enum values",
				)
			}
		}
		return types.TypeVoid, true

	case "mmio_read_u8", "mmio_read_u16", "mmio_read_u32":
		var retType *types.Type
		switch e.Callee {
		case "mmio_read_u8":
			retType = types.TypeU8
		case "mmio_read_u16":
			retType = types.TypeU16
		case "mmio_read_u32":
			retType = types.TypeU32
		}
		if len(e.Args) != 1 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(
				e.Span,
				"E2010",
				fmt.Sprintf("builtin '%s' expects 1 argument, got %d", e.Callee, len(e.Args)),
				fmt.Sprintf("call '%s(addr)' with a 'u64' address", e.Callee),
			)
			return retType, true
		}
		addrType := c.checkExpr(e.Args[0], types.TypeU64)
		if addrType.Kind != types.Unknown && addrType.Kind != types.U64 {
			c.error(
				e.Args[0].NodeSpan(),
				"E2004",
				fmt.Sprintf("argument 1 of '%s': expected 'u64', got '%s'", e.Callee, addrType.String()),
				expectedMismatchSuggestion(types.TypeU64, addrType),
			)
		}
		return retType, true

	case "mmio_write_u8", "mmio_write_u16", "mmio_write_u32":
		var valExpected *types.Type
		switch e.Callee {
		case "mmio_write_u8":
			valExpected = types.TypeU8
		case "mmio_write_u16":
			valExpected = types.TypeU16
		case "mmio_write_u32":
			valExpected = types.TypeU32
		}
		if len(e.Args) != 2 {
			for _, arg := range e.Args {
				c.checkExpr(arg, nil)
			}
			c.error(
				e.Span,
				"E2010",
				fmt.Sprintf("builtin '%s' expects 2 arguments, got %d", e.Callee, len(e.Args)),
				fmt.Sprintf("call '%s(addr, val)' with a 'u64' address and '%s' value", e.Callee, valExpected.String()),
			)
			return types.TypeVoid, true
		}
		addrType := c.checkExpr(e.Args[0], types.TypeU64)
		if addrType.Kind != types.Unknown && addrType.Kind != types.U64 {
			c.error(
				e.Args[0].NodeSpan(),
				"E2004",
				fmt.Sprintf("argument 1 of '%s': expected 'u64', got '%s'", e.Callee, addrType.String()),
				expectedMismatchSuggestion(types.TypeU64, addrType),
			)
		}
		valType := c.checkExpr(e.Args[1], valExpected)
		if valType.Kind != types.Unknown && !valType.Equal(valExpected) {
			c.error(
				e.Args[1].NodeSpan(),
				"E2004",
				fmt.Sprintf("argument 2 of '%s': expected '%s', got '%s'", e.Callee, valExpected.String(), valType.String()),
				expectedMismatchSuggestion(valExpected, valType),
			)
		}
		return types.TypeVoid, true
	}
	return nil, false
}

func (c *checker) checkMemberCallExpr(e *ast.MemberCallExpr) *types.Type {
	if ident, ok := e.Object.(*ast.IdentExpr); ok {
		if _, inScope := c.scope.lookup(ident.Name); !inScope {
			if enumDef, isEnum := c.info.Registry.LookupEnum(ident.Name); isEnum {
				c.info.ExprTypes[e.Object] = types.NewEnum(enumDef.Name)
				v, ok := enumDef.Variant(e.Name)
				if !ok {
					for _, arg := range e.Args {
						c.checkExpr(arg, nil)
					}
					c.error(
						e.Span,
						"E2014",
						fmt.Sprintf("enum '%s' has no variant '%s'", enumDef.Name, e.Name),
						"check the variant name in the enum declaration",
					)
					return types.TypeUnknown
				}
				if v.Payload == nil {
					for _, arg := range e.Args {
						c.checkExpr(arg, nil)
					}
					c.error(
						e.Span,
						"E2014",
						fmt.Sprintf("unit enum variant '%s.%s' does not take a payload", enumDef.Name, v.Name),
						fmt.Sprintf("write '%s.%s' without parentheses", enumDef.Name, v.Name),
					)
					return types.NewEnum(enumDef.Name)
				}
				if len(e.Args) != 1 {
					for _, arg := range e.Args {
						c.checkExpr(arg, nil)
					}
					c.error(
						e.Span,
						"E2010",
						fmt.Sprintf("enum variant '%s.%s' expects 1 payload argument, got %d", enumDef.Name, v.Name, len(e.Args)),
						fmt.Sprintf("construct as '%s.%s(value)'", enumDef.Name, v.Name),
					)
					return types.NewEnum(enumDef.Name)
				}
				argType := c.checkExpr(e.Args[0], v.Payload)
				if argType.Kind != types.Unknown && v.Payload.Kind != types.Unknown && !argType.Equal(v.Payload) {
					c.error(
						e.Args[0].NodeSpan(),
						"E2004",
						fmt.Sprintf("enum variant '%s.%s' payload mismatch: expected '%s', got '%s'", enumDef.Name, v.Name, v.Payload.String(), argType.String()),
						expectedMismatchSuggestion(v.Payload, argType),
					)
				} else if argType.Kind != types.Unknown {
					c.setExprArenaDepth(e, c.exprArenaDepth(e.Args[0]))
					c.moveValue(e.Args[0], argType)
				}
				return types.NewEnum(enumDef.Name)
			}
		}
	}

	c.checkExpr(e.Object, nil)
	for _, arg := range e.Args {
		c.checkExpr(arg, nil)
	}
	c.error(
		e.Span,
		"E2014",
		"Kora does not have OOP methods; call a plain function or enum variant constructor",
		fmt.Sprintf("define a plain function '%s(obj, ...)' instead", e.Name),
	)
	return types.TypeUnknown
}

func (c *checker) checkStructLit(e *ast.StructLit) *types.Type {
	def, ok := c.info.Registry.LookupStruct(e.TypeName)
	if !ok {
		for _, f := range e.Fields {
			c.checkExpr(f.Value, nil)
		}
		if _, isEnum := c.info.Registry.LookupEnum(e.TypeName); isEnum {
			c.error(e.Span, "E2014", fmt.Sprintf("'%s' is an enum, not a struct", e.TypeName), fmt.Sprintf("construct an enum variant with '%s.Variant' or '%s.Variant(val)'", e.TypeName, e.TypeName))
		} else {
			c.error(e.Span, "E2003", fmt.Sprintf("unknown struct type '%s'", e.TypeName), fmt.Sprintf("declare 'struct %s { ... }' before constructing it", e.TypeName))
		}
		return types.TypeUnknown
	}

	seen := make(map[string]bool, len(e.Fields))
	maxDepth := 0
	for _, f := range e.Fields {
		if seen[f.Name] {
			c.error(
				f.Span,
				"E2002",
				fmt.Sprintf("duplicate field '%s' in '%s' literal", f.Name, e.TypeName),
				fmt.Sprintf("specify field '%s' only once", f.Name),
			)
			c.checkExpr(f.Value, nil)
			continue
		}
		seen[f.Name] = true
		sf, exists := def.Field(f.Name)
		if !exists {
			c.error(
				f.Span,
				"E2014",
				fmt.Sprintf("struct '%s' has no field '%s'", e.TypeName, f.Name),
				"remove the unknown field or add it to the struct declaration",
			)
			c.checkExpr(f.Value, nil)
			continue
		}
		vt := c.checkExpr(f.Value, sf.Type)
		if vt.Kind != types.Unknown && sf.Type.Kind != types.Unknown && !vt.Equal(sf.Type) {
			c.error(
				f.Value.NodeSpan(),
				"E2004",
				fmt.Sprintf("field '%s.%s': expected '%s', got '%s'", e.TypeName, f.Name, sf.Type.String(), vt.String()),
				expectedMismatchSuggestion(sf.Type, vt),
			)
		} else if vt.Kind != types.Unknown {
			if d := c.exprArenaDepth(f.Value); d > maxDepth {
				maxDepth = d
			}
			c.moveValue(f.Value, vt)
		}
	}
	c.setExprArenaDepth(e, maxDepth)

	for _, sf := range def.Fields {
		if !seen[sf.Name] {
			c.error(
				e.Span,
				"E2014",
				fmt.Sprintf("missing field '%s' in '%s' literal", sf.Name, e.TypeName),
				fmt.Sprintf("initialize field '%s: <%s>'", sf.Name, sf.Type.String()),
			)
		}
	}
	return types.NewStruct(e.TypeName)
}

func (c *checker) checkFieldExpr(e *ast.FieldExpr) *types.Type {
	if ident, ok := e.Object.(*ast.IdentExpr); ok {
		if _, inScope := c.scope.lookup(ident.Name); !inScope {
			if enumDef, isEnum := c.info.Registry.LookupEnum(ident.Name); isEnum {
				c.info.ExprTypes[e.Object] = types.NewEnum(enumDef.Name)
				v, ok := enumDef.Variant(e.Field)
				if !ok {
					c.error(
						e.Span,
						"E2014",
						fmt.Sprintf("enum '%s' has no variant '%s'", enumDef.Name, e.Field),
						"check the variant name in the enum declaration",
					)
					return types.TypeUnknown
				}
				if v.Payload != nil {
					c.error(
						e.Span,
						"E2014",
						fmt.Sprintf("enum variant '%s.%s' requires a payload of type '%s'", enumDef.Name, v.Name, v.Payload.String()),
						fmt.Sprintf("construct it as '%s.%s(value)'", enumDef.Name, v.Name),
					)
					return types.TypeUnknown
				}
				return types.NewEnum(enumDef.Name)
			}
		}
	}

	objType := c.checkExpr(e.Object, nil)
	if objType.Kind == types.Unknown {
		return types.TypeUnknown
	}
	if objType.Kind == types.Tensor {
		if e.Field == "len" || e.Field == "rows" || e.Field == "cols" {
			return types.TypeI64
		}
		c.error(
			e.Span,
			"E2014",
			fmt.Sprintf("type '%s' has no field '%s'", objType.String(), e.Field),
			fmt.Sprintf("'%s' exposes '.rows', '.cols', and '.len'", objType.String()),
		)
		return types.TypeUnknown
	}
	if objType.Kind == types.Array || objType.Kind == types.Slice || objType.Kind == types.List || objType.Kind == types.Deque || objType.Kind == types.Map || objType.Kind == types.String {
		if e.Field == "len" {
			return types.TypeI64
		}
		c.error(
			e.Span,
			"E2014",
			fmt.Sprintf("type '%s' has no field '%s'", objType.String(), e.Field),
			fmt.Sprintf("'%s' only exposes '.len'", objType.String()),
		)
		return types.TypeUnknown
	}
	if objType.Kind == types.Struct {
		def, _ := c.info.Registry.LookupStruct(objType.Name)
		sf, ok := def.Field(e.Field)
		if !ok {
			c.error(
				e.Span,
				"E2014",
				fmt.Sprintf("struct '%s' has no field '%s'", objType.Name, e.Field),
				"check the field name in the struct declaration",
			)
			return types.TypeUnknown
		}
		return sf.Type
	}
	c.error(
		e.Span,
		"E2014",
		fmt.Sprintf("cannot access field '%s' on type '%s'", e.Field, objType.String()),
		"field access is only supported on structs, arrays/slices ('.len'), and unit enum variants",
	)
	return types.TypeUnknown
}

func (c *checker) checkArrayLit(e *ast.ArrayLit, expected *types.Type) *types.Type {
	if len(e.Elems) == 0 {
		c.error(e.Span, "E2003", "empty array literals are not allowed in v0.2", "provide at least one element")
		return types.TypeUnknown
	}

	var elemExpected *types.Type
	if expected != nil {
		if expected.Kind == types.Array {
			elemExpected = expected.Elem
			if len(e.Elems) != expected.Len {
				c.error(
					e.Span,
					"E2004",
					fmt.Sprintf("array length mismatch: expected %d element(s), got %d", expected.Len, len(e.Elems)),
					fmt.Sprintf("provide exactly %d element(s)", expected.Len),
				)
			}
		} else if expected.Kind == types.Slice {
			elemExpected = expected.Elem
		}
	}

	elemType := c.checkExpr(e.Elems[0], elemExpected)
	maxDepth := c.exprArenaDepth(e.Elems[0])
	if elemExpected == nil && elemType.Kind != types.Unknown {
		elemExpected = elemType
	}
	if elemType.Kind != types.Unknown {
		c.moveValue(e.Elems[0], elemType)
	}
	for i := 1; i < len(e.Elems); i++ {
		et := c.checkExpr(e.Elems[i], elemExpected)
		if elemType.Kind == types.Unknown && et.Kind != types.Unknown {
			elemType = et
			if elemExpected == nil {
				elemExpected = et
			}
			if d := c.exprArenaDepth(e.Elems[i]); d > maxDepth {
				maxDepth = d
			}
			c.moveValue(e.Elems[i], et)
			continue
		}
		if et.Kind != types.Unknown && elemType.Kind != types.Unknown && !et.Equal(elemType) {
			c.error(
				e.Elems[i].NodeSpan(),
				"E2004",
				fmt.Sprintf("array element type mismatch: expected '%s', got '%s'", elemType.String(), et.String()),
				expectedMismatchSuggestion(elemType, et),
			)
		} else if et.Kind != types.Unknown {
			if d := c.exprArenaDepth(e.Elems[i]); d > maxDepth {
				maxDepth = d
			}
			c.moveValue(e.Elems[i], et)
		}
	}
	c.setExprArenaDepth(e, maxDepth)

	if elemType.Kind == types.Void {
		c.error(e.Span, "E2003", "array element type cannot be 'void'", "use a concrete value type")
		return types.TypeUnknown
	}
	if elemType.Kind != types.Unknown && c.info.Registry.TypeContainsSlice(elemType) {
		c.error(e.Span, "E2013", fmt.Sprintf("arrays cannot contain slice type '%s' in v0.2", elemType.String()), "arrays of slices ([[]T; N]) are forbidden in v0.2")
		return types.TypeUnknown
	}
	if elemType.Kind == types.Unknown {
		return types.TypeUnknown
	}
	return types.NewArray(elemType, len(e.Elems))
}

func (c *checker) checkArrayRepeatLit(e *ast.ArrayRepeatLit, expected *types.Type) *types.Type {
	count, ok := c.parsePositiveLen(e.CountRaw, e.Span, "array repeat count")

	var elemExpected *types.Type
	if expected != nil {
		if expected.Kind == types.Array {
			elemExpected = expected.Elem
			if ok && count != expected.Len {
				c.error(
					e.Span,
					"E2004",
					fmt.Sprintf("array length mismatch: expected %d element(s), got %d", expected.Len, count),
					fmt.Sprintf("use repeat count %d", expected.Len),
				)
			}
		} else if expected.Kind == types.Slice {
			elemExpected = expected.Elem
		}
	}

	valType := c.checkExpr(e.Value, elemExpected)
	if valType.Kind == types.Void {
		c.error(e.Span, "E2003", "array element type cannot be 'void'", "use a concrete value type")
		return types.TypeUnknown
	}
	if valType.Kind != types.Unknown && c.info.Registry.TypeContainsSlice(valType) {
		c.error(e.Span, "E2013", fmt.Sprintf("arrays cannot contain slice type '%s' in v0.2", valType.String()), "arrays of slices ([[]T; N]) are forbidden in v0.2")
		return types.TypeUnknown
	}
	if valType.Kind != types.Unknown && c.info.Registry.IsOwning(valType) {
		if ok && count > 1 {
			c.error(
				e.Span,
				"E2017",
				fmt.Sprintf("cannot repeat owning value of type '%s' %d times; array repeat requires a Copy type", valType.String(), count),
				"initialize each element explicitly or use a List<T> with push()",
			)
		} else {
			c.moveValue(e.Value, valType)
		}
	}
	c.setExprArenaDepth(e, c.exprArenaDepth(e.Value))
	if valType.Kind == types.Unknown || !ok {
		return types.TypeUnknown
	}
	return types.NewArray(valType, count)
}

func (c *checker) checkTryExpr(e *ast.TryExpr) *types.Type {
	valType := c.checkExpr(e.Value, nil)
	if valType.Kind == types.Unknown {
		return types.TypeUnknown
	}
	if valType.Kind != types.Result {
		c.error(
			e.Span,
			"E2016",
			fmt.Sprintf("operator '?' requires a Result<T, E> expression, got '%s'", valType.String()),
			"apply '?' only to expressions of type Result<T, E>",
		)
		return types.TypeUnknown
	}
	if c.curFunc == nil || c.curFunc.Return.Kind != types.Result {
		c.error(
			e.Span,
			"E2016",
			"operator '?' can only be used inside a function returning Result<_, E>",
			"change the enclosing function return type to Result<..., E> or handle the error with 'match'",
		)
		return valType.Ok
	}
	if !valType.Err.Equal(c.curFunc.Return.Err) {
		c.error(
			e.Span,
			"E2016",
			fmt.Sprintf("incompatible error type for '?': got '%s', enclosing function returns error type '%s'", valType.Err.String(), c.curFunc.Return.Err.String()),
			"match the error explicitly and convert it to the enclosing function's error type",
		)
	}
	if c.info.Registry.IsOwning(valType.Err) && c.exprArenaDepth(e.Value) > 0 {
		c.error(
			e.Span,
			"E2019",
			"cannot return arena-allocated error value via '?'",
			"allocate the error value outside any 'arena' block",
		)
	}
	if c.info.Registry.IsOwning(valType) {
		c.moveValue(e.Value, valType)
		if d := c.exprArenaDepth(e.Value); d > 0 && c.info.Registry.IsOwning(valType.Ok) {
			c.setExprArenaDepth(e, d)
		}
	}
	return valType.Ok
}

// --- Match Checking & Exhaustiveness ---

func (c *checker) checkMatch(m *ast.MatchExpr, isValue bool, expected *types.Type) (*types.Type, flowResult) {
	c.info.MatchArmValues[m] = isValue
	subjectType := c.checkExpr(m.Subject, nil)

	if len(m.Arms) == 0 {
		c.error(m.Span, "E2015", "match expression must have at least one arm", "add arms covering every variant or a '_' wildcard arm")
		return types.TypeUnknown, flowResult{}
	}

	var enumDef *types.EnumDef
	subjectSupported := false
	switch subjectType.Kind {
	case types.Enum:
		enumDef, subjectSupported = c.info.Registry.LookupEnum(subjectType.Name)
	case types.Result, types.Bool, types.Unknown:
		subjectSupported = true
	default:
		c.error(
			m.Subject.NodeSpan(),
			"E2015",
			fmt.Sprintf("cannot match on type '%s'", subjectType.String()),
			"match supports enum, Result<T, E>, and bool in v0.2",
		)
	}

	seenWildcard := false
	seenVariants := make(map[string]bool)
	seenOk := false
	seenErr := false
	seenTrue := false
	seenFalse := false

	var unified *types.Type
	if isValue && expected != nil && expected.Kind != types.Unknown {
		unified = expected
	}

	allReturn := true
	allDiverge := true
	sawAnyValueArm := false
	subjectDepth := c.exprArenaDepth(m.Subject)
	baseMoved := c.snapshotMoved()
	mergedMoved := make(map[*binding]moveEntry)
	anyNonDiverging := false
	maxResultDepth := 0

	moveMatchSubject := func(payloadType *types.Type, patSpan diag.Span) {
		if payloadType == nil || !c.info.Registry.IsOwning(payloadType) {
			return
		}
		switch subj := m.Subject.(type) {
		case *ast.IdentExpr:
			sb, found := c.scope.lookup(subj.Name)
			if !found || sb.moved {
				return
			}
			if sb.isBorrowedParam() {
				c.error(
					patSpan,
					"E2017",
					fmt.Sprintf("cannot move owning payload out of '%s' parameter '%s'", sb.paramMode.String(), sb.name),
					fmt.Sprintf("declare parameter '%s' as 'take %s: %s' if ownership transfer is intended", sb.name, sb.name, sb.typ.String()),
				)
				return
			}
			if c.isActiveArenaPool(sb) {
				c.error(
					patSpan,
					"E2019",
					fmt.Sprintf("cannot move arena '%s' while it is active in an 'arena' block", sb.name),
					"move the arena only outside its active 'arena' block",
				)
				return
			}
			sb.moved = true
			sb.movedAt = patSpan
		default:
			if isPlaceProjection(m.Subject) {
				c.error(
					patSpan,
					"E2017",
					fmt.Sprintf("cannot move owning payload of type '%s' out of container/struct", payloadType.String()),
					"match on a local variable or use a wildcard '_' binding instead",
				)
			}
		}
	}

	for i := range m.Arms {
		arm := &m.Arms[i]
		c.restoreMoved(baseMoved)
		prevScope := c.scope
		armScope := newScope(prevScope)
		c.scope = armScope

		pat := arm.Pattern
		if seenWildcard {
			c.error(
				pat.Span,
				"E2015",
				"unreachable match arm after wildcard '_'",
				"move '_' to the last arm or remove the unreachable arm",
			)
		}

		if pat.Kind == ast.PatternWildcard {
			if seenWildcard {
				c.error(pat.Span, "E2015", "duplicate wildcard '_' arm in match", "keep only a single '_' arm at the end")
			}
			seenWildcard = true
		} else if subjectSupported && subjectType.Kind != types.Unknown {
			switch subjectType.Kind {
			case types.Enum:
				if pat.Kind != ast.PatternEnumVariant {
					c.error(pat.Span, "E2015", fmt.Sprintf("invalid pattern for enum '%s'", enumDef.Name), fmt.Sprintf("use '%s.Variant' or '_'", enumDef.Name))
					break
				}
				if pat.EnumName != enumDef.Name {
					c.error(pat.Span, "E2015", fmt.Sprintf("pattern enum '%s' does not match subject enum '%s'", pat.EnumName, enumDef.Name), fmt.Sprintf("use '%s.<Variant>'", enumDef.Name))
					break
				}
				v, ok := enumDef.Variant(pat.Variant)
				if !ok {
					c.error(pat.Span, "E2015", fmt.Sprintf("enum '%s' has no variant '%s'", enumDef.Name, pat.Variant), "check the variant name in the enum declaration")
					break
				}
				if seenVariants[v.Name] {
					c.error(pat.Span, "E2015", fmt.Sprintf("duplicate match pattern for '%s.%s'", enumDef.Name, v.Name), "remove the duplicate arm")
				}
				seenVariants[v.Name] = true
				if v.Payload == nil {
					if pat.Binding != "" {
						c.error(pat.Span, "E2015", fmt.Sprintf("unit variant '%s.%s' does not carry a payload to bind", enumDef.Name, v.Name), fmt.Sprintf("write '%s.%s' without parentheses", enumDef.Name, v.Name))
					}
				} else if pat.Binding != "" {
					moveMatchSubject(v.Payload, pat.Span)
					bDepth := 0
					if c.info.Registry.IsOwning(v.Payload) {
						bDepth = subjectDepth
					}
					armScope.vars[pat.Binding] = &binding{
						name:       pat.Binding,
						typ:        v.Payload,
						mutable:    false,
						node:       arm,
						span:       pat.Span,
						arenaDepth: bDepth,
					}
					c.info.VarTypes[arm] = v.Payload
				}

			case types.Result:
				switch pat.Kind {
				case ast.PatternResultOk:
					if seenOk {
						c.error(pat.Span, "E2015", "duplicate 'Ok' pattern in match", "remove the duplicate arm")
					}
					seenOk = true
					if pat.Binding != "" {
						moveMatchSubject(subjectType.Ok, pat.Span)
						bDepth := 0
						if c.info.Registry.IsOwning(subjectType.Ok) {
							bDepth = subjectDepth
						}
						armScope.vars[pat.Binding] = &binding{
							name:       pat.Binding,
							typ:        subjectType.Ok,
							mutable:    false,
							node:       arm,
							span:       pat.Span,
							arenaDepth: bDepth,
						}
						c.info.VarTypes[arm] = subjectType.Ok
					}
				case ast.PatternResultErr:
					if seenErr {
						c.error(pat.Span, "E2015", "duplicate 'Err' pattern in match", "remove the duplicate arm")
					}
					seenErr = true
					if pat.Binding != "" {
						moveMatchSubject(subjectType.Err, pat.Span)
						bDepth := 0
						if c.info.Registry.IsOwning(subjectType.Err) {
							bDepth = subjectDepth
						}
						armScope.vars[pat.Binding] = &binding{
							name:       pat.Binding,
							typ:        subjectType.Err,
							mutable:    false,
							node:       arm,
							span:       pat.Span,
							arenaDepth: bDepth,
						}
						c.info.VarTypes[arm] = subjectType.Err
					}
				default:
					c.error(pat.Span, "E2015", "invalid pattern for Result", "use 'Ok(v)', 'Err(e)', or '_'")
				}

			case types.Bool:
				if pat.Kind != ast.PatternBool {
					c.error(pat.Span, "E2015", "invalid pattern for 'bool'", "use 'true', 'false', or '_'")
					break
				}
				if pat.BoolVal {
					if seenTrue {
						c.error(pat.Span, "E2015", "duplicate 'true' pattern in match", "remove the duplicate arm")
					}
					seenTrue = true
				} else {
					if seenFalse {
						c.error(pat.Span, "E2015", "duplicate 'false' pattern in match", "remove the duplicate arm")
					}
					seenFalse = true
				}
			}
		}

		// Type-check arm body.
		var armExpected *types.Type
		if isValue && unified != nil && unified.Kind != types.Unknown {
			armExpected = unified
		}

		var armType *types.Type
		var armFlow flowResult
		var armValueExpr ast.Expr
		if arm.Block != nil {
			armFlow = c.checkStmtsFlow(arm.Block.Stmts)
			if arm.Tail != nil {
				var tailType *types.Type
				var tailFlow flowResult
				if mTail, ok := arm.Tail.(*ast.MatchExpr); ok {
					tailType, tailFlow = c.checkMatch(mTail, isValue, armExpected)
					c.info.ExprTypes[mTail] = tailType
				} else {
					tailType = c.checkExpr(arm.Tail, armExpected)
					if tailType.Kind == types.Never {
						tailFlow.diverges = true
					}
				}
				if tailFlow.returns {
					armFlow.returns = true
				}
				if tailFlow.diverges {
					armFlow.diverges = true
				}
				if armFlow.diverges {
					armType = types.TypeNever
				} else {
					armType = tailType
					armValueExpr = arm.Tail
				}
			} else if armFlow.diverges {
				armType = types.TypeNever
			} else if isValue {
				c.error(
					arm.Span,
					"E2004",
					"match arm block in value position must produce a value or diverge",
					"end the block with an expression (without ';') or a 'return'/'break'/'continue' statement",
				)
				armType = types.TypeUnknown
			} else {
				armType = types.TypeVoid
			}
		} else if arm.Value != nil {
			if mNested, ok := arm.Value.(*ast.MatchExpr); ok {
				armType, armFlow = c.checkMatch(mNested, isValue, armExpected)
				c.info.ExprTypes[mNested] = armType
			} else {
				armType = c.checkExpr(arm.Value, armExpected)
				if armType.Kind == types.Never {
					armFlow.diverges = true
				}
			}
			if !armFlow.diverges {
				armValueExpr = arm.Value
			}
		} else {
			armType = types.TypeUnknown
		}

		if isValue && armValueExpr != nil && armType.Kind != types.Unknown && armType.Kind != types.Never {
			if d := c.exprArenaDepth(armValueExpr); d > maxResultDepth {
				maxResultDepth = d
			}
			c.moveValue(armValueExpr, armType)
		}

		if !armFlow.returns {
			allReturn = false
		}
		if !armFlow.diverges {
			allDiverge = false
			anyNonDiverging = true
			mergeExistingMovedInto(mergedMoved, c.snapshotMoved(), baseMoved)
		}

		if isValue && armType.Kind != types.Never {
			sawAnyValueArm = true
			if unified == nil {
				if armType.Kind != types.Unknown {
					unified = armType
				}
			} else if unified.Kind != types.Unknown && armType.Kind != types.Unknown && !armType.Equal(unified) {
				c.error(
					arm.Span,
					"E2004",
					fmt.Sprintf("match arm type mismatch: expected '%s', got '%s'", unified.String(), armType.String()),
					expectedMismatchSuggestion(unified, armType),
				)
			}
		}

		c.popScope(prevScope)
	}
	if anyNonDiverging {
		post := copyMoved(baseMoved)
		mergeExistingMovedInto(post, mergedMoved, baseMoved)
		c.applyMoved(post)
	} else {
		c.applyMoved(baseMoved)
	}
	c.setExprArenaDepth(m, maxResultDepth)

	// Exhaustiveness check.
	exhaustive := seenWildcard
	if !seenWildcard && subjectSupported && subjectType.Kind != types.Unknown {
		switch subjectType.Kind {
		case types.Enum:
			var missing []string
			for _, v := range enumDef.Variants {
				if !seenVariants[v.Name] {
					missing = append(missing, enumDef.Name+"."+v.Name)
				}
			}
			if len(missing) == 0 {
				exhaustive = true
			} else {
				c.error(
					m.Span,
					"E2015",
					fmt.Sprintf("non-exhaustive match on enum '%s'; missing: %s", enumDef.Name, strings.Join(missing, ", ")),
					"add arms for all missing variants or a '_' wildcard arm",
				)
			}

		case types.Result:
			var missing []string
			if !seenOk {
				missing = append(missing, "Ok")
			}
			if !seenErr {
				missing = append(missing, "Err")
			}
			if len(missing) == 0 {
				exhaustive = true
			} else {
				c.error(
					m.Span,
					"E2015",
					fmt.Sprintf("non-exhaustive match on Result; missing: %s", strings.Join(missing, ", ")),
					"add arms for both 'Ok' and 'Err' or a '_' wildcard arm",
				)
			}

		case types.Bool:
			var missing []string
			if !seenTrue {
				missing = append(missing, "true")
			}
			if !seenFalse {
				missing = append(missing, "false")
			}
			if len(missing) == 0 {
				exhaustive = true
			} else {
				c.error(
					m.Span,
					"E2015",
					fmt.Sprintf("non-exhaustive match on 'bool'; missing: %s", strings.Join(missing, ", ")),
					"add arms for both 'true' and 'false' or a '_' wildcard arm",
				)
			}
		}
	}

	fl := flowResult{
		returns:  exhaustive && allReturn,
		diverges: exhaustive && allDiverge,
	}

	if !isValue {
		if fl.diverges {
			return types.TypeNever, fl
		}
		return types.TypeVoid, fl
	}
	if !sawAnyValueArm && allDiverge {
		return types.TypeNever, fl
	}
	if unified == nil {
		return types.TypeUnknown, fl
	}
	if unified.Kind != types.Unknown && c.info.Registry.TypeContainsSlice(unified) {
		c.error(
			m.Span,
			"E2013",
			"match expression cannot evaluate to a slice in v0.2",
			"match on the slice or assign into a local slice inside each arm instead",
		)
		return types.TypeUnknown, fl
	}
	return unified, fl
}

func numericMismatchSuggestion(left, right *types.Type) string {
	if left.IsNumeric() && right.IsNumeric() {
		return fmt.Sprintf("convert operands explicitly with 'as %s' or 'as %s'", left.String(), right.String())
	}
	return "ensure both operands have the same type"
}

func expectedMismatchSuggestion(expected, actual *types.Type) string {
	if expected.IsNumeric() && actual.IsNumeric() {
		return fmt.Sprintf("convert explicitly with 'as %s'", expected.String())
	}
	return fmt.Sprintf("provide a value of type '%s'", expected.String())
}
