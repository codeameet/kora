// Package ir defines Kora's language-neutral typed intermediate representation.
// It is designed as the permanent host for future ownership/borrow modes
// (PassRead, PassMut, PassTake), drop insertion, @no_heap checks, and multiple
// backends (C11, LLVM/MLIR).
package ir

import (
	"kora/internal/diag"
	"kora/internal/types"
)

// PassMode specifies how a parameter is passed to a function.
type PassMode int

const (
	PassRead PassMode = iota
	PassMut
	PassTake
)

var passModeNames = [...]string{
	PassRead: "read",
	PassMut:  "mut",
	PassTake: "take",
}

// String returns the textual name of the pass mode.
func (m PassMode) String() string {
	if int(m) >= 0 && int(m) < len(passModeNames) {
		return passModeNames[m]
	}
	return "unknown"
}

// TempID uniquely identifies a parameter or local variable/temporary inside a Function.
// Valid IDs start at 1; 0 denotes an unset TempID.
type TempID int

// Local represents a function-scoped local variable or compiler temporary.
type Local struct {
	ID      TempID
	Name    string
	Type    *types.Type
	Mutable bool
	Owning  bool
}

// Param represents a function parameter with its ownership PassMode.
type Param struct {
	ID   TempID
	Name string
	Type *types.Type
	Mode PassMode
}

// PlaceStepKind identifies a single projection step in a Place path.
type PlaceStepKind int

const (
	StepField PlaceStepKind = iota
	StepIndex
)

var placeStepKindNames = [...]string{
	StepField: "field",
	StepIndex: "index",
}

// String returns the textual name of the place step kind.
func (k PlaceStepKind) String() string {
	if int(k) >= 0 && int(k) < len(placeStepKindNames) {
		return placeStepKindNames[k]
	}
	return "unknown"
}

// PlaceStep is a single field or index projection off a Place root.
type PlaceStep struct {
	Kind  PlaceStepKind
	Field string // for StepField
	Index TempID // for StepIndex (i64 temp)
}

// Place identifies an addressable storage location (root param/local plus
// zero or more field/index projection steps).
type Place struct {
	Root  TempID
	Steps []PlaceStep
}

// Op identifies the operation performed by a Value expression.
type Op int

const (
	OpAdd Op = iota
	OpSub
	OpMul
	OpDiv
	OpMod
	OpNeg
	OpNot
	OpEq
	OpNe
	OpLt
	OpLe
	OpGt
	OpGe
	OpAnd
	OpOr
	OpCast
	OpConstInt
	OpConstFloat
	OpConstBool
	OpConstStr
	OpCopy
	OpCall
	OpPrint
	OpPrintln
	OpStructLit
	OpArrayLit
	OpArrayRepeat
	OpSliceFromArr
	OpSliceFromSlice
	OpFieldGet
	OpIndexGet
	OpLen
	OpEnumLit
	OpResultOk
	OpResultErr
	OpTag
	OpPayload
	OpListNew
	OpListPush
	OpListPop
	OpListClear
	OpStringNew
	OpStringFromStr
	OpStringPush
	OpStringClear
	OpStringView
	OpArenaNew
	OpArenaReset
	OpArenaUsed
	OpArenaCap
	OpSliceFromList
	OpMove
	OpAddrOf
	OpBitAnd
	OpBitOr
	OpBitXor
	OpBitNot
	OpShl
	OpShr
	OpWrappingAdd
	OpWrappingSub
	OpWrappingMul
	OpSaturatingAdd
	OpSaturatingSub
	OpSaturatingMul
	OpMmioRead
	OpMmioWrite
	OpAssert
	OpSort
	OpDequeNew
	OpDequePushBack
	OpDequePushFront
	OpDequePopBack
	OpDequePopFront
	OpDequeClear
	OpMapNew
	OpMapSet
	OpMapGet
	OpMapHas
	OpMapRemove
	OpMapClear
	OpTensorNew
	OpTensorGet
	OpTensorSet
	OpTensorFill
	OpTensorAdd
	OpTensorSub
	OpTensorMul
	OpTensorScale
	OpTensorDot
	OpTensorMatmul
	OpTensorMatmulPar
	OpTensorTranspose
	OpTensorRelu
	OpTensorSigmoid
	OpTensorTanh
	OpTensorSoftmax
	OpTensorSum
	OpTensorArgmax
	OpStdlib
	OpSpawn
	OpJoin
)

var opNames = [...]string{
	OpAdd:            "add",
	OpSub:            "sub",
	OpMul:            "mul",
	OpDiv:            "div",
	OpMod:            "mod",
	OpNeg:            "neg",
	OpNot:            "not",
	OpEq:             "eq",
	OpNe:             "ne",
	OpLt:             "lt",
	OpLe:             "le",
	OpGt:             "gt",
	OpGe:             "ge",
	OpAnd:            "and",
	OpOr:             "or",
	OpCast:           "cast",
	OpConstInt:       "const_int",
	OpConstFloat:     "const_float",
	OpConstBool:      "const_bool",
	OpConstStr:       "const_str",
	OpCopy:           "copy",
	OpCall:           "call",
	OpPrint:          "print",
	OpPrintln:        "println",
	OpStructLit:      "struct_lit",
	OpArrayLit:       "array_lit",
	OpArrayRepeat:    "array_repeat",
	OpSliceFromArr:   "slice_from_arr",
	OpSliceFromSlice: "slice_from_slice",
	OpFieldGet:       "field_get",
	OpIndexGet:       "index_get",
	OpLen:            "len",
	OpEnumLit:        "enum_lit",
	OpResultOk:       "result_ok",
	OpResultErr:      "result_err",
	OpTag:            "tag",
	OpPayload:        "payload",
	OpListNew:        "list_new",
	OpListPush:       "list_push",
	OpListPop:        "list_pop",
	OpListClear:      "list_clear",
	OpStringNew:      "string_new",
	OpStringFromStr:  "string_from_str",
	OpStringPush:     "string_push",
	OpStringClear:    "string_clear",
	OpStringView:     "string_view",
	OpArenaNew:       "arena_new",
	OpArenaReset:     "arena_reset",
	OpArenaUsed:      "arena_used",
	OpArenaCap:       "arena_cap",
	OpSliceFromList:  "slice_from_list",
	OpMove:           "move",
	OpAddrOf:         "addr_of",
	OpBitAnd:         "bit_and",
	OpBitOr:          "bit_or",
	OpBitXor:         "bit_xor",
	OpBitNot:         "bit_not",
	OpShl:            "shl",
	OpShr:            "shr",
	OpWrappingAdd:    "wrapping_add",
	OpWrappingSub:    "wrapping_sub",
	OpWrappingMul:    "wrapping_mul",
	OpSaturatingAdd:  "saturating_add",
	OpSaturatingSub:  "saturating_sub",
	OpSaturatingMul:  "saturating_mul",
	OpMmioRead:       "mmio_read",
	OpMmioWrite:      "mmio_write",
	OpAssert:         "assert",
	OpSort:           "sort",
	OpDequeNew:       "deque_new",
	OpDequePushBack:  "deque_push_back",
	OpDequePushFront: "deque_push_front",
	OpDequePopBack:   "deque_pop_back",
	OpDequePopFront:  "deque_pop_front",
	OpDequeClear:     "deque_clear",
	OpMapNew:         "map_new",
	OpMapSet:         "map_set",
	OpMapGet:         "map_get",
	OpMapHas:         "map_has",
	OpMapRemove:      "map_remove",
	OpMapClear:       "map_clear",
	OpTensorNew:       "tensor_new",
	OpTensorGet:       "tensor_get",
	OpTensorSet:       "tensor_set",
	OpTensorFill:      "tensor_fill",
	OpTensorAdd:       "tensor_add",
	OpTensorSub:       "tensor_sub",
	OpTensorMul:       "tensor_mul",
	OpTensorScale:     "tensor_scale",
	OpTensorDot:       "tensor_dot",
	OpTensorMatmul:    "tensor_matmul",
	OpTensorMatmulPar: "tensor_matmul_par",
	OpTensorTranspose: "tensor_transpose",
	OpTensorRelu:      "tensor_relu",
	OpTensorSigmoid:   "tensor_sigmoid",
	OpTensorTanh:      "tensor_tanh",
	OpTensorSoftmax:   "tensor_softmax",
	OpTensorSum:       "tensor_sum",
	OpTensorArgmax:    "tensor_argmax",
	OpStdlib:          "stdlib",
	OpSpawn:          "spawn",
	OpJoin:           "join",
}

// String returns a human-readable name for the IR op.
func (o Op) String() string {
	if int(o) >= 0 && int(o) < len(opNames) {
		return opNames[o]
	}
	return "unknown"
}

// Value represents a flat, typed IR value expression.
type Value struct {
	Op          Op
	Type        *types.Type
	Left        TempID
	Right       TempID
	IntVal      int64
	UintVal     uint64
	FloatVal    float64
	BoolVal     bool
	StrVal      string
	Callee      string
	Args        []TempID
	ArgModes    []PassMode // OpCall: per-argument pass mode matching Args
	ArgPlaces   []Place    // OpCall: per-argument addressable place when ArgHasPlace[i] is true
	ArgHasPlace []bool     // OpCall: true when argument i is passed as a direct place borrow
	SrcType     *types.Type
	FieldName   string   // OpFieldGet
	FieldNames  []string // OpStructLit (matching Args order)
	Tag         int32    // OpEnumLit, OpPayload
	HasPayload  bool     // OpEnumLit
	HasBounds   bool     // OpSliceFromArr, OpSliceFromSlice, OpSliceFromList (Args = [startT, endT])
	HasPlace    bool     // true when SrcPlace holds addressable storage (slice, list, string, arena, len, field_get, addr_of)
	SrcPlace    Place    // source storage when HasPlace is true
	IsExtern    bool     // OpCall: true when calling an extern fn
}

// Stmt is implemented by every IR statement node.
type Stmt interface {
	stmtNode()
	NodeSpan() diag.Span
}

// Block holds a sequential list of IR statements.
type Block struct {
	Stmts []Stmt
	Span  diag.Span
}

func (b *Block) stmtNode()           {}
func (b *Block) NodeSpan() diag.Span { return b.Span }

// AssignStmt assigns the result of Value to Target.
type AssignStmt struct {
	Target TempID
	Value  Value
	Span   diag.Span
}

func (s *AssignStmt) stmtNode()           {}
func (s *AssignStmt) NodeSpan() diag.Span { return s.Span }

// AssignPlaceStmt writes Value into the addressable storage at Target.
type AssignPlaceStmt struct {
	Target Place
	Value  TempID
	Span   diag.Span
}

func (s *AssignPlaceStmt) stmtNode()           {}
func (s *AssignPlaceStmt) NodeSpan() diag.Span { return s.Span }

// IfStmt branches on Cond. Else may be nil.
type IfStmt struct {
	Cond TempID
	Then *Block
	Else *Block
	Span diag.Span
}

func (s *IfStmt) stmtNode()           {}
func (s *IfStmt) NodeSpan() diag.Span { return s.Span }

// WhileStmt executes CondBlock at the top of each iteration to compute Cond,
// and executes Body while Cond is true. Continue jumps back to CondBlock.
type WhileStmt struct {
	CondBlock *Block
	Cond      TempID
	Body      *Block
	Span      diag.Span
}

func (s *WhileStmt) stmtNode()           {}
func (s *WhileStmt) NodeSpan() diag.Span { return s.Span }

// BreakStmt exits the innermost enclosing WhileStmt.
type BreakStmt struct {
	Span diag.Span
}

func (s *BreakStmt) stmtNode()           {}
func (s *BreakStmt) NodeSpan() diag.Span { return s.Span }

// ContinueStmt jumps to the top (CondBlock) of the innermost enclosing WhileStmt.
type ContinueStmt struct {
	Span diag.Span
}

func (s *ContinueStmt) stmtNode()           {}
func (s *ContinueStmt) NodeSpan() diag.Span { return s.Span }

// ReturnStmt returns from the current function, optionally with Value.
type ReturnStmt struct {
	HasValue bool
	Value    TempID
	Span     diag.Span
}

func (s *ReturnStmt) stmtNode()           {}
func (s *ReturnStmt) NodeSpan() diag.Span { return s.Span }

// CallStmt executes a call (void function, print, println, or discarded value).
type CallStmt struct {
	Value Value
	Span  diag.Span
}

func (s *CallStmt) stmtNode()           {}
func (s *CallStmt) NodeSpan() diag.Span { return s.Span }

// DropStmt drops an owning local or temporary if its alive flag is true,
// and resets its alive flag to false.
type DropStmt struct {
	Target TempID
	Type   *types.Type
	Span   diag.Span
}

func (s *DropStmt) stmtNode()           {}
func (s *DropStmt) NodeSpan() diag.Span { return s.Span }

// DropPlaceStmt drops an owning value stored at an addressable Place
// (for example before overwriting an element, field, or mut param target).
type DropPlaceStmt struct {
	Target Place
	Type   *types.Type
	Span   diag.Span
}

func (s *DropPlaceStmt) stmtNode()           {}
func (s *DropPlaceStmt) NodeSpan() diag.Span { return s.Span }

// MarkDeadStmt clears the alive flag of an owning local or temporary without
// running its destructor (used after moving ownership out of a value).
type MarkDeadStmt struct {
	Target TempID
	Span   diag.Span
}

func (s *MarkDeadStmt) stmtNode()           {}
func (s *MarkDeadStmt) NodeSpan() diag.Span { return s.Span }

// ArenaScopeStmt saves Pool's bump watermark into Watermark on entry,
// executes Body, and restores Pool's watermark on normal exit.
// Early exits (return, break, continue, ?) emit ArenaRestoreStmt first.
type ArenaScopeStmt struct {
	Pool      Place
	Watermark TempID
	Body      *Block
	Span      diag.Span
}

func (s *ArenaScopeStmt) stmtNode()           {}
func (s *ArenaScopeStmt) NodeSpan() diag.Span { return s.Span }

// ArenaRestoreStmt restores Pool's bump watermark from Watermark.
type ArenaRestoreStmt struct {
	Pool      Place
	Watermark TempID
	Span      diag.Span
}

func (s *ArenaRestoreStmt) stmtNode()           {}
func (s *ArenaRestoreStmt) NodeSpan() diag.Span { return s.Span }

// ExternFunc represents a declared foreign C-ABI function in the lowered IR.
type ExternFunc struct {
	Name   string
	Params []*types.Type
	Return *types.Type
	NoHeap bool
	Span   diag.Span
}

// ContractStmt asserts a runtime requires/ensures contract condition.
type ContractStmt struct {
	Kind string // "requires" or "ensures"
	Cond TempID
	Msg  string
	Span diag.Span
}

func (s *ContractStmt) stmtNode()           {}
func (s *ContractStmt) NodeSpan() diag.Span { return s.Span }

// Function is a lowered function definition with all locals registered flat.
type Function struct {
	Name        string
	Params      []Param
	Locals      []Local
	Return      *types.Type
	Body        *Block
	NoHeap      bool
	IsKernel    bool
	NumRequires int
	NumEnsures  int
	Span        diag.Span
}

// Module is the top-level lowered IR program.
type Module struct {
	Registry     *types.Registry
	Externs      []*ExternFunc
	Funcs        []*Function
	UsesAlloc    bool
	UsesThreads  bool
	UsesArgs     bool
	UsesStdlib   bool
	Freestanding bool
}
